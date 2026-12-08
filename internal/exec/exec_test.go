package exec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jeva-lang/jeva-go/internal/api"
	"github.com/jeva-lang/jeva-go/internal/check"
	"github.com/jeva-lang/jeva-go/internal/syntax"
	"github.com/jeva-lang/jeva-go/internal/value"
)

// ---------- Helpers ----------

func compileFS(t testing.TB, fsys fstest.MapFS, main string) *Program {
	t.Helper()
	prog, errs := syntax.Parse(fsys, main)
	if len(errs) > 0 {
		t.Fatalf("parse: %v", errs)
	}
	info, diags := check.Check(prog)
	for _, d := range diags {
		if !d.Warn {
			t.Fatalf("check: %v", diags)
		}
	}
	p, errs := Compile(info)
	if len(errs) > 0 {
		t.Fatalf("compile: %v", errs)
	}
	return p
}

func compile(t testing.TB, src string) *Program {
	return compileFS(t, fstest.MapFS{"main.jeva": {Data: []byte(src)}}, "main.jeva")
}

func example(t testing.TB, name string) *Program {
	t.Helper()
	fsys := fstest.MapFS{}
	for _, f := range []string{name, "policies/house-rules.md"} {
		b, err := os.ReadFile("../syntax/testdata/" + f)
		if err != nil {
			t.Fatal(err)
		}
		fsys[f] = &fstest.MapFile{Data: b}
	}
	return compileFS(t, fsys, name)
}

// env is a scripted environment.
type env struct {
	model    func(q api.Question, state Value) api.Answer
	data     map[string]Value // "source:text"
	service  func(name string, v Value) (Value, error)
	requests []*api.ModelRequest
	reads    []string
	emitted  []string
	emitErr  error
}

func (e *env) Ask(ctx context.Context, at api.Pos, r *api.ModelRequest) (*api.ModelResponse, error) {
	e.requests = append(e.requests, r)
	if e.model == nil {
		return nil, errors.New("no model")
	}
	resp := &api.ModelResponse{}
	for _, q := range r.Questions {
		resp.Answers = append(resp.Answers, e.model(q, r.State))
	}
	return resp, nil
}

func (e *env) Read(ctx context.Context, at api.Pos, source, text string) (Value, error) {
	k := source + ":" + text
	e.reads = append(e.reads, k)
	v, ok := e.data[k]
	if !ok {
		return nil, fmt.Errorf("no data for %s", k)
	}
	return v, nil
}

func (e *env) Call(ctx context.Context, at api.Pos, name string, v Value) (Value, error) {
	return e.service(name, v)
}

func (e *env) Emit(ctx context.Context, at api.Pos, output string, v Value) error {
	if e.emitErr != nil {
		return e.emitErr
	}
	e.emitted = append(e.emitted, output+" "+show(v))
	return nil
}

