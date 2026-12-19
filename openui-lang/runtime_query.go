package openuilang

import (
	"container/heap"
	"math"
	"slices"
	"strings"
	"time"
)

// queryEntry is a registered query: what it asked last and how it stands.
type queryEntry struct {
	id   string
	tool string
	args Value
	// key is the cache key of the current call; prevKey the one whose result
	// stays visible while it loads (spec §6.1).
	key, prevKey string
	// waitFor are the queries it reads; waiting reports one without a result
	// yet.
	waitFor     []string
	waiting     bool
	everFetched bool
	refresh     time.Duration
	next        time.Time
	timer       int // position in the refresh queue, -1 if unscheduled
	order       int // breaks timer ties in registration order
	slot        int // position in the current cache entry's users
	problem     *Problem
}

// cacheEntry is the result for one query key.
type cacheEntry struct {
	// users subscribe to deliveries. previous counts queries that only
	// display this result while waiting for a different key.
	users    []*queryEntry
	previous int
	refetch  bool
	data     Value
	// has reports a result: null is one.
	has bool
	// failed reports that the last fetch failed: it is not fetched again
	// until a refresh.
	failed   bool
	inFlight uint64
	at       time.Time
}

// settleQuery stores a query fetch's answer, returning the queries showing
// it.
func (r *Runtime) settleQuery(id uint64, f *fetch, result Value, err error, fx *effects) []*queryEntry {
	c := r.cache[f.key]
	if c == nil || c.inFlight != id {
		return nil
	}
	c.inFlight = 0
	fx.redraw = true
	users := c.users
	if err == nil {
		c.data, c.has, c.failed, c.at = result, true, false, r.now
	} else {
		c.failed = true
	}
	for _, q := range users {
		if err != nil {
			q.problem = queryProblem(q.id, f.tool, err)
		} else {
			q.problem = nil
			q.everFetched = true
			r.releasePrevious(q)
		}
		if q.refresh > 0 {
			r.schedule(q, r.now.Add(q.refresh))
		}
	}
	if c.refetch && !r.streaming {
		c.refetch = false
		r.startFetch(users[0], fx)
	}
	return users
}

// queryProblem is a failed query fetch (spec §6.4, §8.2).
func queryProblem(statement, tool string, err error) *Problem {
	p := &Problem{Source: SourceQuery, StatementID: statement, Component: "Query", ToolName: tool}
	if tools, ok := notFound(err); ok {
		p.Code = "tool-not-found"
		p.Message = `Query tool "` + tool + `" not found`
		if len(tools) > 0 {
			p.Hint = "Available tools: " + strings.Join(tools, ", ")
		}
		return p
	}
	p.Code = "tool-error"
	p.Message = `Query "` + tool + `" failed: ` + err.Error()
	return p
}

// Tick reports the time: queries whose refresh interval is due fetch again
// (spec §6.1). Call it at the time a [WakeEffect] asked for.
func (r *Runtime) Tick(now time.Time) []Effect {
	r.budget = newBudget()
	r.now = now
	var fx effects
	r.wakeAt = time.Time{} // the host consumed the previous wake
	if r.streaming {
		return nil
	}
	for len(r.timers) > 0 && !r.timers[0].next.After(now) {
		q := r.timers[0]
		r.schedule(q, time.Time{})
		if q.waiting {
			r.schedule(q, now.Add(q.refresh))
			continue
		}
		// A fetch in flight schedules the next refresh when it answers.
		if r.cache[q.key].inFlight == 0 {
			r.startFetch(q, &fx)
		}
	}
	return r.finish(&fx)
}

// Refresh fetches every query again, as a refresh button does; a failed
// one is retried. A query waiting on another stays waiting.
func (r *Runtime) Refresh() []Effect {
	r.budget = newBudget()
	var fx effects
	before := r.lastID
	for _, q := range r.queries {
		r.invalidate(q, before, &fx)
	}
	return r.finish(&fx)
}

// QueryStatus reports whether a query is loading, also when it waits on a
// query that is, and whether that load is a refetch, with an earlier
// result shown meanwhile (spec §6.1).
func (r *Runtime) QueryStatus(statement string) (loading, refetching bool) {
	q := r.query(statement)
	if q == nil {
		return false, false
	}
	loading = r.pending(q, make(map[*queryEntry]bool))
	return loading, loading && q.everFetched
}

