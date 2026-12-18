// Package fixture loads the OpenUI 1.0 conformance cases and compares canonical
// Level-1 summaries with the rules of the suite's README ("Comparison"), exactly as
// the upstream runner packages/lang-core/src/__tests__/conformance.test.ts does.
package fixture

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

// Case is one fixture folder. Exactly one of Input, Chunks and Checks describes
// the program: Chunks for streaming cases, Checks for validation cases, Input
// (plus Patch for editing cases) otherwise.
type Case struct {
	ID       string // "<area>/<name>"
	Input    string
	Chunks   []string
	Patch    string
	HasPatch bool
	Checks   []Check
	Expected []byte // expected.json; nil for validation cases
}

// Check is one entry of validation.json.
type Check struct {
	Rules json.RawMessage `json:"rules"`
	Value json.RawMessage `json:"value"`
	Valid bool            `json:"valid"`
}

// Roundtrip reports whether the case also checks serialize-then-parse.
func (c Case) Roundtrip() bool { return strings.Contains(c.ID, "-roundtrip-") }

// Load reads every case under dir (the folder holding library.json), sorted by ID.
func Load(dir string) ([]Case, error) {
	areas, err := subdirs(dir)
	if err != nil {
		return nil, err
	}
	var cases []Case
	for _, area := range areas {
		names, err := subdirs(filepath.Join(dir, area))
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			c, err := load(filepath.Join(dir, area, name))
			if err != nil {
				return nil, err
			}
			c.ID = area + "/" + name
			cases = append(cases, c)
		}
	}
	return cases, nil
}

// subdirs lists dir's subdirectories in sorted order (os.ReadDir sorts).
func subdirs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

func load(dir string) (Case, error) {
	var c Case
	read := func(name string) ([]byte, bool, error) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return b, err == nil, err
	}
	if b, ok, err := read("validation.json"); err != nil {
		return c, err
	} else if ok {
		var v struct{ Cases []Check }
		if err := json.Unmarshal(b, &v); err != nil {
			return c, fmt.Errorf("%s/validation.json: %w", dir, err)
		}
		c.Checks = v.Cases
		return c, nil
	}
	var err error
	if c.Expected, _, err = read("expected.json"); err != nil {
		return c, err
	}
	if b, ok, err := read("chunks.json"); err != nil {
		return c, err
	} else if ok {
		if err := json.Unmarshal(b, &c.Chunks); err != nil {
			return c, fmt.Errorf("%s/chunks.json: %w", dir, err)
		}
		return c, nil
	}
	b, _, err := read("input.oui")
	if err != nil {
		return c, err
	}
	c.Input = string(b)
	b, c.HasPatch, err = read("patch.oui")
	c.Patch = string(b)
	return c, err
}

type compareFunc func(want, got any) bool

// rules are the README comparison rules, keyed by summary field, in report order.
var rules = []struct {
	key      string
	optional bool // compared only when expected.json lists the key
	equal    compareFunc
}{
	{"root", false, same},
	{"errors", false, func(w, g any) bool {
		ws, gs := list(w), list(g)
		return len(ws) == len(gs) && claims(ws, gs)
	}},
	{"unresolved", false, func(w, g any) bool { return same(asSet(w), asSet(g)) }},
	{"orphans", false, func(w, g any) bool { return same(asSet(w), asSet(g)) }},
	{"incomplete", false, same},
	{"state", true, same},
	{"statements", true, same},
	{"errorObjects", true, func(w, g any) bool { return claims(list(w), list(g)) }},
}

// Diff compares an actual canonical summary with expected.json and returns one
// line per mismatching field ("key: expected X, got Y"); nil means they agree.
// Object key order never matters; errors are a multiset whose expected entries
// match on the keys they list; unresolved and orphans are sets.
func Diff(expected, actual []byte) ([]string, error) {
	want, err := decode(expected)
	if err != nil {
		return nil, fmt.Errorf("expected: %w", err)
	}
	got, err := decode(actual)
	if err != nil {
		return nil, fmt.Errorf("actual: %w", err)
	}
	var diffs []string
	for _, r := range rules {
		w, listed := want[r.key]
		if r.optional && !listed {
			continue
		}
		if !r.equal(w, got[r.key]) {
			diffs = append(diffs, fmt.Sprintf("%s: expected %s, got %s", r.key, show(w), show(got[r.key])))
		}
	}
	return diffs, nil
}

// Root returns the "root" field of a canonical summary.
func Root(summary []byte) (any, error) {
	m, err := decode(summary)
	return m["root"], err
}

// Same reports whether two decoded JSON values are deeply equal.
func Same(a, b any) bool { return same(a, b) }

func decode(b []byte) (map[string]any, error) {
	var m map[string]any
	err := json.Unmarshal(b, &m)
	return m, err
}

func show(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func same(a, b any) bool { return reflect.DeepEqual(a, b) }

func list(v any) []map[string]any {
	xs, _ := v.([]any)
	out := make([]map[string]any, 0, len(xs))
	for _, x := range xs {
		m, _ := x.(map[string]any)
		out = append(out, m)
	}
	return out
}

// claims lets each expected entry claim its own actual entry that agrees on the
// keys it lists (an absent actual key reads as null), so an errors entry without
// statementId matches any statement. Entries listing more keys claim first.
func claims(expected, actual []map[string]any) bool {
	pool := slices.Clone(actual)
	order := slices.Clone(expected)
	slices.SortStableFunc(order, func(a, b map[string]any) int { return len(b) - len(a) })
	for _, e := range order {
		i := slices.IndexFunc(pool, func(a map[string]any) bool {
			for k, v := range e {
				if !same(v, a[k]) {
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

// asSet sorts and deduplicates a list of names; anything else is returned as is.
func asSet(v any) any {
	xs, ok := v.([]any)
	if !ok {
		return v
	}
	names := make([]string, 0, len(xs))
	for _, x := range xs {
		s, ok := x.(string)
		if !ok {
			return v
		}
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
