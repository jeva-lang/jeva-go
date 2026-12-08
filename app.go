package jeva

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jeva-lang/jeva-go/internal/exec"
)

// AppConfig configures an app.
type AppConfig struct {
	Sources fs.FS  // where program files come from; nil: os.DirFS(".")
	Main    string // the main file; "": "main.jeva"

	Model    Model                 // nil: Options.Model; one of them is required
	Outputs  map[string]Output     // one per declared output
	Data     map[string]DataSource // one per declared data source
	Services map[string]Service    // one per declared service
	Resolver Resolver              // binds names the maps above do not

	Watch  time.Duration        // check the sources this often and reload on change; 0: off
	Verify func(*Program) error // a last check before a new version goes live; nil: none

	Workers   int   // messages running at once; 0: 1, a single stream (spec §3.4)
	QueueSize int   // capacity of the built-in queue; 0: 1000. Fixed at Load.
	Queue     Queue // a custom queue instead of the built-in one. Fixed at Load.

	Timeouts Timeouts     // zero fields inherit from Options
	Limits   Limits       // likewise
	Logger   *slog.Logger // nil: the runtime's logger, with app=<name>

	OnError  func(*RuntimeError) // called after every failed run of a handler
	OnTrace  func(*Trace)        // called after every run of a handler; nil: no tracing
	OnReload func(ReloadEvent)   // called after every reload attempt that changes or fails
}

// ReloadEvent reports a reload or update.
type ReloadEvent struct {
	App      string
	From, To string        // versions; To is "" when the update failed
	Changed  []string      // files that differ from the live version
	Err      error         // *CompileError, *BindError, the Verify error, or nil
	Wait     time.Duration // how long the switch waited for running runs
}

// App is a loaded program with its bindings, queue and workers.
type App struct {
	rt   *Runtime
	name string

	ctx    context.Context // cancelled when the app stops for good
	cancel context.CancelFunc

	live atomic.Pointer[version]
	gate gate

	reloadMu sync.Mutex // serializes reloads; guards cfg and stamps
	cfg      AppConfig
	stamps   map[string]stamp

	queue   Queue
	builtin *memQueue // nil with a custom queue
	slots   slots

	mu       sync.Mutex
	closing  bool
	sending  sync.WaitGroup
	waiters  map[string]chan handled
	keys     map[string][]Queued // keys with a message running → messages waiting for it
	workers  sync.WaitGroup
	stopTake context.CancelFunc
	dispatch chan struct{} // closed when the dispatcher returns
	watching chan struct{} // closed when the watcher returns
	stopped  chan struct{} // closed when stop has finished

	queued, running                    atomic.Int64
	handledN, failedN                  atomic.Uint64
	reloads, failedReloads             atomic.Uint64
	modelRequests, modelTime           atomic.Uint64
	inputTokens, outputTokens          atomic.Uint64
	dataReads, serviceCalls, emissions atomic.Uint64
}

type handled struct {
	res *Result
	err error
}

// version is a program with everything bound: what one message runs on.
type version struct {
	prog     *Program
	model    Model
	outputs  map[string]Output
	data     map[string]DataSource
	services map[string]Service
	timeouts Timeouts
	limits   exec.Limits
	log      *slog.Logger
	onError  func(*RuntimeError)
	onTrace  func(*Trace)
}

