package check

import (
	"fmt"
	"strings"

	"github.com/jeva-lang/jeva-go/internal/syntax"
	"github.com/jeva-lang/jeva-go/internal/value"
)

// shape is what the checker knows about the value of an expression. A nil
// shape means nothing is known.
type shape struct {
	kind  value.Kind  // the kind of a data value; Invalid when unknown
	known bool        // val is the value, computed at compile time
	val   value.Value //

	answer  *Question // an answer to this question
	ask     *askShape // the record of answers of an ask
	valueOf *Question // the .value of an answer to this choice
}

type askShape struct {
	names []string
	qs    []*Question // nil where the entry was invalid
}

func knownShape(v value.Value) *shape { return &shape{kind: value.KindOf(v), known: true, val: v} }
func kindShape(k value.Kind) *shape   { return &shape{kind: k} }

func (s *shape) isKnown() bool { return s != nil && s.known }
func (s *shape) notData() bool { return s != nil && (s.answer != nil || s.ask != nil) }

func (s *shape) describe() string {
	switch {
	case s == nil:
		return "the value"
	case s.answer != nil:
		return "a " + s.answer.Kind.String() + " answer"
	case s.ask != nil:
		return "the record of answers from ask"
	case s.known:
		return value.Describe(s.val)
	case s.kind != value.Invalid:
		return "a " + s.kind.String()
	}
	return "the value"
}

// answerHint suggests the field to use instead of an answer.
func answerHint(e syntax.Expr, s *shape) string {
	name := exprString(e)
	if strings.HasSuffix(name, ")") {
		name = "" // a request: suggest its fields, not a second request
	}
	switch {
	case s.ask != nil:
		if len(s.ask.names) > 0 && name != "" {
			return fmt.Sprintf("select one answer and its field, as in %s.%s", name, s.ask.names[0])
		}
		return "select one answer and its field"
	case name == "" && s.answer.Kind == syntax.Noul:
		return "use the answer's probability, .p"
	case name == "" && s.answer.Kind == syntax.Choice:
		return "use the answer's .value or .confidence"
	case name == "":
		return "use the answer's .value"
	case s.answer.Kind == syntax.Noul:
		return fmt.Sprintf("use %s.p", name)
	case s.answer.Kind == syntax.Choice:
		return fmt.Sprintf("use %s.value or %s.confidence", name, name)
	}
	return fmt.Sprintf("use %s.value", name)
}

// dataValue reports an answer used where a data value is needed (spec §7.1).
func (c *checker) dataValue(e syntax.Expr, s *shape, use string) {
	if s.notData() {
		c.errorf(e, "answer-value", answerHint(e, s), "%s is not a data value; it cannot be %s", s.describe(), use)
	}
}

func (c *checker) exprs(x *ctx, es []syntax.Expr, use string) []*shape {
	out := make([]*shape, len(es))
	for i, e := range es {
		out[i] = c.expr(x, e)
		if use != "" {
			c.dataValue(e, out[i], use)
		}
	}
	return out
}

