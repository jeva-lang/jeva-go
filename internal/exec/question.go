package exec

import (
	"context"

	"github.com/jeva-lang/jeva-go/internal/api"
	"github.com/jeva-lang/jeva-go/internal/check"
	"github.com/jeva-lang/jeva-go/internal/syntax"
	"github.com/jeva-lang/jeva-go/internal/value"
)

// qdef is a compiled question definition.
type qdef struct {
	at         api.Pos
	kind       api.QuestionKind
	threshold  float64
	inclusive  bool
	confidence bool // a confidence threshold: answers may be unsure

	size   int   // frame size of a declared question
	params []int // slots of its parameters

	// build evaluates the definition: everything but the name.
	build func(f *frame) api.Question
	// static is the definition evaluated at compile time, for questions
	// without parameters that read no data (spec §9.5).
	static *api.Question
}

func newQdef(q *check.Question, at syntax.Pos) *qdef {
	d := &qdef{
		at:         pos(at),
		kind:       api.QuestionKind(q.Kind),
		threshold:  q.Threshold,
		inclusive:  q.Inclusive,
		confidence: q.Confidence,
		size:       q.FrameSize,
	}
	for _, p := range q.Params {
		d.params = append(d.params, p.Slot)
	}
	return d
}

type instrField struct {
	name string
	x    expr
	at   api.Pos
}

// questionBody compiles the leading text and body of a question (§9.2).
func (c *compiler) questionBody(d *qdef, lead *syntax.TextLit, body *syntax.QuestionBody) {
	var (
		leadX   expr
		instr   []instrField
		yes, no expr
		options func(f *frame) []value.Field
		levels  func(f *frame) []Value
		yesAt   api.Pos
		noAt    api.Pos
		critAt  = d.at
		kind    = d.kind
	)
	if lead != nil {
		leadX = c.expr(lead)
	}
	if body != nil {
		for _, en := range body.Entries {
			switch en := en.(type) {
			case *syntax.OptionBlock:
				options, critAt = c.optionBlock(en), pos(en.Pos)
			case *syntax.LevelBlock:
				levels, critAt = c.levelBlock(en), pos(en.Pos)
			case *syntax.FieldEntry:
				x, at := c.expr(en.Value), pos(en.Pos)
				switch {
				case kind == api.Noul && en.Name.Name == "yes":
					yes, yesAt = x, at
				case kind == api.Noul && en.Name.Name == "no":
					no, noAt = x, at
				case kind == api.Choice && en.Name.Name == "options":
					critAt = at
					if en.By != nil {
						by := en.By.Name
						options = func(f *frame) []value.Field {
							fs, err := value.OptionsFrom(x(f), by)
							if err != nil {
								throw(api.ErrValue, at, "%s", err)
							}
							return fs
						}
					} else {
						options = func(f *frame) []value.Field {
							fs, err := value.OptionsOf(x(f))
							if err != nil {
								throw(api.ErrValue, at, "%s", err)
							}
							return fs
						}
					}
				case kind == api.Score && en.Name.Name == "levels":
					critAt = at
					levels = func(f *frame) []Value {
						ls, err := value.LevelsOf(x(f))
						if err != nil {
							throw(api.ErrValue, at, "%s", err)
						}
						return ls
					}
				default:
					instr = append(instr, instrField{en.Name.Name, x, at})
				}
			}
		}
	}
	leadAt := d.at
	if lead != nil {
		leadAt = pos(lead.Pos)
	}
	d.build = func(f *frame) api.Question {
		q := api.Question{Kind: kind}
		if len(instr) == 0 {
			if leadX != nil {
				q.Instructions = leadX(f)
			}
		} else {
			r := value.NewRecord()
			if leadX != nil {
				r.Set("question", leadX(f))
			}
			for _, in := range instr {
				v := in.x(f)
				dataValue(in.at, v, "sent to the model")
				r.Set(in.name, v)
			}
			q.Instructions = r
		}
		dataValue(leadAt, q.Instructions, "sent to the model")
		if yes != nil {
			q.Yes = yes(f)
			dataValue(yesAt, q.Yes, "sent to the model")
		}
		if no != nil {
			q.No = no(f)
			dataValue(noAt, q.No, "sent to the model")
		}
		if options != nil {
			q.Options = finishOptions(critAt, options(f))
		}
		if levels != nil {
			q.Levels = finishLevels(critAt, levels(f))
		}
		return q
	}
}