func newApp(ctx context.Context, rt *Runtime, name string, cfg AppConfig) (*App, error) {
	cfg = normalize(cfg)
	a := &App{rt: rt, name: name, waiters: map[string]chan handled{}, keys: map[string][]Queued{},
		dispatch: make(chan struct{}), watching: make(chan struct{}), stopped: make(chan struct{})}
	v, snap, err := a.build(cfg)
	if err != nil {
		return nil, err
	}
	a.cfg, a.stamps = cfg, snap.stamps()
	a.live.Store(v)
	for _, w := range v.prog.warnings {
		v.log.Warn("jeva: "+w.Message, "pos", w.Pos.String(), "code", w.Code)
	}
	v.log.Info("jeva: app loaded", "version", v.prog.version, "files", len(v.prog.files))

	a.ctx, a.cancel = context.WithCancel(context.WithoutCancel(ctx))
	takeCtx, stopTake := context.WithCancel(a.ctx)
	a.stopTake = stopTake
	if cfg.Queue != nil {
		a.queue = cfg.Queue
	} else {
		a.builtin = newMemQueue(cfg.QueueSize)
		a.queue = a.builtin
	}
	a.slots.max = cfg.Workers
	go a.dispatcher(takeCtx)
	if cfg.Watch > 0 {
		go a.watch(cfg.Watch)
	} else {
		close(a.watching)
	}
	return a, nil
}

func normalize(cfg AppConfig) AppConfig {
	if cfg.Sources == nil {
		cfg.Sources = os.DirFS(".")
	}
	if cfg.Main == "" {
		cfg.Main = "main.jeva"
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 1
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = 1000
	}
	return cfg
}

// build compiles, binds and verifies a version from cfg's sources.
func (a *App) build(cfg AppConfig) (*version, *snapshot, error) {
	snap := newSnapshot(cfg.Sources)
	prog, err := compile(snap, cfg.Main)
	if err != nil {
		return nil, snap, err
	}
	v, err := a.bind(prog, cfg)
	if err != nil {
		return nil, snap, err
	}
	if cfg.Verify != nil {
		if err := cfg.Verify(prog); err != nil {
			return nil, snap, fmt.Errorf("jeva: verify: %w", err)
		}
	}
	return v, snap, nil
}

func (a *App) bind(p *Program, cfg AppConfig) (*version, error) {
	ropts := a.rt.opts
	v := &version{
		prog:     p,
		model:    cfg.Model,
		outputs:  map[string]Output{},
		data:     map[string]DataSource{},
		services: map[string]Service{},
		timeouts: cfg.Timeouts.or(ropts.Timeouts),
		onError:  cfg.OnError,
		onTrace:  cfg.OnTrace,
		log:      cfg.Logger,
	}
	l := cfg.Limits.or(ropts.Limits)
	v.limits = exec.Limits{ModelRequests: l.ModelRequests, Emissions: l.Emissions, TextBytes: l.TextBytes}
	if v.log == nil {
		v.log = a.rt.log.With("app", a.name)
	}
	if v.model == nil {
		v.model = ropts.Model
	}
	if v.model == nil {
		return nil, ErrNoModel
	}
	be := &BindError{}
	bindAll(be, "output", p.info.Outputs, cfg.Outputs, v.outputs, func(n string) (Output, error) {
		if cfg.Resolver == nil {
			return nil, nil
		}
		return cfg.Resolver.Output(n)
	})
	bindAll(be, "data", p.info.Data, cfg.Data, v.data, func(n string) (DataSource, error) {
		if cfg.Resolver == nil {
			return nil, nil
		}
		return cfg.Resolver.Data(n)
	})
	bindAll(be, "service", p.info.Services, cfg.Services, v.services, func(n string) (Service, error) {
		if cfg.Resolver == nil {
			return nil, nil
		}
		return cfg.Resolver.Service(n)
	})
	if len(be.Missing) > 0 || len(be.Unknown) > 0 || len(be.Errs) > 0 {
		return nil, be
	}
	return v, nil
}

func bindAll[T comparable](be *BindError, kind string, declared []string, given, out map[string]T, resolve func(string) (T, error)) {
	var zero T
	names := map[string]bool{}
	for _, n := range declared {
		names[n] = true
		b := given[n]
		if b == zero {
			r, err := resolve(n)
			if err != nil {
				be.Errs = append(be.Errs, fmt.Errorf("resolving %s %s: %w", kind, n, err))
				continue
			}
			b = r
		}
		if b == zero {
			be.Missing = append(be.Missing, kind+" "+n)
			continue
		}
		out[n] = b
	}
	var unknown []string
	for n := range given {
		if !names[n] {
			unknown = append(unknown, kind+" "+n)
		}
	}
	sort.Strings(unknown)
	be.Unknown = append(be.Unknown, unknown...)
}

