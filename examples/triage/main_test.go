package main

import (
	"bytes"
	"context"
	"testing"

	"github.com/jeva-lang/jeva-go"
	"github.com/jeva-lang/jeva-go/model/mock"
)

func TestTriage(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), &out, scripted()); err != nil {
		t.Fatal(err)
	}
	want := `reply  "About \"I was charged twice for order 1042.\": you have 2 orders; we are looking into it."
reply  "About \"Where is my package? It has been two weeks.\": you have 2 orders; we are looking into it."
people {"why":"upset","customer":"c-23","text":"This is the third time!!! Cancel my account."}
people {"why":"unsure of the topic","customer":"c-23","text":"Do you sell gift cards?"}
`
	if out.String() != want {
		t.Errorf("got\n%s", out.String())
	}
}

// TestRouting shows how to test a Jeva program: script the model's answers
// by question name, send a message, and check what was emitted.
func TestRouting(t *testing.T) {
	ctx := context.Background()
	model := mock.New(map[string]jeva.Answer{
		"upset": mock.Noul(0.1),
		"topic": mock.Choice("other", 0.9), // sure this time
	})
	rt := jeva.New(jeva.Options{Model: model})
	defer rt.Close(ctx)
	discard := jeva.OutputFunc(func(context.Context, jeva.Emission) error { return nil })
	app, err := rt.Load(ctx, "triage", jeva.AppConfig{
		Sources:  sources,
		Main:     "triage.jeva",
		Outputs:  map[string]jeva.Output{"reply": discard, "people": discard},
		Data:     map[string]jeva.DataSource{"orders": jeva.DataFunc(func(context.Context, jeva.DataRequest) (jeva.Value, error) { return []jeva.Value{}, nil })},
		Services: map[string]jeva.Service{"draft": jeva.ServiceFunc(draft)},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.Handle(ctx, "inbox", jeva.Message{Body: Message{"c-1", "Hello"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Emissions) != 1 || res.Emissions[0].Output != "people" {
		t.Fatalf("emitted %+v", res.Emissions)
	}
	why, _ := res.Emissions[0].Value.(*jeva.Record).Get("why")
	if why != "other topic" {
		t.Errorf("why = %v", why)
	}
	// Both questions were asked, about the default state { message }.
	if n := len(model.Requests()); n != 2 {
		t.Errorf("%d model requests", n)
	}
}
