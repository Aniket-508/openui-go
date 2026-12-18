// The oracle is the reference implementation, so it must pass every Level-1
// conformance case; a failure here means the adapter is wrong.
package difftest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aniket-508/openui-go/difftest/fixture"
	"github.com/Aniket-508/openui-go/difftest/oracle"
)

var fixtures = filepath.Join("..", "openui-lang", "testdata", "fixtures", "1.0")

func TestOracleFixtures(t *testing.T) {
	lib, err := os.ReadFile(filepath.Join(fixtures, "library.json"))
	if err != nil {
		t.Fatal(err)
	}
	cases, err := fixture.Load(fixtures)
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no fixtures found")
	}
	o, err := oracle.New(lib)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			switch {
			case c.Checks != nil:
				checkValidation(t, o, c)
			case c.Chunks != nil:
				// Streaming equals parsing (spec §4): both must match.
				check(t, "streamed", c.Expected)(o.Stream(c.Chunks))
				check(t, "batch", c.Expected)(o.Program(strings.Join(c.Chunks, "")))
			case c.HasPatch:
				check(t, "edit", c.Expected)(o.Edit(c.Input, c.Patch))
			default:
				check(t, "program", c.Expected)(o.Program(c.Input))
			}
			if c.Roundtrip() {
				checkRoundtrip(t, o, c)
			}
		})
	}
}

// check returns a function taking an oracle summary call's results, so the call
// can be passed directly: check(t, mode, want)(o.Program(text)).
func check(t *testing.T, mode string, expected []byte) func([]byte, error) {
	return func(got []byte, err error) {
		t.Helper()
		if err == nil {
			var diffs []string
			diffs, err = fixture.Diff(expected, got)
			for _, d := range diffs {
				t.Errorf("%s %s", mode, d)
			}
		}
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
	}
}

func checkValidation(t *testing.T, o *oracle.Oracle, c fixture.Case) {
	for i, v := range c.Checks {
		ok, err := o.Valid(v.Rules, v.Value)
		if err != nil {
			t.Fatal(err)
		}
		if ok != v.Valid {
			t.Errorf("case %d %s %s: valid = %v, want %v", i, v.Rules, v.Value, ok, v.Valid)
		}
	}
}

// checkRoundtrip serializes the rendered tree, parses it again and expects the
// same root.
func checkRoundtrip(t *testing.T, o *oracle.Oracle, c fixture.Case) {
	text, err := o.Serialize(c.Input)
	if err != nil {
		t.Fatal(err)
	}
	if text == "" {
		return
	}
	want, err := fixture.Root(c.Expected)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := o.Program(text)
	if err != nil {
		t.Fatal(err)
	}
	again, err := fixture.Root(summary)
	if err != nil {
		t.Fatal(err)
	}
	if !fixture.Same(want, again) {
		t.Errorf("roundtrip: %q parses to %v", text, again)
	}
}
