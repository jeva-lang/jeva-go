package main

import (
	"bytes"
	"context"
	"testing"
)

func TestHello(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), &out, scripted()); err != nil {
		t.Fatal(err)
	}
	want := `In the beginning. Let there be light.
And God saw that it was good. Let there be a firmament in the midst of the waters.
And God saw that it was good. Let the dry land appear, and let the earth bring forth grass.
And God saw that it was good. Let there be lights in the firmament of the heaven.
And God saw that it was good. Let the waters bring forth the moving creature that hath life, and fowl that may fly.
And God saw that it was good. Let the earth bring forth the living creature, and let us make man in our image.
And God saw every thing that he had made, and, behold, it was very good. Now rest.
`
	if out.String() != want {
		t.Errorf("got\n%s", out.String())
	}
}
