package openuilang

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The Level 1 conformance cases of testdata/fixtures/1.0 (spec Appendix B),
// run and compared as the fixtures' README and lang-core's
// __tests__/conformance.test.ts do.

var fixtureDir = filepath.Join("testdata", "fixtures", "1.0")

// fixtureHost is the runner's page at stream end: no query has returned,
// so a query reads its defaults and a mutation is idle. It implements the
// library's one function, @Upper. Defaults that read each other end as
// null where the runner overflows its stack (queryDefaults).
type fixtureHost struct {
	p        *Program
	lib      *Library
	defaults queryDefaults
	budget   *budget
}

func newFixtureHost(p *Program, lib *Library) fixtureHost {
	return fixtureHost{p, lib, newQueryDefaults(p.queries), newBudget()}
}

func (h fixtureHost) state(name string) Value {
	v, _ := h.p.State.Get(name)
	return v
}

func (h fixtureHost) result(name string) Value {
	for _, m := range h.p.mutations {
		if m.id == name {
			return mutationResult("idle", nil, nil)
		}
	}
	return h.defaults.get(name, func(n node) Value {
		return newEvaluator(h.lib, h, h.budget).eval(n, false)
	})
}

func (fixtureHost) function(name string, args *Map) (Value, error) {
	if name != "Upper" {
		return nil, errors.New("no implementation of @" + name)
	}
	v, _ := args.Get("text")
	return String(strings.ToUpper(text(v))), nil
}

// fixtureSummary is a program's canonical result at stream end, decoded
// from JSON, and its evaluated tree.
func fixtureSummary(p *Program, lib *Library) (map[string]any, *Element) {
	h := newFixtureHost(p, lib)
	e := newEvaluator(lib, h, h.budget)
	tree := e.evaluateRoot(p)
	ev := func(n node) Value { return newEvaluator(lib, h, h.budget).eval(n, false) }
	var root Value
	if tree != nil {
		root = summarizeValue(tree, lib, ev)
	}
	problems := slices.Concat(p.Errors, h.budget.problems(e.problems))
	errs := make(List, len(problems))
	objects := make(List, len(problems))
	for i := range problems {
		pr := &problems[i]
		m := NewMap(2)
		m.Set("code", String(pr.Code))
		if pr.StatementID != "" {
			m.Set("statementId", String(pr.StatementID))
		}
		errs[i] = m
		raw, err := json.Marshal(pr)
		if err != nil {
			panic(err)
		}
		obj, err := ParseJSON(raw)
		if err != nil {
			panic(err)
		}
		objects[i] = obj
	}
	out := NewMap(8)
	out.Set("root", root)
	out.Set("errors", errs)
	out.Set("errorObjects", objects)
	out.Set("unresolved", stringList(p.Unresolved))
	out.Set("orphans", stringList(p.Orphans))
	out.Set("incomplete", Bool(p.Incomplete))
	out.Set("state", p.State)
	var summary map[string]any
	if err := json.Unmarshal(MarshalJSON(out), &summary); err != nil {
		panic(err)
	}
	return summary, tree
}

func stringList(ss []string) List {
	out := make(List, len(ss))
	for i, s := range ss {
		out[i] = String(s)
	}
	return out
}

// summarizeValue summarizes an evaluated value as the README's "How the
// tree is summarized" says. ev evaluates a @Set value at stream end.
func summarizeValue(v Value, lib *Library, ev func(node) Value) Value {
	switch v := v.(type) {
	case List:
		out := make(List, len(v))
		for i, item := range v {
			out[i] = summarizeValue(item, lib, ev)
		}
		return out
	case *Element:
		props := NewMap(v.Props.Len())
		for k, pv := range v.Props.All() {
			if s := summarizeValue(pv, lib, ev); s != nil {
				props.Set(k, s)
			}
		}
		out := NewMap(2)
		out.Set("type", String(v.Name))
		out.Set("props", props)
		return out
	case *Plan:
		actions := make(List, 0, v.Len())
		for _, a := range v.actions(lib, ev) {
			actions = append(actions, summarizeAction(a, lib, ev))
		}
		out := NewMap(1)
		out.Set("actions", actions)
		return out
	case Binding:
		out := NewMap(1)
		out.Set("$binding", String(v))
		return out
	case *Map:
		out := NewMap(v.Len())
		for k, item := range v.All() {
			out.Set(k, summarizeValue(item, lib, ev))
		}
		return out
	case exprValue:
		return nil
	}
	return v
}

