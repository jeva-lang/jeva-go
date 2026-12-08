// Support triage: a Jeva program with data, a service, two outputs and
// request-and-response handling. Without TYPESAFE_API_KEY a scripted model
// stands in for Jev.
package main

import (
	"context"
	"embed"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"github.com/jeva-lang/jeva-go"
	"github.com/jeva-lang/jeva-go/model/jev"
	"github.com/jeva-lang/jeva-go/model/mock"
)

//go:embed triage.jeva
var sources embed.FS

// Message is what arrives in the inbox. Go values become Jeva values: this
// struct becomes the record { customer, text }.
type Message struct {
	Customer string `json:"customer"`
	Text     string `json:"text"`
}

type Order struct {
	ID     int    `json:"id"`
	Status string `json:"status"`
	Total  string `json:"total"`
}

// The host's order database.
var db = map[string][]Order{
	"c-17": {{1042, "delivered", "$59.00"}, {1077, "in transit", "$12.50"}},
	"c-23": {{988, "delivered", "$140.00"}},
}

func main() {
	if err := run(context.Background(), os.Stdout, model()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, w io.Writer, m jeva.Model) error {
	rt := jeva.New(jeva.Options{Model: m})
	defer rt.Close(ctx)

	app, err := rt.Load(ctx, "triage", jeva.AppConfig{
		Sources: sources,
		Main:    "triage.jeva",
		Outputs: map[string]jeva.Output{
			"reply":  jeva.OutputFunc(func(context.Context, jeva.Emission) error { return nil }),
			"people": jeva.OutputFunc(func(context.Context, jeva.Emission) error { return nil }),
		},
		Data: map[string]jeva.DataSource{
			// orders("orders of c-17") reads the customer's orders.
			"orders": jeva.DataFunc(func(ctx context.Context, r jeva.DataRequest) (jeva.Value, error) {
				customer := strings.TrimPrefix(r.Text, "orders of ")
				return jeva.ToValue(db[customer]) // no orders is an empty list, never nil
			}),
		},
		Services: map[string]jeva.Service{
			"draft": jeva.ServiceFunc(draft),
		},
		Workers: 4, // messages of different customers run in parallel
	})
	if err != nil {
		return err
	}

	inbox := []Message{
		{"c-17", "I was charged twice for order 1042."},
		{"c-17", "Where is my package? It has been two weeks."},
		{"c-23", "This is the third time!!! Cancel my account."},
		{"c-23", "Do you sell gift cards?"},
	}
	for _, msg := range inbox {
		// Handle waits for the run and returns what it emitted. The key keeps
		// each customer's messages in order.
		res, err := app.Handle(ctx, "inbox", jeva.Message{Body: msg, Key: msg.Customer})
		if err != nil {
			return err
		}
		for _, e := range res.Emissions {
			b, _ := jeva.ToJSON(e.Value)
			fmt.Fprintf(w, "%-6s %s\n", e.Output, b)
		}
	}
	return nil
}

// draft stands in for a reply writer, such as a call to a language model.
func draft(ctx context.Context, r jeva.ServiceRequest) (jeva.Value, error) {
	var in struct {
		Text   string  `json:"text"`
		Orders []Order `json:"orders"`
	}
	if err := jeva.FromValue(r.Value, &in); err != nil {
		return nil, err
	}
	return fmt.Sprintf("About %q: you have %d orders; we are looking into it.", in.Text, len(in.Orders)), nil
}

func model() jeva.Model {
	if key := os.Getenv("TYPESAFE_API_KEY"); key != "" {
		return jev.New(jev.Options{APIKey: key, Model: "jev-latest"})
	}
	return scripted()
}

// scripted judges by keywords, which is enough to show the flow.
func scripted() jeva.Model {
	return mock.Func(func(q jeva.Question, state jeva.Value) jeva.Answer {
		msg, _ := state.(*jeva.Record).Get("message")
		text, _ := msg.(*jeva.Record).Get("text")
		has := func(words ...string) bool {
			for _, w := range words {
				if strings.Contains(strings.ToLower(text.(string)), w) {
					return true
				}
			}
			return false
		}
		switch q.Name {
		case "upset":
			if has("!!!", "cancel") {
				return mock.Noul(0.93)
			}
			return mock.Noul(0.08)
		case "topic":
			switch {
			case has("charged", "refund", "invoice"):
				return mock.Choice("billing", 0.94)
			case has("package", "delivery", "where is"):
				return mock.Choice("shipping", 0.88)
			}
			return mock.Choice("other", 0.55) // not sure: unsure runs
		}
		return jeva.Answer{}
	})
}
