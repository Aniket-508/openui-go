package openuilang

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

var tokSymbols = map[tokKind]string{
	tokNewline: `\n`, tokLParen: "(", tokRParen: ")", tokLBrack: "[", tokRBrack: "]",
	tokLBrace: "{", tokRBrace: "}", tokComma: ",", tokColon: ":", tokEquals: "=",
	tokTrue: "true", tokFalse: "false", tokNull: "null", tokEOF: "EOF",
	tokDot: ".", tokPlus: "+", tokMinus: "-", tokStar: "*", tokSlash: "/", tokPercent: "%",
	tokEqEq: "==", tokNotEq: "!=", tokGt: ">", tokLt: "<", tokGe: ">=", tokLe: "<=",
	tokAnd: "&&", tokOr: "||", tokNot: "!", tokQuestion: "?",
}

// describeTokens writes tokens one per word: a string quoted, a number
// after #, a name as written ($name, @name) and punctuation as its symbol.
func describeTokens(toks []token) string {
	words := make([]string, len(toks))
	for i, t := range toks {
		switch t.kind {
		case tokStr:
			words[i] = strconv.Quote(t.text)
		case tokNum:
			words[i] = "#" + numberToString(t.num)
		case tokIdent, tokType, tokState:
			words[i] = t.text
		case tokAt:
			words[i] = "@" + t.text
		default:
			words[i] = tokSymbols[t.kind]
		}
	}
	return strings.Join(words, " ")
}

func TestTokenize(t *testing.T) {
	tests := []struct {
		name, src, want string
	}{
		{"empty", "", "EOF"},
		{"names", "root Card _x x1 $s $_1 @Count @each", "root Card _x x1 $s $_1 @Count @each EOF"},
		{"keywords", "true false null nullx True", "true false null nullx True EOF"},
		{"punctuation", "()[]{},:.?+*%/", "( ) [ ] { } , : . ? + * % / EOF"},
		{"pairs", "= == ! != > >= < <= === !==", "= == ! != > >= < <= == = != = EOF"},
		{"single & and | are && and ||", "a & b | c && d || e", "a && b || c && d || e EOF"},
		{"crlf is one newline", "a\r\nb\rc", `a \n b c EOF`},
		{"comments run to the line end", "a # x\nb // y\nc / d", `a \n b \n c / d EOF`},
		{"unknown characters are skipped", "a;b 😀 ~^ $ $1 @ @1 `", "a b #1 #1 EOF"},

		// Spec §1.3 number literals.
		{"integers and decimals", "0 42 1.5 007", "#0 #42 #1.5 #7 EOF"},
		{"exponents", "1e3 1E3 1.5e-3 2e+2 1e400", "#1000 #1000 #0.0015 #200 #Infinity EOF"},
		{"dangling exponent", "1e 1e+ 1e-x", "#NaN #NaN #NaN x EOF"},
		{"dot needs a digit", "1. 1.e5 .5", "#1 . #1 . e5 . #5 EOF"},
		{"number after dot", "m.0 m.0.1 m.-1", "m . #0 m . #0.1 m . #-1 EOF"},
		{"minus after value is subtraction", "1 -2", "#1 - #2 EOF"},
		{"minus at start is a number", "-2", "#-2 EOF"},
		{"minus after comma is a number", "[1, -5]", "[ #1 , #-5 ] EOF"},
		{"minus after } is a number", "{} -2", "{ } #-2 EOF"},
		{"minus after ) or ] is subtraction", "(a) -2 [b] -3", "( a ) - #2 [ b ] - #3 EOF"},
		{
			"minus after names and literals", `x -1 X -1 $s -1 @f -1 "s" -1 true -1 null -1`,
			`x - #1 X - #1 $s - #1 @f - #1 "s" - #1 true - #1 null - #1 EOF`,
		},
		{"minus without a digit", "- 2 -a -.5", "- #2 - a - . #5 EOF"},
		{"minus after newline is a number", "a\n-2", `a \n #-2 EOF`},

		// Spec §1.3 string literals.
		{"json escapes", `"q\"d\\b\tt\u0041\/\b\f\r\n"`, `"q\"d\\b\ttA/\b\f\r\n" EOF`},
		{"surrogate pair escape", `"\ud83d\ude00"`, `"😀" EOF`},
		// lang-core keeps a lone surrogate; a Go string cannot.
		{"lone surrogate escape", `"\ud800x\udc00\ud800\u0041"`, "\"\uFFFDx\uFFFD\uFFFDA\" EOF"},
		{"utf8 passes through", `"é" 'é'`, `"é" "é" EOF`},
		{"raw newline is kept as written", "\"a\nb\"", `"a\nb" EOF`},
		{"bad escape is kept as written", `"a\qb" "\u12G4"`, `"a\\qb" "\\u12G4" EOF`},
		{"unterminated", `"abc`, `"abc" EOF`},
		{"unterminated after backslash", `"abc\`, `"abc\\" EOF`},
		{"unterminated escaped quote", `"abc\"`, `"abc\"" EOF`},
		{"comment markers in strings", `"a // b # c"`, `"a // b # c" EOF`},
		{"single quotes", `'it\'s' 'x\ny' 'a\tb' '\\'`, `"it's" "x\ny" "a\tb" "\\" EOF`},
		{"single quote keeps other escapes", `'\q\"\é\u0041'`, `"q\"éu0041" EOF`},
		{"single quote raw newline", "'a\nb'", `"a\nb" EOF`},
		{"single unterminated", `'ab\`, `"ab" EOF`},
		{"double quote in single", `'say "hi"'`, `"say \"hi\"" EOF`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := describeTokens(tokenize(tt.src)); got != tt.want {
				t.Errorf("tokenize(%q)\n got %s\nwant %s", tt.src, got, tt.want)
			}
		})
	}
}

func TestTokenizeOffsets(t *testing.T) {
	src := "é = \"a\"\n  $s = @F(-1)"
	var got []int
	for _, tok := range tokenize(src) {
		got = append(got, tok.start)
	}
	want := []int{3, 5, 8, 11, 14, 16, 18, 19, 21, 22}
	if !slices.Equal(got, want) {
		t.Errorf("offsets of %q = %v, want %v", src, got, want)
	}
}
