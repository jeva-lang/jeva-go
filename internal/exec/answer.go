package exec

import (
	"fmt"
	"math"

	"github.com/jeva-lang/jeva-go/internal/api"
	"github.com/jeva-lang/jeva-go/internal/value"
)

// Answers are values of a program but not data values (spec §7.1, §11).

// NoulAnswer is the answer to a noul.
type NoulAnswer struct {
	P         float64
	Threshold float64
	Inclusive bool
}

// Passes reports whether the answer passes as a condition (spec §11.1).
func (a *NoulAnswer) Passes() bool {
	if a.Inclusive {
		return a.P >= a.Threshold
	}
	return a.P > a.Threshold
}

// ChoiceAnswer is the answer to a choice.
type ChoiceAnswer struct {
	Value         string
	Confidence    float64
	Probabilities *value.Record // by option, in declared order
	Sure          bool
}

// ScoreAnswer is the answer to a score.
type ScoreAnswer struct {
	Value         float64
	Confidence    float64
	Probabilities []Value // by level
	Sure          bool
}

// AskRecord is the result of ask: answers by name, in order.
type AskRecord struct {
	Names   []string
	Answers []Value
}

func (*NoulAnswer) Describe() string   { return "a noul answer" }
func (*ChoiceAnswer) Describe() string { return "a choice answer" }
func (*ScoreAnswer) Describe() string  { return "a score answer" }
func (*AskRecord) Describe() string    { return "the record of answers from ask" }

// field reads a field of an answer or an ask record. ok is false when v is
// neither.
func answerField(at api.Pos, v Value, name string) (Value, bool) {
	switch a := v.(type) {
	case *NoulAnswer:
		if name == "p" {
			return a.P, true
		}
		throw(api.ErrValue, at, "a noul answer has no field %s; its only field is p", name)
	case *ChoiceAnswer:
		switch name {
		case "value":
			return a.Value, true
		case "confidence":
			return a.Confidence, true
		case "probabilities":
			return a.Probabilities, true
		case "sure":
			return a.Sure, true
		}
		throw(api.ErrValue, at, "a choice answer has no field %s; its fields are value, confidence, probabilities and sure", name)
	case *ScoreAnswer:
		switch name {
		case "value":
			return a.Value, true
		case "confidence":
			return a.Confidence, true
		case "probabilities":
			return a.Probabilities, true
		case "sure":
			return a.Sure, true
		}
		throw(api.ErrValue, at, "a score answer has no field %s; its fields are value, confidence, probabilities and sure", name)
	case *AskRecord:
		for i, n := range a.Names {
			if n == name {
				return a.Answers[i], true
			}
		}
		throw(api.ErrValue, at, "the ask has no question %s", name)
	}
	return nil, false
}

// ---------- Requests ----------

// pending is one question of a request with what is needed to read its
// answer.
type pending struct {
	q   api.Question
	def *qdef
}

// ask sends one request and turns the response into answers (spec §10.4).
func (r *run) ask(at api.Pos, state Value, qs []pending) []Value {
	dataValue(at, state, "used as the state")
	if r.lim.ModelRequests > 0 && r.requests >= r.lim.ModelRequests {
		throw(api.ErrLimit, at, "more than %d model requests in one run", r.lim.ModelRequests)
	}
	r.requests++
	req := &api.ModelRequest{State: state, Questions: make([]api.Question, len(qs))}
	for i, p := range qs {
		req.Questions[i] = p.q
	}
	resp, err := r.env.Ask(r.ctx, at, req)
	if err != nil {
		fail(api.ErrModel, at, "model request", err)
	}
	if resp == nil || len(resp.Answers) != len(qs) {
		n := 0
		if resp != nil {
			n = len(resp.Answers)
		}
		throw(api.ErrModel, at, "invalid response: %d answers to %d questions", n, len(qs))
	}
	out := make([]Value, len(qs))
	for i, p := range qs {
		a, err := p.def.answer(&p.q, resp.Answers[i])
		if err != nil {
			throw(api.ErrModel, at, "%s", err)
		}
		out[i] = a
	}
	return out
}

func unit(x float64) bool { return x >= 0 && x <= 1 && !math.IsNaN(x) }

// answer checks a provider's answer and turns it into a Jeva answer
// (spec Appendix A: an invalid response is a model error).
func (d *qdef) answer(q *api.Question, a api.Answer) (Value, error) {
	name := q.Name
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("invalid answer to %s: %s", name, fmt.Sprintf(format, args...))
	}
	if a.Refused {
		return nil, fmt.Errorf("the model refused to answer %s", name)
	}
	sure := func(conf float64) bool {
		if !d.confidence {
			return true
		}
		if d.inclusive {
			return conf >= d.threshold
		}
		return conf > d.threshold
	}
	switch q.Kind {
	case api.Noul:
		if !unit(a.P) {
			return nil, invalid("probability %v is not between 0 and 1", a.P)
		}
		return &NoulAnswer{P: a.P, Threshold: d.threshold, Inclusive: d.inclusive}, nil

	case api.Choice:
		if !unit(a.Confidence) {
			return nil, invalid("confidence %v is not between 0 and 1", a.Confidence)
		}
		found := false
		for _, o := range q.Options {
			if o.Name == a.Choice {
				found = true
				break
			}
		}
		if !found {
			return nil, invalid("%q is not one of its options", a.Choice)
		}
		if len(a.Probabilities) != len(q.Options) {
			return nil, invalid("%d probabilities for %d options", len(a.Probabilities), len(q.Options))
		}
		probs := value.NewRecord()
		for i, o := range q.Options {
			if !unit(a.Probabilities[i]) {
				return nil, invalid("the probability of %q is not between 0 and 1", o.Name)
			}
			probs.Set(o.Name, a.Probabilities[i])
		}
		return &ChoiceAnswer{Value: a.Choice, Confidence: a.Confidence, Probabilities: probs, Sure: sure(a.Confidence)}, nil

	case api.Score:
		n := len(q.Levels)
		if !unit(a.Confidence) {
			return nil, invalid("confidence %v is not between 0 and 1", a.Confidence)
		}
		if math.IsNaN(a.Score) || a.Score < 0 || a.Score > float64(n-1) {
			return nil, invalid("score %v is outside 0 to %d", a.Score, n-1)
		}
		if len(a.Probabilities) != n {
			return nil, invalid("%d probabilities for %d levels", len(a.Probabilities), n)
		}
		probs := make([]Value, n)
		for i, p := range a.Probabilities {
			if !unit(p) {
				return nil, invalid("the probability of level %d is not between 0 and 1", i)
			}
			probs[i] = p
		}
		return &ScoreAnswer{Value: a.Score, Confidence: a.Confidence, Probabilities: probs, Sure: sure(a.Confidence)}, nil
	}
	return nil, invalid("unknown kind %v", q.Kind)
}