func (c *checker) expr(x *ctx, e syntax.Expr) *shape {
	switch e := e.(type) {
	case *syntax.Ident:
		return c.ident(x, e)
	case *syntax.Number:
		return knownShape(e.Value)
	case *syntax.Bool:
		return knownShape(e.Value)
	case *syntax.Null:
		return knownShape(nil)
	case *syntax.TextLit:
		return c.text(x, e)
	case *syntax.RecordLit:
		return c.record(x, e)
	case *syntax.ListLit:
		shapes := c.exprs(x, e.Elems, "put in a list")
		list := make([]value.Value, len(shapes))
		for i, s := range shapes {
			if !s.isKnown() {
				return kindShape(value.List)
			}
			list[i] = s.val
		}
		return knownShape(list)
	case *syntax.Unary:
		s := c.expr(x, e.X)
		if e.Op == syntax.NOT {
			c.cond(e.X, s)
			if b, ok := s.boolValue(); ok {
				return knownShape(!b)
			}
			return kindShape(value.Bool)
		}
		if c.number(e.X, s, "-") && s.isKnown() {
			if v, err := value.Negate(s.val); err == nil {
				return knownShape(v)
			}
		}
		return kindShape(value.Number)
	case *syntax.Binary:
		return c.binary(x, e)
	case *syntax.Member:
		return c.member(x, e)
	case *syntax.Project:
		return c.project(x, e)
	case *syntax.Index:
		return c.index(x, e)
	case *syntax.Call:
		return c.call(x, e)
	case *syntax.ServiceCall:
		c.serviceCall(x, e)
		return nil
	case *syntax.AskExpr:
		return c.ask(x, e)
	case *syntax.InlineAsk:
		return c.inlineAsk(x, e)
	case *syntax.IfExpr:
		c.cond(e.Cond, c.expr(x, e.Cond))
		a, b := c.expr(x, e.Then), c.expr(x, e.Else)
		if a != nil && b != nil && a.answer == nil && b.answer == nil && a.ask == nil && b.ask == nil && a.kind == b.kind {
			return kindShape(a.kind)
		}
		return nil
	case *syntax.OptionBlock:
		_, _, s := c.optionBlock(x, e)
		return s
	case *syntax.LevelBlock:
		_, s := c.levelBlock(x, e)
		return s
	}
	return nil
}

// answerName names an answer expression in a hint, or "" when it is a request.
func answerName(e syntax.Expr) string {
	name := exprString(e)
	if name == "" || strings.HasSuffix(name, ")") {
		return ""
	}
	return name
}

func (s *shape) boolValue() (bool, bool) {
	if s.isKnown() {
		b, ok := s.val.(bool)
		return b, ok
	}
	return false, false
}

// ---------- Names ----------

func (c *checker) ident(x *ctx, id *syntax.Ident) *shape {
	sym := c.lookup(x, id.Name)
	if sym == nil {
		c.undefined(x, id)
		return nil
	}
	c.info.Uses[id] = sym
	switch sym.Kind {
	case SymLocal, SymParam:
		if x.reassigned[id.Name] {
			return nil
		}
		return x.shapes[sym]
	case SymConst:
		return c.constRef(x, id, sym.Const)
	case SymInput:
		c.errorf(id, "not-value", "in a handler for this input alone, "+id.Name+" is the message's record; elsewhere use event",
			"input %s is not a value here", id.Name)
	case SymQuestion:
		c.errorf(id, "not-value", "ask it: "+id.Name+"(…)", "%s is a question, not a value", id.Name)
	case SymFunc:
		c.errorf(id, "not-value", "call it: "+id.Name+"(…)", "%s is a function, not a value", id.Name)
	case SymData:
		c.errorf(id, "not-value", fmt.Sprintf("read it: %s(\"…\")", id.Name), "%s is a data source, not a value", id.Name)
	case SymService:
		c.errorf(id, "not-value", "call "+id.Name+"(value)", "%s is a service, not a value", id.Name)
	case SymOutput:
		c.errorf(id, "not-value", "emit "+id.Name+"(value)", "%s is an output, not a value", id.Name)
	case SymBuiltin:
		c.errorf(id, "not-value", sym.Builtin.Usage, "%s is a built-in function, not a value", id.Name)
	}
	return nil
}

func (c *checker) undefined(x *ctx, id *syntax.Ident) {
	hint := didYouMean(closest(id.Name, c.visible(x, nil)))
	switch {
	case id.Name == "event" && x.kind != ctxHandler:
		c.errorf(id, "undefined", "", "event exists only in a handler")
		return
	case id.Name == "message" && x.kind == ctxHandler && hint == "":
		hint = "name the message's body: on <input> as message { … }"
	}
	c.errorf(id, "undefined", hint, "undefined: %s", id.Name)
}

// constRef is a use of a constant: its value if known.
func (c *checker) constRef(x *ctx, id *syntax.Ident, k *Const) *shape {
	switch k.state {
	case 0:
		c.constant(k)
	case 1:
		chain := ""
		for i := len(c.constStack) - 1; i >= 0; i-- {
			chain = c.constStack[i].Name + " → " + chain
			if c.constStack[i] == k {
				break
			}
		}
		c.errorf(id, "const-cycle", "", "constants refer to each other in a cycle: %s%s", chain, k.Name)
		return nil
	}
	if k.Live {
		x.readsData = true
		return nil
	}
	if k.OK {
		return knownShape(k.Value)
	}
	return nil
}