// summarizeAction summarizes one action as {action, args}. Only a library
// action's args are summarized, as the upstream runner does; the others
// are as they are.
func summarizeAction(a Action, lib *Library, ev func(node) Value) Value {
	args := a.Args
	if lib.action(a.Name) != nil {
		args = make(List, len(a.Args))
		for i, v := range a.Args {
			args[i] = summarizeValue(v, lib, ev)
		}
	}
	out := NewMap(2)
	out.Set("action", String(a.Name))
	out.Set("args", args)
	return out
}

// sameJSON is deep equality of decoded JSON.
func sameJSON(a, b any) bool { return reflect.DeepEqual(a, b) }

// claims lets each expected entry claim its own actual entry that agrees on
// the keys it lists, an absent actual key reading as null. Entries listing
// more keys claim first.
func claims(expected, actual any) bool {
	want, _ := expected.([]any)
	pool, _ := actual.([]any)
	pool = slices.Clone(pool)
	want = slices.Clone(want)
	sort.SliceStable(want, func(i, j int) bool { return len(asObject(want[i])) > len(asObject(want[j])) })
	for _, w := range want {
		i := slices.IndexFunc(pool, func(a any) bool {
			got := asObject(a)
			for k, v := range asObject(w) {
				if !sameJSON(v, got[k]) {
					return false
				}
			}
			return true
		})
		if i < 0 {
			return false
		}
		pool = slices.Delete(pool, i, i+1)
	}
	return true
}

func asObject(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// asSet sorts and deduplicates a list of names.
func asSet(v any) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}
	names := make([]string, 0, len(list))
	for _, x := range list {
		s, _ := x.(string)
		names = append(names, s)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	out := make([]any, len(names))
	for i, s := range names {
		out[i] = s
	}
	return out
}

// fixtureRules are the README's comparison rules, by summary key. The
// optional ones apply only when expected.json lists them.
var fixtureRules = []struct {
	key      string
	optional bool
	same     func(want, got any) bool
}{
	{"root", false, sameJSON},
	{"errors", false, func(w, g any) bool {
		wl, _ := w.([]any)
		gl, _ := g.([]any)
		return len(wl) == len(gl) && claims(w, g)
	}},
	{"unresolved", false, func(w, g any) bool { return sameJSON(asSet(w), asSet(g)) }},
	{"orphans", false, func(w, g any) bool { return sameJSON(asSet(w), asSet(g)) }},
	{"incomplete", false, sameJSON},
	{"state", true, sameJSON},
	{"statements", true, sameJSON},
	{"errorObjects", true, claims},
}

func diffSummary(expected, actual map[string]any) []string {
	var diffs []string
	for _, r := range fixtureRules {
		want, listed := expected[r.key]
		if r.optional && !listed {
			continue
		}
		if !r.same(want, actual[r.key]) {
			w, _ := json.Marshal(want)
			g, _ := json.Marshal(actual[r.key])
			diffs = append(diffs, r.key+": expected "+string(w)+", got "+string(g))
		}
	}
	return diffs
}

// statementLine matches a line starting a statement at column 0, as the
// upstream runner reads an edited program: /^(\$?\w+)\s*=(?!=)/.
var statementLine = regexp.MustCompile(`^(\$?\w+)\s*=`)

func mergedStatements(text string) []any {
	out := []any{}
	for line := range strings.SplitSeq(text, "\n") {
		m := statementLine.FindStringSubmatchIndex(line)
		if len(m) < 4 || strings.HasPrefix(line[m[1]:], "=") {
			continue
		}
		out = append(out, line[m[2]:m[3]])
	}
	return out
}

func loadFixtureLibrary(t testing.TB) *Library {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtureDir, "library.json"))
	if err != nil {
		t.Fatal(err)
	}
	lib, err := ParseLibrary(data)
	if err != nil {
		t.Fatal(err)
	}
	return lib
}

// fixtureCases lists the case folders as "area/name", sorted.
func fixtureCases(t testing.TB) []string {
	t.Helper()
	cases, err := filepath.Glob(filepath.Join(fixtureDir, "*", "*", "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	more, err := filepath.Glob(filepath.Join(fixtureDir, "*", "*", "validation.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, f := range slices.Concat(cases, more) {
		rel, err := filepath.Rel(fixtureDir, filepath.Dir(f))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, filepath.ToSlash(rel))
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// readCase returns a case's files by name; absent ones are missing.
func readCase(t testing.TB, id string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(fixtureDir, id))
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string]string, len(entries))
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(fixtureDir, id, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = string(data)
	}
	return files
}

