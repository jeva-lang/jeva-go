package check

import (
	"fmt"
	"strings"

	"github.com/jeva-lang/jeva-go/internal/syntax"
	"github.com/jeva-lang/jeva-go/internal/value"
)

// question checks a declared question (spec §9).
func (c *checker) question(q *Question) {
	d := q.Decl
	x := newCtx(ctxQuestion)
	for _, p := range d.Params {
		q.Params = append(q.Params, c.declare(x, p, SymParam, false))
	}
	c.threshold(q, d.Threshold)
	c.questionBody(x, q, d.Lead, d.Body)
	q.FrameSize = x.slots
	q.Dynamic = len(q.Params) > 0 || x.readsData
}

// inlineQuestion checks a question written inside an ask. It may use the
// variables of the code around it.
func (c *checker) inlineQuestion(x *ctx, label string, iq *syntax.InlineQuestion) *Question {
	q := &Question{Name: label, Kind: iq.Kind, Dynamic: true}
	c.info.Inline[iq] = q
	c.threshold(q, iq.Threshold)
	if iq.Lead == nil && iq.Body == nil {
		c.errorf(iq, "question-empty", fmt.Sprintf(`write the question: %s: %s "…"`, label, iq.Kind), "the question is empty")
	}
	c.questionBody(x, q, iq.Lead, iq.Body)
	return q
}

// threshold checks a threshold (spec §9.7).
func (c *checker) threshold(q *Question, t *syntax.Threshold) {
	if q.Kind == syntax.Noul {
		q.Threshold = 0.5
	}
	if t == nil {
		return
	}
	q.HasThreshold, q.Confidence, q.Inclusive = true, t.Confidence, t.Inclusive
	op := ">"
	if t.Inclusive {
		op = ">="
	}
	switch {
	case q.Kind == syntax.Noul && t.Confidence:
		c.errorf(t, "threshold", "write "+op+" x: the threshold of a noul is on its probability",
			"a noul has no confidence")
	case q.Kind != syntax.Noul && !t.Confidence:
		c.errorf(t, "threshold", "write confidence "+op+" x",
			"the threshold of a %s is on its confidence", q.Kind)
	}
	var v value.Value
	switch e := t.Value.(type) {
	case *syntax.Number:
		v = e.Value
	default:
		var ok bool
		if v, ok = c.constPath(t.Value); !ok {
			return
		}
	}
	f, ok := v.(float64)
	if !ok || f < 0 || f > 1 {
		c.errorf(t.Value, "threshold", "", "a threshold is a number from 0 to 1, found %s", value.Describe(v))
		return
	}
	q.Threshold = f
}

// constPath evaluates a threshold path: a constant and its fields.
func (c *checker) constPath(e syntax.Expr) (value.Value, bool) {
	switch e := e.(type) {
	case *syntax.Ident:
		sym := c.info.Names[e.Name]
		if sym == nil || sym.Kind != SymConst {
			if sym == nil {
				var consts []string
				for _, s := range c.info.Names {
					if s.Kind == SymConst {
						consts = append(consts, s.Name)
					}
				}
				c.errorf(e, "undefined", didYouMean(closest(e.Name, consts)), "undefined: %s", e.Name)
			} else {
				c.errorf(e, "threshold", "", "a threshold is a number or a constant; %s is %s", e.Name, sym.Kind)
			}
			return nil, false
		}
		c.info.Uses[e] = sym
		k := sym.Const
		c.constant(k)
		if k.Live {
			c.errorf(e, "threshold", "", "a threshold is fixed when the program is compiled; %s reads data", e.Name)
			return nil, false
		}
		return k.Value, k.OK
	case *syntax.Member:
		v, ok := c.constPath(e.X)
		if !ok {
			return nil, false
		}
		f, err := value.GetField(v, e.Name.Name)
		if err != nil {
			c.errorf(e.Name, "field", "", "%s", err)
			return nil, false
		}
		return f, true
	}
	c.errorf(e, "threshold", "", "a threshold is a number or a constant")
	return nil, false
}

