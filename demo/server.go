package demo

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Config configures the HTTP API.
type Config struct {
	Jev       *Dispatcher   // answered by Jev; nil: always Scripted
	Scripted  *Dispatcher   // answered by the scripted model; required
	DailyCap  int           // Jev requests per UTC day; 0: 2000
	PerMinute int           // wishes per visitor per minute; 0: 10
	IPHeader  string        // a header set by a trusted proxy with the visitor's address, such as X-Real-IP; "": the connection's address
	MaxWish   int           // the longest wish, in characters; 0: 200
	Timeout   time.Duration // one wish; 0: 45s
	Logger    *slog.Logger  // nil: slog.Default()
}

// Server is the API of the demo page:
//
//	POST /api/demo/wish    {"wish": "...", "mood": {...}} → the outcome
//	GET  /api/demo/status  which model answers, and today's remaining quota
//
// It never logs or keeps the text of a wish.
type Server struct {
	cfg Config
	now func() time.Time

	mu      sync.Mutex
	day     string // the UTC day the count is for
	used    int    // Jev requests today
	buckets map[string]*bucket
	swept   time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

func NewServer(cfg Config) *Server {
	if cfg.DailyCap <= 0 {
		cfg.DailyCap = 2000
	}
	if cfg.PerMinute <= 0 {
		cfg.PerMinute = 10
	}
	if cfg.MaxWish <= 0 {
		cfg.MaxWish = 200
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 45 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Server{cfg: cfg, now: time.Now, buckets: map[string]*bucket{}}
}

// Request is the body of POST /api/demo/wish.
type Request struct {
	Wish string `json:"wish"`
	Mood Mood   `json:"mood"` // the mood before the wish; omitted: Neutral
}

// Response is the outcome of a wish.
type Response struct {
	Model      string             `json:"model"` // "jev" or "scripted"
	Notice     string             `json:"notice,omitempty"`
	Agents     []AgentResult      `json:"agents"`
	Mood       Mood               `json:"mood"`
	Confidence map[string]float64 `json:"confidence"`
	Asked      []Asked            `json:"asked"`
	Millis     int64              `json:"millis"`
}

// AgentResult is one agent's part in a wish.
type AgentResult struct {
	Name string  `json:"name"`
	P    float64 `json:"p"`
	Sent bool    `json:"sent"`
}

// Status is the body of GET /api/demo/status.
type Status struct {
	Model     string `json:"model"`
	Remaining int    `json:"remaining"` // Jev requests left today
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/demo/wish", s.wish)
	mux.HandleFunc("GET /api/demo/status", s.status)
	return mux
}

func (s *Server) wish(w http.ResponseWriter, r *http.Request) {
	if !s.allow(s.visitor(r)) {
		w.Header().Set("Retry-After", "10")
		fail(w, http.StatusTooManyRequests, "Too many wishes at once. Wait a few seconds.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var req Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "The request is not valid JSON.")
		return
	}
	wish, msg := s.clean(req.Wish)
	if msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	if req.Mood == nil {
		req.Mood = Neutral()
	}
	if !req.Mood.Valid() {
		fail(w, http.StatusBadRequest, "The mood needs happiness, energy, stress and hope, each from 0 to 4.")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Timeout)
	defer cancel()
	start := s.now()
	resp := &Response{Model: "scripted"}
	var out *Outcome
	var err error
	switch {
	case s.cfg.Jev == nil:
	case !s.spend():
		resp.Notice = "Today's quota of Jev requests is used up, so a scripted model answered. It judges by keywords."
	default:
		out, err = s.cfg.Jev.Dispatch(ctx, wish, req.Mood)
		if err == nil {
			resp.Model = "jev"
			break
		}
		if ctx.Err() != nil && r.Context().Err() != nil {
			return // the visitor left
		}
		s.cfg.Logger.Warn("demo: Jev failed; the scripted model answers", "err", err.Error())
		resp.Notice = "Jev could not answer just now, so a scripted model did. It judges by keywords."
		out = nil
	}
	if out == nil {
		if out, err = s.cfg.Scripted.Dispatch(ctx, wish, req.Mood); err != nil {
			s.cfg.Logger.Error("demo: the scripted model failed", "err", err.Error())
			fail(w, http.StatusInternalServerError, "Something went wrong. Try again.")
			return
		}
	}
	resp.Millis = s.now().Sub(start).Milliseconds()
	resp.Mood, resp.Confidence, resp.Asked = out.Mood, out.Sure, out.Asked
	for _, a := range Agents {
		resp.Agents = append(resp.Agents, AgentResult{Name: a, P: out.P[a], Sent: contains(out.Sent, a)})
	}
	s.cfg.Logger.Info("demo: wish", "model", resp.Model, "sent", len(out.Sent), "millis", resp.Millis)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	st := Status{Model: "scripted"}
	if s.cfg.Jev != nil {
		s.mu.Lock()
		s.rollDay()
		st.Remaining = s.cfg.DailyCap - s.used
		s.mu.Unlock()
		if st.Remaining > 0 {
			st.Model = "jev"
		}
	}
	writeJSON(w, http.StatusOK, st)
}

// clean checks a wish and makes it one line.
func (s *Server) clean(wish string) (string, string) {
	if !utf8.ValidString(wish) {
		return "", "The wish is not valid text."
	}
	wish = strings.Join(strings.FieldsFunc(wish, unicode.IsSpace), " ")
	wish = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, wish)
	switch n := utf8.RuneCountInString(wish); {
	case n == 0:
		return "", "Say what you want."
	case n > s.cfg.MaxWish:
		return "", "Keep it under " + strconv.Itoa(s.cfg.MaxWish) + " characters."
	}
	return wish, ""
}

// spend counts one Jev request against today's cap.
func (s *Server) spend() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rollDay()
	if s.used >= s.cfg.DailyCap {
		return false
	}
	s.used++
	return true
}

func (s *Server) rollDay() {
	if d := s.now().UTC().Format("2006-01-02"); d != s.day {
		s.day, s.used = d, 0
	}
}

// allow takes a token from the visitor's bucket.
func (s *Server) allow(visitor string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if now.Sub(s.swept) > 10*time.Minute {
		for k, b := range s.buckets {
			if now.Sub(b.last) > 10*time.Minute {
				delete(s.buckets, k)
			}
		}
		s.swept = now
	}
	limit := float64(s.cfg.PerMinute)
	b := s.buckets[visitor]
	if b == nil {
		b = &bucket{tokens: limit, last: now}
		s.buckets[visitor] = b
	}
	b.tokens = math.Min(limit, b.tokens+now.Sub(b.last).Minutes()*limit)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (s *Server) visitor(r *http.Request) string {
	if h := s.cfg.IPHeader; h != "" {
		if v := strings.TrimSpace(strings.Split(r.Header.Get(h), ",")[0]); v != "" {
			return v
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil && !errors.Is(err, http.ErrHandlerTimeout) {
		slog.Default().Debug("demo: writing a response", "err", err)
	}
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
