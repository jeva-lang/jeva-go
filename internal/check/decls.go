package check

import (
	"strings"

	"github.com/jeva-lang/jeva-go/internal/syntax"
	"github.com/jeva-lang/jeva-go/internal/value"
)

// ctxKind is the kind of code being checked; it decides what is allowed.
type ctxKind int

const (
	ctxConst ctxKind = iota + 1
	ctxQuestion
	ctxFunc
	ctxHandler
)

// ctx is the state of checking one constant, question, function or handler.
type ctx struct {
	kind  ctxKind
	scope *scope
	slots int // the next free slot

	reassigned map[string]bool    // names assigned anywhere in the body
	shapes     map[*Symbol]*shape // what is known about variables that are never reassigned

	fn *Func // the function being checked

	readsData bool // a data source or a live constant was read
}

func (x *ctx) code() bool { return x.kind == ctxFunc || x.kind == ctxHandler }

func (x *ctx) what() string {
	switch x.kind {
	case ctxConst:
		return "a constant"
	case ctxQuestion:
		return "a question definition"
	case ctxFunc:
		return "a function"
	}
	return "a handler"
}

type scope struct {
	parent *scope
	names  map[string]*Symbol
}

func (s *scope) child() *scope { return &scope{parent: s, names: map[string]*Symbol{}} }

func newCtx(kind ctxKind) *ctx {
	return &ctx{kind: kind, scope: &scope{names: map[string]*Symbol{}}, shapes: map[*Symbol]*shape{}}
}

var builtinSyms = map[string]*Symbol{}

func init() {
	for name, b := range value.Builtins {
		builtinSyms[name] = &Symbol{Kind: SymBuiltin, Name: name, Builtin: b}
	}
}

// lookup resolves a name: variables, then top-level names, then built-ins.
func (c *checker) lookup(x *ctx, name string) *Symbol {
	for s := x.scope; s != nil; s = s.parent {
		if sym := s.names[name]; sym != nil {
			return sym
		}
	}
	if sym := c.info.Names[name]; sym != nil {
		return sym
	}
	return builtinSyms[name]
}

// visible lists the names visible in x, for suggestions.
func (c *checker) visible(x *ctx, keep func(*Symbol) bool) []string {
	var names []string
	add := func(s *Symbol) {
		if keep == nil || keep(s) {
			names = append(names, s.Name)
		}
	}
	if x != nil {
		for s := x.scope; s != nil; s = s.parent {
			for _, sym := range s.names {
				add(sym)
			}
		}
	}
	for _, sym := range c.info.Names {
		add(sym)
	}
	for _, sym := range builtinSyms {
		add(sym)
	}
	return names
}

// declare adds a variable to the innermost scope.
func (c *checker) declare(x *ctx, id *syntax.Ident, kind SymKind, assignable bool) *Symbol {
	sym := &Symbol{Kind: kind, Name: id.Name, Pos: id.Pos, Slot: x.slots, Assignable: assignable}
	x.slots++
	if prev := x.scope.names[id.Name]; prev != nil {
		c.errorf(id, "redeclared", "choose another name, or assign without let: "+id.Name+" = …",
			"%s is already declared in this block, at %s", id.Name, prev.Pos)
	} else if id.Name == "event" && x.kind == ctxHandler {
		c.errorf(id, "redeclared", "choose another name", "event is the message being handled; it cannot be redeclared")
	}
	x.scope.names[id.Name] = sym
	c.info.Uses[id] = sym
	return sym
}

// ---------- The program ----------

func (c *checker) program(prog *syntax.Program) {
	var (
		consts    []*Const
		questions []*Question
		funcs     []*Func
		handlers  []*syntax.HandlerDecl
	)
	for _, d := range prog.Decls {
		switch d := d.(type) {
		case *syntax.PortDecl:
			kind := map[syntax.PortKind]SymKind{
				syntax.PortInput: SymInput, syntax.PortOutput: SymOutput,
				syntax.PortService: SymService, syntax.PortData: SymData,
			}[d.Kind]
			for _, id := range d.Names {
				if c.declareTop(id, &Symbol{Kind: kind}) {
					list := map[syntax.PortKind]*[]string{
						syntax.PortInput: &c.info.Inputs, syntax.PortOutput: &c.info.Outputs,
						syntax.PortService: &c.info.Services, syntax.PortData: &c.info.Data,
					}[d.Kind]
					*list = append(*list, id.Name)
				}
			}
		case *syntax.QuestionDecl:
			q := &Question{Decl: d, Name: d.Name.Name, Kind: d.Kind}
			c.info.Questions[d] = q
			questions = append(questions, q)
			c.declareTop(d.Name, &Symbol{Kind: SymQuestion, Question: q})
		case *syntax.FuncDecl:
			f := &Func{Decl: d, Name: d.Name.Name}
			c.info.Funcs[d] = f
			funcs = append(funcs, f)
			c.declareTop(d.Name, &Symbol{Kind: SymFunc, Func: f})
		case *syntax.ConstDecl:
			k := &Const{Decl: d, Name: d.Name.Name}
			c.info.Consts[d] = k
			consts = append(consts, k)
			c.declareTop(d.Name, &Symbol{Kind: SymConst, Const: k})
		case *syntax.HandlerDecl:
			handlers = append(handlers, d)
		}
	}

	for _, k := range consts {
		c.constant(k)
	}
	for _, q := range questions {
		c.question(q)
	}
	for _, f := range funcs {
		c.function(f)
	}
	handled := map[string]bool{}
	for _, h := range handlers {
		c.handler(h, handled)
	}
	c.recursion(funcs)

	for _, d := range prog.Decls {
		if p, ok := d.(*syntax.PortDecl); ok && p.Kind == syntax.PortInput {
			for _, id := range p.Names {
				if !handled[id.Name] && c.info.Uses[id] != nil {
					c.warnf(id, "input-unhandled", "add a handler: on "+id.Name+" { … }",
						"input %s has no handler", id.Name)
				}
			}
		}
	}
}