// show writes a value compactly, for comparisons.
func show(v Value) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return fmt.Sprintf("%q", x)
	case float64:
		return value.FormatNumber(x)
	case bool:
		return fmt.Sprint(x)
	case []Value:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = show(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *value.Record:
		parts := make([]string, x.Len())
		for i := range parts {
			n, f := x.At(i)
			parts[i] = n + ": " + show(f)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return fmt.Sprintf("%T", v)
}

func rec(kv ...any) *value.Record {
	r := value.NewRecord()
	for i := 0; i < len(kv); i += 2 {
		r.Set(kv[i].(string), kv[i+1])
	}
	return r
}

func choose(name string, conf float64, q api.Question) api.Answer {
	ps := make([]float64, len(q.Options))
	for i, o := range q.Options {
		if o.Name == name {
			ps[i] = conf
		}
	}
	return api.Answer{Choice: name, Confidence: conf, Probabilities: ps}
}

func runOK(t *testing.T, p *Program, e *env, input string, body, ctx Value) {
	t.Helper()
	if errs := p.Run(context.Background(), e, Limits{}, input, body, ctx); len(errs) > 0 {
		t.Fatalf("run: %v", errs)
	}
}

func runErr(t *testing.T, p *Program, e *env, input string, body Value) *Error {
	t.Helper()
	errs := p.Run(context.Background(), e, Limits{ModelRequests: 5, Emissions: 3, TextBytes: 100}, input, body, nil)
	if len(errs) != 1 {
		t.Fatalf("want one error, got %v (emitted %v)", errs, e.emitted)
	}
	return errs[0]
}

// ---------- Examples ----------

func TestGenesis(t *testing.T) {
	p := example(t, "genesis.jeva")
	made := map[string]bool{"light": true, "a firmament": true}
	e := &env{model: func(q api.Question, state Value) api.Answer {
		switch q.Name {
		case "feeling":
			return choose("good", 0.9, q)
		case "exists":
			for thing := range made {
				if strings.Contains(q.Instructions.(string), " "+thing+"?") {
					return api.Answer{P: 0.97}
				}
			}
			return api.Answer{P: 0.02}
		}
		panic(q.Name)
	}}
	world := rec("made", []Value{"light", "a firmament"})
	runOK(t, p, e, "morning", "dawn", world)

	want := `angels "And God saw that it was good. Let the dry land appear, and let the earth bring forth grass."`
	if len(e.emitted) != 1 || e.emitted[0] != want {
		t.Fatalf("emitted %v", e.emitted)
	}
	if n := len(e.requests); n != 4 {
		t.Errorf("%d requests, want 4: feeling and three days", n)
	}
	first := e.requests[0]
	if show(first.State) != `{message: "dawn", context: {made: ["light", "a firmament"]}}` {
		t.Errorf("default state: %s", show(first.State))
	}
	q := first.Questions[0]
	if q.Kind != api.Choice || len(q.Options) != 3 || q.Options[2].Name != "not_good" ||
		q.Options[1].Description != "What has been made is whole and as intended" {
		t.Errorf("feeling: %+v", q)
	}
	if got := e.requests[3].Questions[0].Instructions; got != "Does the world in `context` contain dry land and plants?" {
		t.Errorf("exists instructions: %v", got)
	}

	// "not_good" emits and returns before the days.
	e2 := &env{model: func(q api.Question, _ Value) api.Answer { return choose("not_good", 0.9, q) }}
	runOK(t, p, e2, "morning", "dawn", nil)
	if len(e2.emitted) != 1 || !strings.Contains(e2.emitted[0], "Mend") {
		t.Errorf("not_good: %v", e2.emitted)
	}
	if s := show(e2.requests[0].State); s != `{message: "dawn"}` {
		t.Errorf("state without context: %s", s)
	}
}

func TestProjects(t *testing.T) {
	p := example(t, "projects.jeva")
	projects := []Value{
		rec("id", "jeva", "name", "Jeva", "about", "A language", "goals", "Ship 0.1", "owner", "alex"),
		rec("id", "home", "name", "Home", "about", "The house", "goals", nil),
	}
	tasks := []Value{rec("id", "parser", "title", "Write the parser", "notes", "")}
	data := map[string]Value{"projects:active": projects, "tasks:open tasks of jeva": tasks}

	answer := func(project string, pc float64, task string, tc float64) *env {
		return &env{data: data, model: func(q api.Question, _ Value) api.Answer {
			if q.Name == "project" {
				return choose(project, pc, q)
			}
			return choose(task, tc, q)
		}}
	}

	e := answer("jeva", 0.9, "parser", 0.8)
	runOK(t, p, e, "inbox", "The lexer is done", nil)
	if len(e.emitted) != 1 || e.emitted[0] != `filed {message: "The lexer is done", project: "jeva", task: "parser"}` {
		t.Fatalf("emitted %v", e.emitted)
	}
	opts := e.requests[0].Questions[0].Options
	if len(opts) != 3 || opts[0].Name != "jeva" || opts[2].Name != "none" ||
		show(opts[0].Description) != `{name: "Jeva", about: "A language", goals: "Ship 0.1"}` {
		t.Errorf("project options: %+v", opts)
	}
	if instr := show(e.requests[0].Questions[0].Instructions); !strings.HasPrefix(instr, `{question: "Which project is `+"`message`"+` about?", focus: `) {
		t.Errorf("instructions: %s", instr)
	}

	// A task the model is not sure about is filed without a task.
	e = answer("jeva", 0.9, "parser", 0.5)
	runOK(t, p, e, "inbox", "m", nil)
	if e.emitted[0] != `filed {message: "m", project: "jeva", task: null}` {
		t.Errorf("unsure task: %v", e.emitted)
	}

	// An unsure project goes to triage, whatever the model chose.
	e = answer("home", 0.6, "", 0)
	runOK(t, p, e, "inbox", "m", nil)
	if len(e.emitted) != 1 || e.emitted[0] != `triage "m"` || len(e.requests) != 1 {
		t.Errorf("unsure project: %v", e.emitted)
	}

	// "none" returns.
	e = answer("none", 0.95, "", 0)
	runOK(t, p, e, "inbox", "m", nil)
	if len(e.emitted) != 0 {
		t.Errorf("none: %v", e.emitted)
	}
}

func TestChatWithAsk(t *testing.T) {
	p := example(t, "spec-C4.jeva")
	var got api.ModelRequest
	e := &env{model: func(q api.Question, state Value) api.Answer {
		switch q.Name {
		case "needs_reply":
			return api.Answer{P: 0.2}
		case "breaks_rules":
			return api.Answer{P: 0.7} // >= 0.7 passes
		}
		return api.Answer{Score: 0.4, Confidence: 0.9, Probabilities: []float64{0.6, 0.4, 0}}
	}}
	runOK(t, p, e, "chat", rec("author", "ann", "text", "hi"), rec("recent", []Value{}))
	if len(e.requests) != 1 {
		t.Fatalf("%d requests, want one ask", len(e.requests))
	}
	got = *e.requests[0]
	if len(got.Questions) != 3 || show(got.State) != `{conversation: [], new_post: {author: "ann", text: "hi"}, rules: "Be kind. No insults, no threats.\nKeep it on topic."}` {
		t.Errorf("request: %s %d", show(got.State), len(got.Questions))
	}
	nr := got.Questions[0]
	if show(nr.Instructions) != "{question: \"Does `new_post` need a reply from us?\", inspect: [\"`new_post`\", \"`conversation`\"]}" ||
		nr.Yes == nil || nr.No == nil {
		t.Errorf("needs_reply: %s yes %v", show(nr.Instructions), nr.Yes)
	}
	if len(e.emitted) != 1 || !strings.HasPrefix(e.emitted[0], "moderation ") {
		t.Errorf("emitted %v", e.emitted)
	}
}

func TestRoutingAndService(t *testing.T) {
	p := example(t, "spec-C2.jeva")
	for _, tc := range []struct {
		choice string
		conf   float64
		want   string
	}{{"billing", 0.9, "billing_agent"}, {"billing", 0.69, "review"}, {"other", 0.7, "review"}} {
		e := &env{model: func(q api.Question, _ Value) api.Answer { return choose(tc.choice, tc.conf, q) }}
		runOK(t, p, e, "email", "x", nil)
		if len(e.emitted) != 1 || !strings.HasPrefix(e.emitted[0], tc.want+" ") {
			t.Errorf("%s %v: %v", tc.choice, tc.conf, e.emitted)
		}
	}

	p = example(t, "spec-C3.jeva")
	e := &env{service: func(name string, v Value) (Value, error) { return "Re: " + v.(string), nil }}
	runOK(t, p, e, "inbox", "hello", nil)
	if e.emitted[0] != `reply "Re: hello"` {
		t.Errorf("service: %v", e.emitted)
	}
}

// ---------- Semantics ----------

func TestCode(t *testing.T) {
	p := compile(t, `
input inbox
output out
let base = { n: 2, xs: [1, 2, 3] }
fn sum(xs) {
    let total = 0
    for x in xs { total = total + x }
    return total
}
fn sign(n) {
    if (n < 0) { return "minus" } else if (n == 0) { return "zero" }
    return "plus"
}
fn nothing() { }
on inbox as m {
    emit out(sum(base.xs) * base.n)
    emit out([sign(-1), sign(0), sign("7")])
    emit out(nothing())
    emit out("${m.name} has ${len(m.tags)} tags: ${join(m.tags, ", ")}")
    emit out(m.{name, missing})
    emit out(if (m.n > 1) "many" else "few")
    emit out({ a: "5" == 5, b: "5" == "5.0", c: 7 % 4, d: round(2.345, 2), e: m.tags[1] })
    case (m.n) {
        1, 2 => emit out("small")
        else => emit out("big")
    }
    emit out(event.source)
    emit out(inbox.body.n)
}
`)
	e := &env{}
	runOK(t, p, e, "inbox", rec("name", "Ann", "tags", []Value{"a", "b"}, "n", 2.0), nil)
	want := []string{
		`out 12`,
		`out ["minus", "zero", "plus"]`,
		`out null`,
		`out "Ann has 2 tags: a, b"`,
		`out {name: "Ann", missing: null}`,
		`out "many"`,
		`out {a: true, b: false, c: 3, d: 2.35, e: "b"}`,
		`out "small"`,
		`out "inbox"`,
		`out 2`,
	}
	if strings.Join(e.emitted, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(e.emitted, "\n"), strings.Join(want, "\n"))
	}
}

