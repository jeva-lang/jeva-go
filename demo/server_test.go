package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jeva-lang/jeva-go"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func setup(t *testing.T, jevModel jeva.Model, cfg Config) (*Server, http.Handler) {
	t.Helper()
	ctx := context.Background()
	rt := jeva.New(jeva.Options{Logger: quiet})
	t.Cleanup(func() { rt.Close(ctx) })
	var err error
	if cfg.Scripted, err = New(ctx, rt, "scripted", Scripted(), 2); err != nil {
		t.Fatal(err)
	}
	if jevModel != nil {
		if cfg.Jev, err = New(ctx, rt, "jev", jevModel, 2); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Logger = quiet
	s := NewServer(cfg)
	return s, s.Handler()
}

func post(h http.Handler, body string, header ...string) (*httptest.ResponseRecorder, map[string]any) {
	r := httptest.NewRequest("POST", "/api/demo/wish", strings.NewReader(body))
	r.RemoteAddr = "192.0.2.1:1234"
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

func TestWish(t *testing.T) {
	_, h := setup(t, Scripted(), Config{})
	w, out := post(h, `{"wish":"  more\nmoney ","mood":{"happiness":1,"energy":2,"stress":3,"hope":4}}`)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if out["model"] != "jev" || out["notice"] != nil {
		t.Errorf("model %v notice %v", out["model"], out["notice"])
	}
	agents := out["agents"].([]any)
	if len(agents) != 5 {
		t.Fatalf("agents %v", agents)
	}
	var sent []string
	for _, a := range agents {
		a := a.(map[string]any)
		if a["sent"] == true {
			sent = append(sent, a["name"].(string))
		}
	}
	if strings.Join(sent, ",") != "employer,myself" {
		t.Errorf("sent %v", sent)
	}
	mood := out["mood"].(map[string]any)
	if mood["stress"] != 3.5 || mood["hope"] != 3.7 { // settled, then moved
		t.Errorf("mood %v", mood)
	}
	asked := out["asked"].([]any)
	if len(asked) != 9 || asked[0].(map[string]any)["name"] != "government" {
		t.Errorf("asked %v", asked)
	}
	// The wish reached the model as one line.
	if !strings.Contains(w.Body.String(), `"probabilities"`) {
		t.Errorf("no score probabilities: %s", w.Body)
	}
}

func TestValidation(t *testing.T) {
	_, h := setup(t, nil, Config{MaxWish: 10})
	for _, c := range []struct{ body, want string }{
		{`not json`, "not valid JSON"},
		{`{"wish":"   "}`, "Say what you want"},
		{`{"wish":"far too long a wish"}`, "under 10 characters"},
		{`{"wish":"cake","mood":{"happiness":9,"energy":2,"stress":2,"hope":2}}`, "each from 0 to 4"},
		{`{"wish":"cake","mood":{"happiness":1}}`, "each from 0 to 4"},
		{`{"wish":"` + strings.Repeat("x", 5000) + `"}`, "not valid JSON"},
	} {
		w, out := post(h, c.body)
		if w.Code != 400 || !strings.Contains(out["error"].(string), c.want) {
			t.Errorf("%.40s: %d %v", c.body, w.Code, out)
		}
	}
	// Without Jev, the scripted model answers, with no notice.
	w, out := post(h, `{"wish":"cake"}`)
	if w.Code != 200 || out["model"] != "scripted" || out["notice"] != nil {
		t.Errorf("%d %v", w.Code, out)
	}
	r := httptest.NewRequest("GET", "/api/demo/wish", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", rec.Code)
	}
}

func TestRateLimit(t *testing.T) {
	s, h := setup(t, nil, Config{PerMinute: 3, IPHeader: "X-Real-IP"})
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	for i := range 3 {
		if w, _ := post(h, `{"wish":"cake"}`, "X-Real-IP", "203.0.113.7"); w.Code != 200 {
			t.Fatalf("wish %d: %d", i, w.Code)
		}
	}
	w, _ := post(h, `{"wish":"cake"}`, "X-Real-IP", "203.0.113.7")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Errorf("fourth: %d", w.Code)
	}
	if w, _ := post(h, `{"wish":"cake"}`, "X-Real-IP", "203.0.113.8"); w.Code != 200 {
		t.Errorf("another visitor: %d", w.Code)
	}
	now = now.Add(20 * time.Second) // one token back
	if w, _ := post(h, `{"wish":"cake"}`, "X-Real-IP", "203.0.113.7"); w.Code != 200 {
		t.Errorf("after a while: %d", w.Code)
	}
}

func TestFallbacks(t *testing.T) {
	broken := jeva.ModelFunc(func(context.Context, *jeva.ModelRequest) (*jeva.ModelResponse, error) {
		return nil, errors.New("503 from Jev")
	})
	_, h := setup(t, broken, Config{})
	w, out := post(h, `{"wish":"more money"}`)
	if w.Code != 200 || out["model"] != "scripted" || !strings.Contains(out["notice"].(string), "could not answer") {
		t.Errorf("%d %v", w.Code, out)
	}

	s, h := setup(t, Scripted(), Config{DailyCap: 2})
	day := time.Date(2026, 12, 8, 23, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return day }
	for range 2 {
		if _, out := post(h, `{"wish":"cake"}`); out["model"] != "jev" {
			t.Fatalf("under the cap: %v", out)
		}
	}
	_, out = post(h, `{"wish":"cake"}`)
	if out["model"] != "scripted" || !strings.Contains(out["notice"].(string), "quota") {
		t.Errorf("over the cap: %v", out)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/demo/status", nil))
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"model":"scripted","remaining":0`)) {
		t.Errorf("status %s", rec.Body)
	}
	day = day.Add(2 * time.Hour) // a new UTC day
	if _, out := post(h, `{"wish":"cake"}`); out["model"] != "jev" {
		t.Errorf("next day: %v", out)
	}
}

func TestProgram(t *testing.T) {
	if !strings.Contains(Program(), "on wish as w") {
		t.Error("Program")
	}
}