// The search stops at the first pending fetch. A query already visited
// through another branch need not be searched a second time.
func (r *Runtime) pending(q *queryEntry, seen map[*queryEntry]bool) bool {
	if r.cache[q.key].inFlight != 0 {
		return true
	}
	if !q.waiting || seen[q] {
		return false
	}
	seen[q] = true
	for _, id := range q.waitFor {
		if dep := r.query(id); dep != nil && r.pending(dep, seen) {
			return true
		}
	}
	return false
}

// queryDefaults holds the queries' defaults (spec §6.1), each worked out
// on its first read and then kept, so every read of a query before its
// first result is the same object, as in lang-core's query manager. A
// query's defaults may read another query's, declared before or after it
// (spec §2.3), so they never depend on statement order. A read that closes
// a loop of defaults reads null, as a reference that closes a cycle does
// (spec §2.3); lang-core's conformance runner recurses there until its
// stack overflows.
type queryDefaults struct {
	queries []queryInfo
	// at indexes queries by name.
	at     map[string]int
	values map[string]Value
}

func newQueryDefaults(queries []queryInfo) queryDefaults {
	d := queryDefaults{
		queries: queries,
		at:      make(map[string]int, len(queries)),
		values:  make(map[string]Value),
	}
	for i := range queries {
		d.at[queries[i].id] = i
	}
	return d
}

// get returns the defaults of query id, working them out with eval on the
// first read since they were last forgotten. A statement that is no query
// reads null.
func (d queryDefaults) get(id string, eval func(node) Value) Value {
	if v, ok := d.values[id]; ok {
		return v
	}
	i, ok := d.at[id]
	if !ok {
		return nil
	}
	// Set first: a read from within them closes a loop.
	d.values[id] = nil
	v := eval(d.queries[i].defaults)
	d.values[id] = v
	return v
}

// forget drops the defaults worked out: the state or the results they read
// may have changed.
func (d queryDefaults) forget() { clear(d.values) }

func (r *Runtime) query(id string) *queryEntry { return r.queryIDs[id] }

// shown is the cache entry whose result a query shows: its current key's,
// else while that loads the previous key's. It is nil before any.
func (r *Runtime) shown(q *queryEntry) *cacheEntry {
	if c := r.cache[q.key]; c != nil && c.has {
		return c
	}
	if q.prevKey == "" {
		return nil
	}
	if c := r.cache[q.prevKey]; c != nil && c.has {
		return c
	}
	return nil
}

// syncQueries registers the program's queries and fetches each whose tool
// or args changed (spec §6.1). It works out every query, or with changed
// set, only those reading the results of the queries in it, which a fetch
// answered. A query reading another is worked out again when the result
// that one shows changes, a bounded number of rounds.
func (r *Runtime) syncQueries(fx *effects, changed []*queryEntry) {
	if r.streaming {
		return
	}
	infos := r.prog.queries
	if r.synced != r.prog {
		r.synced = r.prog
		r.dropQueries(infos)
		r.defaults = newQueryDefaults(infos)
		r.readers = make(map[string][]int)
		for i := range infos {
			for _, id := range infos[i].waitsFor {
				r.readers[id] = append(r.readers[id], i)
			}
		}
	}
	// Defaults may read a result without any tool or argument reading it.
	// Invalidate them even when no query needs to be reapplied.
	r.defaults.forget()
	var dirty, next []int
	if changed == nil {
		for i := range infos {
			dirty = r.updateQuery(&infos[i], fx, dirty)
		}
	} else {
		for _, q := range changed {
			dirty = append(dirty, r.readers[q.id]...)
		}
	}
	for round := 0; len(dirty) > 0 && round < len(infos); round++ {
		// Preserve declaration order, including when several subscribers
		// share a key or a query reads multiple changed results.
		slices.Sort(dirty)
		r.defaults.forget()
		for _, i := range slices.Compact(dirty) {
			next = r.updateQuery(&infos[i], fx, next)
		}
		dirty, next = next, dirty[:0]
	}
}

