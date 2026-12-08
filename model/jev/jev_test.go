package jev

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeva-lang/jeva-go"
)

// server answers with the responses in order, the last one repeating, and
// records the request bodies.
type server struct {
	*httptest.Server
	mu        sync.Mutex
	bodies    []string
	responses []reply
	calls     atomic.Int32
}

type reply struct {
	status int
	body   string
	header http.Header
}

func newServer(t *testing.T, responses ...reply) *server {
	s := &server{responses: responses}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" || r.Header.Get("Authorization") != "Bearer key" || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "bad request line or headers", 404)
			return
		}
		b, _ := io.ReadAll(r.Body)
		n := int(s.calls.Add(1)) - 1
		s.mu.Lock()
		s.bodies = append(s.bodies, string(b))
		s.mu.Unlock()
		rep := s.responses[min(n, len(s.responses)-1)]
		for k, v := range rep.header {
			w.Header()[k] = v
		}
		w.WriteHeader(rep.status)
		io.WriteString(w, rep.body)
	}))
	t.Cleanup(s.Close)
	return s
}

func newModel(s *server, o Options) *Model {
	o.APIKey, o.Model, o.BaseURL = "key", "jev-latest", s.URL
	m := New(o)
	m.c.SetBackoff(time.Millisecond)
	return m
}

func rec(kv ...any) *jeva.Record {
	r := jeva.NewRecord()
	for i := 0; i < len(kv); i += 2 {
		r.Set(kv[i].(string), kv[i+1])
	}
	return r
}

var sample = &jeva.ModelRequest{
	State: rec("message", "I was charged twice", "context", nil),
	Questions: []jeva.Question{
		{Name: "spam", Kind: jeva.Noul, Instructions: "Is it spam?", Yes: "Ads", No: nil},
		{Name: "route", Kind: jeva.Choice, Instructions: rec("question", "Who?", "focus", "money"),
			Options: []jeva.Option{{Name: "support", Description: "Help"}, {Name: "billing"}, {Name: "sales", Description: rec("goal", "sell")}}},
		{Name: "heat", Kind: jeva.Score, Instructions: "How heated?", Levels: []jeva.Value{"Calm", 2.0, nil}},
		{Name: "plain", Kind: jeva.Noul},
	},
}

const wantRequest = `{"model":"jev-latest","questions":{` +
	`"heat":{"type":"score","instructions":"How heated?","criteria":["Calm","2",""]},` +
	`"plain":{"type":"noul"},` +
	`"route":{"type":"choice","instructions":{"question":"Who?","focus":"money"},"criteria":{"support":"Help","billing":null,"sales":{"goal":"sell"}}},` +
	`"spam":{"type":"noul","instructions":"Is it spam?","criteria":{"true":"Ads"}}},` +
	`"state":{"message":"I was charged twice","context":null}}`

const goodResponse = `{"model":"jev-1","usage":{"input_tokens":120,"output_tokens":12},"answers":{
	"spam":{"type":"noul","noul":0.98},
	"plain":{"type":"noul","noul":0},
	"route":{"type":"choice","choice":"billing","confidence":0.7,"probabilities":{"sales":0.05,"billing":0.8,"support":0.15}},
	"heat":{"type":"score","score":1.7,"confidence":0.55,"legend":{"0":"Calm","1":"2","2":""},"probabilities":{"0":0.1,"1":0.1,"2":0.8}}}}`

