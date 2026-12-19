package openuilang

import (
	"strconv"
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	lib := fixtureLibrary(t)
	const program = `$title = "Bug"
root = Stack([create, Metric("Open", @Count(t.rows)), Text(@Upper(u.name))])
t = Query("listTickets", {}, {rows: []})
u = Query(toolName, {}, {name: 5})
toolName = "users"
m = Mutation("createTicket", {title: $title})
create = Button("Create", Action([@Run(m), @ToAssistant("Created")]))
`
	tests := []struct {
		name   string
		policy Policy
		want   []string
	}{
		{"everything allowed", Policy{}, []string{"[] Text runtime-error"}},
		{
			"read only",
			Policy{NoMutations: true, NoRun: true, Tools: []string{"listTickets", "users"}, Hint: "Use @ToAssistant"},
			[]string{"[m] Mutation not-allowed", "[create] Run not-allowed", "[] Text runtime-error"},
		},
		{
			"unknown tool",
			Policy{Tools: []string{"listTickets"}},
			[]string{"[u] users unknown-tool /tool", "[] Text runtime-error"},
		},
		{"no tools", Policy{Tools: []string{}}, []string{
			"[t] listTickets unknown-tool /tool", "[u] users unknown-tool /tool", "[] Text runtime-error",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, problems := Check(program, lib, tt.policy)
			if p.Root == nil {
				t.Fatal("no root")
			}
			var got []string
			for _, pr := range problems {
				s := "[" + pr.StatementID + "] " + pr.Component + " " + pr.Code
				if pr.Path != "" {
					s += " " + pr.Path
				}
				got = append(got, s)
				if pr.Code == "not-allowed" && pr.Hint != tt.policy.Hint {
					t.Errorf("hint = %q, want the policy's", pr.Hint)
				}
			}
			if strings.Join(got, "\n") != strings.Join(tt.want, "\n") {
				t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}
		})
	}
}

func TestCheckToolMustBeLiteral(t *testing.T) {
	_, problems := Check("$tool = \"a\"\nroot = Stack([])\nq = Query($tool, {}, {})\n", fixtureLibrary(t), Policy{Tools: []string{"a"}})
	if len(problems) != 1 || problems[0].Code != "not-allowed" || problems[0].Path != "/tool" || problems[0].StatementID != "q" {
		t.Errorf("problems = %+v", problems)
	}
}

func TestCheckToolOrder(t *testing.T) {
	policy := Policy{NoMutations: true, Tools: []string{"z", "b", "b", "c", "d", "e", "f", "g", "a"}}
	_, problems := Check(`root = Stack([])
q = Query("first", {}, {})
m = Mutation("write", {})
ok = Query(alias, {}, {})
alias = "a"
other = Query("second", {}, {})
`, fixtureLibrary(t), policy)
	if len(problems) != 3 || problems[0].StatementID != "q" || problems[1].StatementID != "m" || problems[2].StatementID != "other" {
		t.Fatalf("problems out of order: %+v", problems)
	}
	for i, name := range []string{"first", "second"} {
		pr := problems[i*2]
		if pr.Code != "unknown-tool" || pr.Component != name || pr.Hint != "Tools: z, b, b, c, d, e, f, g, a" {
			t.Errorf("problem for %s = %+v", name, pr)
		}
	}
}

func TestCheckFieldDefault(t *testing.T) {
	p, problems := Check(`$title = {value: "Bug", componentType: "Input"}
root = Stack([Text(@Upper($title))])
`, fixtureLibrary(t), Policy{})
	if len(problems) != 0 {
		t.Fatalf("@Upper should read the field's string: %+v", problems)
	}
	if got := mapValue(p.State, "$title"); !Equal(got, jsonValue(t, `{"value":"Bug","componentType":"Input"}`)) {
		t.Errorf("stored field = %s", MarshalJSON(got))
	}
}

func BenchmarkCheckLargePolicy(b *testing.B) {
	lib := loadFixtureLibrary(b)
	policy := Policy{Tools: make([]string, 4096)}
	var src strings.Builder
	src.WriteString("root = Stack([])\n")
	for i := range policy.Tools {
		id := strconv.Itoa(i)
		policy.Tools[i] = "read" + id
		src.WriteString("q" + id + ` = Query("read` + id + `", {}, {})` + "\n")
	}
	text := src.String()
	b.ReportAllocs()
	for b.Loop() {
		if _, problems := Check(text, lib, policy); len(problems) != 0 {
			b.Fatal(problems[0])
		}
	}
}

func TestCheckDefaultsReadingEachOther(t *testing.T) {
	// Query defaults that read each other's results end as null instead of
	// looping.
	_, problems := Check(`root = Stack([Metric("A", @Count(a.rows))])
a = Query("x", {}, b)
b = Query("y", {}, a)
`, fixtureLibrary(t), Policy{})
	for _, p := range problems {
		if p.Code != "runtime-error" {
			t.Errorf("problem %+v", p)
		}
	}
}

func TestFormatProblems(t *testing.T) {
	got := FormatProblems([]Problem{
		{Code: "unknown-tool", StatementID: "q", Path: "/tool", Message: `Unknown data tool "x"`, Hint: "Tools: a, b"},
		{Code: "no-root", Message: "No root statement"},
	})
	want := "q: [unknown-tool] at /tool Unknown data tool \"x\" (Tools: a, b)\n[no-root] No root statement"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
