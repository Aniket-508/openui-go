package openuilang

import "testing"

func TestMerge(t *testing.T) {
	tests := []struct {
		name, existing, patch, want string
	}{
		{
			"replace in place and append",
			"root = Stack([a])\na = Text(\"x\")",
			"a = Text(\"y\") // new\nb = 1\nroot = Stack([a, b])",
			"root = Stack([a, b])\na = Text(\"y\") // new\nb = 1",
		},
		{
			"delete and collect",
			"root = Stack([a, b])\na = Text(\"a\")\nb = Card(\"b\", [c])\nc = Text(\"c\")\n$s = 1",
			"b = null\nroot = Stack([a])",
			"root = Stack([a])\na = Text(\"a\")\n$s = 1",
		},
		{
			"deleted then added goes last",
			"root = Stack([a, b])\na = 1\nb = 2",
			"a = null\na = 3",
			"root = Stack([a, b])\nb = 2\na = 3",
		},
		{
			"results are reachable",
			"root = Stack([Text(q.n)])\nq = Query(\"t\", {}, {n: 1})",
			"root = Stack([Text(q.n + 1)])",
			"root = Stack([Text(q.n + 1)])\nq = Query(\"t\", {}, {n: 1})",
		},
		{
			"no root keeps everything",
			"a = 1\nb = 2",
			"b = 3",
			"a = 1\nb = 3",
		},
		{"empty program takes the patch", "", "```openui\nroot = Stack([])\n```", "root = Stack([])"},
		{"empty patch keeps the program", "root = Stack([])  \n", "no statements here", "root = Stack([])  \n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Merge(tt.existing, tt.patch); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
