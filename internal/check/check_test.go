package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jeva-lang/jeva-go/internal/syntax"
)

func checkSource(t *testing.T, src string) (*Info, []*syntax.Error) {
	t.Helper()
	fsys := fstest.MapFS{"main.jeva": {Data: []byte(src)}}
	prog, errs := syntax.Parse(fsys, "main.jeva")
	if len(errs) > 0 {
		t.Fatalf("parse errors:\n%s", show(errs))
	}
	return Check(prog)
}

func show(errs []*syntax.Error) string {
	var b strings.Builder
	for _, e := range errs {
		b.WriteString(e.Error())
		if e.Hint != "" {
			b.WriteString("  [" + e.Hint + "]")
		}
		b.WriteString("  (" + e.Code + ")\n")
	}
	return b.String()
}

func TestExamples(t *testing.T) {
	dir := "../syntax/testdata"
	files, _ := filepath.Glob(filepath.Join(dir, "*.jeva"))
	if len(files) == 0 {
		t.Fatal("no examples")
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			prog, errs := syntax.Parse(os.DirFS(dir), filepath.Base(f))
			if len(errs) > 0 {
				t.Fatalf("parse:\n%s", show(errs))
			}
			_, diags := Check(prog)
			if len(diags) > 0 {
				t.Errorf("diagnostics:\n%s", show(diags))
			}
		})
	}
}

// head declares the names most cases use.
const head = `
input inbox
output out
service svc
data db
let limits = { alert: 0.85, low: 0.2, name: "x" }
noul spam "Is this spam?"
noul about(topic) "Is this about ${topic}?"
choice route "Who?" {
    options {
        support: Product problems
        billing: Charges
        other
    }
}
choice route7 "Who?" confidence >= 0.7 {
    options: ["a", "b"]
}
choice proj "Which project?" confidence > 0.6 {
    options {
        from db("x") by id
        none: Nothing
    }
}
score heat "How heated?" {
    levels {
        - Calm
        - Hot
    }
}
fn f(a, b) { return a }
`