var criteria = map[string]syntax.QuestionKind{
	"yes": syntax.Noul, "no": syntax.Noul, "options": syntax.Choice, "levels": syntax.Score,
}

var criteriaOf = map[syntax.QuestionKind]string{
	syntax.Noul: "yes and no", syntax.Choice: "options", syntax.Score: "levels",
}

// questionBody checks the leading text and the body of a question (§9.1–9.4).
func (c *checker) questionBody(x *ctx, q *Question, lead *syntax.TextLit, body *syntax.QuestionBody) {
	var paths []string
	if lead != nil {
		c.text(x, lead)
		paths = append(paths, c.paths(lead)...)
	}
	hasCriteria := false
	if body != nil {
		seen := map[string]bool{}
		for _, en := range body.Entries {
			var name string
			var at syntax.Node = en
			switch en := en.(type) {
			case *syntax.OptionBlock:
				name = "options"
			case *syntax.LevelBlock:
				name = "levels"
			case *syntax.FieldEntry:
				name, at = en.Name.Name, en.Name
			}
			if seen[name] {
				c.errorf(at, "duplicate-field", "", "%s appears twice in the question", name)
			}
			seen[name] = true
			if k, ok := criteria[name]; ok && k != q.Kind {
				c.errorf(at, "criteria", fmt.Sprintf("a %s has %s", q.Kind, criteriaOf[q.Kind]),
					"%s is only for a %s, not a %s", name, k, q.Kind)
			}
			if name == "question" && lead != nil {
				c.errorf(at, "question-twice", "remove the leading text or the question field",
					"the question has a leading text and a question field")
			}
			isOptions := name == "options" && q.Kind == syntax.Choice
			isLevels := name == "levels" && q.Kind == syntax.Score
			hasCriteria = hasCriteria || isOptions || isLevels
			switch en := en.(type) {
			case *syntax.OptionBlock:
				names, known, _ := c.optionBlock(x, en)
				if isOptions {
					q.Options, q.OptionsKnown = names, known
				}
			case *syntax.LevelBlock:
				c.levelBlock(x, en)
			case *syntax.FieldEntry:
				switch {
				case isOptions:
					c.optionsExpr(x, q, en.Value, en.By)
				case isLevels:
					c.levelsExpr(x, en.Value)
				default:
					c.dataValue(en.Value, c.expr(x, en.Value), "sent to the model")
				}
			}
			paths = append(paths, c.paths(en)...)
		}
	}
	if !hasCriteria && q.Kind != syntax.Noul {
		at := syntax.Node(lead)
		if q.Decl != nil {
			at = q.Decl.Name
		} else if lead == nil && body != nil {
			at = body
		}
		if at != nil {
			if q.Kind == syntax.Choice {
				c.errorf(at, "criteria", "add options { … }", "a choice needs options")
			} else {
				c.errorf(at, "criteria", "add levels { - … }", "a score needs levels")
			}
		}
	}
	q.paths = unique(paths)
}