func (r *Runtime) updateQuery(info *queryInfo, fx *effects, next []int) []int {
	var before *cacheEntry
	if q := r.query(info.id); q != nil {
		before = r.shown(q)
	}
	if r.shown(r.applyQuery(info, fx)) != before {
		next = append(next, r.readers[info.id]...)
	}
	return next
}

// dropQueries unregisters the queries the program no longer has.
func (r *Runtime) dropQueries(infos []queryInfo) {
	declared := make(map[string]bool, len(infos))
	for i := range infos {
		declared[infos[i].id] = true
	}
	r.queries = slices.DeleteFunc(r.queries, func(q *queryEntry) bool {
		if declared[q.id] {
			return false
		}
		r.schedule(q, time.Time{})
		r.unsubscribe(q)
		r.releasePrevious(q)
		delete(r.queryIDs, q.id)
		return true
	})
	for i, q := range r.queries {
		q.order = i
	}
}

// maxRefresh bounds a refresh interval, so a huge one cannot overflow.
const maxRefresh = 100 * 365 * 24 * time.Hour

// applyQuery works q out with the current state and results, and fetches
// it when nothing is cached or in flight for its key. It returns the
// registered query.
func (r *Runtime) applyQuery(info *queryInfo, fx *effects) *queryEntry {
	tool := ""
	if info.tool != nil {
		tool = toString(r.eval(info.tool))
	}
	args := r.eval(info.args)
	var interval time.Duration
	if info.refresh != nil {
		if secs := toNumber(r.eval(info.refresh)); secs > 0 {
			interval = time.Duration(math.Min(secs*float64(time.Second), float64(maxRefresh)))
		}
	}
	key := r.queryKey(tool, args, info.deps)

	q := r.query(info.id)
	if q == nil {
		q = &queryEntry{id: info.id, timer: -1, order: len(r.queries)}
		r.queries = append(r.queries, q)
		r.queryIDs[q.id] = q
	}
	if q.key != key {
		r.subscribe(q, key)
	}
	q.tool, q.args = tool, args
	q.waitFor = info.waitsFor
	q.waiting = slices.Contains(r.prog.cycles, q.id) || slices.ContainsFunc(q.waitFor, func(id string) bool {
		dep := r.query(id)
		return dep == nil || r.shown(dep) == nil
	})
	c := r.cache[key]
	if !q.waiting && c.inFlight == 0 && (c.refetch || !c.has && !c.failed) {
		c.refetch = false
		r.startFetch(q, fx)
	}
	if interval != q.refresh {
		q.refresh = interval
		var next time.Time
		// An answer in flight schedules the next refresh when it arrives.
		if interval > 0 && c.inFlight == 0 && !r.now.IsZero() {
			next = r.now.Add(interval)
		}
		r.schedule(q, next)
	}
	return q
}

// queryKey identifies what a query asks: its tool, its args and the values
// of the $names they read, objects with sorted keys.
func (r *Runtime) queryKey(tool string, args Value, deps []string) string {
	b := appendJSONString(nil, tool)
	b = append(b, 0)
	b = appendStable(b, args)
	if len(deps) > 0 {
		values := NewMap(len(deps))
		for _, name := range deps {
			values.Set(name, page{r, r.budget}.state(name))
		}
		b = append(b, 0)
		b = appendStable(b, values)
	}
	return string(b)
}

// appendStable writes v as JSON with object keys sorted and NaN and the
// infinities told apart.
func appendStable(b []byte, v Value) []byte {
	switch v := v.(type) {
	case Number:
		switch f := float64(v); {
		case math.IsNaN(f):
			return append(b, `"__NaN__"`...)
		case math.IsInf(f, 1):
			return append(b, `"__Inf__"`...)
		case math.IsInf(f, -1):
			return append(b, `"__-Inf__"`...)
		}
	case List:
		b = append(b, '[')
		for i, item := range v {
			if i > 0 {
				b = append(b, ',')
			}
			b = appendStable(b, item)
		}
		return append(b, ']')
	case *Map:
		b = append(b, '{')
		for i, k := range slices.Sorted(slices.Values(v.Keys())) {
			if i > 0 {
				b = append(b, ',')
			}
			item, _ := v.Get(k)
			b = appendJSONString(b, k)
			b = append(b, ':')
			b = appendStable(b, item)
		}
		return append(b, '}')
	}
	return appendJSON(b, v)
}

