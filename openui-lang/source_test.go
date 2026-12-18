package openuilang

import "testing"

func TestStartsStatement(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{"root = 1", true},
		{"root=", true},
		{"$count = 0", true},
		{"  \n\t_x1 = y", true},
		{"\u00a0Root\u3000= 1", true},
		{"x == 1", false},
		{"x = = 1", true},
		{"$ x = 1", false},
		{"1x = 1", false},
		{"x y = 1", false},
		{"x.y = 1", false},
		{"é = 1", false},
		{"root", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := startsStatement(tt.text); got != tt.want {
			t.Errorf("startsStatement(%q) = %v, want %v", tt.text, got, tt.want)
		}
	}
}

func TestFenceLine(t *testing.T) {
	tests := []struct {
		line, tag, rest string
		ok              bool
	}{
		{"```", "", "", true},
		{"```openui", "openui", "", true},
		{" \t```  openui-lang  ", "openui-lang", "", true},
		{"```openui root = Stack([", "openui", "root = Stack([", true},
		{"```root = x", "root", "= x", true},
		{"```c++ x \r", "c++", "x", true},
		{"````", "", "`", true},
		{"```a.b_c-1+ \t rest \t", "a.b_c-1+", "rest", true},
		{"```openui\rx", "", "", false},
		{"```openui\u2028", "", "", false},
		{"text ```", "", "", false},
		{"``", "", "", false},
	}
	for _, tt := range tests {
		tag, rest, ok := fenceLine(tt.line)
		if tag != tt.tag || rest != tt.rest || ok != tt.ok {
			t.Errorf("fenceLine(%q) = %q, %q, %v; want %q, %q, %v", tt.line, tag, rest, ok, tt.tag, tt.rest, tt.ok)
		}
	}
}

func TestStripFences(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"no fence", "root = 1\n", "root = 1\n"},
		{
			"fixture 003: joined, unterminated, backticks in a string",
			"First part:\n```openui\nroot = Stack([a, b])\na = Text(\"use ``` here\")\n```\nAnd the rest, in a fence that is never closed:\n```openui\nb = Text(\"B\")\n",
			"root = Stack([a, b])\na = Text(\"use ``` here\")\nb = Text(\"B\")\n",
		},
		{
			"apostrophes in prose",
			"Here's the UI:\n```openui\nroot = Text('hi')\n```\nIt's done, isn't it?",
			"root = Text('hi')",
		},
		{"code after the tag", "```openui root = Stack([\na])\n```", "root = Stack([\na])"},
		{"tag read as the name", "```root = Text(\"x\")\n```", "root = Text(\"x\")"},
		{"tag then ==", "```root == x\n```\nroot = 1", "root = 1"},
		{"empty fence and prose", "```\n```\nprose", "prose"},
		{"inline code is no fence", "```x``` is inline\nroot = 1", "root = 1"},
		{"backticks mid-line are no fence", "see ```x``` here\nroot = 1", "see ```x``` here\nroot = 1"},
		{"crlf fence lines", "```openui\r\nroot = 1\r\n```\r\n", "root = 1\r"},
		{"comment lines before the program", "```openui\n// c\n# d\nroot = 1\n```", "// c\n# d\nroot = 1"},
		{"stray closing fence", "root = Stack([a])\na = 1\n```", "root = Stack([a])\na = 1"},
		{"js helpers after the program", "root = 1\n```js\nfoo()\n```", "root = 1"},
		{"openui-js block is skipped", "```openui-js\nx = 1\n```\n```openui\nroot = 2\n```", "root = 2"},
		{"openui-js tag is case-insensitive", "```OpenUI-JS\nx = 1\n```\nroot = 2", "root = 2"},
		{"block without a statement", "```\nhello\n```\nno code here", "hello"},
		{"comment-only block, unfenced program", "```openui\n// only\n```\nroot = 2", "root = 2"},
		{"fence inside a string in a block", "```\nroot = \"a\n```\nb\"\n```", "root = \"a\n```\nb\""},
		{"fence inside a string on a statement line", "root = \"a\n```\nb\"\nx = 1", "root = \"a\n```\nb\"\nx = 1"},
		{"quote in prose opens no string", "A 5\" panel:\n```openui\nroot = 1\n```", "root = 1"},
		{"single quotes do not shield a fence", "```\nroot = 'a\n```\nb'", "root = 'a"},
		{"unclosed bracket ends at a fence", "root = Stack([\n```\nx = 1\n```", "x = 1"},
		{"fence line with a line separator is prose", "```openui\u2028\nroot = 1\n```", "```openui\u2028\nroot = 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := stripFences(tt.in); got != tt.want {
				t.Errorf("stripFences(%q)\n got %q\nwant %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestStripComments(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"none", "root = 1", "root = 1"},
		{"line comments", "a = 1 // the page\t\n# note\nb = 2 # z", "a = 1\n\nb = 2"},
		{"slash alone", "a = 4 / 2", "a = 4 / 2"},
		{
			"fixture 004: markers in strings",
			"t = Text(\"a // not\")\nu = Text('b # not')\nv = Text(\"one\n// still inside\")",
			"t = Text(\"a // not\")\nu = Text('b # not')\nv = Text(\"one\n// still inside\")",
		},
		{"escaped quote", `a = "x\" // y" // z`, `a = "x\" // y"`},
		{"escaped backslash", `a = "\\" // z`, `a = "\\"`},
		{"backslash ending a line in a string", "a = \"x\\\n\" // z", "a = \"x\\\n\""},
		{"other quote inside", `a = "it's" # z`, `a = "it's"`},
		{"apostrophe opens a string", "it's # not a comment\nb' # yes", "it's # not a comment\nb'"},
		{"trailing js whitespace", "a = 1\u00a0\u3000// z", "a = 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := stripComments(tt.in); got != tt.want {
				t.Errorf("stripComments(%q)\n got %q\nwant %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestPrepare(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"\n\n  root = 1 // c\n\n", "root = 1"},
		{"\ufeff\u00a0root = 1\u2028", "root = 1"},
		{"Sure:\n\n```openui\n# header\nroot = Text(\"#1\") // done\n```\n\nEnjoy!", "root = Text(\"#1\")"},
		{"   ```openui\nroot = 1\n```   ", "root = 1"},
		{"// only a comment", ""},
	}
	for _, tt := range tests {
		if got := prepare(tt.in); got != tt.want {
			t.Errorf("prepare(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestAutoClose(t *testing.T) {
	tests := []struct {
		in, want string
		open     bool
	}{
		{"root = Stack([a])", "root = Stack([a])", false},
		{"", "", false},
		{"root = Stack([Text(\"hi", "root = Stack([Text(\"hi\")])", true},
		{"x = 'a", "x = 'a'", true},
		{`x = "a\`, `x = "a\\"`, true},
		{`x = "a\"`, `x = "a\""`, true},
		{`x = "(" + '['`, `x = "(" + '['`, false},
		{"x = {a: [1, (2", "x = {a: [1, (2)]}", true},
		{"x = (]", "x = (])", true},
		{"x = )]}", "x = )]}", false},
		{"x = [\"a\", 'b\"", "x = [\"a\", 'b\"']", true},
	}
	for _, tt := range tests {
		got, open := autoClose(tt.in)
		if got != tt.want || open != tt.open {
			t.Errorf("autoClose(%q) = %q, %v; want %q, %v", tt.in, got, open, tt.want, tt.open)
		}
	}
}
