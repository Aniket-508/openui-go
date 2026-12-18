package openuilang

import (
	"fmt"
	"os"
	"testing"
)

func TestValidationFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/fixtures/1.0/state/005-validation-rules/validation.json")
	if err != nil {
		t.Fatal(err)
	}
	doc := jsonValue(t, string(data))
	cases, _ := field(doc, "cases")
	if len(cases.(List)) == 0 {
		t.Fatal("no cases")
	}
	for i, c := range cases.(List) {
		rules, _ := field(c, "rules")
		value, _ := field(c, "value")
		valid, _ := field(c, "valid")
		msg, failed := checkRules(value, parseRules(rules))
		if failed == bool(valid.(Bool)) || failed != (msg != "") {
			t.Errorf("case %d: rules %s, value %s: got %q, %v; want valid %v",
				i, MarshalJSON(rules), MarshalJSON(value), msg, failed, valid)
		}
	}
}

func TestParseRules(t *testing.T) {
	got := parseRules(jsonValue(t, `{"required":true,"email":false,"min":null,"maxLength":80,"pattern":"^a"}`))
	want := []rule{{"required", nil}, {"maxLength", Number(80)}, {"pattern", String("^a")}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("parseRules = %v, want %v", got, want)
	}
	for _, v := range []string{`null`, `[]`, `"required"`} {
		if got := parseRules(jsonValue(t, v)); got != nil {
			t.Errorf("parseRules(%s) = %v", v, got)
		}
	}
}

// TestCheckRules pins lang-core's messages and its JavaScript corner cases.
func TestCheckRules(t *testing.T) {
	tests := []struct{ rules, value, want string }{
		{`{"required":true}`, `{"value":""}`, "This field is required"},
		{`{"required":true}`, `{"value":{"value":[]}}`, "This field is required"},
		{`{"required":true}`, `{"a":false,"b":false}`, "At least one option is required"},
		{`{"required":true}`, `{"a":false,"b":true}`, ""},
		{`{"required":true}`, `{}`, "This field is required"},
		{`{"required":true}`, `0`, ""},
		{`{"required":true}`, `false`, ""},
		{`{"required":true,"minLength":3}`, `"ab"`, "Must be at least 3 characters"},
		{`{"minLength":3,"required":true}`, `""`, "This field is required"},
		{`{"email":true,"required":false}`, `null`, ""},
		{`{"email":true}`, `"a\u00a0b@c.d"`, "Please enter a valid email"},
		{`{"email":true}`, `"a@b@c.d"`, "Please enter a valid email"},
		{`{"email":true}`, `"a@.cd"`, "Please enter a valid email"},
		{`{"email":true}`, `"a@bc."`, "Please enter a valid email"},
		{`{"email":true}`, `"@b.cd"`, "Please enter a valid email"},
		{`{"email":true}`, `"a@b..c"`, ""},
		{`{"email":true}`, `5`, "Please enter a valid email"},
		{`{"numeric":true}`, `" "`, "Must be a number"},
		{`{"numeric":true}`, `"Infinity"`, ""},
		{`{"numeric":true}`, `" .5"`, ""},
		{`{"numeric":true}`, `true`, "Must be a number"},
		{`{"min":5}`, `"12abc"`, ""},
		{`{"min":5}`, `"abc"`, ""},
		{`{"min":true}`, `3`, "Must be at least NaN"},
		{`{"min":"5"}`, `4`, "Must be at least 5"},
		{`{"min":[5]}`, `4`, "Must be at least 5"},
		{`{"max":5}`, `[6]`, "Must be no more than 5"},
		{`{"max":5}`, `true`, ""},
		{`{"max":1e21}`, `2e21`, "Must be no more than 1e+21"},
		{`{"maxLength":1}`, `"😀"`, "Must be no more than 1 characters"},
		{`{"minLength":2}`, `"😀"`, ""},
		{`{"maxLength":"x"}`, `"a"`, "Must be no more than NaN characters"},
		{`{"maxLength":2}`, `123`, ""},
		{`{"nope":true,"min":1}`, `0`, "Must be at least 1"},
		{`{"url":true}`, `5`, "Please enter a valid URL"},
	}
	for _, tt := range tests {
		rules, value := jsonValue(t, tt.rules), jsonValue(t, tt.value)
		msg, failed := checkRules(value, parseRules(rules))
		if msg != tt.want || failed != (tt.want != "") {
			t.Errorf("rules %s, value %s: got %q, %v; want %q", tt.rules, tt.value, msg, failed, tt.want)
		}
	}
}