// fetchArgs is what a fetch passes: the args, or {} without any.
func fetchArgs(args Value) Value {
	if args == nil {
		return NewMap(0)
	}
	return args
}

// startFetch hands q's call to the host.
func (r *Runtime) startFetch(q *queryEntry, fx *effects) {
	c := r.cache[q.key]
	r.lastID++
	c.inFlight = r.lastID
	r.fetches[r.lastID] = &fetch{statement: q.id, key: q.key, tool: q.tool}
	fx.add(FetchEffect{ID: r.lastID, Statement: q.id, Tool: q.tool, Args: copyValue(fetchArgs(q.args))})
	fx.redraw = true
}

// invalidate fetches q again. A fetch already started by this action or
// refresh covers every subscriber to the key. Only an older fetch needs
// another request queued behind it.
func (r *Runtime) invalidate(q *queryEntry, before uint64, fx *effects) {
	if r.streaming || q.waiting {
		return
	}
	c := r.cache[q.key]
	if c.inFlight == 0 {
		r.startFetch(q, fx)
	} else if c.inFlight <= before {
		c.refetch = true
	}
}

// subscribe changes keys without losing the last visible result, even
// across several edits before a fetch answers (spec §6.1).
func (r *Runtime) subscribe(q *queryEntry, key string) {
	c := r.cache[key]
	if c == nil {
		c = &cacheEntry{}
		r.cache[key] = c
	}
	q.problem = nil
	if q.key != "" {
		old := r.cache[q.key]
		if old.has && !c.has {
			r.releasePrevious(q)
			q.prevKey = q.key
			old.previous++
		}
		r.unsubscribe(q)
	}
	q.key, q.slot = key, len(c.users)
	c.users = append(c.users, q)
	if c.has {
		q.everFetched = true
		r.releasePrevious(q)
	}
}

func (r *Runtime) unsubscribe(q *queryEntry) {
	c := r.cache[q.key]
	last := len(c.users) - 1
	c.users[q.slot] = c.users[last]
	c.users[q.slot].slot = q.slot
	c.users[last] = nil
	c.users = c.users[:last]
	if last == 0 {
		// Previous results stay visible but never accept stale deliveries.
		delete(r.fetches, c.inFlight)
		c.inFlight, c.refetch = 0, false
		if c.previous == 0 {
			delete(r.cache, q.key)
		}
	}
}

func (r *Runtime) releasePrevious(q *queryEntry) {
	if q.prevKey == "" {
		return
	}
	c := r.cache[q.prevKey]
	c.previous--
	if c.previous == 0 && len(c.users) == 0 {
		delete(r.cache, q.prevKey)
	}
	q.prevKey = ""
}

// refreshQueue keeps the next wake available without scanning all queries
// after each delivery. Only queries with a scheduled refresh are in it.
type refreshQueue []*queryEntry

func (h refreshQueue) Len() int { return len(h) }
func (h refreshQueue) Less(i, j int) bool {
	if h[i].next.Equal(h[j].next) {
		return h[i].order < h[j].order
	}
	return h[i].next.Before(h[j].next)
}

func (h refreshQueue) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].timer, h[j].timer = i, j
}

func (h *refreshQueue) Push(v any) {
	q := v.(*queryEntry)
	q.timer = len(*h)
	*h = append(*h, q)
}

func (h *refreshQueue) Pop() any {
	last := len(*h) - 1
	q := (*h)[last]
	(*h)[last] = nil
	*h = (*h)[:last]
	q.timer = -1
	return q
}

func (r *Runtime) schedule(q *queryEntry, at time.Time) {
	q.next = at
	switch {
	case at.IsZero():
		if q.timer >= 0 {
			heap.Remove(&r.timers, q.timer)
		}
	case q.timer < 0:
		heap.Push(&r.timers, q)
	default:
		heap.Fix(&r.timers, q.timer)
	}
}

func (r *Runtime) wake(fx *effects) {
	if len(r.timers) == 0 || r.streaming {
		r.wakeAt = time.Time{}
		return
	}
	at := r.timers[0].next
	if !at.Equal(r.wakeAt) {
		fx.add(WakeEffect{At: at})
		r.wakeAt = at
	}
}
