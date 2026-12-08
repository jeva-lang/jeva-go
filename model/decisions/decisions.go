// Package decisions is the model provider for the OpenAI Decisions API
// (POST /v1/decisions), served by OpenAI, Azure OpenAI and gateways. The
// mapping follows spec Appendix A.2.
//
// For Azure, set BaseURL to https://<resource>.openai.azure.com/openai,
// Model to the deployment name, and the key as a header instead of APIKey:
//
//	decisions.New(decisions.Options{
//	    BaseURL: "https://my-resource.openai.azure.com/openai",
//	    Model:   "gpt-6-luna",
//	    Headers: http.Header{"Api-Key": {key}},
//	})
package decisions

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
	APIKey        string       // sent as a bearer token; "" when Headers authenticate
	Model         string       // required: the model, or the deployment name on Azure
	BaseURL       string       // "": https://api.openai.com; Azure or a gateway otherwise
	Headers       http.Header  // added to every request, such as Api-Key for Azure
	Client        *http.Client // nil: a client with sane defaults
	MaxConcurrent int          // requests in flight; 0: 8
	Retries       int          // retries of rate limits, server and network errors; 0: 2; negative: none
}

// HTTPError is an error status from the API. Use errors.As to inspect it.
type HTTPError = httpjson.Error

// Model is the Decisions provider. It is safe for concurrent use.
type Model struct {
	model string
	url   string
	c     *httpjson.Client
}

// New creates the provider. It panics if Model is empty, or if neither
// APIKey nor an authentication header is given, since that is a mistake in
// the host's configuration.
func New(o Options) *Model {
	h := o.Headers.Clone()
	if h == nil {
		h = http.Header{}
	}
	if o.APIKey != "" {
		h.Set("Authorization", "Bearer "+o.APIKey)
	}
	if o.Model == "" || (h.Get("Authorization") == "" && h.Get("Api-Key") == "") {
		panic("decisions: Options.Model and an APIKey or authentication header are required")
	}
	if o.BaseURL == "" {
		o.BaseURL = "https://api.openai.com"
	}
	return &Model{
		model: o.Model,
		url:   strings.TrimRight(o.BaseURL, "/") + "/v1/decisions",
		c: httpjson.New(httpjson.Options{Name: "decisions", Client: o.Client, Headers: h,
			MaxConcurrent: o.MaxConcurrent, Retries: o.Retries}),
	}
}

type request struct {
	Model     string     `json:"model"`
	Input     string     `json:"input"`
	Questions []question `json:"questions"`
}

type question struct {
	Type         string   `json:"type"`
	Name         string   `json:"name"`
	Instructions string   `json:"instructions,omitempty"`
	Choices      []choice `json:"choices,omitempty"`
	Levels       []level  `json:"levels,omitempty"`
}

type choice struct {
	Value       string `json:"value"`
	Description string `json:"description,omitempty"`
}

type level struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type response struct {
	Answers []json.RawMessage `json:"answers"`
	Usage   struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

type answer struct {
	Type          string   `json:"type"`
	Name          *string  `json:"name"`
	Probability   *float64 `json:"probability"`
	Choice        *string  `json:"choice"`
	Score         *float64 `json:"score"`
	Confidence    *float64 `json:"confidence"`
	Probabilities []struct {
		Value       json.RawMessage `json:"value"`
		Probability *float64        `json:"probability"`
	} `json:"probabilities"`
}

var kinds = map[jeva.QuestionKind]string{jeva.Noul: "predicate", jeva.Choice: "choice", jeva.Score: "score"}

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
	byName := make(map[string]answer, len(resp.Answers))
	for _, raw := range resp.Answers {
		var a answer
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("decisions: invalid response: %w", err)
		}
		if a.Name == nil {
			return nil, errors.New("decisions: invalid response: an answer without a name")
		}
		byName[*a.Name] = a
	}
	out := &jeva.ModelResponse{Answers: make([]jeva.Answer, len(r.Questions)),
		Usage: jeva.Usage{InputTokens: resp.Usage.InputTokens, OutputTokens: resp.Usage.OutputTokens}}
	for i, q := range r.Questions {
		a, ok := byName[q.Name]
		if !ok {
			return nil, fmt.Errorf("decisions: invalid response: no answer to %q", q.Name)
		}
		if out.Answers[i], err = convert(q, a); err != nil {
			return nil, fmt.Errorf("decisions: invalid response: the answer to %q: %w", q.Name, err)
		}
	}
	return out, nil
}

