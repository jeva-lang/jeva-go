// Package exec compiles a checked Jeva program into Go closures and runs
// its handlers (design §11, step 4 and 5).
//
// Every expression and statement becomes a closure over a frame of variable
// slots. A compiled Program is immutable and shared: each handler invocation
// gets its own frame and its own run state (data cache, live constants,
// counters), so any number of invocations can run at once without locks.
//
// Effects go through an Env supplied by the runtime: model requests, data
// reads, service calls and emissions. The runtime adds timeouts, retries,
// tracing and the bindings; exec applies the language's rules: the data
// cache (§8.4), live constants (§8.7), response checks (Appendix A),
// thresholds (§9.7) and limits.
package exec

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/jeva-lang/jeva-go/internal/api"
	"github.com/jeva-lang/jeva-go/internal/check"
	"github.com/jeva-lang/jeva-go/internal/syntax"
	"github.com/jeva-lang/jeva-go/internal/value"
)

// Value is a Jeva value: a data value, or an answer.
type Value = value.Value

// Env performs the effects of one run. Its methods receive the run's
// context and the position of the statement that caused the effect.
type Env interface {
	Ask(ctx context.Context, at api.Pos, r *api.ModelRequest) (*api.ModelResponse, error)
	Read(ctx context.Context, at api.Pos, source, text string) (Value, error)
	Call(ctx context.Context, at api.Pos, service string, v Value) (Value, error)
	Emit(ctx context.Context, at api.Pos, output string, v Value) error
}

// CacheReporter is implemented by an Env that wants to know about data
// reads answered from the run's cache, for tracing.
type CacheReporter interface {
	Cached(at api.Pos, source, text string, v Value)
}

// Limits bound one run. A zero field means no limit.
type Limits struct {
	ModelRequests int // model requests per run
	Emissions     int // emissions per run
	TextBytes     int // the largest text a run may build
}