func TestErrors(t *testing.T) {
	tests := []struct {
		name, src, code, msg string
		warn                 bool
	}{
		// names
		{"undefined", `on inbox as m { emit out(mesage) }`, "undefined", "undefined: mesage", false},
		{"undefined hint", `on inbox as message { emit out(mesage) }`, "undefined", "", false},
		{"redeclared", `input spam`, "redeclared", "already declared", false},
		{"builtin name", `fn len(x) { return 1 }`, "redeclared", "built-in", false},
		{"let twice", `on inbox { let a = 1; let a = 2 }`, "redeclared", "already declared in this block", false},
		{"event redeclared", `on inbox { let event = 1 }`, "redeclared", "event", false},
		{"event outside", `fn g() { return event }`, "undefined", "only in a handler", false},
		{"handler input", `on nothing { }`, "undefined", "undefined input", false},
		{"handler not input", `on out { }`, "not-input", "not an input", false},
		{"input unhandled", `input other`, "input-unhandled", "no handler", true},
		{"question as value", `on inbox { let x = spam }`, "not-value", "is a question", false},
		{"input as value", `input b
on b { } 
on inbox { let x = b }`, "not-value", "input b", false},
		{"assign const", `on inbox { limits = 1 }`, "assign", "only variables declared with let", false},
		{"assign param", `fn g(a) { a = 1 }`, "assign", "cannot be assigned", false},
		{"assign undefined", `on inbox { z = 1 }`, "undefined", "undefined: z", false},

		// calls
		{"func arity", `on inbox { f(1) }`, "arguments", "f takes 2 arguments, found 1", false},
		{"builtin arity", `on inbox { let n = len(1, 2) }`, "arguments", "len takes 1 argument", false},
		{"builtin fold", `on inbox { let n = len(5) }`, "value", "len needs", false},
		{"call service", `on inbox { svc(1) }`, "call", "call it with call", false},
		{"call output", `on inbox { out(1) }`, "call", "emit", false},
		{"call variable", `on inbox { let a = 1; a() }`, "call", "not a function", false},
		{"emit not output", `on inbox { emit svc(1) }`, "not-output", "not an output", false},
		{"emit undefined", `on inbox { emit ot(1) }`, "undefined", "undefined output", false},
		{"call not service", `on inbox { call out(1) }`, "not-service", "not a service", false},
		{"data args", `on inbox { let x = db("a", "b") }`, "arguments", "one text", false},
		{"data request kind", `on inbox { let x = db(5) }`, "data-request", "is text", false},
		{"recursion", `fn g(n) { return h(n) }
fn h(n) { return g(n) }`, "recursion", "g → h → g", false},
		{"self recursion", `fn g(n) { return g(n) }`, "recursion", "g → g", false},
		{"discarded builtin", `on inbox { len("a") }`, "unused", "discarded", false},
		{"expr stmt", `on inbox as m { m }`, "unused", "must be a call", false},
		{"return value in handler", `on inbox { return 1 }`, "return-value", "returns no value", false},

		// questions called
		{"question arity", `on inbox { let a = about() }`, "arguments", "about takes 1 parameter", false},
		{"default state in fn", `fn g() { return spam() }`, "default-state", "only a handler", false},
		{"ask default state in fn", `fn g() { return ask { spam } }`, "default-state", "only a handler", false},
		{"question in const", `let a = spam("x")`, "not-allowed", "a constant cannot ask", false},
		{"function in question", `noul q(x) "a ${f(x, x)}"`, "not-allowed", "a question definition cannot call", false},
		{"ask not question", `on inbox { let a = ask { f } }`, "not-question", "not a question", false},
		{"ask undefined", `on inbox { let a = ask { spma } }`, "undefined", "undefined question spma", false},
		{"ask twice", `on inbox { let a = ask { spam, spam } }`, "ask-duplicate", "asked twice", false},
		{"ask ref args", `on inbox { let a = ask { about } }`, "arguments", "about takes 1 parameter", false},
		{"ask field", `on inbox { let a = ask { spam }
if (a.spma) { } }`, "ask-field", "no question spma", false},
		{"inline args", `on inbox as m { let a = choice(m, "x") }`, "arguments", "choice takes 3", false},
		{"inline noul criteria", `on inbox as m { let a = noul(m, "x", { yes: "a", maybe: "b" }) }`, "criteria", "only yes and no", false},
		{"inline options", `on inbox as m { let a = choice(m, "x", 5) }`, "options", "must be a list", false},
		{"inline levels", `on inbox as m { let a = score(m, "x", ["one"]) }`, "levels", "2 to 10", false},

		// answers (§11.4)
		{"choice condition", `on inbox { if (route()) { } }`, "condition", "choice answer is not a condition", false},
		{"score condition", `on inbox { let h = heat()
if (h) { } }`, "condition", "score answer is not a condition", false},
		{"text condition", `on inbox { if ("yes") { } }`, "condition", "no truthiness", false},
		{"answer ==", `on inbox { if (spam() == 1) { } }`, "answer-compare", "cannot be compared with ==", false},
		{"choice <", `on inbox { if (route() > 0.5) { } }`, "answer-compare", "choice answer cannot be compared", false},
		{"two answers", `on inbox { if (heat() > heat()) { } }`, "answer-compare", "two answers", false},
		{"answer arithmetic", `on inbox { let x = spam() + 1 }`, "answer-value", "cannot be used with +", false},
		{"answer in text", `on inbox { let r = route()
emit out("${r}") }`, "answer-value", "cannot be inserted into text", false},
		{"emit answer", `on inbox { emit out(spam()) }`, "answer-value", "cannot be emitted", false},
		{"answer in record", `on inbox { emit out({ a: spam() }) }`, "answer-value", "put in a record", false},
		{"answer field", `on inbox { let x = spam().value }`, "answer-field", "noul answer has no field value", false},
		{"answer field hint", `on inbox { let x = route().confidance }`, "answer-field", "", false},
		{"answer as state", `on inbox { let x = spam(spam()) }`, "answer-value", "used as the state", false},

		// values evident at compile time
		{"text plus", `on inbox { let x = "a" + "b" }`, "not-number", "+ needs numbers", false},
		{"division by zero", `on inbox { let x = 1 / 0 }`, "value", "division by zero", false},
		{"missing const field", `on inbox { let x = limits.alrt }`, "field", "no field \"alrt\"", false},
		{"interpolate list", `let xs = [1]
let t = "${xs}"`, "interpolate", "cannot insert", false},
		{"for over number", `on inbox { for x in 5 { } }`, "for", "needs a list", false},
		{"record duplicate", `let r = { a: 1, a: 2 }`, "duplicate-field", "appears twice", false},
		{"projection duplicate", `let r = limits.{alert, alert}`, "duplicate-field", "appears twice", false},
		{"index out of range", `let xs = [1]
let y = xs[3]`, "value", "out of range", false},
		{"const cycle", `let a = b
let b = a`, "const-cycle", "a → b → a", false},

		// question declarations
		{"noul confidence", `noul q "x" confidence > 0.5`, "threshold", "noul has no confidence", false},
		{"choice without confidence", `choice q "x" > 0.5 { options: ["a"] }`, "threshold", "on its confidence", false},
		{"threshold range", `noul q "x" > 1.5`, "threshold", "from 0 to 1", false},
		{"threshold const", `noul q "x" > limits.alert`, "", "", false},
		{"threshold const text", `noul q "x" > limits.name`, "threshold", "from 0 to 1", false},
		{"threshold live", `let t = db("t")
noul q "x" > t`, "threshold", "reads data", false},
		{"threshold undefined", `noul q "x" > nope`, "undefined", "undefined: nope", false},
		{"levels in noul", `noul q "x" { levels { 
- a
- b
} }`, "criteria", "levels is only for a score", false},
		{"yes in choice", `choice q "x" { yes: "a"
options: ["a"] }`, "criteria", "yes is only for a noul", false},
		{"choice without options", `choice q "x"`, "criteria", "needs options", false},
		{"score without levels", `score q "x" { focus: "y" }`, "criteria", "needs levels", false},
		{"question twice", `noul q "x" { question: "y" }`, "question-twice", "leading text and a question field", false},
		{"field twice", `noul q "x" { focus: "a"
focus: "b" }`, "duplicate-field", "appears twice", false},
		{"option twice", `choice q "x" { options {
a
a
} }`, "option-duplicate", "\"a\" appears twice", false},
		{"one level", `score q "x" { levels {
- a
} }`, "levels-count", "2 to 10 levels, found 1", false},
		{"levels const", `let ls = ["a"]
score q "x" { levels: ls }`, "levels", "2 to 10 levels, found 1", false},
		{"options const", `let os = ["a", 1]
choice q "x" { options: os }`, "options", "element 1", false},
		{"options from const", `let ps = [{ id: "a" }, { name: "b" }]
choice q "x" { options: ps by id }`, "options", "no field \"id\"", false},
		{"param twice", `noul q(a, a) "x"`, "redeclared", "already declared", false},
		{"inline threshold", `on inbox { let a = ask { x: noul "y" confidence > 0.5 } }`, "threshold", "no confidence", false},

		// case
		{"case missing option", `on inbox { case (route()) {
"support" => return
"billing" => return
} }`, "case-missing", "\"other\"", false},
		{"case unknown option", `on inbox { case (route().value) {
"suport" => return
else => return
} }`, "pattern", "not an option of route", false},
		{"case unsure needs branch", `on inbox { case (route7()) {
"a" => return
"b" => return
} }`, "case-unsure", "unsure or an else", false},
		{"case unsure without threshold", `on inbox { case (route()) {
unsure => return
else => return
} }`, "unsure", "no confidence threshold", false},
		{"case unsure on value", `on inbox { let r = route7()
case (r.value) {
unsure => return
else => return
} }`, "unsure", "match the answer itself", false},
		{"case from needs else", `on inbox { case (proj()) {
"none" => return
unsure => return
} }`, "case-else", "needs an else", false},
		{"case duplicate", `on inbox { case (1) {
1 => return
1 => return
else => return
} }`, "pattern-duplicate", "twice", false},
		{"case noul", `on inbox { case (spam()) {
true => return
} }`, "case-subject", "noul answer", false},
		{"case ask", `on inbox { case (ask { spam }) {
else => return
} }`, "case-subject", "record of answers", false},

		// state paths
		{"state path default", `noul q "Does ` + "`mesage`" + ` matter?"
on inbox { if (q()) { } }`, "state-path", "state path `mesage`", true},
		{"state path record", `noul q "Does ` + "`post`" + ` matter?"
on inbox as m { if (q({ message: m })) { } }`, "state-path", "the state has message", true},
		{"state path ask", `noul q "Does ` + "`post`" + ` matter?"
on inbox as m { let a = ask { post: m } { q } }`, "", "", true},
		{"state path inline", `on inbox as m { if (noul({ post: m }, "Is ` + "`psot`" + ` ok?")) { } }`, "state-path", "did you mean post", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, diags := checkSource(t, head+tt.src+"\non inbox { }\n")
			var got []*syntax.Error
			for _, d := range diags {
				if d.Code == "input-unhandled" && tt.code != "input-unhandled" {
					continue
				}
				got = append(got, d)
			}
			if tt.code == "" {
				if len(got) > 0 {
					t.Fatalf("want no diagnostics, got:\n%s", show(got))
				}
				return
			}
			for _, d := range got {
				if d.Code == tt.code && strings.Contains(d.Msg+" "+d.Hint, tt.msg) && d.Warn == tt.warn {
					return
				}
			}
			t.Fatalf("want %s %q (warning %v), got:\n%s", tt.code, tt.msg, tt.warn, show(got))
		})
	}
}