func (m *Model) request(r *jeva.ModelRequest) (*request, error) {
	req := &request{Model: m.model, Input: httpjson.Text(r.State), Questions: make([]question, len(r.Questions))}
	seen := map[string]bool{}
	for i, q := range r.Questions {
		if seen[q.Name] {
			return nil, fmt.Errorf("decisions: two questions named %q in one request", q.Name)
		}
		seen[q.Name] = true
		dq := question{Type: kinds[q.Kind], Name: q.Name}
		instr := q.Instructions
		switch q.Kind {
		case jeva.Noul:
			if q.Yes != nil || q.No != nil {
				// yes and no become fields of the instructions (A.2).
				r := jeva.NewRecord()
				switch x := instr.(type) {
				case *jeva.Record:
					for n, v := range x.All() {
						r.Set(n, v)
					}
				case nil:
				default:
					r.Set("question", x)
				}
				if q.Yes != nil {
					r.Set("yes", q.Yes)
				}
				if q.No != nil {
					r.Set("no", q.No)
				}
				instr = r
			}
		case jeva.Choice:
			for _, o := range q.Options {
				c := choice{Value: o.Name}
				if o.Description != nil {
					c.Description = httpjson.Text(o.Description)
				}
				dq.Choices = append(dq.Choices, c)
			}
		case jeva.Score:
			for j, l := range q.Levels {
				d := ""
				if l != nil {
					d = httpjson.Text(l)
				}
				dq.Levels = append(dq.Levels, level{Label: strconv.Itoa(j), Description: d})
			}
		default:
			return nil, fmt.Errorf("decisions: question %q has an unknown kind", q.Name)
		}
		if instr != nil {
			dq.Instructions = httpjson.Text(instr)
		}
		req.Questions[i] = dq
	}
	return req, nil
}

func convert(q jeva.Question, a answer) (jeva.Answer, error) {
	if a.Type == "refusal" {
		return jeva.Answer{Refused: true}, nil
	}
	if a.Type != kinds[q.Kind] {
		return jeva.Answer{}, fmt.Errorf("a %q answer to a %s question", a.Type, kinds[q.Kind])
	}
	need := func(name string, p *float64) (float64, error) {
		if p == nil {
			return 0, errors.New("no " + name)
		}
		return *p, nil
	}
	var out jeva.Answer
	var err error
	if q.Kind == jeva.Noul {
		out.P, err = need("probability", a.Probability)
		return out, err
	}
	if out.Confidence, err = need("confidence", a.Confidence); err != nil {
		return out, err
	}
	// Probabilities by option name, or by level number.
	probs := map[string]*float64{}
	for _, p := range a.Probabilities {
		var s string
		var n float64
		switch {
		case json.Unmarshal(p.Value, &s) == nil:
		case json.Unmarshal(p.Value, &n) == nil:
			s = strconv.FormatFloat(n, 'f', -1, 64)
		default:
			return out, fmt.Errorf("a probability for %s", p.Value)
		}
		probs[s] = p.Probability
	}
	if q.Kind == jeva.Choice {
		if a.Choice == nil {
			return out, errors.New("no choice")
		}
		out.Choice = *a.Choice
		out.Probabilities = make([]float64, len(q.Options))
		for i, o := range q.Options {
			if out.Probabilities[i], err = need("probability for "+strconv.Quote(o.Name), probs[o.Name]); err != nil {
				return out, err
			}
		}
		return out, nil
	}
	if out.Score, err = need("score", a.Score); err != nil {
		return out, err
	}
	out.Probabilities = make([]float64, len(q.Levels))
	for i := range q.Levels {
		if out.Probabilities[i], err = need("probability for level "+strconv.Itoa(i), probs[strconv.Itoa(i)]); err != nil {
			return out, err
		}
	}
	return out, nil
}
