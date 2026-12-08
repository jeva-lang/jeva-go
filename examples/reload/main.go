// Live updates: an app watches its source folder and picks up edits while
// it runs. A broken edit never goes live; the running version keeps
// serving until the file is fixed.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/jeva-lang/jeva-go"
	"github.com/jeva-lang/jeva-go/model/mock"
)

func main() {
	if err := run(context.Background(), os.Stdout); err != nil {
		log.Fatal(err)
	}
}

const greet = `input  inbox
output out

on inbox as name { emit out("%s, ${name}") }
`

func run(ctx context.Context, w io.Writer) error {
	dir, err := os.MkdirTemp("", "jeva-reload")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := write(dir, fmt.Sprintf(greet, "Hello")); err != nil {
		return err
	}

	reloads := make(chan jeva.ReloadEvent, 1)
	rt := jeva.New(jeva.Options{Model: mock.New(nil)})
	defer rt.Close(ctx)
	app, err := rt.Load(ctx, "greeter", jeva.AppConfig{
		Sources:  os.DirFS(dir),
		Watch:    20 * time.Millisecond, // check the files this often
		Outputs:  map[string]jeva.Output{"out": jeva.OutputFunc(func(context.Context, jeva.Emission) error { return nil })},
		OnReload: func(e jeva.ReloadEvent) { reloads <- e },
	})
	if err != nil {
		return err
	}
	greetAda := func(label string) {
		res, err := app.Handle(ctx, "inbox", jeva.Message{Body: "Ada"})
		if err != nil {
			fmt.Fprintf(w, "%-15s %v\n", label+":", err)
			return
		}
		fmt.Fprintf(w, "%-15s %s\n", label+":", res.Emissions[0].Value)
	}

	greetAda("first version")

	// An edit: the watcher notices it and switches once running messages
	// have finished.
	write(dir, fmt.Sprintf(greet, "Good morning"))
	e := <-reloads
	fmt.Fprintf(w, "%-15s %v changed\n", "reloaded:", e.Changed)
	greetAda("second version")

	// A broken edit is reported, and the second version keeps running.
	write(dir, "input inbox\noutput out\non inbox as name { emit out( }\n")
	e = <-reloads
	var ce *jeva.CompileError
	if errors.As(e.Err, &ce) {
		fmt.Fprintf(w, "%-15s %s\n", "not reloaded:", ce.Diagnostics[0])
	}
	greetAda("still second")
	return nil
}

// write replaces main.jeva atomically, so the watcher never reads half a
// file.
func write(dir, src string) error {
	tmp := filepath.Join(dir, ".main.jeva.tmp")
	if err := os.WriteFile(tmp, []byte(src), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "main.jeva"))
}