// constant checks a top-level constant and evaluates it unless it reads data.
func (c *checker) constant(k *Const) {
	if k.state != 0 {
		return
	}
	k.state = 1
	c.constStack = append(c.constStack, k)
	x := newCtx(ctxConst)
	s := c.expr(x, k.Decl.Value)
	c.constStack = c.constStack[:len(c.constStack)-1]
	c.dataValue(k.Decl.Value, s, "a constant")
	k.Live = x.readsData
	if !k.Live && s.isKnown() {
		k.Value, k.OK = s.val, true
	}
	k.state = 2
}

// ---------- Text, records ----------

func (c *checker) text(x *ctx, t *syntax.TextLit) *shape {
	out, known := "", true
	for _, p := range t.Parts {
		if p.X == nil {
			out += p.Lit
			continue
		}
		s := c.expr(x, p.X)
		switch {
		case s.notData():
			c.errorf(p.X, "answer-value", answerHint(p.X, s), "%s cannot be inserted into text", s.describe())
			known = false
		case s.isKnown():
			v, err := value.Interpolate(s.val)
			if err != nil {
				c.errorf(p.X, "interpolate", "", "%s", err)
				known = false
			}
			out += v
		default:
			if s != nil && (s.kind == value.Null || s.kind == value.List || s.kind == value.RecordKind) {
				c.errorf(p.X, "interpolate", "", "cannot insert %s into text", s.describe())
			}
			known = false
		}
	}
	if known {
		return knownShape(out)
	}
	return kindShape(value.Text)
}

func (c *checker) record(x *ctx, e *syntax.RecordLit) *shape {
	r := value.NewRecord()
	known := true
	seen := map[string]bool{}
	for _, en := range e.Entries {
		if seen[en.Name.Name] {
			c.errorf(en.Name, "duplicate-field", "", "field %q appears twice in the record", en.Name.Name)
		}
		seen[en.Name.Name] = true
		s := c.expr(x, en.Value)
		c.dataValue(en.Value, s, "put in a record")
		if s.isKnown() {
			r.Set(en.Name.Name, s.val)
		} else {
			known = false
		}
	}
	if known {
		return knownShape(r)
	}
	return kindShape(value.RecordKind)
}

// ---------- Operators ----------

// cond checks a condition (spec §12.4).
func (c *checker) cond(e syntax.Expr, s *shape) {
	switch {
	case s == nil:
	case s.answer != nil:
		name := answerName(e)
		switch {
		case s.answer.Kind == syntax.Choice && name != "":
			c.errorf(e, "condition", fmt.Sprintf("compare %s.value or %s.confidence", name, name),
				"a choice answer is not a condition")
		case s.answer.Kind == syntax.Choice:
			c.errorf(e, "condition", "compare the answer's .value, or match it with case",
				"a choice answer is not a condition")
		case s.answer.Kind == syntax.Score:
			c.errorf(e, "condition", "compare it with a level, as in heat() >= 1.5",
				"a score answer is not a condition")
		}
	case s.ask != nil:
		c.errorf(e, "condition", answerHint(e, s), "the record of answers from ask is not a condition")
	case s.kind != value.Invalid && s.kind != value.Bool:
		c.errorf(e, "condition", "there is no truthiness in Jeva: compare explicitly, as in len(x) > 0",
			"a condition must be true, false or a noul answer, found %s", s.describe())
	}
}

// number checks an operand that must be a number. It reports whether the
// operand may be one.
func (c *checker) number(e syntax.Expr, s *shape, op string) bool {
	switch {
	case s == nil:
		return true
	case s.notData():
		c.errorf(e, "answer-value", answerHint(e, s), "%s cannot be used with %s", s.describe(), op)
		return false
	case s.known:
		if _, ok := value.ToNumber(s.val); !ok {
			hint := ""
			if op == "+" && s.kind == value.Text {
				hint = `+ never joins text; use interpolation: "${a}${b}"`
			}
			c.errorf(e, "not-number", hint, "%s needs numbers, found %s", op, s.describe())
			return false
		}
	case s.kind == value.Bool || s.kind == value.Null || s.kind == value.List || s.kind == value.RecordKind:
		c.errorf(e, "not-number", "", "%s needs numbers, found %s", op, s.describe())
		return false
	}
	return true
}

