// The wish dispatcher: sends each wish to the agents who could help, and
// tracks the person's mood from wish to wish. It is the program behind the
// demo at jeva.alexna.ca/go/demo.
//
//	go run ./examples/dispatcher                       # the sample wishes
//	go run ./examples/dispatcher "more money" "a nap"  # your own
//
// With TYPESAFE_API_KEY set it asks Jev; otherwise a scripted model that
// judges by keywords stands in.
package main

import (
	"context"
	"embed"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"strings"
	"sync"

	"github.com/jeva-lang/jeva-go"
	"github.com/jeva-lang/jeva-go/model/jev"
	"github.com/jeva-lang/jeva-go/model/mock"
)

//go:embed dispatcher.jeva
var sources embed.FS

var (
	agents   = []string{"government", "employer", "friends", "partner", "myself"}
	feelings = []string{"happiness", "energy", "stress", "hope"}
)

// Mood is a level from 0 (none) to 4 (very much) per feeling.
type Mood map[string]float64

// Neutral is the mood before the first wish.
var Neutral = Mood{"happiness": 2, "energy": 2, "stress": 2, "hope": 2}

// Outcome is what the dispatcher did with one wish.
type Outcome struct {
	Wish  string
	P     map[string]float64 // per agent: the probability that it could help
	Sent  map[string]bool    // the agents the wish went to
	Mood  Mood               // after the wish
	Sure  map[string]float64 // per feeling: the model's confidence
	Error error
}

// Dispatcher runs the program.
type Dispatcher struct {
	app    *jeva.App
	mu     sync.Mutex
	traces map[string]*jeva.Trace // by message ID, until collected
}

