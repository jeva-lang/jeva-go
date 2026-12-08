// Package demo is the wish dispatcher behind jeva.alexna.ca/go/demo: a
// Jeva program that sends a wish to the agents who could help and tracks
// the person's mood, and an HTTP API for the page.
package demo

import (
	"context"
	"embed"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/jeva-lang/jeva-go"
	"github.com/jeva-lang/jeva-go/model/mock"
)

//go:embed dispatcher.jeva
var sources embed.FS

// Program returns the source of the dispatcher program.
func Program() string {
	b, _ := sources.ReadFile("dispatcher.jeva")
	return string(b)
}

var (
	// Agents are the program's outputs for agents, in display order.
	Agents = []string{"government", "employer", "friends", "partner", "myself"}
	// Feelings are the parts of the mood, in display order.
	Feelings = []string{"happiness", "energy", "stress", "hope"}
)

// MaxLevel is the highest level of a feeling: 0 is none, 4 very much.
const MaxLevel = 4

// Mood is a level from 0 to MaxLevel per feeling.
type Mood map[string]float64

// Neutral is the mood before the first wish.
func Neutral() Mood { return Mood{"happiness": 2, "energy": 2, "stress": 2, "hope": 2} }

// Valid reports whether m has every feeling, each within its levels.
func (m Mood) Valid() bool {
	if len(m) != len(Feelings) {
		return false
	}
	for _, f := range Feelings {
		v, ok := m[f]
		if !ok || math.IsNaN(v) || v < 0 || v > MaxLevel {
			return false
		}
	}
	return true
}

// Outcome is what the dispatcher did with one wish.
type Outcome struct {
	P     map[string]float64 // per agent: the probability that it could help
	Sent  []string           // the agents the wish went to, in display order
	Mood  Mood               // after the wish
	Sure  map[string]float64 // per feeling: the model's confidence
	Asked []Asked            // the model request, for the trace
}

// Asked is one question of the model request and its answer.
type Asked struct {
	Name         string     `json:"name"`
	Kind         string     `json:"kind"`
	Instructions jeva.Value `json:"instructions"`
	Criteria     jeva.Value `json:"criteria,omitempty"`
	Answer       jeva.Value `json:"answer"`
}

// Dispatcher runs the program in an app of its own.
type Dispatcher struct {
	app    *jeva.App
	mu     sync.Mutex
	traces map[string]*jeva.Trace // by message ID, until collected
}

// New loads the program into rt as an app named name, answered by m. Up to
// workers wishes run at once.
func New(ctx context.Context, rt *jeva.Runtime, name string, m jeva.Model, workers int) (*Dispatcher, error) {
	d := &Dispatcher{traces: map[string]*jeva.Trace{}}
	outputs := map[string]jeva.Output{}
	for _, o := range append(slices.Clone(Agents), "feeling") {
		outputs[o] = jeva.OutputFunc(func(context.Context, jeva.Emission) error { return nil })
	}
	app, err := rt.Load(ctx, name, jeva.AppConfig{
		Sources: sources,
		Main:    "dispatcher.jeva",
		Model:   m,
		Outputs: outputs,
		Workers: workers,
		OnTrace: func(t *jeva.Trace) {
			d.mu.Lock()
			d.traces[t.Message.ID] = t
			d.mu.Unlock()
		},
	})
	if err != nil {
		return nil, err
	}
	d.app = app
	return d, nil
}

// Dispatch handles one wish, given the mood before it.
func (d *Dispatcher) Dispatch(ctx context.Context, wish string, before Mood) (*Outcome, error) {
	cx := jeva.NewRecord()
	for _, f := range Feelings {
		cx.Set(f, before[f])
	}
	res, err := d.app.Handle(ctx, "wish", jeva.Message{Body: wish, Context: cx})
	if res != nil {
		d.mu.Lock()
		t := d.traces[res.Message.ID]
		delete(d.traces, res.Message.ID)
		d.mu.Unlock()
		if err != nil {
			return nil, err
		}
		out := &Outcome{P: map[string]float64{}, Mood: Mood{}, Sure: map[string]float64{}}
		if t != nil {
			readTrace(t, out)
		}
		sent := map[string]bool{}
		for _, e := range res.Emissions {
			if e.Output != "feeling" {
				sent[e.Output] = true
				continue
			}
			r := e.Value.(*jeva.Record)
			for _, f := range Feelings {
				v, _ := r.Get(f)
				out.Mood[f], _ = v.(float64)
			}
		}
		for _, a := range Agents {
			if sent[a] {
				out.Sent = append(out.Sent, a)
			}
		}
		return out, nil
	}
	return nil, err
}