// Name returns the app's name.
func (a *App) Name() string { return a.name }

// Program returns the program currently live.
func (a *App) Program() *Program { return a.live.Load().prog }

// Version is the version of the program currently live.
func (a *App) Version() string { return a.live.Load().prog.version }

// Stats returns the app's counters.
func (a *App) Stats() Stats {
	q := a.queued.Load()
	if q < 0 {
		q = 0
	}
	return Stats{
		Version:       a.Version(),
		Queued:        int(q),
		Running:       int(a.running.Load()),
		Handled:       a.handledN.Load(),
		Failed:        a.failedN.Load(),
		Reloads:       a.reloads.Load(),
		FailedReloads: a.failedReloads.Load(),
		ModelRequests: a.modelRequests.Load(),
		ModelTime:     time.Duration(a.modelTime.Load()),
		InputTokens:   a.inputTokens.Load(),
		OutputTokens:  a.outputTokens.Load(),
		DataReads:     a.dataReads.Load(),
		ServiceCalls:  a.serviceCalls.Load(),
		Emissions:     a.emissions.Load(),
	}
}

// ---------- Sending ----------

// Send queues a message for an input and returns. If the queue is full it
// waits until there is room or ctx ends. ctx governs only the waiting: once
// queued, the message runs under the app's own timeouts.
// Errors: ErrUnknownInput, ErrClosed, a conversion error, ctx.Err().
func (a *App) Send(ctx context.Context, input string, m Message) error {
	q, err := a.prepare(input, m)
	if err != nil {
		return err
	}
	return a.put(ctx, q, false)
}

// TrySend is Send without waiting: ErrQueueFull when the queue is full. A
// custom Queue that does not implement TryPutter is waited for as by Send.
func (a *App) TrySend(input string, m Message) error {
	q, err := a.prepare(input, m)
	if err != nil {
		return err
	}
	return a.put(context.Background(), q, true)
}

// Handle queues a message like Send and waits until it has run. It returns
// what the run emitted. If a handler failed, the error is its
// *RuntimeError (several are joined), and the Result still holds what was
// emitted. If ctx ends first, Handle stops waiting and returns ctx.Err();
// the run continues.
func (a *App) Handle(ctx context.Context, input string, m Message) (*Result, error) {
	q, err := a.prepare(input, m)
	if err != nil {
		return nil, err
	}
	ch := make(chan handled, 1)
	id := q.Message.ID
	a.mu.Lock()
	if _, ok := a.waiters[id]; ok {
		a.mu.Unlock()
		return nil, fmt.Errorf("jeva: message ID %q is already being handled", id)
	}
	a.waiters[id] = ch
	a.mu.Unlock()
	if err := a.put(ctx, q, false); err != nil {
		a.dropWaiter(id)
		return nil, err
	}
	select {
	case h := <-ch:
		return h.res, h.err
	case <-ctx.Done():
		a.dropWaiter(id)
		return nil, ctx.Err()
	}
}

func (a *App) dropWaiter(id string) {
	a.mu.Lock()
	delete(a.waiters, id)
	a.mu.Unlock()
}

func (a *App) prepare(input string, m Message) (Queued, error) {
	if !a.live.Load().prog.inputs[input] {
		return Queued{}, fmt.Errorf("%w %q in app %s", ErrUnknownInput, input, a.name)
	}
	body, err := ToValue(m.Body)
	if err != nil {
		return Queued{}, fmt.Errorf("jeva: message body: %w", err)
	}
	cx, err := ToValue(m.Context)
	if err != nil {
		return Queued{}, fmt.Errorf("jeva: message context: %w", err)
	}
	m.Body, m.Context = body, cx
	if m.ID == "" {
		m.ID = newID()
	}
	return Queued{Input: input, Message: m}, nil
}

