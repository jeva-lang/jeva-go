// Package check applies the static rules of the Jeva language to a parsed
// program (spec §3.2, phase 3): names, arguments, questions and their
// thresholds, options and levels, `case` exhaustiveness, state paths, the
// misuse of answers, recursion, and the other rules the spec makes compile
// errors. It also evaluates the constants that do not read data (phase 4).
//
// The result is an Info that the compiler uses: what every name refers to,
// what every call is, the slot of every variable, and the constant values.
package check

import (
	"fmt"
	"sort"
	"strings"

	"github.com/jeva-lang/jeva-go/internal/syntax"
	"github.com/jeva-lang/jeva-go/internal/value"
)

// maxErrors stops checking after this many diagnostics.
const maxErrors = 100

// SymKind is what a name refers to.
type SymKind int

const (
	SymInput SymKind = iota + 1
	SymOutput
	SymService
	SymData
	SymQuestion
	SymFunc
	SymConst
	SymBuiltin
	SymLocal // a variable in a function or handler: let, for, a parameter, event, the as name
	SymParam // a parameter of a question
)

var symKindNames = [...]string{"", "an input", "an output", "a service", "a data source",
	"a question", "a function", "a constant", "a built-in function", "a variable", "a parameter"}

func (k SymKind) String() string { return symKindNames[k] }

// Symbol is a declared name.
type Symbol struct {
	Kind       SymKind
	Name       string
	Pos        syntax.Pos // where it is declared; invalid for built-ins
	Slot       int        // SymLocal, SymParam: the index in the frame
	Assignable bool       // SymLocal declared with let

	Const    *Const
	Question *Question
	Func     *Func
	Builtin  *value.Builtin
}

// Const is a top-level constant (spec §8.7).
type Const struct {
	Decl  *syntax.ConstDecl
	Name  string
	Live  bool        // reads data: evaluated in each run, not at compile time
	Value value.Value // the value, when not Live and evaluated without error
	OK    bool        // Value is set

	state int // 0 new, 1 checking, 2 done
}

// Question is a declared question, or an inline question in an ask or an
// inline ask.
type Question struct {
	Decl      *syntax.QuestionDecl // nil when inline
	Name      string               // the declared name or the ask label; "" for an inline ask
	Kind      syntax.QuestionKind
	Params    []*Symbol
	FrameSize int // slots needed to evaluate the definition

	HasThreshold bool
	Confidence   bool    // a confidence threshold (choice, score)
	Inclusive    bool    // >= rather than >
	Threshold    float64 // the threshold value; 0.5 exclusive for a noul without one

	// Dynamic questions are evaluated each time they are asked: they have
	// parameters or read data (spec §9.5).
	Dynamic bool

	// Options of a choice, as far as known at compile time. OptionsKnown
	// means the list is complete.
	Options      []string
	OptionsKnown bool

	paths []string // state paths in the definition: first segments, unique
}

// Func is a declared function.
type Func struct {
	Decl      *syntax.FuncDecl
	Name      string
	Params    []*Symbol
	FrameSize int

	calls []funcCall
}

type funcCall struct {
	to  *Func
	pos syntax.Pos
}

// Handler is a handler.
type Handler struct {
	Decl      *syntax.HandlerDecl
	FrameSize int
	Event     *Symbol // slot of the event record
	Body      *Symbol // slot of the body, when the handler has `as`; else nil
}

// CallKind is what a call expression calls.
type CallKind int

const (
	CallFunc CallKind = iota + 1
	CallQuestion
	CallData
	CallBuiltin
)

// Call describes a call expression.
type Call struct {
	Kind     CallKind
	Func     *Func
	Question *Question
	Builtin  *value.Builtin
	Data     string
	// DefaultState: a question called without a state, about the message
	// being handled (spec §10).
	DefaultState bool
}

// Case describes a case statement.
type Case struct {
	// Question is set when the subject is a choice answer or its .value.
	Question *Question
	// OverAnswer: the subject is the answer itself, so unsure applies.
	OverAnswer bool
}

