package main

import (
	"context"
	"testing"

	"github.com/jeva-lang/jeva-go"
)

func TestDispatch(t *testing.T) {
	ctx := context.Background()
	rt := jeva.New(jeva.Options{Model: scripted()})
	defer rt.Close(ctx)
	d, err := New(ctx, rt)
	if err != nil {
		t.Fatal(err)
	}
	o := d.Dispatch(ctx, "more money", Neutral)
	if o.Error != nil {
		t.Fatal(o.Error)
	}
	if !o.Sent["employer"] || !o.Sent["myself"] || len(o.Sent) != 2 {
		t.Errorf("sent to %v", o.Sent)
	}
	if o.P["employer"] != 0.86 || o.P["government"] != 0.12 || len(o.P) != 5 {
		t.Errorf("probabilities %v", o.P)
	}
	if o.Mood["stress"] != 2.6 || o.Mood["happiness"] != 2 || o.Sure["stress"] != 0.8 {
		t.Errorf("mood %v, confidence %v", o.Mood, o.Sure)
	}
	// The mood carries: the next wish starts from it.
	o = d.Dispatch(ctx, "the neighbours to stop partying every night", o.Mood)
	if o.Mood["stress"] != 3.4 {
		t.Errorf("stress %v", o.Mood["stress"])
	}
	// No agent can help: the wish goes to myself.
	o = d.Dispatch(ctx, "a nap", o.Mood)
	if len(o.Sent) != 1 || !o.Sent["myself"] {
		t.Errorf("sent to %v", o.Sent)
	}
}