var opNames = map[syntax.Kind]string{
	syntax.PLUS: "+", syntax.MINUS: "-", syntax.STAR: "*", syntax.SLASH: "/", syntax.PERCENT: "%",
	syntax.EQ: "==", syntax.NE: "!=", syntax.LT: "<", syntax.LE: "<=", syntax.GT: ">", syntax.GE: ">=",
	syntax.AND: "&&", syntax.OR: "||",
}

var valueOps = map[syntax.Kind]value.Op{
	syntax.PLUS: value.Add, syntax.MINUS: value.Sub, syntax.STAR: value.Mul, syntax.SLASH: value.Div,
	syntax.PERCENT: value.Mod, syntax.LT: value.Less, syntax.LE: value.LessEq, syntax.GT: value.Greater,
	syntax.GE: value.GreaterEq,
}

func (c *checker) binary(x *ctx, e *syntax.Binary) *shape {
	l, r := c.expr(x, e.X), c.expr(x, e.Y)
	op := opNames[e.Op]
	switch e.Op {
	case syntax.AND, syntax.OR:
		c.cond(e.X, l)
		c.cond(e.Y, r)
		a, okA := l.boolValue()
		b, okB := r.boolValue()
		switch {
		case okA && e.Op == syntax.AND && !a, okA && e.Op == syntax.OR && a:
			return knownShape(a)
		case okA && okB:
			return knownShape(b)
		}
		return kindShape(value.Bool)

	case syntax.EQ, syntax.NE:
		for i, s := range []*shape{l, r} {
			if s.notData() {
				side := []syntax.Expr{e.X, e.Y}[i]
				c.errorf(side, "answer-compare", answerHint(side, s), "%s cannot be compared with %s", s.describe(), op)
			}
		}
		if l.isKnown() && r.isKnown() {
			return knownShape(value.Equal(l.val, r.val) == (e.Op == syntax.EQ))
		}
		return kindShape(value.Bool)

	case syntax.LT, syntax.LE, syntax.GT, syntax.GE:
		ok := true
		switch {
		case l.notData() && r.notData():
			c.errorf(e, "answer-compare", "compare their fields, as in a.value < b.value", "two answers cannot be compared")
			return kindShape(value.Bool)
		case l.notData():
			ok = c.orderAnswer(e.X, l, op) && c.number(e.Y, r, op)
		case r.notData():
			ok = c.number(e.X, l, op) && c.orderAnswer(e.Y, r, op)
		default:
			ok = c.number(e.X, l, op) && c.number(e.Y, r, op)
		}
		if ok && l.isKnown() && r.isKnown() {
			v, err := value.Binary(valueOps[e.Op], l.val, r.val)
			if err != nil {
				c.errorf(e, "value", "", "%s", err)
			} else {
				return knownShape(v)
			}
		}
		return kindShape(value.Bool)
	}

	// arithmetic
	ok := c.number(e.X, l, op)
	ok = c.number(e.Y, r, op) && ok
	if ok && l.isKnown() && r.isKnown() {
		v, err := value.Binary(valueOps[e.Op], l.val, r.val)
		if err != nil {
			c.errorf(e, "value", "", "%s", err)
		} else {
			return knownShape(v)
		}
	}
	return kindShape(value.Number)
}

// orderAnswer checks an answer compared with a number: allowed for noul
// and score answers (spec §11.1, §11.3).
func (c *checker) orderAnswer(e syntax.Expr, s *shape, op string) bool {
	if s.answer != nil && s.answer.Kind != syntax.Choice {
		return true
	}
	if s.answer != nil {
		hint := "compare the answer's .confidence"
		if name := answerName(e); name != "" {
			hint = fmt.Sprintf("compare %s.confidence", name)
		}
		c.errorf(e, "answer-compare", hint, "a choice answer cannot be compared with %s", op)
	} else {
		c.errorf(e, "answer-compare", answerHint(e, s), "%s cannot be compared with %s", s.describe(), op)
	}
	return false
}