func unique(xs []string) []string {
	seen := map[string]bool{}
	out := xs[:0]
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// optionBlock checks options { … } and returns the option names as far as
// they are known, whether that is all of them, and the block's value shape.
func (c *checker) optionBlock(x *ctx, b *syntax.OptionBlock) ([]string, bool, *shape) {
	var names []string
	var fields []value.Field
	complete, known := true, true
	seen := map[string]bool{}
	add := func(at syntax.Node, name string, desc value.Value) {
		if seen[name] {
			c.errorf(at, "option-duplicate", "", "option %q appears twice", name)
		}
		seen[name] = true
		names = append(names, name)
		fields = append(fields, value.Field{Name: name, Value: desc})
	}
	for _, en := range b.Entries {
		switch en := en.(type) {
		case *syntax.Option:
			var desc value.Value
			if en.Desc != nil {
				s := c.expr(x, en.Desc)
				c.dataValue(en.Desc, s, "an option's description")
				if s.isKnown() {
					desc = s.val
				} else {
					known = false
				}
			}
			add(en.Name, en.Name.Name, desc)
		case *syntax.FromOptions:
			s := c.expr(x, en.List)
			c.dataValue(en.List, s, "used for options")
			if !s.isKnown() {
				complete, known = false, false
				if s != nil && s.kind != value.Invalid && s.kind != value.List {
					c.errorf(en.List, "options", "", "options from: needs a list of records, found %s", s.describe())
				}
				continue
			}
			opts, err := value.OptionsFrom(s.val, en.By.Name)
			if err != nil {
				c.errorf(en.List, "options", "", "%s", err)
				complete, known = false, false
				continue
			}
			for _, o := range opts {
				add(en, o.Name, o.Value)
			}
		}
	}
	if (complete && len(names) == 0) || len(names) > value.MaxOptions {
		c.errorf(b, "options-count", "", "a choice has 1 to %d options, found %d", value.MaxOptions, len(names))
	}
	if known {
		return names, complete, knownShape(value.NewRecord(fields...))
	}
	return names, complete, kindShape(value.RecordKind)
}

// optionsExpr checks `options: expr` and `options: list by field` (§9.3).
func (c *checker) optionsExpr(x *ctx, q *Question, e syntax.Expr, by *syntax.Ident) {
	s := c.expr(x, e)
	c.dataValue(e, s, "used for options")
	q.Options, q.OptionsKnown = nil, false
	if !s.isKnown() {
		want := value.List
		if by == nil && s != nil && s.kind == value.RecordKind {
			want = value.RecordKind
		}
		if s != nil && s.answer == nil && s.ask == nil && s.kind != value.Invalid && s.kind != want {
			c.errorf(e, "options", "", "options must be a list of names or a record, found %s", s.describe())
		}
		return
	}
	var opts []value.Field
	var err error
	if by != nil {
		opts, err = value.OptionsFrom(s.val, by.Name)
	} else {
		opts, err = value.OptionsOf(s.val)
	}
	if err == nil {
		err = value.CheckOptions(opts)
	}
	if err != nil {
		c.errorf(e, "options", "", "%s", err)
		return
	}
	for _, o := range opts {
		q.Options = append(q.Options, o.Name)
	}
	q.OptionsKnown = true
}

// levelBlock checks levels { - … } (§9.4).
func (c *checker) levelBlock(x *ctx, b *syntax.LevelBlock) (int, *shape) {
	list := make([]value.Value, 0, len(b.Levels))
	known := true
	for _, l := range b.Levels {
		s := c.expr(x, l)
		c.dataValue(l, s, "a level's description")
		if s.isKnown() {
			list = append(list, s.val)
		} else {
			known = false
		}
	}
	if err := value.CheckLevels(len(b.Levels)); err != nil {
		c.errorf(b, "levels-count", "", "%s", err)
	}
	if known {
		return len(b.Levels), knownShape(list)
	}
	return len(b.Levels), kindShape(value.List)
}

// levelsExpr checks `levels: expr`.
func (c *checker) levelsExpr(x *ctx, e syntax.Expr) {
	s := c.expr(x, e)
	c.dataValue(e, s, "used for levels")
	switch {
	case s.isKnown():
		if _, err := value.LevelsOf(s.val); err != nil {
			c.errorf(e, "levels", "", "%s", err)
		}
	case s != nil && s.answer == nil && s.ask == nil && s.kind != value.Invalid && s.kind != value.List:
		c.errorf(e, "levels", "", "levels must be a list, found %s", s.describe())
	}
}

// ---------- State paths (§10.5) ----------

// paths collects the first segments of the state paths written in the
// literal text of a question definition, and in constants it uses.
func (c *checker) paths(n syntax.Node) []string {
	var out []string
	var fromValue func(v value.Value)
	fromValue = func(v value.Value) {
		switch v := v.(type) {
		case string:
			out = append(out, statePaths(v)...)
		case []value.Value:
			for _, e := range v {
				fromValue(e)
			}
		case *value.Record:
			for i := 0; i < v.Len(); i++ {
				_, f := v.At(i)
				fromValue(f)
			}
		}
	}
	var walk func(n syntax.Node)
	walk = func(n syntax.Node) {
		switch n := n.(type) {
		case *syntax.TextLit:
			for _, p := range n.Parts {
				if p.X == nil {
					out = append(out, statePaths(p.Lit)...)
				}
			}
		case *syntax.Ident:
			if sym := c.info.Uses[n]; sym != nil && sym.Kind == SymConst && sym.Const.OK {
				fromValue(sym.Const.Value)
			}
		case *syntax.RecordLit:
			for _, e := range n.Entries {
				walk(e.Value)
			}
		case *syntax.ListLit:
			for _, e := range n.Elems {
				walk(e)
			}
		case *syntax.FieldEntry:
			walk(n.Value)
		case *syntax.OptionBlock:
			for _, e := range n.Entries {
				if o, ok := e.(*syntax.Option); ok && o.Desc != nil {
					walk(o.Desc)
				}
			}
		case *syntax.LevelBlock:
			for _, l := range n.Levels {
				walk(l)
			}
		case *syntax.IfExpr:
			walk(n.Then)
			walk(n.Else)
		}
	}
	walk(n)
	return out
}

// statePaths finds `path` spans in a text and returns their first segments.
func statePaths(s string) []string {
	var out []string
	for {
		i := strings.IndexByte(s, '`')
		if i < 0 {
			return out
		}
		s = s[i+1:]
		j := strings.IndexByte(s, '`')
		if j < 0 {
			return out
		}
		if first, ok := statePath(s[:j]); ok {
			out = append(out, first)
		}
		s = s[j+1:]
	}
}

// statePath matches identifier { "." identifier | "[" digits "]" } and
// returns the first identifier.
func statePath(s string) (string, bool) {
	ident := func(i int) int {
		if i >= len(s) || !(isLetter(s[i])) {
			return -1
		}
		for i < len(s) && (isLetter(s[i]) || s[i] >= '0' && s[i] <= '9') {
			i++
		}
		return i
	}
	i := ident(0)
	if i < 0 {
		return "", false
	}
	first := s[:i]
	for i < len(s) {
		switch s[i] {
		case '.':
			if i = ident(i + 1); i < 0 {
				return "", false
			}
		case '[':
			j := i + 1
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			if j == i+1 || j >= len(s) || s[j] != ']' {
				return "", false
			}
			i = j + 1
		default:
			return "", false
		}
	}
	return first, true
}

func isLetter(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_' }

// statePaths warns about state paths that name no field of the state, when
// the state's fields are known: a record literal, a constant record, or the
// default state.
func (c *checker) statePaths(x *ctx, state syntax.Expr, isDefault bool, qs []*Question, at syntax.Node) {
	var fields []string
	switch {
	case isDefault:
		if x.kind != ctxHandler {
			return
		}
		fields = []string{"message", "context"}
	case state == nil:
		return
	default:
		switch s := state.(type) {
		case *syntax.RecordLit:
			for _, e := range s.Entries {
				fields = append(fields, e.Name.Name)
			}
		case *syntax.Ident:
			sym := c.info.Uses[s]
			if sym == nil || sym.Kind != SymConst || !sym.Const.OK {
				return
			}
			r, ok := sym.Const.Value.(*value.Record)
			if !ok {
				return
			}
			fields = r.Names()
		default:
			return
		}
	}
	has := map[string]bool{}
	for _, f := range fields {
		has[f] = true
	}
	for _, q := range qs {
		for _, p := range q.paths {
			if has[p] {
				continue
			}
			in := "the question"
			if q.Name != "" {
				in = q.Name
			}
			state := "the message being handled has message and context"
			if !isDefault {
				state = "the state has " + joinNames(fields)
			}
			c.warnf(at, "state-path", didYouMean(closest(p, fields)),
				"state path `%s` in %s names no field of the state: %s", p, in, state)
		}
	}
}