func TestConformance(t *testing.T) {
	lib := loadFixtureLibrary(t)
	ids := fixtureCases(t)
	if len(ids) != 59 {
		t.Errorf("found %d cases, want 59", len(ids))
	}
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			files := readCase(t, id)
			if v, ok := files["validation.json"]; ok {
				checkValidation(t, v)
				return
			}
			var expected map[string]any
			if err := json.Unmarshal([]byte(files["expected.json"]), &expected); err != nil {
				t.Fatal(err)
			}
			for _, d := range runProgram(t, id, lib, files, expected) {
				t.Error(d)
			}
		})
	}
}

func runProgram(t *testing.T, id string, lib *Library, files map[string]string, expected map[string]any) []string {
	check := func(mode string, p *Program, statements []any) []string {
		actual, tree := fixtureSummary(p, lib)
		if statements != nil {
			actual["statements"] = statements
		}
		diffs := diffSummary(expected, actual)
		if strings.Contains(id, "-roundtrip-") && tree != nil {
			text := serializeProgram(tree, nil, lib)
			again, _ := fixtureSummary(Parse(text, lib), lib)
			if !sameJSON(again["root"], expected["root"]) {
				diffs = append(diffs, "roundtrip: "+text)
			}
		}
		for i, d := range diffs {
			diffs[i] = mode + " " + d
		}
		return diffs
	}
	if c, ok := files["chunks.json"]; ok {
		var chunks []string
		if err := json.Unmarshal([]byte(c), &chunks); err != nil {
			t.Fatal(err)
		}
		s := NewStream(lib)
		for _, chunk := range chunks {
			s.Push(chunk)
		}
		return append(check("streamed", s.End(), nil), check("batch", Parse(strings.Join(chunks, ""), lib), nil)...)
	}
	if patch, ok := files["patch.oui"]; ok {
		merged := Merge(files["input.oui"], patch)
		return check("edited", Parse(merged, lib), mergedStatements(merged))
	}
	return check("parsed", Parse(files["input.oui"], lib), nil)
}

func checkValidation(t *testing.T, file string) {
	doc, err := ParseJSON([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	cases, _ := mapValue(asMap(doc), "cases").(List)
	if len(cases) == 0 {
		t.Fatal("no validation cases")
	}
	for i, c := range cases {
		m := asMap(c)
		rules := mapValue(m, "rules")
		value := mapValue(m, "value")
		_, failed := checkRules(value, parseRules(rules))
		if valid := mapValue(m, "valid") == Bool(true); failed == valid {
			t.Errorf("case %d %s %s: valid = %v, want %v", i, MarshalJSON(rules), MarshalJSON(value), !failed, valid)
		}
	}
}

// fixtureTexts returns every case's program text: input.oui, or its
// chunks joined.
func fixtureTexts(t *testing.T) map[string]string {
	texts := make(map[string]string)
	for _, id := range fixtureCases(t) {
		files := readCase(t, id)
		if c, ok := files["chunks.json"]; ok {
			var chunks []string
			if err := json.Unmarshal([]byte(c), &chunks); err != nil {
				t.Fatal(err)
			}
			texts[id] = strings.Join(chunks, "")
		} else if in, ok := files["input.oui"]; ok {
			texts[id] = in
		}
	}
	return texts
}

// Streaming equals parsing (spec §4): cut anywhere into two chunks, every
// fixture program streams to what a batch parse gives.
func TestStreamSplitEqualsParse(t *testing.T) {
	lib := loadFixtureLibrary(t)
	for id, text := range fixtureTexts(t) {
		want, _ := fixtureSummary(Parse(text, lib), lib)
		for cut := range len(text) + 1 {
			s := NewStream(lib)
			s.Push(text[:cut])
			s.Push(text[cut:])
			got, _ := fixtureSummary(s.End(), lib)
			if !reflect.DeepEqual(got, want) {
				g, _ := json.Marshal(got)
				w, _ := json.Marshal(want)
				t.Errorf("%s cut at %d:\n got %s\nwant %s", id, cut, g, w)
				break
			}
		}
	}
}