// ---------- Member, projection, index ----------

var answerFields = map[syntax.QuestionKind]map[string]*shape{
	syntax.Noul:   {"p": kindShape(value.Number)},
	syntax.Choice: {"value": kindShape(value.Text), "confidence": kindShape(value.Number), "probabilities": kindShape(value.RecordKind), "sure": kindShape(value.Bool)},
	syntax.Score:  {"value": kindShape(value.Number), "confidence": kindShape(value.Number), "probabilities": kindShape(value.List), "sure": kindShape(value.Bool)},
}

var answerFieldList = map[syntax.QuestionKind]string{
	syntax.Noul:   "p",
	syntax.Choice: "value, confidence, probabilities and sure",
	syntax.Score:  "value, confidence, probabilities and sure",
}

func (c *checker) member(x *ctx, e *syntax.Member) *shape {
	s := c.expr(x, e.X)
	name := e.Name.Name
	switch {
	case s == nil:
		return nil
	case s.answer != nil:
		k := s.answer.Kind
		f, ok := answerFields[k][name]
		if !ok {
			var names []string
			for n := range answerFields[k] {
				names = append(names, n)
			}
			c.errorf(e.Name, "answer-field", didYouMean(closest(name, names)),
				"a %s answer has no field %s; its fields are %s", k, name, answerFieldList[k])
			return nil
		}
		if k == syntax.Choice && name == "value" {
			return &shape{kind: value.Text, valueOf: s.answer}
		}
		return f
	case s.ask != nil:
		for i, n := range s.ask.names {
			if n == name {
				if s.ask.qs[i] == nil {
					return nil
				}
				return &shape{answer: s.ask.qs[i]}
			}
		}
		c.errorf(e.Name, "ask-field", didYouMean(closest(name, s.ask.names)),
			"the ask has no question %s; it asks %s", name, joinNames(s.ask.names))
		return nil
	case s.known:
		v, err := value.GetField(s.val, name)
		if err != nil {
			hint := ""
			if r, ok := s.val.(*value.Record); ok {
				hint = didYouMean(closest(name, r.Names()))
			}
			c.errorf(e.Name, "field", hint, "%s", err)
			return nil
		}
		return knownShape(v)
	case s.kind != value.Invalid && s.kind != value.RecordKind:
		c.errorf(e.Name, "field", "", "cannot read .%s of %s", name, s.describe())
	}
	return nil
}

func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return "nothing"
	case 1:
		return names[0]
	}
	out := names[0]
	for _, n := range names[1 : len(names)-1] {
		out += ", " + n
	}
	return out + " and " + names[len(names)-1]
}

func (c *checker) project(x *ctx, e *syntax.Project) *shape {
	s := c.expr(x, e.X)
	names := make([]string, len(e.Fields))
	seen := map[string]bool{}
	for i, f := range e.Fields {
		if seen[f.Name] {
			c.errorf(f, "duplicate-field", "", "field %s appears twice in the projection", f.Name)
		}
		seen[f.Name] = true
		names[i] = f.Name
	}
	switch {
	case s.notData():
		c.errorf(e.X, "answer-value", answerHint(e.X, s), "%s cannot be projected", s.describe())
	case s.isKnown():
		v, err := value.Project(s.val, names)
		if err != nil {
			c.errorf(e, "value", "", "%s", err)
			return nil
		}
		return knownShape(v)
	case s != nil && s.kind != value.Invalid && s.kind != value.RecordKind && s.kind != value.List:
		c.errorf(e, "value", "", "a projection needs a record or a list of records, found %s", s.describe())
	case s != nil:
		return kindShape(s.kind)
	}
	return nil
}

