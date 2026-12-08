package jeva

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/jeva-lang/jeva-go/internal/api"
	"github.com/jeva-lang/jeva-go/internal/exec"
)

// runKey marks the contexts of an app's runs, so that the app can tell when
// a binding calls back into it (see App.Reload).
type runKey struct{}

// handle runs one message on the live version: every handler listening on
// its input, each with its own timeout and run state.
func (a *App) handle(q Queued) {
	a.queued.Add(-1)
	a.running.Add(1)
	defer a.running.Add(-1)

	a.mu.Lock()
	waiter := a.waiters[q.Message.ID]
	delete(a.waiters, q.Message.ID)
	a.mu.Unlock()
	reply := func(res *Result, err error) {
		if waiter != nil {
			waiter <- handled{res, err}
		}
	}
	if a.ctx.Err() != nil {
		reply(nil, ErrClosed)
		return
	}

	a.gate.enter()
	defer a.gate.leave()
	v := a.live.Load()
	m := q.Message
	info := MessageInfo{App: a.name, Input: q.Input, ID: m.ID, Key: m.Key, Version: v.prog.version}
	res := &Result{Message: info}
	if !v.prog.inputs[q.Input] {
		err := fmt.Errorf("%w %q: version %s of app %s does not declare it; the message is dropped",
			ErrUnknownInput, q.Input, v.prog.version, a.name)
		v.log.Warn("jeva: message dropped", "input", q.Input, "message_id", m.ID, "err", err)
		a.failedN.Add(1)
		reply(res, err)
		return
	}

	var errs []error
	ctx := context.WithValue(a.ctx, runKey{}, a)
	n := v.prog.exec.Handlers(q.Input)
	for i := range n {
		if e := a.runHandler(ctx, v, info, res, q.Input, i, m.Body, m.Context); e != nil {
			errs = append(errs, e)
		}
	}
	a.handledN.Add(1)
	if len(errs) > 0 {
		a.failedN.Add(1)
	}
	switch len(errs) {
	case 0:
		reply(res, nil)
	case 1:
		reply(res, errs[0])
	default:
		reply(res, errors.Join(errs...))
	}
}

func (a *App) runHandler(ctx context.Context, v *version, info MessageInfo, res *Result, input string, i int, body, cx Value) (rerr *RuntimeError) {
	start := time.Now()
	env := &runEnv{a: a, v: v, info: info, res: res}
	if v.onTrace != nil {
		env.trace = &Trace{Message: info, Handler: v.prog.exec.HandlerPos(input, i), Start: start}
	}
	hctx, cancel := context.WithTimeout(ctx, v.timeouts.Run)
	defer cancel()

	defer func() {
		if x := recover(); x != nil {
			// A bug in the runtime: keep the app serving.
			v.log.Error("jeva: internal error", "input", input, "message_id", info.ID,
				"panic", fmt.Sprint(x), "stack", string(debug.Stack()))
			rerr = &RuntimeError{Kind: ErrValue, Message: fmt.Sprintf("internal error: %v", x), Run: info}
		}
		d := time.Since(start)
		if rerr != nil {
			v.log.Error("jeva: run failed", "input", input, "message_id", info.ID, "version", info.Version,
				"kind", string(rerr.Kind), "pos", rerr.Pos.String(), "err", rerr.Message)
			if v.onError != nil {
				callback(v.log, "OnError", func() { v.onError(rerr) })
			}
		} else if v.log.Enabled(hctx, slog.LevelDebug) {
			v.log.Debug("jeva: run", "input", input, "message_id", info.ID, "version", info.Version, "duration", d)
		}
		if env.trace != nil {
			env.trace.Duration = d
			env.trace.Err = rerr
			callback(v.log, "OnTrace", func() { v.onTrace(env.trace) })
		}
	}()

	if e := v.prog.exec.RunHandler(hctx, env, v.limits, input, i, body, cx); e != nil {
		return &RuntimeError{Kind: e.Kind, Message: e.Msg, Pos: e.Pos, Run: info, Err: e.Err}
	}
	return nil
}

// callback calls a host callback, logging a panic instead of passing it on.
func callback(log *slog.Logger, name string, f func()) {
	defer func() {
		if x := recover(); x != nil {
			log.Error("jeva: "+name+" panicked", "panic", fmt.Sprint(x), "stack", string(debug.Stack()))
		}
	}()
	f()
}

// runEnv performs the effects of one run of a handler through the bindings
// of its version, with their timeouts, and records them.
type runEnv struct {
	a     *App
	v     *version
	info  MessageInfo
	res   *Result
	trace *Trace
}

