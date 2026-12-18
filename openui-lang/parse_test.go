package openuilang

import (
	"slices"
	"testing"
)

func TestParseQueries(t *testing.T) {
	lib := loadFixtureLibrary(t)
	src := `root = Stack([Text(a.n + b.n + c.n)])
a = Query("t", {x: bRows}, {n: 1})
bRows = b.rows
b = Query("t", {x: a.rows, y: $f}, {n: 2})
c = Query("t", {y: $g, z: $f}, {n: 3})
d = Query("t", {self: d.n}, {})`
	p := Parse(src, lib)
	if !slices.Equal(p.cycles, []string{"a", "b", "d"}) {
		t.Errorf("cycles = %v", p.cycles)
	}
	var cycleErrs []string
	for i := range p.Errors {
		if p.Errors[i].Code == "query-cycle" {
			cycleErrs = append(cycleErrs, p.Errors[i].StatementID)
		}
	}
	if !slices.Equal(cycleErrs, []string{"a", "d"}) {
		t.Errorf("query-cycle errors on %v, want [a d]", cycleErrs)
	}
	// An alias hides a query read the raw statement does not show.
	if got := p.queries[0].waitsFor; !slices.Equal(got, []string{"b"}) {
		t.Errorf("a waits for %v", got)
	}
	if got := p.queries[2].deps; !slices.Equal(got, []string{"$g", "$f"}) {
		t.Errorf("c deps = %v", got)
	}
}

func TestParseStateDefaults(t *testing.T) {
	lib := loadFixtureLibrary(t)
	src := `$n = @Count([1, 2])
$m = $n + $later
$later = 5
$up = @Upper("x")
$list = [$n, {k: $n * 10}]
root = Stack([Text($n + $used)])`
	p := Parse(src, lib)
	want := `{"$n":2,"$m":2,"$later":5,"$up":null,"$list":[2,{"k":20}],"$used":null}`
	if got := string(MarshalJSON(p.State)); got != want {
		t.Errorf("state = %s, want %s", got, want)
	}
}

func TestParseStatementNames(t *testing.T) {
	p := Parse("b = 1\nroot = Stack([])\nb = 2\n$s = 1", nil)
	if got := p.StatementNames(); !slices.Equal(got, []string{"b", "root", "$s"}) {
		t.Errorf("names = %v", got)
	}
}

// A redefinition decides a statement's kind: the later one wins (spec §2.3).
func TestParseQueriesAndMutations(t *testing.T) {
	p := Parse(`root = Stack([Button("Save", @Run(save))])
save = Query("old", {})
rows = Query("list", {})
save = Mutation("save", {})
del = Mutation("delete", {})`, nil)
	if got := p.Queries(); !slices.Equal(got, []string{"rows"}) {
		t.Errorf("queries = %v", got)
	}
	if got := p.Mutations(); !slices.Equal(got, []string{"save", "del"}) {
		t.Errorf("mutations = %v", got)
	}
}

// Text without a statement renders nothing and reports nothing; it is
// incomplete when empty or left open.
func TestParseNoStatements(t *testing.T) {
	tests := []struct {
		src        string
		incomplete bool
	}{
		{"", true},
		{"  \n", true},
		{"// only a comment", true},
		{"just prose", false},
		{`"open string`, true},
	}
	for _, tt := range tests {
		p := Parse(tt.src, nil)
		if p.Root != nil || len(p.Errors) > 0 || p.Incomplete != tt.incomplete {
			t.Errorf("%q: root %v, errors %v, incomplete %v", tt.src, p.Root, p.Errors, p.Incomplete)
		}
	}
}
