// Package mock is a model with scripted answers, for tests and for running
// programs without a provider.
package mock

import (
	"context"
	"math"
	"sync"

	"github.com/jeva-lang/jeva-go"
)

// Model answers questions from a script. It is safe for concurrent use.
type Model struct {
	mu       sync.Mutex
	answers  map[string]jeva.Answer
	fn       func(q jeva.Question, state jeva.Value) jeva.Answer
	requests []*jeva.ModelRequest
}

// New answers each question by its name. Questions without a scripted
// answer get the default: noul 0.5, the first option, the lowest level,
// both with confidence 1. Inline questions are named after their kind:
// "noul", "choice" or "score".
func New(answers map[string]jeva.Answer) *Model {
	m := &Model{answers: map[string]jeva.Answer{}}
	for n, a := range answers {
		m.answers[n] = a
	}
	return m
}

// Func answers every question with f. Missing probabilities are filled in
// as for New.
func Func(f func(q jeva.Question, state jeva.Value) jeva.Answer) *Model {
	return &Model{fn: f}
}

// Set scripts the answer to a question from now on.
func (m *Model) Set(question string, a jeva.Answer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.answers == nil {
		m.answers = map[string]jeva.Answer{}
	}
	m.answers[question] = a
}

// Requests returns every request received so far, in order.
func (m *Model) Requests() []*jeva.ModelRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*jeva.ModelRequest(nil), m.requests...)
}

// Ask implements jeva.Model.
func (m *Model) Ask(ctx context.Context, r *jeva.ModelRequest) (*jeva.ModelResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.requests = append(m.requests, r)
	fn := m.fn
	resp := &jeva.ModelResponse{Answers: make([]jeva.Answer, len(r.Questions))}
	for i, q := range r.Questions {
		a, ok := jeva.Answer{}, false
		if fn == nil {
			a, ok = m.answers[q.Name]
		}
		m.mu.Unlock()
		if fn != nil {
			a, ok = fn(q, r.State), true
		}
		m.mu.Lock()
		if !ok {
			a = defaultAnswer(q)
		}
		resp.Answers[i] = complete(q, a)
	}
	m.mu.Unlock()
	return resp, nil
}

func defaultAnswer(q jeva.Question) jeva.Answer {
	switch q.Kind {
	case jeva.Noul:
		return Noul(0.5)
	case jeva.Choice:
		if len(q.Options) > 0 {
			return Choice(q.Options[0].Name, 1)
		}
	case jeva.Score:
		return Score(0, 1)
	}
	return jeva.Answer{}
}

// complete fills in the probabilities an answer leaves out, consistently
// with its choice or score.
func complete(q jeva.Question, a jeva.Answer) jeva.Answer {
	if a.Refused || len(a.Probabilities) > 0 {
		return a
	}
	switch q.Kind {
	case jeva.Choice:
		n := len(q.Options)
		p := make([]float64, n)
		rest := 0.0
		if n > 1 {
			rest = (1 - a.Confidence) / float64(n-1)
		}
		for i, o := range q.Options {
			if o.Name == a.Choice {
				p[i] = a.Confidence
			} else {
				p[i] = rest
			}
		}
		a.Probabilities = p
	case jeva.Score:
		n := len(q.Levels)
		if n == 0 || a.Score < 0 || a.Score > float64(n-1) || math.IsNaN(a.Score) {
			return a // the runtime reports the invalid score
		}
		p := make([]float64, n)
		lo := math.Floor(a.Score)
		frac := a.Score - lo
		p[int(lo)] = 1 - frac
		if frac > 0 {
			p[int(lo)+1] = frac
		}
		a.Probabilities = p
	}
	return a
}

// Noul is a noul answer with probability p of yes.
func Noul(p float64) jeva.Answer { return jeva.Answer{P: p} }

// Choice is a choice answer selecting option.
func Choice(option string, confidence float64) jeva.Answer {
	return jeva.Answer{Choice: option, Confidence: confidence}
}

// Score is a score answer: level counts from 0, the lowest level, and may
// fall between levels.
func Score(level, confidence float64) jeva.Answer {
	return jeva.Answer{Score: level, Confidence: confidence}
}

// Refuse is a refusal: a model error in the program (spec §15.3).
func Refuse() jeva.Answer { return jeva.Answer{Refused: true} }
