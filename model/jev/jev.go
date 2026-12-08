// Package jev is the model provider for TypeSafe Jev, through the System One
// API (POST /v1/systemone). The mapping follows spec Appendix A.1.
package jev

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/jeva-lang/jeva-go"
	"github.com/jeva-lang/jeva-go/internal/httpjson"
)

// Options configure the provider.
type Options struct {
	APIKey        string       // required
	Model         string       // required, such as "jev-latest"
	BaseURL       string       // "": https://api.typesafe.ai
	Headers       http.Header  // added to every request
	Client        *http.Client // nil: a client with sane defaults
	MaxConcurrent int          // requests in flight; 0: 8
	Retries       int          // retries of rate limits, server and network errors; 0: 2; negative: none
}

// HTTPError is an error status from the API. Use errors.As to inspect it.
type HTTPError = httpjson.Error

// Model is the Jev provider. It is safe for concurrent use.
type Model struct {
	model string
	url   string
	c     *httpjson.Client
}

// New creates the provider. It panics if APIKey or Model is empty, since
// that is a mistake in the host's configuration.
func New(o Options) *Model {
	if o.APIKey == "" || o.Model == "" {
		panic("jev: Options.APIKey and Options.Model are required")
	}
	if o.BaseURL == "" {
		o.BaseURL = "https://api.typesafe.ai"
	}
	h := o.Headers.Clone()
	if h == nil {
		h = http.Header{}
	}
	h.Set("Authorization", "Bearer "+o.APIKey)
	return &Model{
		model: o.Model,
		url:   strings.TrimRight(o.BaseURL, "/") + "/v1/systemone",
		c: httpjson.New(httpjson.Options{Name: "jev", Client: o.Client, Headers: h,
			MaxConcurrent: o.MaxConcurrent, Retries: o.Retries}),
	}
}

type request struct {
	Model     string              `json:"model"`
	State     any                 `json:"state"`
	Questions map[string]question `json:"questions"`
}

type question struct {
	Type         string `json:"type"`
	Instructions any    `json:"instructions,omitempty"`
	Criteria     any    `json:"criteria,omitempty"`
}

type response struct {
	Answers map[string]json.RawMessage `json:"answers"`
	Usage   struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

type answer struct {
	Type          string              `json:"type"`
	Noul          *float64            `json:"noul"`
	Choice        *string             `json:"choice"`
	Score         *float64            `json:"score"`
	Confidence    *float64            `json:"confidence"`
	Probabilities map[string]*float64 `json:"probabilities"`
}

// Ask implements jeva.Model.
func (m *Model) Ask(ctx context.Context, r *jeva.ModelRequest) (*jeva.ModelResponse, error) {
	req, err := m.request(r)
	if err != nil {
		return nil, err
	}
	var resp response
	if err := m.c.Post(ctx, m.url, req, &resp); err != nil {
		return nil, err
	}
	out := &jeva.ModelResponse{Answers: make([]jeva.Answer, len(r.Questions)),
		Usage: jeva.Usage{InputTokens: resp.Usage.InputTokens, OutputTokens: resp.Usage.OutputTokens}}
	for i, q := range r.Questions {
		raw, ok := resp.Answers[q.Name]
		if !ok {
			return nil, fmt.Errorf("jev: invalid response: no answer to %q", q.Name)
		}
		var a answer
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("jev: invalid response: the answer to %q: %w", q.Name, err)
		}
		if out.Answers[i], err = convert(q, a); err != nil {
			return nil, fmt.Errorf("jev: invalid response: the answer to %q: %w", q.Name, err)
		}
	}
	return out, nil
}

func (m *Model) request(r *jeva.ModelRequest) (*request, error) {
	req := &request{Model: m.model, State: state(r.State), Questions: make(map[string]question, len(r.Questions))}
	for _, q := range r.Questions {
		if _, dup := req.Questions[q.Name]; dup {
			return nil, fmt.Errorf("jev: two questions named %q in one request", q.Name)
		}
		jq := question{Type: q.Kind.String(), Instructions: q.Instructions}
		switch q.Kind {
		case jeva.Noul:
			if q.Yes != nil || q.No != nil {
				c := map[string]any{}
				if q.Yes != nil {
					c["true"] = q.Yes
				}
				if q.No != nil {
					c["false"] = q.No
				}
				jq.Criteria = c
			}
		case jeva.Choice:
			c := jeva.NewRecord()
			for _, o := range q.Options {
				c.Set(o.Name, criterion(o.Description))
			}
			jq.Criteria = c
		case jeva.Score:
			c := make([]any, len(q.Levels))
			for i, l := range q.Levels {
				if l == nil {
					l = ""
				}
				c[i] = criterion(l)
			}
			jq.Criteria = c
		default:
			return nil, fmt.Errorf("jev: question %q has an unknown kind", q.Name)
		}
		req.Questions[q.Name] = jq
	}
	return req, nil
}

// state: Jev accepts text, objects and arrays; other values go as their
// JSON form, as text.
func state(v jeva.Value) any {
	switch v.(type) {
	case string, *jeva.Record, []jeva.Value:
		return v
	}
	return httpjson.Text(v)
}

// criterion: descriptions are text, objects, arrays or null.
func criterion(v jeva.Value) any {
	switch v.(type) {
	case nil, string, *jeva.Record, []jeva.Value:
		return v
	}
	return httpjson.Text(v)
}

func convert(q jeva.Question, a answer) (jeva.Answer, error) {
	if a.Type != q.Kind.String() {
		return jeva.Answer{}, fmt.Errorf("a %q answer to a %s question", a.Type, q.Kind)
	}
	need := func(name string, p *float64) (float64, error) {
		if p == nil {
			return 0, errors.New("no " + name)
		}
		return *p, nil
	}
	var out jeva.Answer
	var err error
	switch q.Kind {
	case jeva.Noul:
		out.P, err = need("noul", a.Noul)
		return out, err
	case jeva.Choice:
		if a.Choice == nil {
			return out, errors.New("no choice")
		}
		out.Choice = *a.Choice
		if out.Confidence, err = need("confidence", a.Confidence); err != nil {
			return out, err
		}
		out.Probabilities = make([]float64, len(q.Options))
		for i, o := range q.Options {
			if out.Probabilities[i], err = need("probability for "+strconv.Quote(o.Name), a.Probabilities[o.Name]); err != nil {
				return out, err
			}
		}
	case jeva.Score:
		if out.Score, err = need("score", a.Score); err != nil {
			return out, err
		}
		if out.Confidence, err = need("confidence", a.Confidence); err != nil {
			return out, err
		}
		out.Probabilities = make([]float64, len(q.Levels))
		for i := range q.Levels {
			if out.Probabilities[i], err = need("probability for level "+strconv.Itoa(i), a.Probabilities[strconv.Itoa(i)]); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}