func TestAnswers(t *testing.T) {
	p := compile(t, `
input inbox
output out
noul spam "Is it spam?" > 0.8
score heat "How heated?" confidence >= 0.5 {
    levels {
        - Calm
        - Warm
        - Hot
    }
}
on inbox as m {
    let s = spam()
    emit out({ passes: if (s) true else false, over: s > 0.5, p: s.p })
    let h = heat(m)
    emit out({ v: h.value, sure: h.sure, hot: h >= 1.5, probs: h.probabilities })
    let a = ask m { spam, warm: heat, polite: noul "Is it polite?" }
    emit out({ spam: a.spam.p, warm: a.warm.value, polite: if (a.polite) "yes" else "no" })
    emit out(choice(m, "Pick", ["x", "y"]).probabilities)
    emit out(score(m, "How much?", levels {
        - None
        - Some
    }).value)
}
`)
	e := &env{model: func(q api.Question, _ Value) api.Answer {
		switch q.Kind {
		case api.Noul:
			if q.Name == "polite" {
				return api.Answer{P: 0.51}
			}
			return api.Answer{P: 0.8}
		case api.Choice:
			return api.Answer{Choice: "y", Confidence: 0.6, Probabilities: []float64{0.3, 0.7}}
		}
		if len(q.Levels) == 2 {
			return api.Answer{Score: 0.6, Confidence: 0.9, Probabilities: []float64{0.4, 0.6}}
		}
		return api.Answer{Score: 1.6, Confidence: 0.5, Probabilities: []float64{0, 0.4, 0.6}}
	}}
	runOK(t, p, e, "inbox", "m", nil)
	want := []string{
		`out {passes: false, over: true, p: 0.8}`,
		`out {v: 1.6, sure: true, hot: true, probs: [0, 0.4, 0.6]}`,
		`out {spam: 0.8, warm: 1.6, polite: "yes"}`,
		`out {x: 0.3, y: 0.7}`,
		`out 0.6`,
	}
	if strings.Join(e.emitted, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(e.emitted, "\n"), strings.Join(want, "\n"))
	}
	names := []string{}
	for _, q := range e.requests[2].Questions {
		names = append(names, q.Name)
	}
	if strings.Join(names, ",") != "spam,warm,polite" || show(e.requests[2].State) != `"m"` {
		t.Errorf("ask request: %v %s", names, show(e.requests[2].State))
	}
}

