package check

import (
	"fmt"

	"github.com/jeva-lang/jeva-go/internal/syntax"
	"github.com/jeva-lang/jeva-go/internal/value"
)

// block checks a block in a new scope.
func (c *checker) block(x *ctx, b *syntax.Block) {
	outer := x.scope
	x.scope = outer.child()
	for _, s := range b.Stmts {
		c.stmt(x, s)
	}
	x.scope = outer
}

// branch checks the body of an if, for or case branch in a new scope.
func (c *checker) branch(x *ctx, s syntax.Stmt) {
	if b, ok := s.(*syntax.Block); ok {
		c.block(x, b)
		return
	}
	outer := x.scope
	x.scope = outer.child()
	c.stmt(x, s)
	x.scope = outer
}

func (c *checker) stmt(x *ctx, s syntax.Stmt) {
	switch s := s.(type) {
	case *syntax.Block:
		c.block(x, s)

	case *syntax.LetStmt:
		sh := c.expr(x, s.Value)
		sym := c.declare(x, s.Name, SymLocal, true)
		if !x.reassigned[s.Name.Name] {
			x.shapes[sym] = sh
		}

	case *syntax.AssignStmt:
		c.expr(x, s.Value)
		sym := c.lookup(x, s.Name.Name)
		switch {
		case sym == nil:
			c.errorf(s.Name, "undefined", "declare it: let "+s.Name.Name+" = …", "undefined: %s", s.Name.Name)
		case sym.Kind == SymLocal && sym.Assignable:
			c.info.Uses[s.Name] = sym
		case sym.Kind == SymLocal:
			c.info.Uses[s.Name] = sym
			c.errorf(s.Name, "assign", "declare a new variable: let name = …",
				"%s cannot be assigned; only variables declared with let can", s.Name.Name)
		default:
			c.errorf(s.Name, "assign", "", "%s is %s; only variables declared with let can be assigned", s.Name.Name, sym.Kind)
		}

	case *syntax.IfStmt:
		c.cond(s.Cond, c.expr(x, s.Cond))
		c.block(x, s.Then)
		if s.Else != nil {
			c.branch(x, s.Else)
		}

	case *syntax.ForStmt:
		it := c.expr(x, s.Iter)
		switch {
		case it.notData():
			c.errorf(s.Iter, "for", answerHint(s.Iter, it), "for needs a list, found %s", it.describe())
		case it != nil && it.kind != value.Invalid && it.kind != value.List:
			c.errorf(s.Iter, "for", "", "for needs a list, found %s", it.describe())
		}
		outer := x.scope
		x.scope = outer.child()
		v := c.declare(x, s.Var, SymLocal, false)
		if it.isKnown() {
			// every element is known; remember only their common kind
			if xs, ok := it.val.([]value.Value); ok && len(xs) > 0 {
				k := value.KindOf(xs[0])
				for _, e := range xs[1:] {
					if value.KindOf(e) != k {
						k = value.Invalid
					}
				}
				if k != value.Invalid {
					x.shapes[v] = kindShape(k)
				}
			}
		}
		c.block(x, s.Body)
		x.scope = outer

	case *syntax.CaseStmt:
		c.caseStmt(x, s)

	case *syntax.EmitStmt:
		sym := c.info.Names[s.Output.Name]
		switch {
		case sym == nil:
			c.errorf(s.Output, "undefined", didYouMean(closest(s.Output.Name, c.info.Outputs)),
				"undefined output %s; declare it: output %s", s.Output.Name, s.Output.Name)
		case sym.Kind != SymOutput:
			c.errorf(s.Output, "not-output", "", "%s is %s, not an output", s.Output.Name, sym.Kind)
		default:
			c.info.Uses[s.Output] = sym
		}
		c.dataValue(s.Value, c.expr(x, s.Value), "emitted")

	case *syntax.ReturnStmt:
		if s.Value != nil {
			c.expr(x, s.Value)
			if x.kind == ctxHandler {
				c.errorf(s.Value, "return-value", "write return alone, or emit the value to an output",
					"a handler returns no value")
			}
		}

	case *syntax.ExprStmt:
		c.expr(x, s.X)
		switch e := s.X.(type) {
		case *syntax.Call:
			if call := c.info.Calls[e]; call != nil && (call.Kind == CallBuiltin || call.Kind == CallData) {
				c.errorf(s.X, "unused", "store it: let name = …", "the value of %s is discarded", exprString(e))
			}
		case *syntax.ServiceCall, *syntax.InlineAsk, *syntax.AskExpr:
		default:
			c.errorf(s.X, "unused", "store it, emit it, or remove it",
				"an expression used as a statement must be a call of a function, a service or a question")
		}
	}
}

