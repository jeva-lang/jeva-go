package jeva

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"time"
)

// Options configure a runtime.
type Options struct {
	Logger   *slog.Logger // nil: slog.Default()
	Model    Model        // default model for apps that set none
	Timeouts Timeouts     // defaults for every app; zero fields use the built-in defaults
	Limits   Limits       // likewise
}

// Timeouts bound the time effects take. A zero field inherits: from Options
// for an app, from the built-in default for Options. There is no infinite
// timeout. Exceeding one is an ErrTimeout runtime error.
type Timeouts struct {
	Run     time.Duration // one whole run of a handler        default 2m
	Model   time.Duration // one model request, with retries   default 30s
	Data    time.Duration // one data read                     default 10s
	Service time.Duration // one service call                  default 30s
	Output  time.Duration // one emission                      default 10s
}

// Limits bound what one run of a handler may do. A zero field inherits, as
// for Timeouts. Exceeding a limit is an ErrLimit runtime error.
type Limits struct {
	ModelRequests int // per run          default 50
	Emissions     int // per run          default 100
	TextBytes     int // largest text     default 1 MiB
}

var (
	defaultTimeouts = Timeouts{Run: 2 * time.Minute, Model: 30 * time.Second, Data: 10 * time.Second,
		Service: 30 * time.Second, Output: 10 * time.Second}
	defaultLimits = Limits{ModelRequests: 50, Emissions: 100, TextBytes: 1 << 20}
)

func (t Timeouts) or(d Timeouts) Timeouts {
	pick := func(a, b time.Duration) time.Duration {
		if a > 0 {
			return a
		}
		return b
	}
	return Timeouts{pick(t.Run, d.Run), pick(t.Model, d.Model), pick(t.Data, d.Data),
		pick(t.Service, d.Service), pick(t.Output, d.Output)}
}

func (l Limits) or(d Limits) Limits {
	pick := func(a, b int) int {
		if a > 0 {
			return a
		}
		return b
	}
	return Limits{pick(l.ModelRequests, d.ModelRequests), pick(l.Emissions, d.Emissions), pick(l.TextBytes, d.TextBytes)}
}

// Runtime holds apps. Usually there is one per process.
type Runtime struct {
	opts   Options
	log    *slog.Logger
	mu     sync.Mutex
	apps   map[string]*App
	closed bool
}

// New creates a runtime. It starts no goroutines until an app is loaded.
func New(opts Options) *Runtime {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	opts.Timeouts = opts.Timeouts.or(defaultTimeouts)
	opts.Limits = opts.Limits.or(defaultLimits)
	return &Runtime{opts: opts, log: opts.Logger, apps: map[string]*App{}}
}

// Load compiles an app's program, checks its bindings, starts its workers,
// and registers it under name. Errors: *CompileError, *BindError,
// ErrNoModel, ErrAppExists, ErrClosed, or an error from Verify.
func (rt *Runtime) Load(ctx context.Context, name string, cfg AppConfig) (*App, error) {
	rt.mu.Lock()
	if rt.closed {
		rt.mu.Unlock()
		return nil, ErrClosed
	}
	if _, ok := rt.apps[name]; ok {
		rt.mu.Unlock()
		return nil, ErrAppExists
	}
	rt.apps[name] = nil // reserved while loading
	rt.mu.Unlock()

	a, err := newApp(ctx, rt, name, cfg)

	rt.mu.Lock()
	defer rt.mu.Unlock()
	if err != nil || rt.closed {
		delete(rt.apps, name)
		if err == nil {
			a.stop(ctx)
			err = ErrClosed
		}
		return nil, err
	}
	rt.apps[name] = a
	return a, nil
}

// App returns a loaded app.
func (rt *Runtime) App(name string) (*App, bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	a := rt.apps[name]
	return a, a != nil
}

// Apps returns the loaded apps, sorted by name.
func (rt *Runtime) Apps() []*App {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	var out []*App
	for _, a := range rt.apps {
		if a != nil {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

// Unload stops the app accepting messages, lets queued and running messages
// finish until ctx ends, and removes it. Runs still going when ctx ends are
// cancelled and fail with ErrTimeout; messages still queued in the built-in
// queue are dropped and logged. A custom Queue keeps its messages.
func (rt *Runtime) Unload(ctx context.Context, name string) error {
	rt.mu.Lock()
	a := rt.apps[name]
	if a == nil {
		rt.mu.Unlock()
		return errors.New("jeva: no app " + name)
	}
	delete(rt.apps, name)
	rt.mu.Unlock()
	return a.stop(ctx)
}

// Close unloads every app, at the same time. After Close, Load returns
// ErrClosed.
func (rt *Runtime) Close(ctx context.Context) error {
	rt.mu.Lock()
	rt.closed = true
	apps := rt.apps
	rt.apps = map[string]*App{}
	rt.mu.Unlock()

	var wg sync.WaitGroup
	errs := make([]error, 0, len(apps))
	var mu sync.Mutex
	for _, a := range apps {
		if a == nil {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := a.stop(ctx); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}
