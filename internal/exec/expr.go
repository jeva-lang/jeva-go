package exec

import (
	"strings"

	"github.com/jeva-lang/jeva-go/internal/api"
	"github.com/jeva-lang/jeva-go/internal/check"
	"github.com/jeva-lang/jeva-go/internal/syntax"
	"github.com/jeva-lang/jeva-go/internal/value"
)

type compiler struct {
	info  *check.Info
	funcs map[*check.Func]*fn
	qdefs map[*check.Question]*qdef
	live  map[*check.Const]*liveConst
	errs  []*syntax.Error
}

type fn struct {
	size   int
	params []int
	body   stmt
}

type liveConst struct {
	k *check.Const
	x expr
}

func (r *run) liveValue(l *liveConst) Value {
	if v, ok := r.live[l.k]; ok {
		return v
	}
	v := l.x(&frame{r: r})
	if r.live == nil {
		r.live = map[*check.Const]Value{}
	}
	r.live[l.k] = v
	return v
}

func constant(v Value) expr { return func(*frame) Value { return v } }

func (c *compiler) exprs(es []syntax.Expr) []expr {
	out := make([]expr, len(es))
	for i, e := range es {
		out[i] = c.expr(e)
	}
	return out
}

func (c *compiler) expr(e syntax.Expr) expr {
	at := pos(e.Position())
	switch e := e.(type) {
	case *syntax.Ident:
		return c.ident(e)
	case *syntax.Number:
		return constant(e.Value)
	case *syntax.Bool:
		return constant(e.Value)
	case *syntax.Null:
		return constant(nil)
	case *syntax.TextLit:
		return c.text(e)

	case *syntax.RecordLit:
		names := make([]string, len(e.Entries))
		xs := make([]expr, len(e.Entries))
		ats := make([]api.Pos, len(e.Entries))
		for i, en := range e.Entries {
			names[i], xs[i], ats[i] = en.Name.Name, c.expr(en.Value), pos(en.Value.Position())
		}
		return func(f *frame) Value {
			fields := make([]value.Field, len(xs))
			for i, x := range xs {
				v := x(f)
				dataValue(ats[i], v, "put in a record")
				fields[i] = value.Field{Name: names[i], Value: v}
			}
			return value.NewRecord(fields...)
		}

	case *syntax.ListLit:
		xs := c.exprs(e.Elems)
		return func(f *frame) Value {
			out := make([]Value, len(xs))
			for i, x := range xs {
				v := x(f)
				dataValue(at, v, "put in a list")
				out[i] = v
			}
			return out
		}

	case *syntax.Unary:
		x := c.expr(e.X)
		if e.Op == syntax.NOT {
			return func(f *frame) Value { return !cond(at, x(f)) }
		}
		return func(f *frame) Value {
			v := x(f)
			noAnswer(at, v, "-")
			n, err := value.Negate(v)
			if err != nil {
				throw(api.ErrValue, at, "%s", err)
			}
			return n
		}

	case *syntax.Binary:
		return c.binary(e)

	case *syntax.Member:
		x, name := c.expr(e.X), e.Name.Name
		return func(f *frame) Value {
			v := x(f)
			if a, ok := answerField(at, v, name); ok {
				return a
			}
			r, err := value.GetField(v, name)
			if err != nil {
				throw(api.ErrValue, at, "%s", err)
			}
			return r
		}

	case *syntax.Project:
		x := c.expr(e.X)
		names := make([]string, len(e.Fields))
		for i, n := range e.Fields {
			names[i] = n.Name
		}
		return func(f *frame) Value {
			v := x(f)
			noAnswer(at, v, "a projection")
			r, err := value.Project(v, names)
			if err != nil {
				throw(api.ErrValue, at, "%s", err)
			}
			return r
		}

	case *syntax.Index:
		x, i := c.expr(e.X), c.expr(e.Index)
		return func(f *frame) Value {
			v := x(f)
			noAnswer(at, v, "an index")
			r, err := value.Index(v, i(f))
			if err != nil {
				throw(api.ErrValue, at, "%s", err)
			}
			return r
		}

	case *syntax.Call:
		return c.call(e)

	case *syntax.ServiceCall:
		name, x := e.Name.Name, c.expr(e.Arg)
		return func(f *frame) Value {
			v := x(f)
			dataValue(at, v, "sent to a service")
			r, err := f.r.env.Call(f.r.ctx, at, name, v)
			if err != nil {
				fail(api.ErrService, at, "service "+name, err)
			}
			if err := checkData(r); err != nil {
				throw(api.ErrService, at, "service %s replied with %s", name, err)
			}
			return r
		}

	case *syntax.AskExpr:
		return c.ask(e)
	case *syntax.InlineAsk:
		return c.inlineAsk(e)

	case *syntax.IfExpr:
		cx, a, b := c.expr(e.Cond), c.expr(e.Then), c.expr(e.Else)
		return func(f *frame) Value {
			if cond(at, cx(f)) {
				return a(f)
			}
			return b(f)
		}

	case *syntax.OptionBlock:
		opts := c.optionBlock(e)
		return func(f *frame) Value {
			fs := opts(f)
			seen := make(map[string]bool, len(fs))
			for _, o := range fs {
				if seen[o.Name] {
					throw(api.ErrValue, at, "option %q appears twice", o.Name)
				}
				seen[o.Name] = true
				dataValue(at, o.Value, "an option's description")
			}
			return value.NewRecord(fs...)
		}

	case *syntax.LevelBlock:
		levels := c.levelBlock(e)
		return func(f *frame) Value {
			ls := levels(f)
			for _, l := range ls {
				dataValue(at, l, "a level's description")
			}
			return ls
		}
	}
	panic("exec: unexpected expression")
}

