package decisions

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

type server struct {
	*httptest.Server
	mu      sync.Mutex
	bodies  []string
	headers []http.Header
	replies []reply
	calls   atomic.Int32
}

type reply struct {
	status int
	body   string
}

func newServer(t *testing.T, path string, replies ...reply) *server {
	s := &server{replies: replies}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.Error(w, "wrong path "+r.URL.Path, 404)
			return
		}
		b, _ := io.ReadAll(r.Body)
		n := int(s.calls.Add(1)) - 1
		s.mu.Lock()
		s.bodies = append(s.bodies, string(b))
		s.headers = append(s.headers, r.Header.Clone())
		s.mu.Unlock()
		rep := s.replies[min(n, len(s.replies)-1)]
		w.WriteHeader(rep.status)
		io.WriteString(w, rep.body)
	}))
	t.Cleanup(s.Close)
	return s
}

func newModel(s *server, o Options) *Model {
	if o.APIKey == "" && o.Headers == nil {
		o.APIKey = "key"
	}
	if o.BaseURL == "" {
		o.BaseURL = s.URL
	}
	o.Model = "gpt-6-luna"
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

func canonical(t *testing.T, s string) string {
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("%v: %s", err, s)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

var sample = &jeva.ModelRequest{
	State: rec("message", "I was charged twice"),
	Questions: []jeva.Question{
		{Name: "spam", Kind: jeva.Noul, Instructions: "Is it spam?", Yes: "Ads", No: "A real message"},
		{Name: "route", Kind: jeva.Choice, Instructions: rec("question", "Who?", "focus", "money"),
			Options: []jeva.Option{{Name: "support", Description: "Help"}, {Name: "billing"}, {Name: "sales", Description: rec("goal", "sell")}}},
		{Name: "heat", Kind: jeva.Score, Instructions: "How heated?", Levels: []jeva.Value{"Calm", 2.0, nil}},
		{Name: "plain", Kind: jeva.Noul},
		{Name: "ruled", Kind: jeva.Noul, Instructions: rec("rule", "r1"), No: "fine"},
	},
}

const wantRequest = `{"model":"gpt-6-luna","input":"{\"message\":\"I was charged twice\"}","questions":[` +
	`{"type":"predicate","name":"spam","instructions":"{\"question\":\"Is it spam?\",\"yes\":\"Ads\",\"no\":\"A real message\"}"},` +
	`{"type":"choice","name":"route","instructions":"{\"question\":\"Who?\",\"focus\":\"money\"}","choices":[{"value":"support","description":"Help"},{"value":"billing"},{"value":"sales","description":"{\"goal\":\"sell\"}"}]},` +
	`{"type":"score","name":"heat","instructions":"How heated?","levels":[{"label":"0","description":"Calm"},{"label":"1","description":"2"},{"label":"2","description":""}]},` +
	`{"type":"predicate","name":"plain"},` +
	`{"type":"predicate","name":"ruled","instructions":"{\"rule\":\"r1\",\"no\":\"fine\"}"}]}`

// Answers out of order, as matching is by name.
const goodResponse = `{"model":"gpt-6-luna","answers":[
	{"type":"choice","name":"route","choice":"billing","confidence":0.93,"probabilities":[{"value":"sales","probability":0.03},{"value":"billing","probability":0.95},{"value":"support","probability":0.02}]},
	{"type":"predicate","name":"spam","probability":0.95},
	{"type":"score","name":"heat","score":1.1,"confidence":0.55,"probabilities":[{"value":0,"label":"0","probability":0.1},{"value":1,"label":"1","probability":0.7},{"value":2,"label":"2","probability":0.2}]},
	{"type":"predicate","name":"plain","probability":0},
	{"type":"refusal","name":"ruled"}],
	"usage":{"input_tokens":162,"input_tokens_details":{"cached_tokens":0},"output_tokens":4,"total_tokens":166}}`

func TestRequestAndAnswers(t *testing.T) {
	s := newServer(t, "/v1/decisions", reply{200, goodResponse})
	resp, err := newModel(s, Options{}).Ask(context.Background(), sample)
	if err != nil {
		t.Fatal(err)
	}
	if got := canonical(t, s.bodies[0]); got != canonical(t, wantRequest) {
		t.Errorf("request\n got %s\nwant %s", got, canonical(t, wantRequest))
	}
	if s.headers[0].Get("Authorization") != "Bearer key" {
		t.Errorf("auth %v", s.headers[0])
	}
	a := resp.Answers
	if a[0].P != 0.95 || a[3].P != 0 || !a[4].Refused {
		t.Errorf("predicates %+v %+v %+v", a[0], a[3], a[4])
	}
	if a[1].Choice != "billing" || a[1].Confidence != 0.93 || !equal(a[1].Probabilities, 0.02, 0.95, 0.03) {
		t.Errorf("choice %+v", a[1])
	}
	if a[2].Score != 1.1 || a[2].Confidence != 0.55 || !equal(a[2].Probabilities, 0.1, 0.7, 0.2) {
		t.Errorf("score %+v", a[2])
	}
	if resp.Usage.InputTokens != 162 || resp.Usage.OutputTokens != 4 {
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

func TestAzure(t *testing.T) {
	s := newServer(t, "/openai/v1/decisions", reply{200, `{"answers":[{"type":"predicate","name":"n","probability":0.5}]}`})
	m := newModel(s, Options{BaseURL: s.URL + "/openai/", Headers: http.Header{"Api-Key": {"azure-key"}}})
	q := &jeva.ModelRequest{State: "text stays text", Questions: []jeva.Question{{Name: "n", Kind: jeva.Noul, Instructions: "Q?"}}}
	if _, err := m.Ask(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	h := s.headers[0]
	if h.Get("Api-Key") != "azure-key" || h.Get("Authorization") != "" {
		t.Errorf("headers %v", h)
	}
	if !strings.Contains(s.bodies[0], `"input":"text stays text"`) {
		t.Errorf("body %s", s.bodies[0])
	}
}

func TestInvalidResponses(t *testing.T) {
	q := &jeva.ModelRequest{State: "x", Questions: []jeva.Question{
		{Name: "route", Kind: jeva.Choice, Options: []jeva.Option{{Name: "a"}, {Name: "b"}}},
		{Name: "heat", Kind: jeva.Score, Levels: []jeva.Value{"lo", "hi"}}}}
	heat := `{"type":"score","name":"heat","score":1,"confidence":1,"probabilities":[{"value":0,"probability":0},{"value":1,"probability":1}]}`
	for _, c := range []struct{ body, want string }{
		{`{"answers":[` + heat + `]}`, `no answer to "route"`},
		{`{"answers":[{"type":"predicate","name":"route","probability":1},` + heat + `]}`, `a "predicate" answer to a choice question`},
		{`{"answers":[{"type":"choice","name":"route","choice":"a","confidence":1,"probabilities":[{"value":"a","probability":1}]},` + heat + `]}`, `no probability for "b"`},
		{`{"answers":[{"type":"choice","choice":"a"},` + heat + `]}`, `an answer without a name`},
		{`{"answers":[{"type":"choice","name":"route","choice":"a","confidence":1,"probabilities":[{"value":"a","probability":1},{"value":"b","probability":0}]},{"type":"score","name":"heat","score":1,"confidence":1,"probabilities":[{"value":0,"probability":1}]}]}`, `no probability for level 1`},
		{`{"answers":[{"type":"choice","name":"route","choice":"a","confidence":1,"probabilities":[{"value":[],"probability":1}]},` + heat + `]}`, `a probability for []`},
	} {
		s := newServer(t, "/v1/decisions", reply{200, c.body})
		_, err := newModel(s, Options{}).Ask(context.Background(), q)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.body, err, c.want)
		}
	}
}

func TestErrors(t *testing.T) {
	ctx := context.Background()
	q := &jeva.ModelRequest{State: "x", Questions: []jeva.Question{{Name: "n", Kind: jeva.Noul}}}
	s := newServer(t, "/v1/decisions", reply{401, `{"error":{"message":"Incorrect API key provided","type":"invalid_request_error"}}`})
	_, err := newModel(s, Options{}).Ask(ctx, q)
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 401 || he.Message != "Incorrect API key provided" || s.calls.Load() != 1 {
		t.Errorf("401: %v", err)
	}
	s = newServer(t, "/v1/decisions", reply{502, "<html>bad gateway</html>"}, reply{200, `{"answers":[{"type":"predicate","name":"n","probability":1}]}`})
	if _, err := newModel(s, Options{}).Ask(ctx, q); err != nil || s.calls.Load() != 2 {
		t.Errorf("retry: %v %d", err, s.calls.Load())
	}
	dup := &jeva.ModelRequest{State: "x", Questions: []jeva.Question{{Name: "n", Kind: jeva.Noul}, {Name: "n", Kind: jeva.Noul}}}
	if _, err := newModel(s, Options{}).Ask(ctx, dup); err == nil {
		t.Error("duplicate names accepted")
	}
}

func TestWithRuntime(t *testing.T) {
	s := newServer(t, "/v1/decisions", reply{200, `{"answers":[{"type":"refusal","name":"spam"}]}`})
	ctx := context.Background()
	rt := jeva.New(jeva.Options{Model: newModel(s, Options{})})
	defer rt.Close(ctx)
	app, err := rt.Load(ctx, "a", jeva.AppConfig{
		Sources: jeva.Texts(map[string]string{"main.jeva": "input inbox\noutput out\nnoul spam \"Spam?\"\non inbox { if (spam()) { emit out(1) } }\n"}),
		Outputs: map[string]jeva.Output{"out": jeva.OutputFunc(func(context.Context, jeva.Emission) error { return nil })},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.Handle(ctx, "inbox", jeva.Message{Body: "buy now"})
	var re *jeva.RuntimeError
	if !errors.As(err, &re) || re.Kind != jeva.ErrModel || !strings.Contains(re.Message, "refused") {
		t.Errorf("got %v", err)
	}
}

func TestNewPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("no panic without authentication")
		}
	}()
	New(Options{Model: "m"})
}
