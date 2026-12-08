// Package httpjson is the HTTP client shared by the model providers: JSON
// requests with a bound on requests in flight, retries of transient
// failures, and errors that say what the API answered.
package httpjson

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Options configure a Client.
type Options struct {
	Name          string       // the provider's name, for errors
	Client        *http.Client // nil: a client with sane defaults
	Headers       http.Header  // added to every request
	MaxConcurrent int          // requests in flight; 0: 8
	Retries       int          // retries after the first attempt; 0: 2; negative: none
}

// Client posts JSON and decodes JSON.
type Client struct {
	name    string
	http    *http.Client
	headers http.Header
	sem     chan struct{}
	retries int
	backoff time.Duration
}

// MaxResponse bounds the size of a response body.
const MaxResponse = 16 << 20

func New(o Options) *Client {
	if o.MaxConcurrent <= 0 {
		o.MaxConcurrent = 8
	}
	switch {
	case o.Retries == 0:
		o.Retries = 2
	case o.Retries < 0:
		o.Retries = 0
	}
	if o.Client == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.MaxIdleConnsPerHost = o.MaxConcurrent
		t.ResponseHeaderTimeout = 2 * time.Minute
		o.Client = &http.Client{Transport: t}
	}
	return &Client{name: o.Name, http: o.Client, headers: o.Headers.Clone(),
		sem: make(chan struct{}, o.MaxConcurrent), retries: o.Retries, backoff: 250 * time.Millisecond}
}

// SetBackoff sets the first wait between retries, for tests.
func (c *Client) SetBackoff(d time.Duration) { c.backoff = d }

// Error is an HTTP error from the API.
type Error struct {
	Provider string
	Status   int    // the HTTP status
	Message  string // the API's explanation, when it gave one
	Body     string // the start of the response body
}

func (e *Error) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Body
	}
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	return fmt.Sprintf("%s: HTTP %d: %s", e.Provider, e.Status, msg)
}

// Temporary reports whether retrying may help: rate limits and server
// errors.
func (e *Error) Temporary() bool {
	return e.Status == http.StatusTooManyRequests || e.Status == http.StatusRequestTimeout || e.Status >= 500
}

// Post sends body as JSON to url and decodes the response into out.
func (c *Client) Post(ctx context.Context, url string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("%s: encoding the request: %w", c.name, err)
	}
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return fmt.Errorf("%s: waiting for a free connection: %w", c.name, ctx.Err())
	}
	wait := c.backoff
	for attempt := 0; ; attempt++ {
		retryAfter, err := c.post(ctx, url, b, out)
		if err == nil {
			return nil
		}
		if attempt >= c.retries || !retryable(ctx, err) {
			if attempt > 0 {
				return fmt.Errorf("%w (after %d attempts)", err, attempt+1)
			}
			return err
		}
		d := wait + rand.N(wait/2+1)
		if retryAfter > d {
			d = retryAfter
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < d {
			return err // no time left to retry
		}
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return err
		}
		wait *= 2
	}
}

func retryable(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	var he *Error
	if errors.As(err, &he) {
		return he.Temporary()
	}
	var ne net.Error
	return errors.As(err, &ne) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
		strings.Contains(err.Error(), "connection reset")
}

func (c *Client) post(ctx context.Context, url string, body []byte, out any) (time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("%s: %w", c.name, err)
	}
	for k, vs := range c.headers {
		req.Header[k] = vs
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "jeva-go")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", c.name, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse+1))
	if err != nil {
		return 0, fmt.Errorf("%s: reading the response: %w", c.name, err)
	}
	if resp.StatusCode/100 != 2 {
		return retryAfter(resp.Header.Get("Retry-After")), apiError(c.name, resp.StatusCode, data)
	}
	if len(data) > MaxResponse {
		return 0, fmt.Errorf("%s: the response is larger than %d bytes", c.name, MaxResponse)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return 0, fmt.Errorf("%s: invalid response: %w", c.name, err)
	}
	return 0, nil
}

func retryAfter(h string) time.Duration {
	if h == "" {
		return 0
	}
	if s, err := strconv.Atoi(h); err == nil && s >= 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		return time.Until(t)
	}
	return 0
}

// apiError reads the explanation of common error bodies:
// {"detail": "..."}, {"detail": {...}}, {"error": {"message": "..."}},
// {"error": "..."} and {"message": "..."}.
func apiError(name string, status int, body []byte) *Error {
	e := &Error{Provider: name, Status: status}
	var x struct {
		Detail  json.RawMessage `json:"detail"`
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if json.Unmarshal(body, &x) == nil {
		var s string
		var inner struct {
			Message string `json:"message"`
		}
		switch {
		case json.Unmarshal(x.Error, &inner) == nil && inner.Message != "":
			e.Message = inner.Message
		case json.Unmarshal(x.Error, &s) == nil && s != "":
			e.Message = s
		case json.Unmarshal(x.Detail, &s) == nil && s != "":
			e.Message = s
		case len(x.Detail) > 0 && string(x.Detail) != "null":
			e.Message = string(x.Detail)
		case x.Message != "":
			e.Message = x.Message
		}
	}
	if e.Message == "" {
		e.Body = string(body)
	}
	e.Message = shorten(e.Message, 500)
	e.Body = shorten(strings.TrimSpace(e.Body), 500)
	return e
}

func shorten(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}

// Text returns a value as text: text as it is, anything else as its JSON
// form.
func Text(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}