// readTrace takes the model request of the run: every agent's probability,
// every feeling's confidence, and the questions and answers.
func readTrace(t *jeva.Trace, out *Outcome) {
	for _, s := range t.Steps {
		if s.Model == nil || s.Model.Response == nil {
			continue
		}
		for i, q := range s.Model.Request.Questions {
			a := s.Model.Response.Answers[i]
			asked := Asked{Name: q.Name, Kind: q.Kind.String(), Instructions: q.Instructions}
			switch q.Kind {
			case jeva.Noul:
				out.P[q.Name] = a.P
				asked.Criteria = jeva.NewRecord(jeva.Field{Name: "yes", Value: q.Yes}, jeva.Field{Name: "no", Value: q.No})
				asked.Answer = jeva.NewRecord(jeva.Field{Name: "p", Value: a.P})
			case jeva.Score:
				out.Sure[q.Name] = a.Confidence
				asked.Criteria = q.Levels
				probs := make([]jeva.Value, len(a.Probabilities))
				for i, p := range a.Probabilities {
					probs[i] = p
				}
				asked.Answer = jeva.NewRecord(jeva.Field{Name: "score", Value: a.Score},
					jeva.Field{Name: "confidence", Value: a.Confidence},
					jeva.Field{Name: "probabilities", Value: probs})
			}
			out.Asked = append(out.Asked, asked)
		}
	}
}

// Scripted is a model that judges by keywords: enough to show the flow
// without a real model, and the fallback when Jev cannot be reached.
func Scripted() jeva.Model {
	words := map[string][]string{
		"the government":  {"healthcare", "neighbour", "tax", "law", "school", "apartment", "rent", "road", "pension", "visa"},
		"their employer":  {"money", "promotion", "job", "raise", "salary", "holiday", "vacation", "career", "work"},
		"their friends":   {"friend", "guitar", "party", "fun", "lonely", "company", "advice"},
		"their partner":   {"love", "baby", "holiday", "vacation", "home", "family", "hug", "date"},
		"themselves":      {"money", "lose", "learn", "guitar", "quit", "friend", "apartment", "fit", "sleep", "read", "nap"},
	}
	moods := map[string]map[string]float64{ // how a wish moves each feeling
		"happiness": {"love": -0.5, "lonely": -0.7, "quit": -0.8, "holiday": 0.4, "vacation": 0.4, "baby": 0.5, "party": 0.4},
		"energy":    {"holiday": -0.5, "vacation": -0.5, "sleep": -0.6, "nap": -0.6, "learn": 0.6, "lose": 0.4, "quit": -0.4},
		"stress":    {"money": 0.6, "neighbour": 0.8, "quit": 0.9, "cheaper": 0.6, "rent": 0.6, "holiday": 0.4, "vacation": 0.4},
		"hope":      {"promotion": 0.5, "baby": 0.7, "learn": 0.4, "quit": -0.3, "lonely": -0.4},
	}
	return mock.Func(func(q jeva.Question, state jeva.Value) jeva.Answer {
		s, _ := state.(*jeva.Record)
		if s == nil {
			return jeva.Answer{}
		}
		msg, _ := s.Get("message")
		text, _ := msg.(string)
		wish := strings.ToLower(text)
		instr := fmt.Sprint(q.Instructions)
		switch q.Kind {
		case jeva.Noul:
			for agent, ws := range words {
				if !strings.Contains(instr, "turn to "+agent+" ") {
					continue
				}
				for _, k := range ws {
					if strings.Contains(wish, k) {
						return mock.Noul(0.86)
					}
				}
				return mock.Noul(0.12)
			}
			return mock.Noul(0.12)
		case jeva.Score:
			// The levels run from much less (0) through about the same (2)
			// to much more (4); the program moves the mood by half the
			// distance from 2.
			for f, ws := range moods {
				if !strings.Contains(instr, "change the person's "+f+",") {
					continue
				}
				level := 2.0
				for k, d := range ws {
					if strings.Contains(wish, k) {
						level += 2 * d
					}
				}
				level = math.Round(math.Max(0, math.Min(MaxLevel, level))*10) / 10
				return mock.Score(level, 0.8)
			}
			return mock.Score(2, 0.5)
		}
		return jeva.Answer{}
	})
}