func canonical(t *testing.T, s string) string {
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("%v: %s", err, s)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func TestRequestAndAnswers(t *testing.T) {
	s := newServer(t, reply{200, goodResponse, nil})
	resp, err := newModel(s, Options{}).Ask(context.Background(), sample)
	if err != nil {
		t.Fatal(err)
	}
	if got := canonical(t, s.bodies[0]); got != canonical(t, wantRequest) {
		t.Errorf("request\n got %s\nwant %s", got, canonical(t, wantRequest))
	}
	a := resp.Answers
	if a[0].P != 0.98 || a[3].P != 0 {
		t.Errorf("noul %+v %+v", a[0], a[3])
	}
	if a[1].Choice != "billing" || a[1].Confidence != 0.7 || !equal(a[1].Probabilities, 0.15, 0.8, 0.05) {
		t.Errorf("choice %+v", a[1])
	}
	if a[2].Score != 1.7 || a[2].Confidence != 0.55 || !equal(a[2].Probabilities, 0.1, 0.1, 0.8) {
		t.Errorf("score %+v", a[2])
	}
	if resp.Usage.InputTokens != 120 || resp.Usage.OutputTokens != 12 {
		t.Errorf("usage %+v", resp.Usage)
	}
}

func equal(xs []float64, want ...float64) bool {
	if len(xs) != len(want) {
		return false
	}
	for i := range xs {
		if xs[i] != want[i] {
			return false
		}
	}
	return true
}

func TestStates(t *testing.T) {
	for _, c := range []struct {
		state jeva.Value
		want  string
	}{
		{"text", `"text"`}, {[]jeva.Value{1.0}, `[1]`}, {2.5, `"2.5"`}, {true, `"true"`}, {nil, `"null"`},
	} {
		b, _ := json.Marshal(state(c.state))
		if string(b) != c.want {
			t.Errorf("state %v: %s", c.state, b)
		}
	}
}

func TestInvalidResponses(t *testing.T) {
	q := &jeva.ModelRequest{State: "x", Questions: []jeva.Question{
		{Name: "route", Kind: jeva.Choice, Options: []jeva.Option{{Name: "a"}, {Name: "b"}}},
		{Name: "heat", Kind: jeva.Score, Levels: []jeva.Value{"lo", "hi"}}}}
	heat := `"heat":{"type":"score","score":1,"confidence":1,"probabilities":{"0":0,"1":1}}`
	for _, c := range []struct{ body, want string }{
		{`{"answers":{` + heat + `}}`, `no answer to "route"`},
		{`{"answers":{"route":{"type":"noul","noul":1},` + heat + `}}`, `a "noul" answer to a choice question`},
		{`{"answers":{"route":{"type":"choice","choice":"a","confidence":1,"probabilities":{"a":1}},` + heat + `}}`, `no probability for "b"`},
		{`{"answers":{"route":{"type":"choice","confidence":1,"probabilities":{"a":1,"b":0}},` + heat + `}}`, `no choice`},
		{`{"answers":{"route":{"type":"choice","choice":"a","confidence":1,"probabilities":{"a":1,"b":0}},"heat":{"type":"score","score":1,"confidence":1,"probabilities":{"0":1}}}}`, `no probability for level 1`},
		{`{"answers":{"route":{"type":"choice","choice":"a","probabilities":{"a":1,"b":0}},` + heat + `}}`, `no confidence`},
		{`not json`, `invalid response`},
	} {
		s := newServer(t, reply{200, c.body, nil})
		_, err := newModel(s, Options{}).Ask(context.Background(), q)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.body, err, c.want)
		}
	}
}