// caseStmt checks a case statement (spec §13.5).
func (c *checker) caseStmt(x *ctx, s *syntax.CaseStmt) {
	subj := c.expr(x, s.Subject)
	info := &Case{}
	c.info.Cases[s] = info
	switch {
	case subj == nil:
	case subj.answer != nil && subj.answer.Kind == syntax.Choice:
		info.Question, info.OverAnswer = subj.answer, true
	case subj.answer != nil:
		hint := "use if with a comparison, as in if (heat() >= 1.5)"
		if subj.answer.Kind == syntax.Noul {
			hint = "use if, as in if (spam()), or compare its .p"
		}
		c.errorf(s.Subject, "case-subject", hint, "case cannot match a %s answer", subj.answer.Kind)
	case subj.ask != nil:
		c.errorf(s.Subject, "case-subject", answerHint(s.Subject, subj), "case cannot match the record of answers from ask")
	case subj.valueOf != nil:
		info.Question = subj.valueOf
	}
	q := info.Question

	type key struct {
		kind syntax.PatternKind
		text string
		num  float64
		b    bool
	}
	seen := map[key]bool{}
	covered := map[string]bool{}
	hasUnsure := false
	for _, br := range s.Branches {
		for _, p := range br.Patterns {
			k := key{kind: p.Kind, text: p.Text, num: p.Num, b: p.Bool}
			if seen[k] {
				c.errorf(p, "pattern-duplicate", "", "this pattern appears twice in the case")
			}
			seen[k] = true
			switch p.Kind {
			case syntax.PatUnsure:
				hasUnsure = true
				switch {
				case q == nil || !info.OverAnswer:
					hint := ""
					if m, ok := s.Subject.(*syntax.Member); ok && q != nil && exprString(m.X) != "" {
						hint = "match the answer itself: case (" + exprString(m.X) + ")"
					}
					c.errorf(p, "unsure", hint, "unsure matches only a choice answer whose question has a confidence threshold")
				case !q.Confidence:
					c.errorf(p, "unsure", fmt.Sprintf("give %s a threshold, as in confidence >= 0.7", questionName(q)),
						"unsure can never match: %s has no confidence threshold", questionName(q))
				}
			default:
				if q == nil {
					continue
				}
				var name string
				switch p.Kind {
				case syntax.PatText:
					name = p.Text
				case syntax.PatNumber:
					name = value.FormatNumber(p.Num)
				case syntax.PatBool:
					c.errorf(p, "pattern", "", "option names are text; %v is not an option", p.Bool)
					continue
				}
				covered[name] = true
				if q.OptionsKnown && !contains(q.Options, name) {
					c.errorf(p, "pattern", didYouMean(quoteOpt(closest(name, q.Options))),
						"%q is not an option of %s; the options are %s", name, questionName(q), quoteList(q.Options))
				}
			}
		}
		c.branch(x, br.Body)
	}
	if s.Else != nil {
		c.branch(x, s.Else.Body)
	}
	if q == nil || s.Else != nil {
		return
	}
	if info.OverAnswer && q.Confidence && !hasUnsure {
		c.errorf(s, "case-unsure", "add a branch: unsure => …, or else => …",
			"%s has a confidence threshold, so the case needs an unsure or an else branch", questionName(q))
	}
	if !q.OptionsKnown {
		c.errorf(s, "case-else", "add else => …",
			"some options of %s are known only when the program runs, so the case needs an else branch", questionName(q))
		return
	}
	var missing []string
	for _, o := range q.Options {
		if !covered[o] {
			missing = append(missing, o)
		}
	}
	if len(missing) > 0 {
		c.errorf(s, "case-missing", "add a branch for each, or else => …",
			"the case does not cover %s of %s: %s", plural(len(missing), "option"), questionName(q), quoteList(missing))
	}
}

func questionName(q *Question) string {
	if q.Name == "" {
		return "the question"
	}
	return q.Name
}

func quoteOpt(s string) string {
	if s == "" {
		return ""
	}
	return fmt.Sprintf("%q", s)
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