func New(ctx context.Context, rt *jeva.Runtime) (*Dispatcher, error) {
	d := &Dispatcher{traces: map[string]*jeva.Trace{}}
	outputs := map[string]jeva.Output{}
	for _, name := range append(slicesClone(agents), "feeling") {
		outputs[name] = jeva.OutputFunc(func(context.Context, jeva.Emission) error { return nil })
	}
	app, err := rt.Load(ctx, "dispatcher", jeva.AppConfig{
		Sources: sources,
		Main:    "dispatcher.jeva",
		Outputs: outputs,
		Workers: 8, // wishes of different visitors run in parallel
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
func (d *Dispatcher) Dispatch(ctx context.Context, wish string, before Mood) Outcome {
	out := Outcome{Wish: wish, P: map[string]float64{}, Sent: map[string]bool{}, Mood: Mood{}, Sure: map[string]float64{}}
	ctxValue := map[string]any{}
	for k, v := range before {
		ctxValue[k] = v
	}
	res, err := d.app.Handle(ctx, "wish", jeva.Message{Body: wish, Context: ctxValue})
	if res != nil {
		d.mu.Lock()
		t := d.traces[res.Message.ID]
		delete(d.traces, res.Message.ID)
		d.mu.Unlock()
		if t != nil {
			readTrace(t, &out)
		}
		for _, e := range res.Emissions {
			if e.Output == "feeling" {
				r := e.Value.(*jeva.Record)
				for _, f := range feelings {
					v, _ := r.Get(f)
					out.Mood[f], _ = v.(float64)
				}
			} else {
				out.Sent[e.Output] = true
			}
		}
	}
	out.Error = err
	return out
}

// readTrace takes every agent's probability and every feeling's confidence
// from the model step of the run.
func readTrace(t *jeva.Trace, out *Outcome) {
	for _, s := range t.Steps {
		if s.Model == nil || s.Model.Response == nil {
			continue
		}
		for i, q := range s.Model.Request.Questions {
			a := s.Model.Response.Answers[i]
			switch q.Kind {
			case jeva.Noul:
				out.P[q.Name] = a.P
			case jeva.Score:
				out.Sure[q.Name] = a.Confidence
			}
		}
	}
}

func main() {
	ctx := context.Background()
	wishes := os.Args[1:]
	if len(wishes) == 0 {
		wishes = samples
	}
	if err := run(ctx, os.Stdout, model(), wishes); err != nil {
		log.Fatal(err)
	}
}

var samples = []string{
	"more money",
	"a promotion",
	"to see my friends more often",
	"to lose ten kilos",
	"a cheaper apartment",
	"to feel loved",
	"the neighbours to stop partying every night",
	"to learn the guitar",
	"free healthcare",
	"a baby",
	"to quit my job",
	"a long holiday by the sea",
}

func run(ctx context.Context, w io.Writer, m jeva.Model, wishes []string) error {
	rt := jeva.New(jeva.Options{Model: m})
	defer rt.Close(ctx)
	d, err := New(ctx, rt)
	if err != nil {
		return err
	}
	mood := Neutral
	for _, wish := range wishes {
		o := d.Dispatch(ctx, wish, mood)
		if o.Error != nil {
			return o.Error
		}
		fmt.Fprintf(w, "I want %s\n", wish)
		for _, a := range agents {
			mark := " "
			if o.Sent[a] {
				mark = "→"
			}
			fmt.Fprintf(w, "  %s %-10s %4.2f\n", mark, a, o.P[a])
		}
		var parts []string
		for _, f := range feelings {
			parts = append(parts, fmt.Sprintf("%s %.1f", f, o.Mood[f]))
		}
		fmt.Fprintf(w, "  mood: %s\n\n", strings.Join(parts, ", "))
		mood = o.Mood
	}
	return nil
}

func model() jeva.Model {
	if key := os.Getenv("TYPESAFE_API_KEY"); key != "" {
		return jev.New(jev.Options{APIKey: key, Model: "jev-latest"})
	}
	return scripted()
}

// scripted judges by keywords: enough to show the flow without a model.
func scripted() jeva.Model {
	words := map[string][]string{
		"government": {"healthcare", "neighbours", "tax", "law", "school", "apartment"},
		"employer":   {"money", "promotion", "job", "holiday", "raise"},
		"friends":    {"friends", "guitar", "party", "fun"},
		"partner":    {"loved", "baby", "holiday", "home"},
		"myself":     {"money", "lose", "learn", "guitar", "quit", "friends", "apartment"},
	}
	moods := map[string]map[string]float64{ // how a wish moves each feeling
		"happiness": {"loved": -0.5, "quit": -0.8, "holiday": 0.3, "baby": 0.5},
		"energy":    {"holiday": -0.5, "learn": 0.6, "lose": 0.4, "quit": -0.4},
		"stress":    {"money": 0.6, "neighbours": 0.8, "quit": 0.9, "cheaper": 0.6, "holiday": 0.4},
		"hope":      {"promotion": 0.5, "baby": 0.7, "learn": 0.4, "quit": -0.3},
	}
	return mock.Func(func(q jeva.Question, state jeva.Value) jeva.Answer {
		s := state.(*jeva.Record)
		msg, _ := s.Get("message")
		wish := strings.ToLower(msg.(string))
		instr := fmt.Sprint(q.Instructions)
		switch q.Kind {
		case jeva.Noul:
			for agent, ws := range words {
				if strings.Contains(instr, agentText[agent]) {
					for _, k := range ws {
						if strings.Contains(wish, k) {
							return mock.Noul(0.86)
						}
					}
					return mock.Noul(0.12)
				}
			}
		case jeva.Score:
			c, _ := s.Get("context")
			before, _ := c.(*jeva.Record)
			for f, ws := range moods {
				if !strings.Contains(instr, "How much "+f+" ") {
					continue
				}
				v, _ := before.Get(f)
				level, _ := v.(float64)
				for k, d := range ws {
					if strings.Contains(wish, k) {
						level += d
					}
				}
				level = math.Round(math.Max(0, math.Min(4, level))*10) / 10
				return mock.Score(level, 0.8)
			}
		}
		return jeva.Answer{}
	})
}

// agentText is how the program names each agent in its question.
var agentText = map[string]string{
	"government": "the government", "employer": "their employer", "friends": "their friends",
	"partner": "their partner", "myself": "they themselves",
}

func slicesClone(s []string) []string { return append([]string(nil), s...) }
