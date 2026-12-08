// Hello, world: the genesis program, run over seven mornings.
//
// Each morning God looks at the world and speaks; the angels carry out the
// word, and the world grows by one work. Without TYPESAFE_API_KEY a scripted
// model stands in for Jev.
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

//go:embed genesis.jeva
var sources embed.FS

// works are what the angels make, day by day.
var works = []string{"light", "a firmament", "dry land and plants", "sun, moon and stars",
	"fish and birds", "beasts and mankind"}

func main() {
	if err := run(context.Background(), os.Stdout, model()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, w io.Writer, m jeva.Model) error {
	rt := jeva.New(jeva.Options{Model: m})
	defer rt.Close(ctx)

	var world []string
	app, err := rt.Load(ctx, "genesis", jeva.AppConfig{
		Sources: sources,
		Main:    "genesis.jeva",
		Outputs: map[string]jeva.Output{
			// The angels carry out the word: the next work is made.
			"angels": jeva.OutputFunc(func(ctx context.Context, e jeva.Emission) error {
				fmt.Fprintln(w, e.Value)
				if len(world) < len(works) {
					world = append(world, works[len(world)])
				}
				return nil
			}),
		},
	})
	if err != nil {
		return err // a *jeva.CompileError lists every problem
	}
	for morning := 1; morning <= 7; morning++ {
		// The context of each morning is the world as it is now.
		if _, err := app.Handle(ctx, "morning", jeva.Message{Context: world}); err != nil {
			return err
		}
	}
	return nil
}

// model is Jev when a key is set, and otherwise a scripted model that looks
// at the world in the state.
func model() jeva.Model {
	if key := os.Getenv("TYPESAFE_API_KEY"); key != "" {
		return jev.New(jev.Options{APIKey: key, Model: "jev-latest"})
	}
	return scripted()
}

func scripted() jeva.Model {
	return mock.Func(func(q jeva.Question, state jeva.Value) jeva.Answer {
		var made []jeva.Value
		if s, ok := state.(*jeva.Record); ok {
			c, _ := s.Get("context")
			made, _ = c.([]jeva.Value)
		}
		switch q.Name {
		case "feeling":
			if len(made) == 0 {
				return mock.Choice("empty", 0.97)
			}
			return mock.Choice("good", 0.9)
		case "exists":
			// "Does the world in `context` contain <thing>?"
			text, _ := q.Instructions.(string)
			thing := strings.TrimSuffix(text[strings.LastIndex(text, "contain ")+len("contain "):], "?")
			for _, x := range made {
				if x == thing {
					return mock.Noul(0.98)
				}
			}
			return mock.Noul(0.03)
		}
		return jeva.Answer{}
	})
}
