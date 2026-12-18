package openuilang

import (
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
