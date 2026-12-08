package exec

import (
	"github.com/jeva-lang/jeva-go/internal/api"
	"github.com/jeva-lang/jeva-go/internal/check"
	"github.com/jeva-lang/jeva-go/internal/syntax"
	"github.com/jeva-lang/jeva-go/internal/value"
)

// Compile compiles a checked program. Its errors are compile errors found
// while evaluating question definitions that do not depend on the run.
func Compile(info *check.Info) (*Program, []*syntax.Error) {
	c := &compiler{
		info:  info,
		funcs: map[*check.Func]*fn{},
		qdefs: map[*check.Question]*qdef{},
		live:  map[*check.Const]*liveConst{},
	}
	p := &Program{Info: info, handlers: map[string][]*handler{}}

	// Everything a closure may refer to exists before any body is compiled.
	for _, d := range info.Program.Decls {
		switch d := d.(type) {
		case *syntax.ConstDecl:
			if k := info.Consts[d]; k.Live {
				c.live[k] = &liveConst{k: k}
			}
		case *syntax.QuestionDecl:
			q := info.Questions[d]
			c.qdefs[q] = newQdef(q, d.Pos)
		case *syntax.FuncDecl:
			f := info.Funcs[d]
			x := &fn{size: f.FrameSize}
			for _, p := range f.Params {
				x.params = append(x.params, p.Slot)
			}
			c.funcs[f] = x
		}
	}
	for _, d := range info.Program.Decls {
		switch d := d.(type) {
		case *syntax.ConstDecl:
			if l := c.live[info.Consts[d]]; l != nil {
				l.x = c.expr(d.Value)
			}
		case *syntax.QuestionDecl:
			q := info.Questions[d]
			c.questionBody(c.qdefs[q], d.Lead, d.Body)
		case *syntax.FuncDecl:
			c.funcs[info.Funcs[d]].body = c.block(d.Body)
		case *syntax.HandlerDecl:
			h := info.Handlers[d]
			x := &handler{at: pos(d.Pos), size: h.FrameSize, event: h.Event.Slot, body: -1, code: c.block(d.Body)}
			if h.Body != nil {
				x.body = h.Body.Slot
			}
			for _, in := range d.Inputs {
				p.handlers[in.Name] = append(p.handlers[in.Name], x)
			}
		}
	}
	for _, d := range info.Program.Decls {
		if d, ok := d.(*syntax.QuestionDecl); ok {
			if q := info.Questions[d]; !q.Dynamic {
				c.prebuild(c.qdefs[q], q)
			}
		}
	}
	return p, c.errs
}

func (c *compiler) block(b *syntax.Block) stmt {
	ss := make([]stmt, len(b.Stmts))
	for i, s := range b.Stmts {
		ss[i] = c.stmt(s)
	}
	switch len(ss) {
	case 0:
		return func(*frame) bool { return false }
	case 1:
		return ss[0]
	}
	return func(f *frame) bool {
		for _, s := range ss {
			if s(f) {
				return true
			}
		}
		return false
	}
}

func (c *compiler) stmt(s syntax.Stmt) stmt {
	at := pos(s.Position())
	switch s := s.(type) {
	case *syntax.Block:
		return c.block(s)

	case *syntax.LetStmt:
		i, x := c.info.Uses[s.Name].Slot, c.expr(s.Value)
		return func(f *frame) bool { f.slots[i] = x(f); return false }

	case *syntax.AssignStmt:
		i, x := c.info.Uses[s.Name].Slot, c.expr(s.Value)
		return func(f *frame) bool { f.slots[i] = x(f); return false }

	case *syntax.IfStmt:
		cx, then := c.expr(s.Cond), c.block(s.Then)
		cat := pos(s.Cond.Position())
		if s.Else == nil {
			return func(f *frame) bool {
				if cond(cat, cx(f)) {
					return then(f)
				}
				return false
			}
		}
		els := c.stmt(s.Else)
		return func(f *frame) bool {
			if cond(cat, cx(f)) {
				return then(f)
			}
			return els(f)
		}

	case *syntax.ForStmt:
		i, it, body := c.info.Uses[s.Var].Slot, c.expr(s.Iter), c.block(s.Body)
		return func(f *frame) bool {
			v := it(f)
			xs, ok := v.([]Value)
			if !ok {
				throw(api.ErrValue, at, "for needs a list, found %s", value.Describe(v))
			}
			for _, x := range xs {
				f.r.tick(at)
				f.slots[i] = x
				if body(f) {
					return true
				}
			}
			return false
		}

	case *syntax.CaseStmt:
		return c.caseStmt(s)

	case *syntax.EmitStmt:
		name, x := s.Output.Name, c.expr(s.Value)
		return func(f *frame) bool {
			v := x(f)
			dataValue(at, v, "emitted")
			r := f.r
			if r.lim.Emissions > 0 && r.emitted >= r.lim.Emissions {
				throw(api.ErrLimit, at, "more than %d emissions in one run", r.lim.Emissions)
			}
			r.emitted++
			if err := r.env.Emit(r.ctx, at, name, v); err != nil {
				fail(api.ErrOutput, at, "output "+name, err)
			}
			return false
		}

	case *syntax.ReturnStmt:
		if s.Value == nil {
			return func(*frame) bool { return true }
		}
		x := c.expr(s.Value)
		return func(f *frame) bool { f.ret = x(f); return true }

	case *syntax.ExprStmt:
		x := c.expr(s.X)
		return func(f *frame) bool { x(f); return false }
	}
	panic("exec: unexpected statement")
}

// caseStmt compiles a case statement (spec §13.5).
func (c *compiler) caseStmt(s *syntax.CaseStmt) stmt {
	at := pos(s.Pos)
	subject := c.expr(s.Subject)
	type branch struct {
		patterns []Value
		body     stmt
	}
	var branches []branch
	var unsure, els stmt
	for _, br := range s.Branches {
		body := c.stmt(br.Body)
		var b branch
		for _, p := range br.Patterns {
			switch p.Kind {
			case syntax.PatUnsure:
				unsure = body
			case syntax.PatText:
				b.patterns = append(b.patterns, p.Text)
			case syntax.PatNumber:
				b.patterns = append(b.patterns, p.Num)
			case syntax.PatBool:
				b.patterns = append(b.patterns, p.Bool)
			}
		}
		if len(b.patterns) > 0 {
			b.body = body
			branches = append(branches, b)
		}
	}
	if s.Else != nil {
		els = c.stmt(s.Else.Body)
	}
	return func(f *frame) bool {
		v := subject(f)
		switch a := v.(type) {
		case *ChoiceAnswer:
			if !a.Sure {
				// An answer that is not sure runs unsure, or else (§13.5).
				if unsure != nil {
					return unsure(f)
				}
				if els != nil {
					return els(f)
				}
			}
			v = a.Value
		case value.Describer:
			throw(api.ErrValue, at, "case cannot match %s", a.Describe())
		}
		for _, b := range branches {
			for _, p := range b.patterns {
				if value.Equal(p, v) {
					return b.body(f)
				}
			}
		}
		if els != nil {
			return els(f)
		}
		throw(api.ErrCase, at, "no branch matches %s", value.Describe(v))
		return false
	}
}