func newID() string {
	var b [8]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (a *App) put(ctx context.Context, q Queued, try bool) error {
	a.mu.Lock()
	if a.closing {
		a.mu.Unlock()
		return ErrClosed
	}
	a.sending.Add(1)
	a.mu.Unlock()
	defer a.sending.Done()

	a.queued.Add(1)
	var err error
	if tp, ok := a.queue.(TryPutter); ok && try {
		err = tp.TryPut(q)
	} else {
		err = a.queue.Put(ctx, q)
	}
	if err != nil {
		a.queued.Add(-1)
	}
	return err
}

// ---------- Dispatching ----------

// dispatcher takes messages from the queue while a worker slot is free.
// A message whose key has a message running waits for it, keeping its slot,
// so messages with one key run in order (spec §3.4).
func (a *App) dispatcher(ctx context.Context) {
	defer close(a.dispatch)
	backoff := 10 * time.Millisecond
	for {
		if err := a.slots.acquire(ctx); err != nil {
			return
		}
		q, err := a.queue.Take(ctx)
		if err != nil {
			a.slots.release()
			if errors.Is(err, errDrained) || ctx.Err() != nil {
				return
			}
			a.live.Load().log.Error("jeva: taking a message from the queue failed", "err", err)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			backoff = min(2*backoff, 5*time.Second)
			continue
		}
		backoff = 10 * time.Millisecond
		if k := q.Message.Key; k != "" {
			a.mu.Lock()
			if waiting, busy := a.keys[k]; busy {
				a.keys[k] = append(waiting, q)
				a.mu.Unlock()
				continue
			}
			a.keys[k] = nil
			a.mu.Unlock()
		}
		a.workers.Add(1)
		go a.work(q)
	}
}

func (a *App) work(q Queued) {
	defer a.workers.Done()
	for {
		a.handle(q)
		dctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), 10*time.Second)
		if err := a.queue.Done(dctx, q); err != nil {
			a.live.Load().log.Error("jeva: marking a message done failed", "message_id", q.Message.ID, "err", err)
		}
		cancel()
		k := q.Message.Key
		if k == "" {
			a.slots.release()
			return
		}
		a.mu.Lock()
		waiting := a.keys[k]
		if len(waiting) == 0 {
			delete(a.keys, k)
			a.mu.Unlock()
			a.slots.release()
			return
		}
		q = waiting[0]
		a.keys[k] = waiting[1:]
		a.mu.Unlock()
		a.slots.release() // the slot q held while it waited
	}
}

// ---------- Stopping ----------

// stop stops intake, lets queued and running messages finish until ctx
// ends, then cancels whatever still runs.
func (a *App) stop(ctx context.Context) error {
	a.mu.Lock()
	if a.closing {
		a.mu.Unlock()
		select {
		case <-a.stopped:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	a.closing = true
	a.mu.Unlock()
	defer close(a.stopped)

	if a.builtin != nil {
		a.builtin.close()
		a.sending.Wait()
		a.builtin.startDrain()
	} else {
		a.sending.Wait()
		a.stopTake()
	}
	done := make(chan struct{})
	go func() {
		<-a.dispatch
		a.workers.Wait()
		close(done)
	}()
	var err error
	select {
	case <-done:
	case <-ctx.Done():
		err = ctx.Err()
		a.cancel()
		<-done
	}
	a.cancel()
	<-a.watching

	a.mu.Lock()
	for id, ch := range a.waiters {
		ch <- handled{err: ErrClosed}
		delete(a.waiters, id)
	}
	a.mu.Unlock()
	if a.builtin != nil {
		if n := len(a.builtin.ch); n > 0 {
			a.live.Load().log.Warn("jeva: app stopped with messages still queued; they are dropped", "dropped", n)
		}
	}
	a.live.Load().log.Info("jeva: app unloaded")
	return err
}
