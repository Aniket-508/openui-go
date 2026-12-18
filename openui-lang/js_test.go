package openuilang

import (
	"math"
	"testing"
)

func TestStringToNumber(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want float64
	}{
		{" 12 ", 12},
		{"", 0},
		{"\u00a0\t", 0},
		{"0x1F", 31},
		{"0b101", 5},
		{"0o17", 15},
		{"1e3", 1000},
		{".5", 0.5},
		{"5.", 5},
		{"-.5e1", -5},
		{"+7", 7},
		{"1e400", math.Inf(1)},
		{"-Infinity", math.Inf(-1)},
	} {
		if got := stringToNumber(tc.in); got != tc.want {
			t.Errorf("stringToNumber(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	for _, in := range []string{"inf", "nan", "NaN", "12abc", "1e", "0x", "-0x10", "1_000", "0x1p3", ".", "+", "1.2.3"} {
		if got := stringToNumber(in); !math.IsNaN(got) {
			t.Errorf("stringToNumber(%q) = %v, want NaN", in, got)
		}
	}
}

func TestParseFloat(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want float64
	}{
		{"12abc", 12},
		{"  -3.5e2x", -350},
		{"5.", 5},
		{".5.", 0.5},
		{"1e", 1},
		{"1e+", 1},
		{"Infinityx", math.Inf(1)},
	} {
		if got := parseFloat(tc.in); got != tc.want {
			t.Errorf("parseFloat(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	for _, in := range []string{"abc", "", ".", "-", "e5"} {
		if got := parseFloat(in); !math.IsNaN(got) {
			t.Errorf("parseFloat(%q) = %v, want NaN", in, got)
		}
	}
}

func TestNumberToString(t *testing.T) {
	// Go folds constant expressions exactly; JavaScript rounds each step.
	tenth, fifth := 0.1, 0.2
	for _, tc := range []struct {
		in   float64
		want string
	}{
		{1, "1"},
		{math.Copysign(0, -1), "0"},
		{tenth + fifth, "0.30000000000000004"},
		{1e21, "1e+21"},
		{1e20, "100000000000000000000"},
		{1.5e-7, "1.5e-7"},
		{0.000001, "0.000001"},
		{123.456, "123.456"},
		{-42, "-42"},
		{5e-324, "5e-324"},
		{math.MaxFloat64, "1.7976931348623157e+308"},
		{math.NaN(), "NaN"},
		{math.Inf(-1), "-Infinity"},
	} {
		if got := numberToString(tc.in); got != tc.want {
			t.Errorf("numberToString(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLooseEqual(t *testing.T) {
	for _, tc := range []struct {
		a, b Value
		want bool
	}{
		{nil, nil, true},
		{nil, Number(0), false},
		{nil, String(""), false},
		{String(""), Number(0), true},
		{Number(5), String("5"), true},
		{Bool(true), Number(1), true},
		{Bool(true), String("1"), true},
		{Bool(false), String(""), true},
		{List{Number(1)}, Number(1), true},
		{List{Number(1), nil}, String("1,"), true},
		{NewMap(0), String("[object Object]"), true},
		{List{}, List{}, false},
		{Bool(true), List{Number(1)}, true},
	} {
		if got := looseEqual(tc.a, tc.b); got != tc.want {
			t.Errorf("looseEqual(%#v, %#v) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
		if got := looseEqual(tc.b, tc.a); got != tc.want {
			t.Errorf("looseEqual(%#v, %#v) = %v, want %v (swapped)", tc.b, tc.a, got, tc.want)
		}
	}
}

func TestToNumberAndTruthy(t *testing.T) {
	if toNumber(String("abc")) != 0 || toNumber(Bool(true)) != 1 || toNumber(List{}) != 0 || toNumber(nil) != 0 {
		t.Error("toNumber does not follow spec §3.1")
	}
	for _, v := range []Value{nil, Bool(false), Number(0), Number(math.NaN()), String("")} {
		if truthy(v) {
			t.Errorf("truthy(%#v) = true", v)
		}
	}
	for _, v := range []Value{Bool(true), Number(-1), String("0"), List{}, NewMap(0), &Element{}, Binding("$x")} {
		if !truthy(v) {
			t.Errorf("truthy(%#v) = false", v)
		}
	}
}

func TestJSRound(t *testing.T) {
	x, hundred := 1.005, 100.0
	for _, tc := range []struct{ in, want float64 }{
		{2.5, 3}, {-2.5, -2}, {-2.6, -3}, {0.49999999999999994, 0}, {x * hundred, 100},
	} {
		if got := jsRound(tc.in); got != tc.want {
			t.Errorf("jsRound(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestUTF16(t *testing.T) {
	if n := utf16Len("a😀é"); n != 4 {
		t.Errorf("utf16Len = %d, want 4", n)
	}
	if s, ok := utf16At("a😀é", 3); !ok || s != "é" {
		t.Errorf("utf16At(3) = %q, %v", s, ok)
	}
	if s, ok := utf16At("a😀", 1); !ok || s != "\ufffd" {
		t.Errorf("utf16At on a surrogate half = %q, %v", s, ok)
	}
	if _, ok := utf16At("a", 1); ok {
		t.Error("utf16At past the end reported a unit")
	}
}