// declareTop declares a top-level name. It reports whether the name is new.
func (c *checker) declareTop(id *syntax.Ident, sym *Symbol) bool {
	sym.Name, sym.Pos = id.Name, id.Pos
	if prev := c.info.Names[id.Name]; prev != nil {
		c.errorf(id, "redeclared", "", "%s is already declared at %s, as %s", id.Name, prev.Pos, prev.Kind)
		return false
	}
	if b := value.Builtins[id.Name]; b != nil {
		c.errorf(id, "redeclared", "choose another name", "%s is the name of a built-in function: %s", id.Name, b.Usage)
		return false
	}
	if id.Name == "event" {
		c.errorf(id, "redeclared", "choose another name", "event is the name of the message in a handler")
		return false
	}
	c.info.Names[id.Name] = sym
	c.info.Uses[id] = sym
	return true
}

// ---------- Functions and handlers ----------

func (c *checker) function(f *Func) {
	x := newCtx(ctxFunc)
	x.fn = f
	for _, p := range f.Decl.Params {
		f.Params = append(f.Params, c.declare(x, p, SymLocal, false))
	}
	x.reassigned = assignedNames(f.Decl.Body)
	c.block(x, f.Decl.Body)
	f.FrameSize = x.slots
}

func (c *checker) handler(d *syntax.HandlerDecl, handled map[string]bool) {
	h := &Handler{Decl: d}
	c.info.Handlers[d] = h
	seen := map[string]bool{}
	for _, id := range d.Inputs {
		sym := c.info.Names[id.Name]
		switch {
		case sym == nil:
			c.errorf(id, "undefined", didYouMean(closest(id.Name, c.info.Inputs)),
				"undefined input %s; declare it: input %s", id.Name, id.Name)
			continue
		case sym.Kind != SymInput:
			c.errorf(id, "not-input", "", "%s is %s, not an input", id.Name, sym.Kind)
			continue
		case seen[id.Name]:
			c.errorf(id, "duplicate", "", "input %s is listed twice", id.Name)
		}
		seen[id.Name] = true
		handled[id.Name] = true
		c.info.Uses[id] = sym
	}

	x := newCtx(ctxHandler)
	h.Event = &Symbol{Kind: SymLocal, Name: "event", Pos: d.Pos, Slot: 0}
	x.slots = 1
	x.scope.names["event"] = h.Event
	x.shapes[h.Event] = &shape{kind: value.RecordKind}
	if len(d.Inputs) == 1 {
		alias := &Symbol{Kind: SymLocal, Name: d.Inputs[0].Name, Pos: d.Inputs[0].Pos, Slot: 0}
		x.scope.names[alias.Name] = alias
		x.shapes[alias] = x.shapes[h.Event]
	}
	if d.As != nil {
		x.scope = x.scope.child()
		h.Body = c.declare(x, d.As, SymLocal, false)
	}
	x.reassigned = assignedNames(d.Body)
	c.block(x, d.Body)
	h.FrameSize = x.slots
}

// assignedNames collects the names assigned anywhere in a body. Variables
// with these names are not tracked, because their value may change.
func assignedNames(b *syntax.Block) map[string]bool {
	names := map[string]bool{}
	var walk func(s syntax.Stmt)
	walk = func(s syntax.Stmt) {
		switch s := s.(type) {
		case *syntax.Block:
			for _, t := range s.Stmts {
				walk(t)
			}
		case *syntax.AssignStmt:
			names[s.Name.Name] = true
		case *syntax.IfStmt:
			walk(s.Then)
			if s.Else != nil {
				walk(s.Else)
			}
		case *syntax.ForStmt:
			walk(s.Body)
		case *syntax.CaseStmt:
			for _, br := range s.Branches {
				walk(br.Body)
			}
			if s.Else != nil {
				walk(s.Else.Body)
			}
		}
	}
	walk(b)
	return names
}

// recursion reports cycles of function calls (spec §13.8).
func (c *checker) recursion(funcs []*Func) {
	const (
		white = iota
		grey
		black
	)
	color := map[*Func]int{}
	var stack []*Func
	var visit func(f *Func)
	visit = func(f *Func) {
		color[f] = grey
		stack = append(stack, f)
		for _, call := range f.calls {
			switch color[call.to] {
			case grey:
				var chain []string
				for i := len(stack) - 1; i >= 0; i-- {
					chain = append([]string{stack[i].Name}, chain...)
					if stack[i] == call.to {
						break
					}
				}
				chain = append(chain, call.to.Name)
				c.add(&syntax.Error{Pos: call.pos, Code: "recursion",
					Msg:  "recursion is not allowed: " + strings.Join(chain, " → "),
					Hint: "Jeva code is bounded (§13.8); use for over a list instead"})
			case white:
				visit(call.to)
			}
		}
		stack = stack[:len(stack)-1]
		color[f] = black
	}
	for _, f := range funcs {
		if color[f] == white {
			visit(f)
		}
	}
}
