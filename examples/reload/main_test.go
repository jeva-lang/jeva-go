package main

import (
	"bytes"
	"context"
	"testing"
)

func TestReload(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	want := `first version:  Hello, Ada
reloaded:       [main.jeva] changed
second version: Good morning, Ada
not reloaded:   main.jeva:3:30: expected an expression, found "}"
still second:   Good morning, Ada
`
	if out.String() != want {
		t.Errorf("got\n%s", out.String())
	}
}
