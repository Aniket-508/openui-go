package openuilang

import "testing"

func textOf(t *testing.T, p *Program) string {
	t.Helper()
	children, _ := p.Root.Prop("children").(List)
	if len(children) == 0 {
		t.Fatalf("no children: %s", MarshalJSON(p.Root))
	}
	s, _ := children[0].(*Element).Prop("text").(String)
	return string(s)
}

// A $name ending the text may still grow, so it declares no state until
// more text or the end of the stream arrives (spec §4).
func TestStreamTrailingStateName(t *testing.T) {
	lib := loadFixtureLibrary(t)
	s := NewStream(lib)
	p := s.Push(`root = Stack([Text("a" + $d`)
	if _, ok := p.State.Get("$d"); ok {
		t.Errorf("state %s declares a growing name", MarshalJSON(p.State))
	}
	p = s.Push("ish")
	if _, ok := p.State.Get("$dish"); ok {
		t.Errorf("state %s declares a growing name", MarshalJSON(p.State))
	}
	p = s.End()
	if got := string(MarshalJSON(p.State)); got != `{"$dish":null}` {
		t.Errorf("state at end = %s", got)
	}
}

// While streaming, a statement still being written never replaces a
// completed one of the same name.
func TestStreamIncompleteRedefinition(t *testing.T) {
	lib := loadFixtureLibrary(t)
	s := NewStream(lib)
	p := s.Push("root = Stack([a])\na = Text(\"old\")\na = Text(\"ne")
	if got := textOf(t, p); got != "old" {
		t.Errorf("text = %q, want old", got)
	}
	if got := textOf(t, s.Push("w\")\n")); got != "new" {
		t.Errorf("text = %q, want new", got)
	}
}

func TestStreamReset(t *testing.T) {
	lib := loadFixtureLibrary(t)
	s := NewStream(lib)
	s.Push("root = Stack([Text(\"a\")])\n")
	s.Reset()
	if s.Text() != "" {
		t.Fatalf("text after reset = %q", s.Text())
	}
	p := s.Push("root = Stack([Text(\"b\")])")
	if got := textOf(t, p); got != "b" || s.Text() != "root = Stack([Text(\"b\")])" {
		t.Errorf("text = %q, stream text %q", got, s.Text())
	}
}

// Every chunk renders: a partial element is marked so, and the prose
// before a late fence is dropped once the fence arrives.
func TestStreamChunks(t *testing.T) {
	lib := loadFixtureLibrary(t)
	s := NewStream(lib)
	p := s.Push("Here you go:\n```openui\nroot = Stack([Text(\"hel")
	if p.Root == nil || !p.Root.Partial || !p.Incomplete || textOf(t, p) != "hel" {
		t.Fatalf("partial program: %s incomplete=%v", MarshalJSON(p.Root), p.Incomplete)
	}
	p = s.Push("lo\")])\n```\nDone.")
	if p.Root == nil || p.Root.Partial || p.Incomplete || textOf(t, p) != "hello" {
		t.Errorf("final program: %s incomplete=%v", MarshalJSON(p.Root), p.Incomplete)
	}
}