func TestDataCacheAndLiveConstants(t *testing.T) {
	p := compile(t, `
input inbox
output out
data texts
let rules = texts("rules")
let both = "${rules} / ${texts("more")}"
noul breaks "Does it break ${rules}?"
on inbox {
    emit out(both)
    emit out(texts("rules"))
    if (breaks()) { emit out("broken") }
}
`)
	e := &env{data: map[string]Value{"texts:rules": "R1", "texts:more": "M"},
		model: func(api.Question, Value) api.Answer { return api.Answer{P: 0.9} }}
	runOK(t, p, e, "inbox", nil, nil)
	runOK(t, p, e, "inbox", nil, nil)
	if strings.Join(e.reads, ",") != "texts:rules,texts:more,texts:rules,texts:more" {
		t.Errorf("reads: %v (want one read per text per run)", e.reads)
	}
	if len(e.emitted) != 6 || e.emitted[0] != `out "R1 / M"` || e.emitted[2] != `out "broken"` {
		t.Errorf("emitted: %v", e.emitted)
	}
	if q := e.requests[0].Questions[0].Instructions; q != "Does it break R1?" {
		t.Errorf("question: %v", q)
	}
}

func TestStaticQuestions(t *testing.T) {
	p := compile(t, `
input inbox
output out
let policy = "Be kind"
choice route "Who?" {
    focus: "the ${policy}"
    options: ["a", "b"]
}
on inbox { case (route()) {
    "a" => emit out(1)
    "b" => emit out(2)
} }
`)
	d := p.Info.Names["route"].Question
	if d.Dynamic {
		t.Fatal("route should be static")
	}
	e := &env{model: func(q api.Question, _ Value) api.Answer { return choose("b", 1, q) }}
	runOK(t, p, e, "inbox", nil, nil)
	q := e.requests[0].Questions[0]
	if show(q.Instructions) != `{question: "Who?", focus: "the Be kind"}` || len(q.Options) != 2 || e.emitted[0] != "out 2" {
		t.Errorf("%s %v %v", show(q.Instructions), q.Options, e.emitted)
	}
}