func finishOptions(at api.Pos, fs []value.Field) []api.Option {
	if err := value.CheckOptions(fs); err != nil {
		throw(api.ErrValue, at, "%s", err)
	}
	out := make([]api.Option, len(fs))
	for i, f := range fs {
		dataValue(at, f.Value, "an option's description")
		out[i] = api.Option{Name: f.Name, Description: f.Value}
	}
	return out
}

func finishLevels(at api.Pos, ls []Value) []Value {
	if err := value.CheckLevels(len(ls)); err != nil {
		throw(api.ErrValue, at, "%s", err)
	}
	for _, l := range ls {
		dataValue(at, l, "a level's description")
	}
	return ls
}

// optionBlock compiles options { … } into a function that lists the
// options in order. Duplicates and the count are checked by the user.
func (c *compiler) optionBlock(b *syntax.OptionBlock) func(f *frame) []value.Field {
	type entry struct {
		name string
		desc expr // nil: no description
		list expr // from list by field
		by   string
		at   api.Pos
	}
	var entries []entry
	for _, en := range b.Entries {
		switch en := en.(type) {
		case *syntax.Option:
			e := entry{name: en.Name.Name, at: pos(en.Pos)}
			if en.Desc != nil {
				e.desc = c.expr(en.Desc)
			}
			entries = append(entries, e)
		case *syntax.FromOptions:
			entries = append(entries, entry{list: c.expr(en.List), by: en.By.Name, at: pos(en.Pos)})
		}
	}
	return func(f *frame) []value.Field {
		out := make([]value.Field, 0, len(entries))
		for _, e := range entries {
			switch {
			case e.list != nil:
				fs, err := value.OptionsFrom(e.list(f), e.by)
				if err != nil {
					throw(api.ErrValue, e.at, "%s", err)
				}
				out = append(out, fs...)
			case e.desc != nil:
				out = append(out, value.Field{Name: e.name, Value: e.desc(f)})
			default:
				out = append(out, value.Field{Name: e.name})
			}
		}
		return out
	}
}

func (c *compiler) levelBlock(b *syntax.LevelBlock) func(f *frame) []Value {
	xs := make([]expr, len(b.Levels))
	for i, l := range b.Levels {
		xs[i] = c.expr(l)
	}
	return func(f *frame) []Value {
		out := make([]Value, len(xs))
		for i, x := range xs {
			out[i] = x(f)
		}
		return out
	}
}

// prebuild evaluates a question that has no parameters and reads no data,
// once, at compile time. Its errors are compile errors.
func (c *compiler) prebuild(d *qdef, q *check.Question) {
	defer func() {
		if x := recover(); x != nil {
			e, ok := x.(*Error)
			if !ok {
				panic(x)
			}
			c.errs = append(c.errs, &syntax.Error{Pos: q.Decl.Name.Pos, Code: "question",
				Msg: q.Name + ": " + e.Msg})
		}
	}()
	f := &frame{slots: make([]Value, d.size), r: &run{ctx: context.Background()}}
	built := d.build(f)
	d.static = &built
}

// instance returns a function that evaluates a declared question with
// arguments, about to be asked.
func instance(d *qdef, args []expr, at api.Pos) func(f *frame) api.Question {
	if d.static != nil {
		q := *d.static
		return func(*frame) api.Question { return q }
	}
	return func(f *frame) api.Question {
		nf := &frame{slots: make([]Value, d.size), r: f.r}
		for i, a := range args {
			v := a(f)
			dataValue(at, v, "passed to a question")
			nf.slots[d.params[i]] = v
		}
		return d.build(nf)
	}
}