func (c *checker) index(x *ctx, e *syntax.Index) *shape {
	s := c.expr(x, e.X)
	i := c.expr(x, e.Index)
	c.dataValue(e.Index, i, "used as an index")
	switch {
	case s.notData():
		hint := answerHint(e.X, s)
		if s.ask != nil {
			hint = "write the name: " + exprString(e.X) + ".name"
		}
		c.errorf(e.X, "answer-value", hint, "%s cannot be indexed", s.describe())
	case s.isKnown() && i.isKnown():
		v, err := value.Index(s.val, i.val)
		if err != nil {
			c.errorf(e, "value", "", "%s", err)
			return nil
		}
		return knownShape(v)
	case s != nil && s.kind != value.Invalid && s.kind != value.RecordKind && s.kind != value.List:
		c.errorf(e.X, "value", "", "cannot index %s", s.describe())
	}
	return nil
}

// ---------- Calls ----------

func (c *checker) call(x *ctx, e *syntax.Call) *shape {
	id, ok := e.Fun.(*syntax.Ident)
	if !ok {
		c.expr(x, e.Fun)
		c.exprs(x, e.Args, "")
		c.errorf(e, "call", "", "only declared functions, questions, data sources and built-in functions can be called")
		return nil
	}
	sym := c.lookup(x, id.Name)
	if sym == nil {
		c.undefined(x, id)
		c.exprs(x, e.Args, "")
		return nil
	}
	c.info.Uses[id] = sym
	switch sym.Kind {
	case SymFunc:
		f := sym.Func
		if !x.code() {
			c.errorf(e, "not-allowed", "", "%s cannot call functions", x.what())
		}
		if len(e.Args) != len(f.Decl.Params) {
			c.errorf(e, "arguments", "", "%s takes %s, found %d", f.Name, plural(len(f.Decl.Params), "argument"), len(e.Args))
		}
		c.exprs(x, e.Args, "")
		if x.fn != nil {
			x.fn.calls = append(x.fn.calls, funcCall{to: f, pos: e.Pos})
		}
		c.info.Calls[e] = &Call{Kind: CallFunc, Func: f}
		return nil

	case SymQuestion:
		return c.questionCall(x, e, sym.Question)

	case SymData:
		if len(e.Args) > 1 {
			c.errorf(e, "arguments", fmt.Sprintf("%s(\"…\")", id.Name),
				"a data source takes one text, found %d arguments", len(e.Args))
		}
		for _, a := range e.Args {
			s := c.expr(x, a)
			c.dataValue(a, s, "sent to a data source")
			if s != nil && s.answer == nil && s.ask == nil && s.kind != value.Invalid && s.kind != value.Text {
				c.errorf(a, "data-request", `write it as text: "${…}"`, "the request to a data source is text, found %s", s.describe())
			}
		}
		x.readsData = true
		c.info.Calls[e] = &Call{Kind: CallData, Data: id.Name}
		return nil

	case SymBuiltin:
		b := sym.Builtin
		if len(e.Args) < b.Min || len(e.Args) > b.Max {
			c.errorf(e, "arguments", b.Usage, "%s takes %s, found %d", b.Name, argCount(b.Min, b.Max), len(e.Args))
		}
		shapes := c.exprs(x, e.Args, "passed to "+b.Name)
		c.info.Calls[e] = &Call{Kind: CallBuiltin, Builtin: b}
		if len(e.Args) < b.Min || len(e.Args) > b.Max {
			return kindShape(b.Result)
		}
		args := make([]value.Value, len(shapes))
		for i, s := range shapes {
			if !s.isKnown() {
				return kindShape(b.Result)
			}
			args[i] = s.val
		}
		v, err := b.Fn(args)
		if err != nil {
			c.errorf(e, "value", "", "%s", err)
			return kindShape(b.Result)
		}
		return knownShape(v)

	case SymService:
		c.errorf(e, "call", "call "+id.Name+"(value)", "%s is a service: call it with call", id.Name)
	case SymOutput:
		c.errorf(e, "call", "emit "+id.Name+"(value)", "%s is an output: send to it with emit", id.Name)
	default:
		c.errorf(id, "call", "", "%s is %s, not a function", id.Name, sym.Kind)
	}
	c.exprs(x, e.Args, "")
	return nil
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func argCount(lo, hi int) string {
	if lo == hi {
		return plural(lo, "argument")
	}
	return fmt.Sprintf("%d or %d arguments", lo, hi)
}

// questionCall is q(args) or q(state, args) (spec §10.2).
func (c *checker) questionCall(x *ctx, e *syntax.Call, q *Question) *shape {
	if !x.code() {
		c.errorf(e, "not-allowed", "", "%s cannot ask questions", x.what())
		c.exprs(x, e.Args, "")
		return nil
	}
	n := len(q.Decl.Params)
	call := &Call{Kind: CallQuestion, Question: q}
	c.info.Calls[e] = call
	var state syntax.Expr
	args := e.Args
	switch len(e.Args) {
	case n:
		call.DefaultState = true
	case n + 1:
		state, args = e.Args[0], e.Args[1:]
	default:
		usage := q.Name + "() or " + q.Name + "(state)"
		if n > 0 {
			ps := ""
			for i, p := range q.Decl.Params {
				if i > 0 {
					ps += ", "
				}
				ps += p.Name
			}
			usage = fmt.Sprintf("%s(%s) or %s(state, %s)", q.Name, ps, q.Name, ps)
		}
		c.errorf(e, "arguments", "write "+usage, "%s takes %s, with or without a state first; found %d arguments",
			q.Name, plural(n, "parameter"), len(e.Args))
		c.exprs(x, e.Args, "")
		return &shape{answer: q}
	}
	if call.DefaultState && x.kind != ctxHandler && x.code() {
		c.errorf(e, "default-state", fmt.Sprintf("pass the state: %s(state, …)", q.Name),
			"only a handler has a message to ask about")
	}
	if state != nil {
		c.dataValue(state, c.expr(x, state), "used as the state")
	}
	c.exprs(x, args, "passed to a question")
	c.statePaths(x, state, call.DefaultState, []*Question{q}, e)
	return &shape{answer: q}
}

func (c *checker) serviceCall(x *ctx, e *syntax.ServiceCall) {
	if !x.code() {
		c.errorf(e, "not-allowed", "", "%s cannot call services", x.what())
	}
	sym := c.info.Names[e.Name.Name]
	switch {
	case sym == nil:
		c.errorf(e.Name, "undefined", didYouMean(closest(e.Name.Name, c.info.Services)),
			"undefined service %s; declare it: service %s", e.Name.Name, e.Name.Name)
	case sym.Kind != SymService:
		c.errorf(e.Name, "not-service", "", "%s is %s, not a service", e.Name.Name, sym.Kind)
	default:
		c.info.Uses[e.Name] = sym
	}
	c.dataValue(e.Arg, c.expr(x, e.Arg), "sent to a service")
}

// ---------- Asking ----------

func (c *checker) ask(x *ctx, e *syntax.AskExpr) *shape {
	if !x.code() {
		c.errorf(e, "not-allowed", "", "%s cannot ask questions", x.what())
		return nil
	}
	if e.State == nil {
		if x.kind != ctxHandler && x.code() {
			c.errorf(e, "default-state", "pass the state: ask state { … }", "only a handler has a message to ask about")
		}
	} else {
		c.dataValue(e.State, c.expr(x, e.State), "used as the state")
	}
	as := &askShape{}
	seen := map[string]bool{}
	for _, en := range e.Entries {
		var q *Question
		name := ""
		if en.Ref != nil {
			name = en.Ref.Name.Name
			q = c.askRef(x, en.Ref)
		} else {
			label := ""
			if en.Label != nil {
				label = en.Label.Name
			}
			q = c.inlineQuestion(x, label, en.Inline)
		}
		if en.Label != nil {
			name = en.Label.Name
		}
		if seen[name] {
			at := syntax.Node(en)
			if en.Label != nil {
				at = en.Label
			}
			c.errorf(at, "ask-duplicate", "give one of them a label: other_name: "+name, "%s is asked twice in this ask", name)
		}
		seen[name] = true
		as.names = append(as.names, name)
		as.qs = append(as.qs, q)
	}
	var qs []*Question
	for _, q := range as.qs {
		if q != nil {
			qs = append(qs, q)
		}
	}
	c.statePaths(x, e.State, e.State == nil, qs, e)
	return &shape{ask: as}
}

func (c *checker) askRef(x *ctx, r *syntax.QuestionRef) *Question {
	id := r.Name
	sym := c.info.Names[id.Name]
	if sym == nil || sym.Kind != SymQuestion {
		var questions []string
		for _, s := range c.info.Names {
			if s.Kind == SymQuestion {
				questions = append(questions, s.Name)
			}
		}
		if sym == nil {
			c.errorf(id, "undefined", didYouMean(closest(id.Name, questions)), "undefined question %s", id.Name)
		} else {
			c.errorf(id, "not-question", "", "%s is %s, not a question", id.Name, sym.Kind)
		}
		c.exprs(x, r.Args, "")
		return nil
	}
	c.info.Uses[id] = sym
	q := sym.Question
	c.info.Refs[r] = q
	if n := len(q.Decl.Params); len(r.Args) != n {
		c.errorf(r, "arguments", "the state of an ask is given once, after ask",
			"%s takes %s, found %d", q.Name, plural(n, "parameter"), len(r.Args))
	}
	c.exprs(x, r.Args, "passed to a question")
	return q
}

var inlineUsage = map[syntax.QuestionKind]string{
	syntax.Noul:   `noul(state, "question") or noul(state, "question", { yes: …, no: … })`,
	syntax.Choice: `choice(state, "question", options)`,
	syntax.Score:  `score(state, "question", levels)`,
}

// inlineAsk is noul(…), choice(…) or score(…) (spec §10.3).
func (c *checker) inlineAsk(x *ctx, e *syntax.InlineAsk) *shape {
	if !x.code() {
		c.errorf(e, "not-allowed", "", "%s cannot ask questions", x.what())
		return nil
	}
	q := &Question{Kind: e.Kind, Dynamic: true, Threshold: 0.5, OptionsKnown: false}
	c.info.Inline[e] = q
	lo, hi := 3, 3
	if e.Kind == syntax.Noul {
		lo = 2
	}
	if len(e.Args) < lo || len(e.Args) > hi {
		c.errorf(e, "arguments", inlineUsage[e.Kind], "%s takes %s, found %d", e.Kind, argCount(lo, hi), len(e.Args))
		c.exprs(x, e.Args, "")
		return &shape{answer: q}
	}
	c.dataValue(e.Args[0], c.expr(x, e.Args[0]), "used as the state")
	c.dataValue(e.Args[1], c.expr(x, e.Args[1]), "sent to the model")
	if len(e.Args) == 3 {
		crit := e.Args[2]
		switch e.Kind {
		case syntax.Noul:
			s := c.expr(x, crit)
			c.dataValue(crit, s, "sent to the model")
			switch {
			case s.isKnown():
				r, ok := s.val.(*value.Record)
				if !ok {
					c.errorf(crit, "criteria", "write { yes: …, no: … }", "the criteria of a noul are a record with yes and no, found %s", s.describe())
					break
				}
				for _, n := range r.Names() {
					if n != "yes" && n != "no" {
						c.errorf(crit, "criteria", "", "the criteria of a noul have only yes and no, found %s", n)
					}
				}
			case s != nil && s.kind != value.Invalid && s.kind != value.RecordKind:
				c.errorf(crit, "criteria", "write { yes: …, no: … }", "the criteria of a noul are a record with yes and no, found %s", s.describe())
			}
		case syntax.Choice:
			if b, ok := crit.(*syntax.OptionBlock); ok {
				q.Options, q.OptionsKnown, _ = c.optionBlock(x, b)
			} else {
				c.optionsExpr(x, q, crit, nil)
			}
		case syntax.Score:
			if b, ok := crit.(*syntax.LevelBlock); ok {
				c.levelBlock(x, b)
			} else {
				c.levelsExpr(x, crit)
			}
		}
	}
	q.paths = c.paths(e.Args[1])
	c.statePaths(x, e.Args[0], false, []*Question{q}, e)
	return &shape{answer: q}
}