// TestPattern checks ECMAScript pattern semantics: each want is what
// lang-core's new RegExp(pattern).test(value) gives, except where noted.
func TestPattern(t *testing.T) {
	tests := []struct {
		pattern, value string
		pass           bool
	}{
		{`^\d+$`, "123", true},
		{`^\s$`, "\u00a0", true},
		{`^\S$`, "\u00a0", false},
		{`^\s$`, "\v", true},
		{`^.$`, "\n", false},
		{`^.$`, "\u2028", false},
		{`^.$`, "é", true},
		{`^[^]$`, "\n", true},
		{`[]`, "a", false},
		{`(?i)abc`, "ABC", true}, // invalid in ECMAScript: passes
		{`^\a$`, "a", true},
		{`^[[:alpha:]]+$`, "a", false},
		{`^[[:alpha:]]+$`, "[:a]", false},
		{`^[[:alpha:]]+$`, "a]]", true},
		{`^\u0041$`, "A", true},
		{`^\u004$`, "u004", true},
		{`^\x41$`, "A", true},
		{`^\x4$`, "x4", true},
		{`^\cJ$`, "\n", true},
		{`(`, "x", true},
		{`^\z$`, "z", true},
		{`^\p{L}$`, "p{L}", true},
		{`^\p{L}$`, "a", false},
		{`^[\b]$`, "\b", true},
		{`^\bx\b$`, "x", true},
		{`^[\s]+$`, "\u3000 ", true},
		{`^[^\S]+$`, "\u3000 ", true},
		{`^[\S]+$`, "ab", true},
		{`^[\S]+$`, "a b", false},
		{`^\uD83D\uDE00$`, "😀", true},
		{`^(?<y>\d{4})$`, "2024", true},
		{`^(?:ab)+$`, "abab", true},
		{`^a{2}$`, "aa", true},
		{`^a{,2}$`, "a{,2}", true},
		{`^\-$`, "-", true},
		{`^]$`, "]", true},
		{`^[a\]]+$`, "a]", true},
		{`^\0$`, "\x00", true},
		{`^\Q$`, "Q", true},
		{`\`, "x", true},
		// RE2 cannot express these, so they pass like a pattern that throws.
		{`^(?=a)a$`, "b", true},
		{`(a)\1`, "ab", true},
		{`^\uD83D$`, "x", true},
	}
	for _, tt := range tests {
		rules := []rule{{"pattern", String(tt.pattern)}}
		if _, failed := checkRules(String(tt.value), rules); failed == tt.pass {
			t.Errorf("pattern %q on %q: pass = %v, want %v", tt.pattern, tt.value, !failed, tt.pass)
		}
	}
	if _, failed := checkRules(String("a"), []rule{{"pattern", Number(5)}}); failed {
		t.Error("a pattern that is not a string must pass")
	}
	if _, failed := checkRules(String(""), []rule{{"pattern", String("^x")}}); failed {
		t.Error("pattern must skip empty values")
	}
}

func TestPatternCacheBound(t *testing.T) {
	for i := range maxPatterns + 10 {
		compilePattern(fmt.Sprintf("^a{%d}$", i))
	}
	patterns.Lock()
	n := len(patterns.m)
	patterns.Unlock()
	if n > maxPatterns {
		t.Errorf("cache holds %d patterns, over the bound of %d", n, maxPatterns)
	}
}

// TestURL checks the url rule against what WHATWG new URL() accepts with a
// non-empty host, as Node reports it.
func TestURL(t *testing.T) {
	tests := []struct {
		url  string
		pass bool
	}{
		{"https://openui.com/x", true},
		{"openui.com", false},
		{"http:example.com", true},
		{`http:\\x.com`, true},
		{"https://", false},
		{"http://a:99999", false},
		{"http://a:65535", true},
		{"http://x.com:", true},
		{"http://:80", false},
		{"http://a:b", false},
		{"http://1.2.3.256", false},
		{"http://0x7f.1", true},
		{"http://1.2.3.4.5", false},
		{"http://1.2.3.4.", true},
		{"http://08", false},
		{"http://0x", true},
		{"http://999999999999", false},
		{"http://4294967295", true},
		{"http://4294967296", false},
		{"http://0xffffffff", true},
		{"http://a.b.c.1", false},
		{"http://a.1.b", true},
		{"http://a..b", true},
		{"http://[::1]:80/", true},
		{"http://[::1", false},
		{"http://[1.2.3.4]", false},
		{"http://[fe80::1%25eth0]", false},
		{"http://exa mple.com", false},
		{"http://exa\u00a0mple.com", false},
		{"http://x\u2028y.com", false},
		{"http://x\ufeffy.com", true},
		{"http://ｅｘａｍｐｌｅ.com", true},
		{"http://１２７。０。０。１", true},
		{"http://例え.jp", true},
		{"http://a%20b", false},
		{"http://%41.com", true},
		{"http://a%zz.com", false},
		{"  https://x.com  ", true},
		{"ht\ntp://x.com", true},
		{"http://@x", true},
		{"http://u:p@x", true},
		{"http://x@", false},
		{`http://a\b`, true},
		{"HTTPS://X.COM", true},
		{"1http://x", false},
		{"ws://x", true},
		{"a+b-c.d://h", true},
		{"foo://host", true},
		{"foo://a%zz", true},
		{"foo://[::1]", true},
		{"foo://a b", false},
		{"file://server/x", true},
		{"file://a:b/x", false},
		// new URL() accepts these, but they have no host (spec §5.4).
		{"mailto:a@b.co", false},
		{"javascript:alert(1)", false},
		{"foo://", false},
		{"file:///x", false},
		{"file://localhost/x", false},
		{"file://LOCALHOST/x", false},
		{"file://C:/x", false},
	}
	for _, tt := range tests {
		if got := isAbsoluteURL(tt.url); got != tt.pass {
			t.Errorf("isAbsoluteURL(%q) = %v, want %v", tt.url, got, tt.pass)
		}
	}
}