// Info is everything the checker learned about a program.
type Info struct {
	Program *syntax.Program
	Names   map[string]*Symbol // top-level names

	Uses      map[*syntax.Ident]*Symbol // every name, where declared and where used
	Calls     map[*syntax.Call]*Call
	Refs      map[*syntax.QuestionRef]*Question
	Inline    map[syntax.Node]*Question // *InlineQuestion and *InlineAsk
	Cases     map[*syntax.CaseStmt]*Case
	Consts    map[*syntax.ConstDecl]*Const
	Questions map[*syntax.QuestionDecl]*Question
	Funcs     map[*syntax.FuncDecl]*Func
	Handlers  map[*syntax.HandlerDecl]*Handler

	// Declared ports, in declaration order.
	Inputs, Outputs, Services, Data []string
}

// Check checks a parsed program. It returns every diagnostic, errors and
// warnings, in source order within each file. The program can run only if
// none of them is an error.
func Check(prog *syntax.Program) (info *Info, diags []*syntax.Error) {
	c := &checker{info: &Info{
		Program:   prog,
		Names:     map[string]*Symbol{},
		Uses:      map[*syntax.Ident]*Symbol{},
		Calls:     map[*syntax.Call]*Call{},
		Refs:      map[*syntax.QuestionRef]*Question{},
		Inline:    map[syntax.Node]*Question{},
		Cases:     map[*syntax.CaseStmt]*Case{},
		Consts:    map[*syntax.ConstDecl]*Const{},
		Questions: map[*syntax.QuestionDecl]*Question{},
		Funcs:     map[*syntax.FuncDecl]*Func{},
		Handlers:  map[*syntax.HandlerDecl]*Handler{},
	}}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(tooMany); !ok {
				panic(r)
			}
		}
		info, diags = c.info, c.diags
	}()
	c.program(prog)
	return c.info, c.diags
}

type tooMany struct{}

type checker struct {
	info   *Info
	diags  []*syntax.Error
	errors int

	constStack []*Const // constants being checked, for cycle messages
}

func (c *checker) add(d *syntax.Error) {
	c.diags = append(c.diags, d)
	if !d.Warn {
		c.errors++
	}
	if len(c.diags) >= maxErrors {
		panic(tooMany{})
	}
}

func (c *checker) errorf(n syntax.Node, code, hint, format string, args ...any) {
	c.add(&syntax.Error{Pos: n.Position(), Code: code, Msg: fmt.Sprintf(format, args...), Hint: hint})
}

func (c *checker) warnf(n syntax.Node, code, hint, format string, args ...any) {
	c.add(&syntax.Error{Pos: n.Position(), Code: code, Msg: fmt.Sprintf(format, args...), Hint: hint, Warn: true})
}

// ---------- Names ----------

// closest returns the candidate nearest to name, or "" when none is close.
func closest(name string, candidates []string) string {
	best, bestD := "", len(name)/3+1
	if bestD > 3 {
		bestD = 3
	}
	sorted := append([]string(nil), candidates...)
	sort.Strings(sorted)
	for _, s := range sorted {
		if s == name {
			continue
		}
		if d := distance(strings.ToLower(name), strings.ToLower(s)); d < bestD || d == 0 {
			best, bestD = s, d
		}
	}
	return best
}

// distance is the Levenshtein distance, counting a swap of two neighbors as
// one edit.
func distance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	d := make([][]int, len(ra)+1)
	for i := range d {
		d[i] = make([]int, len(rb)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(ra)][len(rb)]
}

func didYouMean(s string) string {
	if s == "" {
		return ""
	}
	return "did you mean " + s + "?"
}

// exprString renders a simple expression (a name or a path) for messages,
// or "" for anything else.
func exprString(e syntax.Expr) string {
	switch x := e.(type) {
	case *syntax.Ident:
		return x.Name
	case *syntax.Member:
		if s := exprString(x.X); s != "" {
			return s + "." + x.Name.Name
		}
	case *syntax.Call:
		if s := exprString(x.Fun); s != "" {
			if len(x.Args) == 0 {
				return s + "()"
			}
			return s + "(…)"
		}
	}
	return ""
}

func quoteList(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = fmt.Sprintf("%q", n)
	}
	return strings.Join(q, ", ")
}