func (c *compiler) ident(id *syntax.Ident) expr {
	sym := c.info.Uses[id]
	switch sym.Kind {
	case check.SymLocal, check.SymParam:
		i := sym.Slot
		return func(f *frame) Value { return f.slots[i] }
	case check.SymConst:
		k := sym.Const
		if !k.Live {
			return constant(k.Value)
		}
		l := c.live[k]
		return func(f *frame) Value { return f.r.liveValue(l) }
	}
	panic("exec: unexpected name " + id.Name)
}

func (c *compiler) text(t *syntax.TextLit) expr {
	if s, ok := t.Static(); ok {
		return constant(s)
	}
	type part struct {
		lit string
		x   expr
		at  api.Pos
	}
	parts := make([]part, len(t.Parts))
	for i, p := range t.Parts {
		parts[i].lit = p.Lit
		if p.X != nil {
			parts[i].x, parts[i].at = c.expr(p.X), pos(p.X.Position())
		}
	}
	at := pos(t.Pos)
	return func(f *frame) Value {
		var b strings.Builder
		for _, p := range parts {
			if p.x == nil {
				b.WriteString(p.lit)
				continue
			}
			v := p.x(f)
			s, err := value.Interpolate(v)
			if err != nil {
				throw(api.ErrValue, p.at, "%s", err)
			}
			b.WriteString(s)
		}
		return f.r.text(at, b.String())
	}
}

// cond evaluates a condition (spec §12.4).
func cond(at api.Pos, v Value) bool {
	switch x := v.(type) {
	case bool:
		return x
	case *NoulAnswer:
		return x.Passes()
	}
	throw(api.ErrValue, at, "a condition must be true, false or a noul answer, found %s", value.Describe(v))
	return false
}

// noAnswer stops the run when v is an answer used in an operation on data.
func noAnswer(at api.Pos, v Value, op string) {
	if _, ok := v.(value.Describer); ok {
		throw(api.ErrValue, at, "%s cannot be used with %s", value.Describe(v), op)
	}
}

