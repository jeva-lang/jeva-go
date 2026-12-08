package mock

import (
	"context"
	"slices"
	"testing"

	"github.com/jeva-lang/jeva-go"
)

func TestAnswers(t *testing.T) {
	choice := jeva.Question{Name: "route", Kind: jeva.Choice, Options: []jeva.Option{{Name: "a"}, {Name: "b"}, {Name: "c"}}}
	score := jeva.Question{Name: "heat", Kind: jeva.Score, Levels: []jeva.Value{"low", "mid", "high"}}
	noul := jeva.Question{Name: "noul", Kind: jeva.Noul}
	req := &jeva.ModelRequest{Questions: []jeva.Question{choice, score, noul}}

	m := New(map[string]jeva.Answer{"route": Choice("b", 0.8), "heat": Score(1.25, 0.9)})
	resp, err := m.Ask(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	a := resp.Answers
	if a[0].Choice != "b" || !slices.Equal(a[0].Probabilities, []float64{0.09999999999999998, 0.8, 0.09999999999999998}) {
		t.Errorf("choice %+v", a[0])
	}
	if !slices.Equal(a[1].Probabilities, []float64{0, 0.75, 0.25}) {
		t.Errorf("score %+v", a[1])
	}
	if a[2].P != 0.5 {
		t.Errorf("noul default %+v", a[2])
	}
	if len(m.Requests()) != 1 {
		t.Error("requests")
	}

	d, _ := New(nil).Ask(context.Background(), req)
	if d.Answers[0].Choice != "a" || d.Answers[0].Confidence != 1 || d.Answers[1].Score != 0 {
		t.Errorf("defaults %+v", d.Answers)
	}
	f := Func(func(q jeva.Question, _ jeva.Value) jeva.Answer { return Refuse() })
	r, _ := f.Ask(context.Background(), req)
	if !r.Answers[0].Refused || r.Answers[0].Probabilities != nil {
		t.Errorf("func %+v", r.Answers[0])
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Ask(ctx, req); err == nil {
		t.Error("a cancelled request succeeded")
	}
}