func TestRuntimeErrors(t *testing.T) {
	head := "input inbox\noutput out\ndata db\nservice svc\nnoul q \"Q?\"\nchoice c \"C?\" { options: db(\"opts\") }\n"
	tests := []struct {
		name, src string
		kind      api.ErrorKind
		msg       string
		env       *env
	}{
		{"case", `on inbox as m { case (m) { "a" => return } }`, api.ErrCase, `no branch matches the text "b"`, nil},
		{"number", `on inbox as m { emit out(m + 1) }`, api.ErrValue, `the text "b" is not a number`, nil},
		{"condition", `on inbox as m { if (m == "a" || m) { } }`, api.ErrValue, "", nil},
		{"condition text", `on inbox as m { if (m) { } }`, api.ErrValue, "a condition must be", nil},
		{"field", `on inbox as m { emit out(event.nope) }`, api.ErrValue, `no field "nope"`, nil},
		{"data missing", `on inbox { emit out(db("x")) }`, api.ErrData, "no data for db:x", nil},
		{"data null", `on inbox { emit out(db("null")) }`, api.ErrData, "returned null", nil},
		{"data request", `fn g(x) { return db(x) }
on inbox { emit out(g(event)) }`, api.ErrValue, "must be text", nil},
		{"refused", `on inbox { if (q()) { } }`, api.ErrModel, "refused to answer q", &env{
			model: func(api.Question, Value) api.Answer { return api.Answer{Refused: true} }}},
		{"bad probability", `on inbox { if (q()) { } }`, api.ErrModel, "probability 1.5", &env{
			model: func(api.Question, Value) api.Answer { return api.Answer{P: 1.5} }}},
		{"unknown option", `on inbox { let a = c() }`, api.ErrModel, `"z" is not one of its options`, &env{
			data:  map[string]Value{"db:opts": []Value{"x", "y"}},
			model: func(q api.Question, _ Value) api.Answer { return choose("z", 1, q) }}},
		{"options duplicate", `on inbox { let a = c() }`, api.ErrValue, `option "x" appears twice`, &env{
			data: map[string]Value{"db:opts": []Value{"x", "x"}}}},
		{"model error", `on inbox { if (q()) { } }`, api.ErrModel, "no model", nil},
		{"model limit", `on inbox { for i in [1,2,3,4,5,6] { if (q()) { } } }`, api.ErrLimit, "more than 5 model requests", &env{
			model: func(api.Question, Value) api.Answer { return api.Answer{P: 0.1} }}},
		{"emission limit", `on inbox { for i in [1,2,3,4] { emit out(i) } }`, api.ErrLimit, "more than 3 emissions", nil},
		{"text limit", `on inbox as m { let t = "${m}${m}"
for i in [1,2,3,4,5,6,7] { t = "${t}${t}" } }`, api.ErrLimit, "larger than the limit", nil},
		{"output fails", `on inbox { emit out(1) }`, api.ErrOutput, "output out: closed", &env{emitErr: errors.New("closed")}},
		{"service fails", `on inbox { let r = call svc(1) }`, api.ErrService, "service svc: down", &env{
			service: func(string, Value) (Value, error) { return nil, errors.New("down") }}},
		{"answer through a function", `fn f(a) { return a + 1 }
on inbox { emit out(f(q())) }`, api.ErrValue, "a noul answer cannot be used with +", &env{
			model: func(api.Question, Value) api.Answer { return api.Answer{P: 0.1} }}},
		{"index", `on inbox as m { let xs = [1]
emit out(xs[len(m)]) }`, api.ErrValue, "out of range", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := compile(t, head+tt.src+"\n")
			e := tt.env
			if e == nil {
				e = &env{}
			}
			if e.data == nil {
				e.data = map[string]Value{"db:null": nil}
			}
			err := runErr(t, p, e, "inbox", "b")
			if err.Kind != tt.kind || !strings.Contains(err.Msg, tt.msg) {
				t.Fatalf("got %v, want %s %q", err, tt.kind, tt.msg)
			}
			if err.Pos.File != "main.jeva" || err.Pos.Line < 6 {
				t.Errorf("position %v", err.Pos)
			}
		})
	}
}

func TestHandlersAreIndependent(t *testing.T) {
	p := compile(t, `
input inbox
output out
on inbox { emit out(1) }
on inbox as m { emit out(m + 1) }
on inbox { emit out(3) }
`)
	e := &env{}
	errs := p.Run(context.Background(), e, Limits{}, "inbox", "x", nil)
	if len(errs) != 1 || strings.Join(e.emitted, ",") != "out 1,out 3" {
		t.Errorf("errs %v emitted %v", errs, e.emitted)
	}
	if p.Handlers("inbox") == 0 || p.Handlers("other") != 0 {
		t.Error("Handlers")
	}
}