// Error is a runtime error (spec §15.2).
type Error struct {
	Kind api.ErrorKind
	Msg  string
	Pos  api.Pos
	Err  error // the cause, if any
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s (%s)", e.Kind, e.Msg, e.Pos) }
func (e *Error) Unwrap() error { return e.Err }

// throw stops the run with an error. Runs recover it in Program.Run.
func throw(kind api.ErrorKind, at api.Pos, format string, args ...any) {
	panic(&Error{Kind: kind, Msg: fmt.Sprintf(format, args...), Pos: at})
}

// fail stops the run with an error from an Env call.
func fail(kind api.ErrorKind, at api.Pos, what string, err error) {
	var e *Error
	if errors.As(err, &e) {
		panic(e)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		kind = api.ErrTimeout
	}
	panic(&Error{Kind: kind, Msg: what + ": " + err.Error(), Pos: at, Err: err})
}

func pos(p syntax.Pos) api.Pos {
	if p.File == nil {
		return api.Pos{}
	}
	return api.Pos{File: p.File.Name, Line: p.Line, Column: p.Col}
}

// ---------- Programs ----------

// Program is a compiled program.
type Program struct {
	Info     *check.Info
	handlers map[string][]*handler // by input, in declaration order
}

type handler struct {
	at    api.Pos
	size  int
	event int // slot of the event record
	body  int // slot of the body, or -1
	code  stmt
}

// Run delivers one message on an input: every handler listening on it runs
// once, in declaration order (spec §3.3). A failed handler does not stop
// the others. Run returns the errors of the failed handlers.
func (p *Program) Run(ctx context.Context, env Env, lim Limits, input string, body, context Value) []*Error {
	var errs []*Error
	for i := range p.handlers[input] {
		if err := p.RunHandler(ctx, env, lim, input, i, body, context); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// Handlers returns the number of handlers listening on input.
func (p *Program) Handlers(input string) int { return len(p.handlers[input]) }

// HandlerPos returns the position of the i-th handler listening on input.
func (p *Program) HandlerPos(input string, i int) api.Pos { return p.handlers[input][i].at }

// RunHandler runs the i-th handler listening on input, with its own run
// state.
func (p *Program) RunHandler(ctx context.Context, env Env, lim Limits, input string, i int, body, context Value) *Error {
	return p.runHandler(ctx, env, lim, p.handlers[input][i], input, body, context)
}

func (p *Program) runHandler(ctx context.Context, env Env, lim Limits, h *handler, input string, body, context Value) (err *Error) {
	r := &run{ctx: ctx, env: env, lim: lim, body: body, context: context}
	f := &frame{slots: make([]Value, h.size), r: r}
	f.slots[h.event] = value.NewRecord(
		value.Field{Name: "source", Value: input},
		value.Field{Name: "body", Value: body},
		value.Field{Name: "context", Value: context},
	)
	if h.body >= 0 {
		f.slots[h.body] = body
	}
	defer func() {
		if x := recover(); x != nil {
			e, ok := x.(*Error)
			if !ok {
				panic(x)
			}
			err = e
		}
	}()
	if ctx.Err() != nil {
		throw(api.ErrTimeout, h.at, "the run was cancelled before it started: %v", ctx.Err())
	}
	h.code(f)
	return nil
}

// run is the state of one handler invocation.
type run struct {
	ctx           context.Context
	env           Env
	lim           Limits
	body, context Value

	state    Value                  // the default state, built when first needed
	cache    map[dataKey]Value      // data reads (spec §8.4)
	live     map[*check.Const]Value // live constants (spec §8.7)
	requests int
	emitted  int
	steps    int
}

type dataKey struct{ source, text string }

// frame holds the variables of one function, handler or question.
type frame struct {
	slots []Value
	r     *run
	ret   Value // the value of return
}

type (
	expr func(f *frame) Value
	stmt func(f *frame) bool // true: return was executed
)

// defaultState is { message: body, context: context } (spec §10).
func (r *run) defaultState() Value {
	if r.state == nil {
		fields := []value.Field{{Name: "message", Value: r.body}}
		if r.context != nil {
			fields = append(fields, value.Field{Name: "context", Value: r.context})
		}
		r.state = value.NewRecord(fields...)
	}
	return r.state
}

// tick checks for cancellation every so often in loops.
func (r *run) tick(at api.Pos) {
	r.steps++
	if r.steps&63 == 0 && r.ctx.Err() != nil {
		throw(api.ErrTimeout, at, "the run took too long: %v", r.ctx.Err())
	}
}

// read reads a data source, once per source and text in a run (spec §8.4).
func (r *run) read(at api.Pos, source, text string) Value {
	k := dataKey{source, text}
	if v, ok := r.cache[k]; ok {
		if c, ok := r.env.(CacheReporter); ok {
			c.Cached(at, source, text, v)
		}
		return v
	}
	v, err := r.env.Read(r.ctx, at, source, text)
	if err != nil {
		fail(api.ErrData, at, fmt.Sprintf("reading %s(%q)", source, text), err)
	}
	if v == nil {
		throw(api.ErrData, at, "%s(%q) returned null; no data is an empty text, list or record", source, text)
	}
	if err := checkData(v); err != nil {
		throw(api.ErrData, at, "%s(%q) returned %s", source, text, err)
	}
	if r.cache == nil {
		r.cache = map[dataKey]Value{}
	}
	r.cache[k] = v
	return v
}

// checkData checks that a value from the host is a data value throughout.
func checkData(v Value) error {
	switch x := v.(type) {
	case nil, bool, string:
		return nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return errors.New("a number that is not finite")
		}
		return nil
	case []Value:
		for _, e := range x {
			if err := checkData(e); err != nil {
				return err
			}
		}
		return nil
	case *value.Record:
		for i := 0; i < x.Len(); i++ {
			_, e := x.At(i)
			if err := checkData(e); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("a %T, which is not a data value", v)
}

// dataValue stops the run when v is an answer where a data value is needed.
func dataValue(at api.Pos, v Value, use string) {
	if value.KindOf(v) == value.Invalid {
		throw(api.ErrValue, at, "%s is not a data value; it cannot be %s", value.Describe(v), use)
	}
}

// text checks the size of a text the program built.
func (r *run) text(at api.Pos, s string) string {
	if r.lim.TextBytes > 0 && len(s) > r.lim.TextBytes {
		throw(api.ErrLimit, at, "a text of %d bytes is larger than the limit of %d", len(s), r.lim.TextBytes)
	}
	return s
}