var valueOps = map[syntax.Kind]value.Op{
	syntax.PLUS: value.Add, syntax.MINUS: value.Sub, syntax.STAR: value.Mul, syntax.SLASH: value.Div,
	syntax.PERCENT: value.Mod, syntax.LT: value.Less, syntax.LE: value.LessEq, syntax.GT: value.Greater,
	syntax.GE: value.GreaterEq,
}

// level is the number an answer stands for in a comparison (spec §11.1,
// §11.3).
func level(at api.Pos, v Value, op value.Op) Value {
	switch a := v.(type) {
	case *NoulAnswer:
		return a.P
	case *ScoreAnswer:
		return a.Value
	case *ChoiceAnswer:
		throw(api.ErrValue, at, "a choice answer cannot be compared with %s; compare its .confidence", op)
	case *AskRecord:
		throw(api.ErrValue, at, "the record of answers from ask cannot be compared with %s", op)
	}
	return v
}

func (c *compiler) binary(e *syntax.Binary) expr {
	at := pos(e.Pos)
	x, y := c.expr(e.X), c.expr(e.Y)
	switch e.Op {
	case syntax.AND:
		return func(f *frame) Value { return cond(at, x(f)) && cond(at, y(f)) }
	case syntax.OR:
		return func(f *frame) Value { return cond(at, x(f)) || cond(at, y(f)) }
	case syntax.EQ, syntax.NE:
		eq := e.Op == syntax.EQ
		op := "=="
		if !eq {
			op = "!="
		}
		return func(f *frame) Value {
			a, b := x(f), y(f)
			noAnswer(at, a, op)
			noAnswer(at, b, op)
			return value.Equal(a, b) == eq
		}
	case syntax.LT, syntax.LE, syntax.GT, syntax.GE:
		op := valueOps[e.Op]
		return func(f *frame) Value {
			a, b := x(f), y(f)
			_, aa := a.(value.Describer)
			_, ba := b.(value.Describer)
			if aa && ba {
				throw(api.ErrValue, at, "two answers cannot be compared; compare their fields")
			}
			r, err := value.Binary(op, level(at, a, op), level(at, b, op))
			if err != nil {
				throw(api.ErrValue, at, "%s", err)
			}
			return r
		}
	}
	op := valueOps[e.Op]
	return func(f *frame) Value {
		a, b := x(f), y(f)
		noAnswer(at, a, op.String())
		noAnswer(at, b, op.String())
		r, err := value.Binary(op, a, b)
		if err != nil {
			throw(api.ErrValue, at, "%s", err)
		}
		return r
	}
}

// ---------- Calls ----------

func (c *compiler) call(e *syntax.Call) expr {
	at := pos(e.Pos)
	info := c.info.Calls[e]
	args := c.exprs(e.Args)
	switch info.Kind {
	case check.CallFunc:
		fn := c.funcs[info.Func] // its body may not be compiled yet; read fn.body when called
		return func(f *frame) Value {
			nf := &frame{slots: make([]Value, fn.size), r: f.r}
			for i, a := range args {
				nf.slots[fn.params[i]] = a(f)
			}
			fn.body(nf)
			return nf.ret
		}

	case check.CallQuestion:
		d := c.qdefs[info.Question]
		name := info.Question.Name
		var state expr
		if !info.DefaultState {
			state, args = args[0], args[1:]
		}
		build := instance(d, args, at)
		return func(f *frame) Value {
			var s Value
			if state != nil {
				s = state(f)
			} else {
				s = f.r.defaultState()
			}
			q := build(f)
			q.Name = name
			return f.r.ask(at, s, []pending{{q, d}})[0]
		}

	case check.CallData:
		source := info.Data
		var text expr
		if len(args) == 1 {
			text = args[0]
		}
		return func(f *frame) Value {
			t := ""
			if text != nil {
				v := text(f)
				s, ok := v.(string)
				if !ok {
					throw(api.ErrValue, at, "the request to %s must be text, found %s", source, value.Describe(v))
				}
				t = s
			}
			return f.r.read(at, source, t)
		}

	case check.CallBuiltin:
		b := info.Builtin
		return func(f *frame) Value {
			vs := make([]Value, len(args))
			for i, a := range args {
				vs[i] = a(f)
				dataValue(at, vs[i], "passed to "+b.Name)
			}
			r, err := b.Fn(vs)
			if err != nil {
				throw(api.ErrValue, at, "%s", err)
			}
			if s, ok := r.(string); ok {
				f.r.text(at, s)
			}
			return r
		}
	}
	panic("exec: unexpected call")
}