func TestInfo(t *testing.T) {
	info, diags := checkSource(t, head+`
let base = 0.5
let t = { cut: base + 0.25 }
let rules = db("rules")
noul strict "Is it ok?" >= t.cut
noul ruled "Does it break ${rules}?"

on inbox as m {
    let a = 1
    if (true) { let b = 2 }
    for x in [1, 2] { }
    if (spam()) { }
    let r = about(m, "billing")
    case (route()) {
        "support", "billing" => return
        else => return
    }
}
`)
	for _, d := range diags {
		if !d.Warn {
			t.Fatalf("unexpected:\n%s", show(diags))
		}
	}
	q := func(name string) *Question { return info.Names[name].Question }
	k := func(name string) *Const { return info.Names[name].Const }

	if got := k("t"); !got.OK || got.Live {
		t.Errorf("t: %+v", got)
	}
	if !k("rules").Live || k("rules").OK {
		t.Errorf("rules should be live")
	}
	if s := q("strict"); s.Threshold != 0.75 || !s.Inclusive || s.Dynamic {
		t.Errorf("strict: %+v", s)
	}
	if s := q("spam"); s.Threshold != 0.5 || s.Inclusive || s.HasThreshold {
		t.Errorf("spam: %+v", s)
	}
	if !q("ruled").Dynamic || !q("about").Dynamic || q("route").Dynamic || !q("proj").Dynamic {
		t.Errorf("dynamic: ruled %v about %v route %v proj %v",
			q("ruled").Dynamic, q("about").Dynamic, q("route").Dynamic, q("proj").Dynamic)
	}
	if r := q("route"); strings.Join(r.Options, ",") != "support,billing,other" || !r.OptionsKnown {
		t.Errorf("route options %v %v", r.Options, r.OptionsKnown)
	}
	if p := q("proj"); strings.Join(p.Options, ",") != "none" || p.OptionsKnown {
		t.Errorf("proj options %v %v", p.Options, p.OptionsKnown)
	}
	if r := q("route7"); !r.Confidence || r.Threshold != 0.7 || !r.OptionsKnown {
		t.Errorf("route7: %+v", r)
	}

	var h *Handler
	for _, x := range info.Handlers {
		if x.Decl.As != nil && x.Decl.As.Name == "m" {
			h = x
		}
	}
	if h == nil || h.Event.Slot != 0 || h.Body.Slot != 1 || h.FrameSize != 6 {
		t.Fatalf("handler: %+v", h)
	}
	var calls []string
	for e, c := range info.Calls {
		if c.Kind == CallQuestion {
			calls = append(calls, fmtCall(e, c))
		}
	}
	got := strings.Join(sorted(calls), " ")
	if got != "about:state route:default spam:default" {
		t.Errorf("calls: %s", got)
	}
	if len(info.Cases) != 1 {
		t.Fatalf("cases: %d", len(info.Cases))
	}
	for _, c := range info.Cases {
		if c.Question != q("route") || !c.OverAnswer {
			t.Errorf("case: %+v", c)
		}
	}
	if strings.Join(info.Data, ",") != "db" || strings.Join(info.Inputs, ",") != "inbox" {
		t.Errorf("ports: %v %v", info.Data, info.Inputs)
	}
}