var _ exec.Env = (*runEnv)(nil)
var _ exec.CacheReporter = (*runEnv)(nil)

// protect calls a binding: it turns a panic into an error, and an error
// after the binding's own timeout into a timeout.
func protect[T any](ctx context.Context, what string, limit time.Duration, f func() (T, error)) (v T, err error) {
	defer func() {
		if x := recover(); x != nil {
			err = fmt.Errorf("%s panicked: %v", what, x)
		}
		if err != nil && ctx.Err() != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			err = fmt.Errorf("%s: %w (limit %v): %w", what, ctx.Err(), limit, err)
		}
	}()
	return f()
}

func (e *runEnv) step(s Step) {
	if e.trace != nil {
		e.trace.Steps = append(e.trace.Steps, s)
	}
}

func (e *runEnv) Ask(ctx context.Context, at api.Pos, r *ModelRequest) (*ModelResponse, error) {
	r.Message = e.info
	limit := e.v.timeouts.Model
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	start := time.Now()
	resp, err := protect(ctx, "the model", limit, func() (*ModelResponse, error) { return e.v.model.Ask(ctx, r) })
	d := time.Since(start)
	a := e.a
	a.modelRequests.Add(1)
	a.modelTime.Add(uint64(d))
	if resp != nil {
		a.inputTokens.Add(uint64(max(resp.Usage.InputTokens, 0)))
		a.outputTokens.Add(uint64(max(resp.Usage.OutputTokens, 0)))
	}
	if e.trace != nil {
		ms := &ModelStep{Request: r}
		if err == nil {
			ms.Response = resp
		}
		e.step(Step{Kind: StepModel, Pos: at, Start: start, Duration: d, Model: ms, Err: err})
	}
	return resp, err
}

func (e *runEnv) Read(ctx context.Context, at api.Pos, source, text string) (Value, error) {
	limit := e.v.timeouts.Data
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	start := time.Now()
	req := DataRequest{Source: source, Text: text, Message: e.info}
	v, err := protect(ctx, "data source "+source, limit, func() (Value, error) { return e.v.data[source].Read(ctx, req) })
	if err == nil {
		v, err = convert("data source "+source, v)
	}
	e.a.dataReads.Add(1)
	if e.trace != nil {
		e.step(Step{Kind: StepData, Pos: at, Start: start, Duration: time.Since(start), Name: source,
			Data: &DataStep{Text: text, Result: v}, Err: err})
	}
	return v, err
}

func (e *runEnv) Cached(at api.Pos, source, text string, v Value) {
	if e.trace != nil {
		e.step(Step{Kind: StepData, Pos: at, Start: time.Now(), Name: source,
			Data: &DataStep{Text: text, Result: v, Cached: true}})
	}
}

func (e *runEnv) Call(ctx context.Context, at api.Pos, service string, v Value) (Value, error) {
	limit := e.v.timeouts.Service
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	start := time.Now()
	req := ServiceRequest{Service: service, Value: v, Message: e.info}
	reply, err := protect(ctx, "service "+service, limit, func() (Value, error) { return e.v.services[service].Call(ctx, req) })
	if err == nil {
		reply, err = convert("service "+service, reply)
	}
	e.a.serviceCalls.Add(1)
	if e.trace != nil {
		e.step(Step{Kind: StepService, Pos: at, Start: start, Duration: time.Since(start), Name: service,
			Service: &ServiceStep{Value: v, Reply: reply}, Err: err})
	}
	return reply, err
}

func (e *runEnv) Emit(ctx context.Context, at api.Pos, output string, v Value) error {
	limit := e.v.timeouts.Output
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	start := time.Now()
	em := Emission{Output: output, Value: v, Message: e.info, Pos: at}
	_, err := protect(ctx, "output "+output, limit, func() (struct{}, error) {
		return struct{}{}, e.v.outputs[output].Emit(ctx, em)
	})
	if err == nil {
		e.res.Emissions = append(e.res.Emissions, em)
		e.a.emissions.Add(1)
	}
	if e.trace != nil {
		e.step(Step{Kind: StepEmit, Pos: at, Start: start, Duration: time.Since(start), Name: output, Emission: &em, Err: err})
	}
	return err
}

// convert accepts what a data source or service returns: a Value, or any Go
// value ToValue converts.
func convert(what string, x any) (Value, error) {
	v, err := ToValue(x)
	if err != nil {
		return nil, fmt.Errorf("%s returned %T, which is not a value: %w", what, x, err)
	}
	return v, nil
}
