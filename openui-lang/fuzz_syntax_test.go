package openuilang

import (
	"strings"
	"testing"
)

var syntaxSeeds = []string{
	"",
	"root = Stack([a, b])\na = Text(\"hi\", 'x\\'y')",
	"```openui\nroot = 1 // c\n```\nIt's done.",
	"x = c\n  ? a\n  : b ? $s = 1 : @Each(m.0.1, \"r\", r[0])",
	"x = {a: 1, \"b\": -2e, 3: [1 -2], $s: !(1 & 2 | 3)}",
	"\"\\ud83d\\ude00\\u12",
	"'\\",
	strings.Repeat("[", 1<<20),
	strings.Repeat("(", 1000) + strings.Repeat("!-", 1000),
	"a" + strings.Repeat(".b[0]", 1000),
	strings.Repeat("a ? b : ", 1000),
	strings.Repeat("{a:", 1000),
	strings.Repeat("$s = ", 1000),
	strings.Repeat("Foo(", 1000),
}

func FuzzTokenize(f *testing.F) {
	for _, s := range syntaxSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		toks := tokenize(src)
		last := toks[len(toks)-1]
		if last.kind != tokEOF || last.start != len(src) {
			t.Fatalf("last token %+v, want EOF at %d", last, len(src))
		}
		for i, tok := range toks[:len(toks)-1] {
			if tok.kind == tokEOF || tok.start < 0 || tok.start >= len(src) || i > 0 && tok.start <= toks[i-1].start {
				t.Fatalf("token %d %+v out of place", i, tok)
			}
		}
		for _, s := range splitStatements(toks) {
			if s.start >= s.end || s.end > len(src) || len(s.tokens) == 0 {
				t.Fatalf("statement %q spans %d-%d with %d tokens", s.id, s.start, s.end, len(s.tokens))
			}
		}
	})
}

func FuzzPrepare(f *testing.F) {
	for _, s := range syntaxSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		prepare(src)
		closed, open := autoClose(src)
		if !strings.HasPrefix(closed, src) || open != (closed != src) {
			t.Fatalf("autoClose(%q) = %q, %v", src, closed, open)
		}
		if again, open := autoClose(closed); open {
			t.Fatalf("autoClose(%q) left %q open", src, again)
		}
	})
}

func FuzzParseExpression(f *testing.F) {
	for _, s := range syntaxSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		toks := tokenize(src)
		if h := height(parseExpression(toks)); h > maxExprDepth {
			t.Fatalf("height %d exceeds %d", h, maxExprDepth)
		}
		for _, s := range splitStatements(toks) {
			if h := height(parseExpression(s.tokens)); h > maxExprDepth {
				t.Fatalf("statement %s: height %d exceeds %d", s.id, h, maxExprDepth)
			}
		}
	})
}