func (c *compiler) ask(e *syntax.AskExpr) expr {
	at := pos(e.Pos)
	var state expr
	if e.State != nil {
		state = c.expr(e.State)
	}
	type entry struct {
		name  string
		def   *qdef
		build func(f *frame) api.Question
	}
	entries := make([]entry, len(e.Entries))
	names := make([]string, len(e.Entries))
	for i, en := range e.Entries {
		var en2 entry
		if en.Ref != nil {
			q := c.info.Refs[en.Ref]
			en2.name = en.Ref.Name.Name
			en2.def = c.qdefs[q]
			en2.build = instance(en2.def, c.exprs(en.Ref.Args), pos(en.Ref.Pos))
		} else {
			q := c.info.Inline[en.Inline]
			d := newQdef(q, en.Pos)
			c.questionBody(d, en.Inline.Lead, en.Inline.Body)
			en2.def, en2.build = d, d.build
		}
		if en.Label != nil {
			en2.name = en.Label.Name
		}
		entries[i], names[i] = en2, en2.name
	}
	return func(f *frame) Value {
		var s Value
		if state != nil {
			s = state(f)
		} else {
			s = f.r.defaultState()
		}
		qs := make([]pending, len(entries))
		for i, en := range entries {
			qs[i] = pending{en.build(f), en.def}
			qs[i].q.Name = en.name
		}
		return &AskRecord{Names: names, Answers: f.r.ask(at, s, qs)}
	}
}

// inlineAsk is noul(…), choice(…) or score(…) (spec §10.3).
func (c *compiler) inlineAsk(e *syntax.InlineAsk) expr {
	at := pos(e.Pos)
	d := newQdef(c.info.Inline[e], e.Pos)
	args := c.exprs(e.Args)
	state, instr := args[0], args[1]
	var crit expr
	if len(args) == 3 {
		crit = args[2]
	}
	kind := d.kind
	name := kind.String()
	return func(f *frame) Value {
		s := state(f)
		q := api.Question{Name: name, Kind: kind, Instructions: instr(f)}
		dataValue(at, q.Instructions, "sent to the model")
		if crit != nil {
			v := crit(f)
			dataValue(at, v, "sent to the model")
			switch kind {
			case api.Noul:
				r, ok := v.(*value.Record)
				if !ok {
					throw(api.ErrValue, at, "the criteria of a noul are a record with yes and no, found %s", value.Describe(v))
				}
				for _, n := range r.Names() {
					if n != "yes" && n != "no" {
						throw(api.ErrValue, at, "the criteria of a noul have only yes and no, found %s", n)
					}
				}
				q.Yes, _ = r.Get("yes")
				q.No, _ = r.Get("no")
			case api.Choice:
				fs, err := value.OptionsOf(v)
				if err != nil {
					throw(api.ErrValue, at, "%s", err)
				}
				q.Options = finishOptions(at, fs)
			case api.Score:
				ls, err := value.LevelsOf(v)
				if err != nil {
					throw(api.ErrValue, at, "%s", err)
				}
				q.Levels = finishLevels(at, ls)
			}
		}
		return f.r.ask(at, s, []pending{{q, d}})[0]
	}
}