func fmtCall(e *syntax.Call, c *Call) string {
	s := e.Fun.(*syntax.Ident).Name + ":"
	if c.DefaultState {
		return s + "default"
	}
	return s + "state"
}

func sorted(xs []string) []string {
	for i := range xs {
		for j := i + 1; j < len(xs); j++ {
			if xs[j] < xs[i] {
				xs[i], xs[j] = xs[j], xs[i]
			}
		}
	}
	return xs
}

func TestShadowing(t *testing.T) {
	// A parameter or variable may share a top-level name (projects.jeva
	// has a question task(project) next to a question project).
	_, diags := checkSource(t, head+`
noul q(spam) "Is it ${spam}?"
fn g(route) { return route }
on inbox {
    let about = 1
    if (true) { let about = 2 }
    let x = g(about)
}
`)
	if len(diags) > 0 {
		t.Fatalf("unexpected:\n%s", show(diags))
	}
}

func TestReassignedNotTracked(t *testing.T) {
	// r is reassigned, so the checker must not assume it is still the
	// answer to route.
	_, diags := checkSource(t, head+`
on inbox {
    let r = route()
    r = { value: "x" }
    emit out(r)
}
`)
	if len(diags) > 0 {
		t.Fatalf("unexpected:\n%s", show(diags))
	}
}

func TestTooMany(t *testing.T) {
	src := head + "on inbox {\n" + strings.Repeat("emit out(nope)\n", 150) + "}\n"
	_, diags := checkSource(t, src)
	if len(diags) != maxErrors {
		t.Fatalf("got %d diagnostics", len(diags))
	}
}

func FuzzCheck(f *testing.F) {
	files, _ := filepath.Glob("../syntax/testdata/*.jeva")
	for _, file := range files {
		b, _ := os.ReadFile(file)
		f.Add(string(b))
	}
	f.Add(head)
	f.Fuzz(func(t *testing.T, src string) {
		fsys := fstest.MapFS{"main.jeva": {Data: []byte(src)}}
		prog, errs := syntax.Parse(fsys, "main.jeva")
		if len(errs) > 0 {
			return
		}
		Check(prog)
	})
}