func TestTimeout(t *testing.T) {
	p := compile(t, `
input inbox
output out
let xs = [1,2,3,4,5,6,7,8,9,10]
on inbox { for a in xs { for b in xs { for c in xs { let d = a } } } }
`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	errs := p.Run(ctx, &env{}, Limits{}, "inbox", nil, nil)
	if len(errs) != 1 || errs[0].Kind != api.ErrTimeout {
		t.Errorf("errs %v", errs)
	}
}

func TestPrebuildError(t *testing.T) {
	prog, _ := syntax.Parse(fstest.MapFS{"m.jeva": {Data: []byte(`
let opts = { a: "x" }
choice c "C?" { options: [opts.a, opts.a] }
`)}}, "m.jeva")
	info, diags := check.Check(prog)
	if len(diags) > 0 {
		// the checker may find the duplicate itself
		return
	}
	if _, errs := Compile(info); len(errs) != 1 || !strings.Contains(errs[0].Msg, "appears twice") {
		t.Errorf("errs %v", errs)
	}
}

func TestConcurrentRuns(t *testing.T) {
	p := example(t, "genesis.jeva")
	done := make(chan []string)
	for i := 0; i < 8; i++ {
		go func() {
			e := &env{model: func(q api.Question, _ Value) api.Answer {
				if q.Kind == api.Choice {
					return choose("good", 1, q)
				}
				return api.Answer{P: 1}
			}}
			p.Run(context.Background(), e, Limits{}, "morning", nil, nil)
			done <- e.emitted
		}()
	}
	var all []string
	for i := 0; i < 8; i++ {
		all = append(all, <-done...)
	}
	sort.Strings(all)
	if len(all) != 8 || all[0] != all[7] || !strings.Contains(all[0], "very good") {
		t.Errorf("runs: %v", all)
	}
}

// anyEnv answers everything plausibly.
func anyEnv() *env {
	return &env{
		model: func(q api.Question, _ Value) api.Answer {
			switch q.Kind {
			case api.Choice:
				return choose(q.Options[0].Name, 0.8, q)
			case api.Score:
				ps := make([]float64, len(q.Levels))
				ps[0] = 1
				return api.Answer{Confidence: 0.8, Probabilities: ps}
			}
			return api.Answer{P: 0.7}
		},
		service: func(_ string, v Value) (Value, error) { return v, nil },
	}
}

func FuzzRun(f *testing.F) {
	files, _ := os.ReadDir("../syntax/testdata")
	for _, file := range files {
		if strings.HasSuffix(file.Name(), ".jeva") {
			b, _ := os.ReadFile("../syntax/testdata/" + file.Name())
			f.Add(string(b))
		}
	}
	f.Add("input i\noutput o\nfn f(x) { return x * 2 }\non i as m { for x in [1, 2] { emit o(f(x)) } }\n")
	f.Fuzz(func(t *testing.T, src string) {
		prog, errs := syntax.Parse(fstest.MapFS{"m.jeva": {Data: []byte(src)}}, "m.jeva")
		if len(errs) > 0 {
			return
		}
		info, diags := check.Check(prog)
		for _, d := range diags {
			if !d.Warn {
				return
			}
		}
		p, errs := Compile(info)
		if len(errs) > 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		lim := Limits{ModelRequests: 20, Emissions: 20, TextBytes: 1 << 16}
		for _, in := range info.Inputs {
			p.Run(ctx, anyEnv(), lim, in, rec("text", "hi", "n", 1.0), nil)
		}
	})
}

func BenchmarkHandler(b *testing.B) {
	p := compile(b, `
input inbox
output out
let weights = { a: 1, b: 2, c: 3 }
fn total_of(tags) {
    let total = 0
    for t in tags { total = total + weights[t] }
    return total
}
on inbox as m {
    let s = total_of(m.tags)
    if (s > 4 && len(m.text) > 3) {
        emit out({ text: "${m.text}: ${s}", n: s })
    }
}
`)
	body := rec("text", "hello world", "tags", []Value{"a", "b", "c", "a"})
	e := &env{}
	ctx := context.Background()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		e.emitted = e.emitted[:0]
		p.Run(ctx, e, Limits{}, "inbox", body, nil)
	}
}