func TestErrorsAndRetries(t *testing.T) {
	ctx := context.Background()
	q := &jeva.ModelRequest{State: "x", Questions: []jeva.Question{{Name: "n", Kind: jeva.Noul}}}
	ok := reply{200, `{"answers":{"n":{"type":"noul","noul":0.5}}}`, nil}

	// A client error is not retried, and its detail is reported.
	s := newServer(t, reply{400, `{"detail":"criteria must not be empty"}`, nil})
	_, err := newModel(s, Options{}).Ask(ctx, q)
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 400 || he.Message != "criteria must not be empty" || s.calls.Load() != 1 {
		t.Errorf("400: %v, %d calls", err, s.calls.Load())
	}
	s = newServer(t, reply{422, `{"detail":[{"loc":["body","model"],"msg":"Field required"}]}`, nil})
	if _, err := newModel(s, Options{}).Ask(ctx, q); err == nil || !strings.Contains(err.Error(), "Field required") {
		t.Errorf("422: %v", err)
	}

	// Server errors and rate limits are retried.
	s = newServer(t, reply{503, "overloaded", nil}, reply{429, "", http.Header{"Retry-After": {"0"}}}, ok)
	if _, err := newModel(s, Options{}).Ask(ctx, q); err != nil || s.calls.Load() != 3 {
		t.Errorf("retries: %v, %d calls", err, s.calls.Load())
	}
	s = newServer(t, reply{500, "", nil})
	_, err = newModel(s, Options{Retries: 1}).Ask(ctx, q)
	if !errors.As(err, &he) || he.Status != 500 || !strings.Contains(err.Error(), "after 2 attempts") {
		t.Errorf("exhausted: %v", err)
	}
	s = newServer(t, reply{500, "", nil}, ok)
	if _, err := newModel(s, Options{Retries: -1}).Ask(ctx, q); err == nil || s.calls.Load() != 1 {
		t.Errorf("no retries: %v, %d calls", err, s.calls.Load())
	}

	// A context that ends stops the request.
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body) // so that the server notices the client leaving
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer slow.Close()
	m := New(Options{APIKey: "key", Model: "m", BaseURL: slow.URL})
	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if _, err := m.Ask(short, q); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("timeout: %v", err)
	}
}

func TestMaxConcurrent(t *testing.T) {
	var running, peak atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := running.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(5 * time.Millisecond)
		running.Add(-1)
		io.WriteString(w, `{"answers":{"n":{"type":"noul","noul":0.5}}}`)
	}))
	defer srv.Close()
	m := New(Options{APIKey: "key", Model: "m", BaseURL: srv.URL, MaxConcurrent: 2})
	q := &jeva.ModelRequest{State: "x", Questions: []jeva.Question{{Name: "n", Kind: jeva.Noul}}}
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.Ask(context.Background(), q); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if p := peak.Load(); p != 2 {
		t.Errorf("peak %d", p)
	}
}

func TestWithRuntime(t *testing.T) {
	s := newServer(t, reply{200, `{"answers":{"route":{"type":"choice","choice":"billing","confidence":0.9,"probabilities":{"bug":0.1,"billing":0.9}}},"usage":{"input_tokens":50,"output_tokens":3}}`, nil})
	ctx := context.Background()
	rt := jeva.New(jeva.Options{Model: newModel(s, Options{})})
	defer rt.Close(ctx)
	app, err := rt.Load(ctx, "triage", jeva.AppConfig{
		Sources: jeva.Texts(map[string]string{"main.jeva": `
input inbox
output out
choice route "Where does it go?" {
    options {
        bug:     A defect
        billing: Money
    }
}
on inbox { case (route()) {
    "bug"     => emit out("bug")
    "billing" => emit out("billing")
} }
`}),
		Outputs: map[string]jeva.Output{"out": jeva.OutputFunc(func(context.Context, jeva.Emission) error { return nil })},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.Handle(ctx, "inbox", jeva.Message{Body: "charged twice"})
	if err != nil || res.Emissions[0].Value != "billing" {
		t.Fatalf("%+v %v", res, err)
	}
	want := `{"model":"jev-latest","state":{"message":"charged twice"},"questions":{"route":{"type":"choice","instructions":"Where does it go?","criteria":{"bug":"A defect","billing":"Money"}}}}`
	if got := canonical(t, s.bodies[0]); got != canonical(t, want) {
		t.Errorf("request %s", s.bodies[0])
	}
	if st := app.Stats(); st.InputTokens != 50 || st.OutputTokens != 3 {
		t.Errorf("stats %+v", st)
	}
}

func TestNewPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("no panic without a key")
		}
	}()
	New(Options{Model: "m"})
}
