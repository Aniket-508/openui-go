// Package oracle runs the official @openuidev/lang-core 1.3.1 in Goja and reports
// the canonical Level-1 fixture summary (openui-lang/testdata/fixtures/1.0/README.md),
// so the Go implementation can be diffed against the reference on any input.
//
// oracle.js is the esbuild bundle of ../js/oracle.js; rebuild it with
// `npm ci && npm run build` in ../js.
package oracle

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/dop251/goja"
)

//go:embed oracle.js
var bundle string

// maxCallStack turns runaway JS recursion on hostile input into ErrTooDeep
// instead of exhausting the Go stack.
const maxCallStack = 10_000

// callTimeout bounds one call. lang-core is exponential on some programs
// (references shared down a chain, `a0 = [a1, a1]`, `a1 = [a2, a2]`, ...,
// and nested @Each) where it would otherwise run for minutes.
const callTimeout = 2 * time.Second

var (
	// ErrTimeout reports a call that ran past callTimeout.
	ErrTimeout = errors.New("oracle: timed out")
	// ErrTooDeep reports lang-core's recursion running past maxCallStack,
	// as deeply nested input makes it.
	ErrTooDeep = errors.New("oracle: call stack exceeded")
)

var compile = sync.OnceValues(func() (*goja.Program, error) {
	return goja.Compile("oracle.js", bundle, true)
})

// Oracle is one lang-core instance with a library loaded. It is not safe for
// concurrent use; create one per goroutine.
type Oracle struct {
	vm                                             *goja.Runtime
	program, stream, edit, merge, serialize, valid goja.Callable
}

// New loads the bundle into a fresh runtime and loads the LibrarySpec into it.
func New(libraryJSON []byte) (*Oracle, error) {
	prg, err := compile()
	if err != nil {
		return nil, fmt.Errorf("oracle: compile bundle: %w", err)
	}
	vm := goja.New()
	vm.SetMaxCallStackSize(maxCallStack)
	if _, err := vm.RunProgram(prg); err != nil {
		return nil, fmt.Errorf("oracle: run bundle: %w", err)
	}
	api := vm.Get("oracle").ToObject(vm)
	o := &Oracle{vm: vm}
	fns := map[string]*goja.Callable{
		"program": &o.program, "stream": &o.stream, "edit": &o.edit,
		"merge": &o.merge, "serialize": &o.serialize, "valid": &o.valid,
	}
	for name, dst := range fns {
		fn, ok := goja.AssertFunction(api.Get(name))
		if !ok {
			return nil, fmt.Errorf("oracle: bundle lacks %s", name)
		}
		*dst = fn
	}
	load, ok := goja.AssertFunction(api.Get("load"))
	if !ok {
		return nil, fmt.Errorf("oracle: bundle lacks load")
	}
	if _, err := load(goja.Undefined(), vm.ToValue(string(libraryJSON))); err != nil {
		return nil, fmt.Errorf("oracle: load library: %w", err)
	}
	return o, nil
}

func (o *Oracle) call(fn goja.Callable, args ...string) (goja.Value, error) {
	vals := make([]goja.Value, len(args))
	for i, a := range args {
		vals[i] = o.vm.ToValue(a)
	}
	fired := make(chan struct{})
	timer := time.AfterFunc(callTimeout, func() {
		o.vm.Interrupt(ErrTimeout)
		close(fired)
	})
	v, err := fn(goja.Undefined(), vals...)
	if !timer.Stop() {
		<-fired
	}
	o.vm.ClearInterrupt()
	var overflow *goja.StackOverflowError
	switch {
	case err == nil:
		return v, nil
	case errors.Is(err, ErrTimeout):
		return nil, ErrTimeout
	case errors.As(err, &overflow):
		return nil, ErrTooDeep
	}
	return nil, fmt.Errorf("oracle: %w", err)
}

func (o *Oracle) text(fn goja.Callable, args ...string) (string, error) {
	v, err := o.call(fn, args...)
	if err != nil {
		return "", err
	}
	return v.String(), nil
}

func (o *Oracle) summary(fn goja.Callable, args ...string) ([]byte, error) {
	s, err := o.text(fn, args...)
	return []byte(s), err
}

// Program summarizes a batch parse of text (createParser).
func (o *Oracle) Program(text string) ([]byte, error) {
	return o.summary(o.program, text)
}

// Stream summarizes a streamed parse (createStreamingParser): every chunk is
// pushed, the last one ending the stream.
func (o *Oracle) Stream(chunks []string) ([]byte, error) {
	b, err := json.Marshal(chunks)
	if err != nil {
		return nil, err
	}
	return o.summary(o.stream, string(b))
}

// Edit merges patch into program (mergeStatements, spec §7) and summarizes the
// merged program; the summary also carries "statements".
func (o *Oracle) Edit(program, patch string) ([]byte, error) {
	return o.summary(o.edit, program, patch)
}

// Merge returns mergeStatements(existing, patch).
func (o *Oracle) Merge(existing, patch string) (string, error) {
	return o.text(o.merge, existing, patch)
}

// Serialize evaluates text and serializes the tree back with jsonToOpenUI, as the
// `*-roundtrip-*` cases do. It returns "" when there is no tree.
func (o *Oracle) Serialize(text string) (string, error) {
	return o.text(o.serialize, text)
}

// Valid reports whether the JSON value passes the JSON validation rules
// (parseStructuredRules + validate, spec §5.4).
func (o *Oracle) Valid(rules, value []byte) (bool, error) {
	v, err := o.call(o.valid, string(rules), string(value))
	if err != nil {
		return false, err
	}
	return v.ToBoolean(), nil
}

// Summarize streams chunks through a fresh oracle for the library. Use
// [Oracle.Program] for a batch parse and reuse an [Oracle] across many inputs.
func Summarize(libraryJSON []byte, chunks []string) ([]byte, error) {
	o, err := New(libraryJSON)
	if err != nil {
		return nil, err
	}
	return o.Stream(chunks)
}
