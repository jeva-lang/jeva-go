package jeva_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeva-lang/jeva-go"
	"github.com/jeva-lang/jeva-go/model/mock"
)

// ---------- Helpers ----------

var quiet = slog.New(slog.NewTextHandler(discard{}, nil))

type discard struct{}

func (discard) Write(b []byte) (int, error) { return len(b), nil }

func newRuntime(t testing.TB, m jeva.Model) *jeva.Runtime {
	t.Helper()
	rt := jeva.New(jeva.Options{Model: m, Logger: quiet})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rt.Close(ctx)
	})
	return rt
}

// sink collects emissions.
type sink struct {
	mu  sync.Mutex
	got []string
}

func (s *sink) Emit(_ context.Context, e jeva.Emission) error {
	b, err := jeva.ToJSON(e.Value)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.got = append(s.got, e.Output+" "+string(b))
	s.mu.Unlock()
	return nil
}

func (s *sink) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.got)
}

func texts(main string) jeva.AppConfig {
	return jeva.AppConfig{Sources: jeva.Texts(map[string]string{"main.jeva": main})}
}

func ctxT(t testing.TB) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// eventually waits for cond, failing the test after a while.
func eventually(t testing.TB, what string, cond func() bool) {
	t.Helper()
	for range 1000 {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

const echo = `
input inbox
output out
on inbox as m { emit out(m) }
`

// ---------- Programs ----------

func TestCompile(t *testing.T) {
	fsys := jeva.Texts(map[string]string{
		"main.jeva":  "#include \"lib/q.jeva\"\ninput inbox\ninput unused\noutput out\ndata db\nservice svc\non inbox { if (spam()) { emit out(db(\"x\")) } }\n",
		"lib/q.jeva": "noul spam \"Is this spam?\"\n",
	})
	p, err := jeva.Compile(fsys, "main.jeva")
	if err != nil {
		t.Fatal(err)
	}
	check := func(what string, got, want []string) {
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", what, got, want)
		}
	}
	check("inputs", p.Inputs(), []string{"inbox", "unused"})
	check("outputs", p.Outputs(), []string{"out"})
	check("data", p.Data(), []string{"db"})
	check("services", p.Services(), []string{"svc"})
	check("files", p.Files(), []string{"main.jeva", "lib/q.jeva"})
	if len(p.Warnings()) != 1 || p.Warnings()[0].Severity != jeva.Warning {
		t.Errorf("warnings: %v", p.Warnings())
	}
	q, _ := jeva.Compile(fsys, "main.jeva")
	if len(p.Version()) != 16 || p.Version() != q.Version() {
		t.Errorf("versions %q %q", p.Version(), q.Version())
	}
	r, _ := jeva.Compile(jeva.Texts(map[string]string{"main.jeva": echo}), "main.jeva")
	if r.Version() == p.Version() {
		t.Error("different sources, same version")
	}
}

func TestCompileError(t *testing.T) {
	fsys := jeva.Texts(map[string]string{
		"main.jeva":  "input inbox\noutput out\non inbox { emit out(nope) }\n#include \"lib/q.jeva\"\n",
		"lib/q.jeva": "noul spam \"Q?\" > 2\n",
	})
	_, err := jeva.Compile(fsys, "main.jeva")
	var ce *jeva.CompileError
	if !errors.As(err, &ce) {
		t.Fatalf("got %v", err)
	}
	if len(ce.Diagnostics) != 2 {
		t.Fatalf("diagnostics: %v", ce)
	}
	d0, d1 := ce.Diagnostics[0], ce.Diagnostics[1]
	if d0.Pos.File != "main.jeva" || d0.Pos.Line != 3 || !strings.Contains(d0.Message, "nope") {
		t.Errorf("first: %+v", d0)
	}
	if d1.Pos.File != "lib/q.jeva" || len(d1.Includes) != 1 || d1.Includes[0].Line != 4 {
		t.Errorf("second: %+v", d1)
	}
	if !strings.Contains(err.Error(), "included at main.jeva:4:1") {
		t.Errorf("message:\n%s", err)
	}

	if _, err := jeva.Compile(fsys, "missing.jeva"); !errors.As(err, &ce) {
		t.Errorf("missing main: %v", err)
	}
}

// ---------- Values ----------

func TestValues(t *testing.T) {
	type item struct {
		Name  string   `json:"name"`
		Count int      `json:"count"`
		Tags  []string `json:"tags,omitempty"`
		Skip  string   `json:"-"`
	}
	v, err := jeva.ToValue(map[string]any{"z": 1, "a": []any{int8(2), uint(3), item{Name: "x", Count: 4}}, "m": nil})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := jeva.ToJSON(v)
	if want := `{"a":[2,3,{"name":"x","count":4}],"m":null,"z":1}`; string(b) != want {
		t.Errorf("got %s, want %s", b, want)
	}
	// Record order survives JSON both ways.
	r := jeva.NewRecord(jeva.Field{Name: "b", Value: 1.0}, jeva.Field{Name: "a", Value: "x"})
	b, _ = json.Marshal(r)
	var back jeva.Record
	if err := json.Unmarshal(b, &back); err != nil || !slices.Equal(back.Names(), []string{"b", "a"}) {
		t.Errorf("round trip %s: %v %v", b, back.Names(), err)
	}
	var it item
	if err := jeva.FromValue(jeva.NewRecord(jeva.Field{Name: "name", Value: "y"}, jeva.Field{Name: "count", Value: 2.0}), &it); err != nil || it.Name != "y" || it.Count != 2 {
		t.Errorf("FromValue: %+v %v", it, err)
	}
	var raw jeva.Value
	jeva.FromValue(r, &raw)
	if raw != jeva.Value(r) {
		t.Error("FromValue into *Value")
	}
	for _, bad := range []any{func() {}, make(chan int), json.RawMessage(`{`)} {
		if _, err := jeva.ToValue(bad); err == nil {
			t.Errorf("ToValue(%T) succeeded", bad)
		}
	}
	nan := 0.0
	if _, err := jeva.ToValue(nan / nan); err == nil {
		t.Error("NaN accepted")
	}
}

// ---------- Loading and binding ----------

func TestLoadAndHandle(t *testing.T) {
	ctx := ctxT(t)
	rt := newRuntime(t, mock.New(nil))
	out := &sink{}
	cfg := texts(echo)
	cfg.Outputs = map[string]jeva.Output{"out": out}
	app, err := rt.Load(ctx, "echo", cfg)
	if err != nil {
		t.Fatal(err)
	}
	type msg struct {
		Text string `json:"text"`
		N    int    `json:"n"`
	}
	res, err := app.Handle(ctx, "inbox", jeva.Message{Body: msg{"hi", 2}, ID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Emissions) != 1 || res.Message.ID != "m1" || res.Message.Version != app.Version() || res.Message.App != "echo" {
		t.Fatalf("result %+v", res)
	}
	if e := res.Emissions[0]; e.Output != "out" || e.Pos.Line != 4 || e.Message.Input != "inbox" {
		t.Errorf("emission %+v", e)
	}
	if got := out.all(); len(got) != 1 || got[0] != `out {"text":"hi","n":2}` {
		t.Errorf("emitted %v", got)
	}

	if err := app.Send(ctx, "nope", jeva.Message{}); !errors.Is(err, jeva.ErrUnknownInput) {
		t.Errorf("unknown input: %v", err)
	}
	if err := app.Send(ctx, "inbox", jeva.Message{Body: func() {}}); err == nil {
		t.Error("a func body was accepted")
	}
	if _, err := rt.Load(ctx, "echo", cfg); !errors.Is(err, jeva.ErrAppExists) {
		t.Errorf("second load: %v", err)
	}
	if a, ok := rt.App("echo"); !ok || a != app || len(rt.Apps()) != 1 {
		t.Error("App, Apps")
	}
	if st := app.Stats(); st.Handled != 1 || st.Emissions != 1 || st.Failed != 0 || st.Version != app.Version() {
		t.Errorf("stats %+v", st)
	}
	if err := rt.Unload(ctx, "echo"); err != nil {
		t.Fatal(err)
	}
	if _, ok := rt.App("echo"); ok {
		t.Error("still loaded")
	}
	if err := app.Send(ctx, "inbox", jeva.Message{Body: 1}); !errors.Is(err, jeva.ErrClosed) {
		t.Errorf("send after unload: %v", err)
	}
}

type resolver struct{}

func (resolver) Output(name string) (jeva.Output, error) {
	if name == "late" {
		return jeva.OutputFunc(func(context.Context, jeva.Emission) error { return nil }), nil
	}
	return nil, nil
}
func (resolver) Data(name string) (jeva.DataSource, error) {
	if name == "broken" {
		return nil, errors.New("no folder broken")
	}
	return nil, nil
}
func (resolver) Service(string) (jeva.Service, error) { return nil, nil }

func TestBindErrors(t *testing.T) {
	ctx := ctxT(t)
	src := "input inbox\noutput out\noutput late\ndata db\ndata broken\nservice svc\non inbox { emit out(1) }\n"
	rt := newRuntime(t, nil)
	cfg := texts(src)
	cfg.Model = mock.New(nil)
	cfg.Outputs = map[string]jeva.Output{"out": &sink{}, "typo": &sink{}}
	cfg.Resolver = resolver{}
	_, err := rt.Load(ctx, "a", cfg)
	var be *jeva.BindError
	if !errors.As(err, &be) {
		t.Fatalf("got %v", err)
	}
	if !slices.Equal(be.Missing, []string{"data db", "service svc"}) || !slices.Equal(be.Unknown, []string{"output typo"}) || len(be.Errs) != 1 {
		t.Errorf("bind error %+v", be)
	}
	if !strings.Contains(err.Error(), "no folder broken") {
		t.Errorf("message: %v", err)
	}

	cfg = texts(echo)
	cfg.Outputs = map[string]jeva.Output{"out": &sink{}}
	if _, err := rt.Load(ctx, "b", cfg); !errors.Is(err, jeva.ErrNoModel) {
		t.Errorf("no model: %v", err)
	}
	cfg.Model = mock.New(nil)
	cfg.Verify = func(*jeva.Program) error { return errors.New("not today") }
	if _, err := rt.Load(ctx, "b", cfg); err == nil || !strings.Contains(err.Error(), "not today") {
		t.Errorf("verify: %v", err)
	}
	if len(rt.Apps()) != 0 {
		t.Error("a failed load left an app")
	}
}

// ---------- Running ----------

const triage = `
input inbox
output out
data db
service svc
choice route "Where does it go?" confidence > 0.6 {
    options {
        bug:     A defect
        billing: Money
    }
}
on inbox as m {
    let rules = db("rules")
    let again = db("rules")
    case (route()) {
        "bug"     => emit out({ to: "bug", rules: rules, reply: call svc(m) })
        "billing" => emit out("billing")
        unsure    => emit out("unsure")
    }
}
`

func TestRunAndTrace(t *testing.T) {
	ctx := ctxT(t)
	m := mock.New(map[string]jeva.Answer{"route": mock.Choice("bug", 0.9)})
	rt := newRuntime(t, m)
	var traces []*jeva.Trace
	cfg := texts(triage)
	cfg.Outputs = map[string]jeva.Output{"out": &sink{}}
	cfg.Data = map[string]jeva.DataSource{"db": jeva.DataFunc(func(_ context.Context, r jeva.DataRequest) (jeva.Value, error) {
		return map[string]any{"text": r.Text, "count": 2}, nil // Go values are converted
	})}
	cfg.Services = map[string]jeva.Service{"svc": jeva.ServiceFunc(func(_ context.Context, r jeva.ServiceRequest) (jeva.Value, error) {
		return "re: " + r.Value.(string), nil
	})}
	cfg.OnTrace = func(tr *jeva.Trace) { traces = append(traces, tr) }
	app, err := rt.Load(ctx, "triage", cfg)
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.Handle(ctx, "inbox", jeva.Message{Body: "crash", Context: "ctx"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := jeva.ToJSON(res.Emissions[0].Value)
	if want := `{"to":"bug","rules":{"count":2,"text":"rules"},"reply":"re: crash"}`; string(b) != want {
		t.Errorf("got %s", b)
	}
	reqs := m.Requests()
	if len(reqs) != 1 || reqs[0].Message.ID != res.Message.ID || reqs[0].Questions[0].Name != "route" {
		t.Fatalf("requests %+v", reqs)
	}
	state, _ := jeva.ToJSON(reqs[0].State)
	if string(state) != `{"message":"crash","context":"ctx"}` {
		t.Errorf("state %s", state)
	}
	if len(traces) != 1 {
		t.Fatalf("%d traces", len(traces))
	}
	var kinds []string
	for _, s := range traces[0].Steps {
		k := s.Kind.String()
		if s.Data != nil && s.Data.Cached {
			k += "(cached)"
		}
		kinds = append(kinds, k)
	}
	if want := "data,data(cached),model,service,emit"; strings.Join(kinds, ",") != want {
		t.Errorf("steps %v, want %s", kinds, want)
	}
	if traces[0].Err != nil || traces[0].Handler.Line != 12 || traces[0].Steps[2].Model.Response == nil {
		t.Errorf("trace %+v", traces[0])
	}

	m.Set("route", mock.Choice("billing", 0.5))
	res, _ = app.Handle(ctx, "inbox", jeva.Message{Body: "x"})
	if b, _ := jeva.ToJSON(res.Emissions[0].Value); string(b) != `"unsure"` {
		t.Errorf("unsure: %s", b)
	}
	if st := app.Stats(); st.ModelRequests != 2 || st.DataReads != 2 || st.ServiceCalls != 1 || st.Handled != 2 {
		t.Errorf("stats %+v", st)
	}
}

func TestRuntimeErrors(t *testing.T) {
	src := `
input inbox
output out
data db
service svc
on inbox as m {
    emit out("before")
    case (m) {
        "data"    => emit out(db("x"))
        "service" => emit out(call svc(m))
        "model"   => if (spam()) { emit out(1) }
        "slow"    => emit out(db("slow"))
        "panic"   => emit out(call svc("panic"))
        "loop"    => for x in db("many") { emit out(x) }
        else      => emit out("fine")
    }
}
on inbox { emit out("second handler") }
noul spam "Spam?"
`
	ctx := ctxT(t)
	m := mock.New(map[string]jeva.Answer{"spam": mock.Refuse()})
	rt := jeva.New(jeva.Options{Model: m, Logger: quiet, Timeouts: jeva.Timeouts{Data: 50 * time.Millisecond}})
	defer rt.Close(ctx)
	var reported []*jeva.RuntimeError
	var mu sync.Mutex
	cfg := texts(src)
	cfg.Outputs = map[string]jeva.Output{"out": &sink{}}
	cfg.Limits = jeva.Limits{Emissions: 3}
	cfg.Data = map[string]jeva.DataSource{"db": jeva.DataFunc(func(ctx context.Context, r jeva.DataRequest) (jeva.Value, error) {
		switch r.Text {
		case "slow":
			<-ctx.Done()
			return nil, errors.New("gave up") // does not wrap ctx.Err(): still a timeout
		case "many":
			return []any{1, 2, 3, 4}, nil
		}
		return nil, errors.New("db down")
	})}
	cfg.Services = map[string]jeva.Service{"svc": jeva.ServiceFunc(func(_ context.Context, r jeva.ServiceRequest) (jeva.Value, error) {
		if r.Value == "panic" {
			panic("boom")
		}
		return make(chan int), nil
	})}
	cfg.OnError = func(e *jeva.RuntimeError) { mu.Lock(); reported = append(reported, e); mu.Unlock() }
	app, err := rt.Load(ctx, "errs", cfg)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		body, kind, msg string
	}{
		{"data", "data", "db down"},
		{"service", "service", "not a value"},
		{"model", "model", "refused"},
		{"slow", "timeout", "gave up"},
		{"panic", "service", "panicked: boom"},
		{"loop", "limit", "more than 3 emissions"},
	}
	for _, c := range cases {
		res, err := app.Handle(ctx, "inbox", jeva.Message{Body: c.body})
		var re *jeva.RuntimeError
		if !errors.As(err, &re) {
			t.Errorf("%s: got %v", c.body, err)
			continue
		}
		if string(re.Kind) != c.kind || !strings.Contains(re.Message, c.msg) || re.Pos.Line == 0 || re.Run.ID == "" {
			t.Errorf("%s: got %s: %s at %v", c.body, re.Kind, re.Message, re.Pos)
		}
		// What was emitted before the failure, and by the other handler.
		if len(res.Emissions) < 2 || res.Emissions[len(res.Emissions)-1].Value != "second handler" {
			t.Errorf("%s: emissions %+v", c.body, res.Emissions)
		}
	}
	if st := app.Stats(); st.Failed != uint64(len(cases)) {
		t.Errorf("stats %+v", st)
	}
	mu.Lock()
	if len(reported) != len(cases) {
		t.Errorf("OnError got %d", len(reported))
	}
	mu.Unlock()
	if _, err := app.Handle(ctx, "inbox", jeva.Message{Body: "ok"}); err != nil {
		t.Errorf("the app stopped serving: %v", err)
	}
}

func TestRunTimeout(t *testing.T) {
	ctx := ctxT(t)
	rt := newRuntime(t, mock.New(nil))
	cfg := texts("input inbox\noutput out\non inbox { for x in [1,2,3] { emit out(x) } }\n")
	cfg.Timeouts = jeva.Timeouts{Run: 30 * time.Millisecond}
	cfg.Outputs = map[string]jeva.Output{"out": jeva.OutputFunc(func(ctx context.Context, e jeva.Emission) error {
		<-ctx.Done()
		return ctx.Err()
	})}
	app, err := rt.Load(ctx, "slow", cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.Handle(ctx, "inbox", jeva.Message{})
	var re *jeva.RuntimeError
	if !errors.As(err, &re) || re.Kind != jeva.ErrTimeout || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
}

// ---------- Queue and workers ----------

func TestOrderOneWorker(t *testing.T) {
	ctx := ctxT(t)
	rt := newRuntime(t, mock.New(nil))
	out := &sink{}
	cfg := texts(echo)
	cfg.Outputs = map[string]jeva.Output{"out": out}
	app, _ := rt.Load(ctx, "order", cfg)
	var want []string
	for i := range 200 {
		if err := app.Send(ctx, "inbox", jeva.Message{Body: i}); err != nil {
			t.Fatal(err)
		}
		want = append(want, fmt.Sprintf("out %d", i))
	}
	eventually(t, "200 messages", func() bool { return len(out.all()) == 200 })
	if !slices.Equal(out.all(), want) {
		t.Error("messages ran out of order")
	}
}

func TestKeysWithWorkers(t *testing.T) {
	ctx := ctxT(t)
	rt := newRuntime(t, mock.New(nil))
	var running, peak atomic.Int32
	var mu sync.Mutex
	seen := map[string][]float64{}
	cfg := texts("input inbox\noutput out\non inbox as m { emit out(m) }\n")
	cfg.Workers = 4
	cfg.Outputs = map[string]jeva.Output{"out": jeva.OutputFunc(func(_ context.Context, e jeva.Emission) error {
		n := running.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(time.Millisecond)
		running.Add(-1)
		mu.Lock()
		seen[e.Message.Key] = append(seen[e.Message.Key], e.Value.(float64))
		mu.Unlock()
		return nil
	})}
	app, _ := rt.Load(ctx, "keys", cfg)
	for i := range 40 {
		for _, k := range []string{"a", "b", "c", "d", "e", "f"} {
			if err := app.Send(ctx, "inbox", jeva.Message{Body: i, Key: k}); err != nil {
				t.Fatal(err)
			}
		}
	}
	eventually(t, "all messages", func() bool { return app.Stats().Handled == 240 })
	mu.Lock()
	defer mu.Unlock()
	for k, xs := range seen {
		if len(xs) != 40 || !slices.IsSorted(xs) {
			t.Errorf("key %s: %v", k, xs)
		}
	}
	if p := peak.Load(); p < 2 || p > 4 {
		t.Errorf("peak concurrency %d", p)
	}
}

func TestTrySendAndQueueFull(t *testing.T) {
	ctx := ctxT(t)
	rt := newRuntime(t, mock.New(nil))
	release := make(chan struct{})
	cfg := texts(echo)
	cfg.QueueSize = 1
	cfg.Outputs = map[string]jeva.Output{"out": jeva.OutputFunc(func(context.Context, jeva.Emission) error {
		<-release
		return nil
	})}
	app, _ := rt.Load(ctx, "full", cfg)
	app.TrySend("inbox", jeva.Message{Body: 1}) // taken by the worker
	eventually(t, "the first message to run", func() bool { return app.Stats().Running == 1 })
	if err := app.TrySend("inbox", jeva.Message{Body: 2}); err != nil {
		t.Fatal(err)
	}
	if err := app.TrySend("inbox", jeva.Message{Body: 3}); !errors.Is(err, jeva.ErrQueueFull) {
		t.Errorf("got %v", err)
	}
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if err := app.Send(short, "inbox", jeva.Message{Body: 3}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Send on a full queue: %v", err)
	}
	if _, err := app.Handle(short, "inbox", jeva.Message{Body: 4}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Handle on a full queue: %v", err)
	}
	if st := app.Stats(); st.Queued != 1 || st.Running != 1 {
		t.Errorf("stats %+v", st)
	}
	close(release)
	eventually(t, "the queue to empty", func() bool { return app.Stats().Handled == 2 })
}

// chanQueue is a custom queue.
type chanQueue struct {
	ch   chan jeva.Queued
	done atomic.Int32
}

func (q *chanQueue) Put(ctx context.Context, m jeva.Queued) error {
	select {
	case q.ch <- m:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (q *chanQueue) Take(ctx context.Context) (jeva.Queued, error) {
	select {
	case m := <-q.ch:
		return m, nil
	case <-ctx.Done():
		return jeva.Queued{}, ctx.Err()
	}
}
func (q *chanQueue) Done(context.Context, jeva.Queued) error { q.done.Add(1); return nil }

func TestCustomQueue(t *testing.T) {
	ctx := ctxT(t)
	rt := newRuntime(t, mock.New(nil))
	q := &chanQueue{ch: make(chan jeva.Queued, 10)}
	cfg := texts(echo)
	cfg.Queue = q
	cfg.Outputs = map[string]jeva.Output{"out": &sink{}}
	app, _ := rt.Load(ctx, "custom", cfg)
	res, err := app.Handle(ctx, "inbox", jeva.Message{Body: "x"})
	if err != nil || len(res.Emissions) != 1 {
		t.Fatalf("%v %v", res, err)
	}
	eventually(t, "Done", func() bool { return q.done.Load() == 1 })
}

// ---------- Stopping ----------

func TestUnloadDrains(t *testing.T) {
	ctx := ctxT(t)
	rt := newRuntime(t, mock.New(nil))
	out := &sink{}
	cfg := texts(echo)
	cfg.Outputs = map[string]jeva.Output{"out": jeva.OutputFunc(func(ctx context.Context, e jeva.Emission) error {
		time.Sleep(time.Millisecond)
		return out.Emit(ctx, e)
	})}
	app, _ := rt.Load(ctx, "drain", cfg)
	for i := range 20 {
		app.Send(ctx, "inbox", jeva.Message{Body: i})
	}
	if err := rt.Unload(ctx, "drain"); err != nil {
		t.Fatal(err)
	}
	if n := len(out.all()); n != 20 {
		t.Errorf("%d of 20 messages ran", n)
	}
}

func TestUnloadCancels(t *testing.T) {
	ctx := ctxT(t)
	rt := newRuntime(t, mock.New(nil))
	cfg := texts(echo)
	cfg.Outputs = map[string]jeva.Output{"out": jeva.OutputFunc(func(ctx context.Context, e jeva.Emission) error {
		<-ctx.Done()
		return ctx.Err()
	})}
	app, _ := rt.Load(ctx, "stuck", cfg)
	first := make(chan error, 1)
	go func() {
		_, err := app.Handle(ctx, "inbox", jeva.Message{Body: 1})
		first <- err
	}()
	eventually(t, "the run to start", func() bool { return app.Stats().Running == 1 })
	second := make(chan error, 1)
	go func() {
		_, err := app.Handle(ctx, "inbox", jeva.Message{Body: 2})
		second <- err
	}()
	eventually(t, "the second message to queue", func() bool { return app.Stats().Queued == 1 })

	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if err := rt.Unload(short, "stuck"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("unload: %v", err)
	}
	var re *jeva.RuntimeError
	if err := <-first; !errors.As(err, &re) || re.Kind != jeva.ErrTimeout {
		t.Errorf("running message: %v", err)
	}
	if err := <-second; !errors.Is(err, jeva.ErrClosed) {
		t.Errorf("queued message: %v", err)
	}
}

func TestClose(t *testing.T) {
	ctx := ctxT(t)
	rt := jeva.New(jeva.Options{Model: mock.New(nil), Logger: quiet})
	for _, n := range []string{"a", "b", "c"} {
		cfg := texts(echo)
		cfg.Outputs = map[string]jeva.Output{"out": &sink{}}
		if _, err := rt.Load(ctx, n, cfg); err != nil {
			t.Fatal(err)
		}
	}
	if err := rt.Close(ctx); err != nil || len(rt.Apps()) != 0 {
		t.Fatal(err)
	}
	if _, err := rt.Load(ctx, "d", texts(echo)); !errors.Is(err, jeva.ErrClosed) {
		t.Errorf("load after close: %v", err)
	}
}

// ---------- Live updates ----------

// writeFile replaces a file atomically, as writers should (api.md §11.4).
func writeFile(t testing.TB, dir, name, content string) {
	t.Helper()
	tmp := filepath.Join(dir, ".tmp")
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

func say(word string) string {
	return "input inbox\noutput out\n#include \"word.jeva\"\non inbox { emit out(\"" + word + "${suffix}\") }\n"
}

func TestReload(t *testing.T) {
	ctx := ctxT(t)
	dir := t.TempDir()
	writeFile(t, dir, "main.jeva", say("one"))
	writeFile(t, dir, "word.jeva", "let suffix = \"!\"\n")
	rt := newRuntime(t, mock.New(nil))
	var events []jeva.ReloadEvent
	cfg := jeva.AppConfig{Sources: os.DirFS(dir), Outputs: map[string]jeva.Output{"out": &sink{}},
		OnReload: func(e jeva.ReloadEvent) { events = append(events, e) }}
	app, err := rt.Load(ctx, "r", cfg)
	if err != nil {
		t.Fatal(err)
	}
	v1 := app.Version()
	emitted := func() string {
		res, err := app.Handle(ctx, "inbox", jeva.Message{})
		if err != nil {
			t.Fatal(err)
		}
		return res.Emissions[0].Value.(string) + "@" + res.Message.Version
	}

	if err := app.Reload(ctx); err != nil || len(events) != 0 {
		t.Fatalf("unchanged reload: %v %v", err, events)
	}
	writeFile(t, dir, "word.jeva", "let suffix = \"?\"\n")
	if err := app.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	v2 := app.Version()
	if v2 == v1 || emitted() != "one?@"+v2 {
		t.Errorf("after reload: %s", emitted())
	}
	if len(events) != 1 || events[0].From != v1 || events[0].To != v2 || !slices.Equal(events[0].Changed, []string{"word.jeva"}) {
		t.Errorf("events %+v", events)
	}

	writeFile(t, dir, "main.jeva", "input inbox\non inbox { emit nowhere(1) }\n")
	err = app.Reload(ctx)
	var ce *jeva.CompileError
	if !errors.As(err, &ce) || app.Version() != v2 || emitted() != "one?@"+v2 {
		t.Errorf("a bad version: %v, version %s", err, app.Version())
	}
	if len(events) != 2 || events[1].Err == nil || events[1].To != "" {
		t.Errorf("events %+v", events)
	}
	// A version that needs a binding the configuration lacks.
	writeFile(t, dir, "main.jeva", "input inbox\noutput out\noutput more\non inbox { emit more(1) }\n")
	var be *jeva.BindError
	if err := app.Reload(ctx); !errors.As(err, &be) {
		t.Errorf("unbound output: %v", err)
	}
	// Update supplies it.
	more := &sink{}
	cfg.Outputs = map[string]jeva.Output{"out": &sink{}, "more": more}
	if err := app.Update(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	app.Handle(ctx, "inbox", jeva.Message{})
	if got := more.all(); len(got) != 1 {
		t.Errorf("after update: %v", got)
	}
	if st := app.Stats(); st.Reloads != 2 || st.FailedReloads != 2 {
		t.Errorf("stats %+v", st)
	}

	// A message queued for an input that the next version removes.
	writeFile(t, dir, "main.jeva", "input other\noutput out\noutput more\non other { emit out(1) }\n")
	if err := app.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Handle(ctx, "inbox", jeva.Message{}); !errors.Is(err, jeva.ErrUnknownInput) {
		t.Errorf("removed input: %v", err)
	}
}

func TestReloadWaitsForRuns(t *testing.T) {
	ctx := ctxT(t)
	dir := t.TempDir()
	writeFile(t, dir, "main.jeva", say("one"))
	writeFile(t, dir, "word.jeva", "let suffix = \"\"\n")
	rt := newRuntime(t, mock.New(nil))
	release := make(chan struct{})
	var versions []string
	var mu sync.Mutex
	cfg := jeva.AppConfig{Sources: os.DirFS(dir), Workers: 3, Outputs: map[string]jeva.Output{"out": jeva.OutputFunc(func(_ context.Context, e jeva.Emission) error {
		if e.Message.Key == "slow" {
			<-release
		}
		mu.Lock()
		versions = append(versions, e.Value.(string))
		mu.Unlock()
		return nil
	})}}
	app, _ := rt.Load(ctx, "w", cfg)
	app.Send(ctx, "inbox", jeva.Message{Key: "slow"})
	eventually(t, "the slow run", func() bool { return app.Stats().Running == 1 })

	writeFile(t, dir, "main.jeva", say("two"))
	reloaded := make(chan error, 1)
	go func() { reloaded <- app.Reload(ctx) }()
	time.Sleep(20 * time.Millisecond)
	// The switch is waiting: new messages wait too, rather than run on
	// either version.
	app.Send(ctx, "inbox", jeva.Message{Key: "fast"})
	time.Sleep(20 * time.Millisecond)
	select {
	case err := <-reloaded:
		t.Fatalf("the switch did not wait: %v", err)
	default:
	}
	mu.Lock()
	if len(versions) != 0 {
		t.Errorf("a message ran during the switch: %v", versions)
	}
	mu.Unlock()
	close(release)
	if err := <-reloaded; err != nil {
		t.Fatal(err)
	}
	eventually(t, "both messages", func() bool { return app.Stats().Handled == 2 })
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(versions, []string{"one", "two"}) {
		t.Errorf("versions %v", versions)
	}
}

func TestReloadFromInsideARun(t *testing.T) {
	ctx := ctxT(t)
	dir := t.TempDir()
	writeFile(t, dir, "main.jeva", "input inbox\noutput out\nservice edit\non inbox as m { emit out(call edit(m)) }\n")
	rt := newRuntime(t, mock.New(nil))
	var app *jeva.App
	cfg := jeva.AppConfig{Sources: os.DirFS(dir), Outputs: map[string]jeva.Output{"out": &sink{}},
		Services: map[string]jeva.Service{"edit": jeva.ServiceFunc(func(ctx context.Context, r jeva.ServiceRequest) (jeva.Value, error) {
			// An agent editing its own program.
			src := "input inbox\noutput out\nservice edit\non inbox as m { emit out(\"" + r.Value.(string) + "\") }\n"
			writeFile(t, dir, "main.jeva", src)
			return "edited", app.Reload(ctx)
		})}}
	app, _ = rt.Load(ctx, "self", cfg)
	v1 := app.Version()
	res, err := app.Handle(ctx, "inbox", jeva.Message{Body: "new"})
	if err != nil || res.Emissions[0].Value != "edited" || res.Message.Version != v1 {
		t.Fatalf("%+v %v", res, err)
	}
	eventually(t, "the switch", func() bool { return app.Version() != v1 })
	res, _ = app.Handle(ctx, "inbox", jeva.Message{Body: "x"})
	if res.Emissions[0].Value != "new" {
		t.Errorf("got %v", res.Emissions[0].Value)
	}
}

func TestWatch(t *testing.T) {
	ctx := ctxT(t)
	dir := t.TempDir()
	writeFile(t, dir, "main.jeva", say("one"))
	writeFile(t, dir, "word.jeva", "let suffix = \"\"\n")
	rt := newRuntime(t, mock.New(nil))
	var failed atomic.Int32
	cfg := jeva.AppConfig{Sources: os.DirFS(dir), Watch: 5 * time.Millisecond, Outputs: map[string]jeva.Output{"out": &sink{}},
		OnReload: func(e jeva.ReloadEvent) {
			if e.Err != nil {
				failed.Add(1)
			}
		}}
	app, _ := rt.Load(ctx, "watched", cfg)
	v1 := app.Version()

	writeFile(t, dir, "word.jeva", "let suffix = \"...\"\n")
	eventually(t, "a reload", func() bool { return app.Version() != v1 })

	// A broken file is reported once, not on every check.
	writeFile(t, dir, "word.jeva", "let suffix = \n")
	eventually(t, "a failed reload", func() bool { return failed.Load() == 1 })
	time.Sleep(30 * time.Millisecond)
	if n := failed.Load(); n != 1 {
		t.Errorf("%d failed reloads", n)
	}
	// A file that was missing is watched too.
	writeFile(t, dir, "main.jeva", "input inbox\noutput out\n#include \"later.jeva\"\non inbox { emit out(1) }\n")
	eventually(t, "a failed reload", func() bool { return failed.Load() == 2 })
	v2 := app.Version()
	writeFile(t, dir, "later.jeva", "let x = 1\n")
	eventually(t, "a reload", func() bool { return app.Version() != v2 })
}

// ---------- Concurrency ----------

func TestConcurrentUse(t *testing.T) {
	ctx := ctxT(t)
	dir := t.TempDir()
	writeFile(t, dir, "main.jeva", say("a"))
	writeFile(t, dir, "word.jeva", "let suffix = \"\"\n")
	rt := newRuntime(t, mock.New(nil))
	cfg := jeva.AppConfig{Sources: os.DirFS(dir), Workers: 8, Outputs: map[string]jeva.Output{"out": &sink{}}}
	app, err := rt.Load(ctx, "busy", cfg)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				if _, err := app.Handle(ctx, "inbox", jeva.Message{Key: fmt.Sprint(i % 3)}); err != nil {
					t.Error(err)
					return
				}
				if g == 0 && i%10 == 0 {
					writeFile(t, dir, "word.jeva", fmt.Sprintf("let suffix = \"%d\"\n", i))
					app.Reload(ctx)
				}
				_ = app.Stats()
			}
		}()
	}
	wg.Wait()
	if st := app.Stats(); st.Handled != 400 || st.Failed != 0 {
		t.Errorf("stats %+v", st)
	}
}

func TestLogging(t *testing.T) {
	ctx := ctxT(t)
	var buf bytes.Buffer
	var mu sync.Mutex
	log := slog.New(slog.NewTextHandler(lockedWriter{&mu, &buf}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	rt := jeva.New(jeva.Options{Model: mock.New(nil), Logger: log})
	defer rt.Close(ctx)
	cfg := texts("input inbox\noutput out\ndata db\non inbox { emit out(db(\"x\")) }\n")
	cfg.Outputs = map[string]jeva.Output{"out": &sink{}}
	cfg.Data = map[string]jeva.DataSource{"db": jeva.DataFunc(func(context.Context, jeva.DataRequest) (jeva.Value, error) { return nil, nil })}
	app, _ := rt.Load(ctx, "logged", cfg)
	app.Handle(ctx, "inbox", jeva.Message{ID: "m-7"})
	mu.Lock()
	defer mu.Unlock()
	s := buf.String()
	for _, want := range []string{"app=logged", "message_id=m-7", "kind=data", "pos=main.jeva:4:", "returned null"} {
		if !strings.Contains(s, want) {
			t.Errorf("log lacks %q:\n%s", want, s)
		}
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  *bytes.Buffer
}

func (l lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

// ---------- Benchmarks ----------

func BenchmarkHandle(b *testing.B) {
	ctx := context.Background()
	rt := jeva.New(jeva.Options{Model: mock.New(nil), Logger: quiet})
	defer rt.Close(ctx)
	cfg := texts(echo)
	cfg.Outputs = map[string]jeva.Output{"out": jeva.OutputFunc(func(context.Context, jeva.Emission) error { return nil })}
	app, _ := rt.Load(ctx, "bench", cfg)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := app.Handle(ctx, "inbox", jeva.Message{Body: "x"}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSend(b *testing.B) {
	ctx := context.Background()
	rt := jeva.New(jeva.Options{Model: mock.New(nil), Logger: quiet})
	defer rt.Close(ctx)
	cfg := texts(echo)
	cfg.QueueSize = 10000
	cfg.Outputs = map[string]jeva.Output{"out": jeva.OutputFunc(func(context.Context, jeva.Emission) error { return nil })}
	app, _ := rt.Load(ctx, "bench", cfg)
	b.ReportAllocs()
	for b.Loop() {
		if err := app.Send(ctx, "inbox", jeva.Message{Body: "x"}); err != nil {
			b.Fatal(err)
		}
	}
	for app.Stats().Queued > 0 {
		time.Sleep(time.Millisecond)
	}
}
