package jeva

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Every binding receives a context carrying its timeout. It is cancelled
// when the timeout expires or the app is unloaded. Bindings must be safe for
// concurrent use when an app has several workers, and when one binding
// serves several apps.

// Model answers questions. It receives one request per ask, question call
// or inline question, and turns it into its API's format (spec Appendix A).
type Model interface {
	Ask(ctx context.Context, r *ModelRequest) (*ModelResponse, error)
}

// ModelFunc is a Model that is a function.
type ModelFunc func(ctx context.Context, r *ModelRequest) (*ModelResponse, error)

func (f ModelFunc) Ask(ctx context.Context, r *ModelRequest) (*ModelResponse, error) {
	return f(ctx, r)
}

// Output receives what a program emits on an output.
type Output interface {
	Emit(ctx context.Context, e Emission) error
}

// OutputFunc is an Output that is a function.
type OutputFunc func(ctx context.Context, e Emission) error

func (f OutputFunc) Emit(ctx context.Context, e Emission) error { return f(ctx, e) }

// DataSource answers a program's data reads. It must not return nil: no
// data is "", an empty list or an empty record (spec §8.4). nil is a data
// error.
type DataSource interface {
	Read(ctx context.Context, r DataRequest) (Value, error)
}

// DataFunc is a DataSource that is a function.
type DataFunc func(ctx context.Context, r DataRequest) (Value, error)

func (f DataFunc) Read(ctx context.Context, r DataRequest) (Value, error) { return f(ctx, r) }

// DataRequest is one data read.
type DataRequest struct {
	Source  string // the data name in the program, so one provider can serve several
	Text    string // the program's request text; "" when called without one
	Message MessageInfo
}

// Service is something a program calls with a value and gets a value back.
type Service interface {
	Call(ctx context.Context, r ServiceRequest) (Value, error)
}

// ServiceFunc is a Service that is a function.
type ServiceFunc func(ctx context.Context, r ServiceRequest) (Value, error)

func (f ServiceFunc) Call(ctx context.Context, r ServiceRequest) (Value, error) { return f(ctx, r) }

// ServiceRequest is one service call.
type ServiceRequest struct {
	Service string
	Value   Value
	Message MessageInfo
}

// Resolver binds names that the maps of an AppConfig do not, typically
// names a changed program declares for the first time (api.md §11.3). It
// returns nil and no error for a name it does not bind.
type Resolver interface {
	Output(name string) (Output, error)
	Data(name string) (DataSource, error)
	Service(name string) (Service, error)
}

// Queue replaces the built-in in-memory queue, for example with a durable
// one. Put may be called from many goroutines; Take and Done from the app's
// dispatcher and workers.
type Queue interface {
	Put(ctx context.Context, q Queued) error
	Take(ctx context.Context) (Queued, error) // blocks until a message is available or ctx ends
	Done(ctx context.Context, q Queued) error // the message has finished, successfully or not
}

// TryPutter is implemented by a Queue that can refuse a message at once when
// it is full, for App.TrySend. It returns ErrQueueFull then.
type TryPutter interface {
	TryPut(q Queued) error
}

// Queued is a message waiting in a queue. Its Body and Context are already
// Jeva values and its ID is set.
type Queued struct {
	Input   string
	Message Message
}

// Message is one message for an app's input.
type Message struct {
	Body    any    // the message itself: a Value, or any Go value ToValue accepts
	Context any    // its surroundings; nil when there are none
	ID      string // "": generated
	Key     string // ordering key, used when Workers > 1 (spec §3.4)
}

// Result is what one message's run emitted.
type Result struct {
	Message   MessageInfo
	Emissions []Emission // in the order they were emitted
}

// Emission is one value emitted on an output.
type Emission struct {
	Output  string
	Value   Value
	Message MessageInfo
	Pos     Pos // the emit statement
}

// ---------- Errors ----------

var (
	ErrAppExists    = errors.New("jeva: app already loaded")
	ErrUnknownInput = errors.New("jeva: unknown input")
	ErrQueueFull    = errors.New("jeva: queue full")
	ErrClosed       = errors.New("jeva: closed")
	ErrNoModel      = errors.New("jeva: no model: set AppConfig.Model or Options.Model")
)

// BindError reports bindings that do not match the program.
type BindError struct {
	Missing []string // declared but not bound, such as "output review"
	Unknown []string // bound but not declared, such as "data projcts"
	Errs    []error  // errors from the Resolver
}

func (e *BindError) Error() string {
	var parts []string
	if len(e.Missing) > 0 {
		parts = append(parts, "not bound: "+strings.Join(e.Missing, ", "))
	}
	if len(e.Unknown) > 0 {
		parts = append(parts, "bound but not declared: "+strings.Join(e.Unknown, ", "))
	}
	for _, err := range e.Errs {
		parts = append(parts, err.Error())
	}
	return "jeva: bindings do not match the program: " + strings.Join(parts, "; ")
}

func (e *BindError) Unwrap() []error { return e.Errs }

// RuntimeError is a failed run of a handler (spec §15.2).
type RuntimeError struct {
	Kind    ErrorKind
	Message string
	Pos     Pos         // where in the program
	Run     MessageInfo // which message
	Err     error       // the cause, if any; for errors.Is and errors.As
}

func (e *RuntimeError) Error() string {
	s := fmt.Sprintf("app %s, message %s: %s: %s", e.Run.App, e.Run.ID, e.Kind, e.Message)
	if e.Pos.File != "" {
		s += " (" + e.Pos.String() + ")"
	}
	return s
}

func (e *RuntimeError) Unwrap() error { return e.Err }

// ---------- Traces and stats ----------

// Trace records one run of a handler, for debugging and audit: why did the
// agent do that?
type Trace struct {
	Message  MessageInfo
	Handler  Pos // the handler that ran
	Start    time.Time
	Duration time.Duration
	Steps    []Step
	Err      *RuntimeError // nil when the run succeeded
}

// Step is one effect of a run.
type Step struct {
	Kind     StepKind
	Pos      Pos
	Start    time.Time
	Duration time.Duration
	Name     string // the output, data source or service name; "" for model steps

	// Exactly one group is set, by Kind.
	Model    *ModelStep
	Data     *DataStep
	Service  *ServiceStep
	Emission *Emission

	Err error
}

// StepKind is the kind of a step.
type StepKind int

const (
	StepModel StepKind = iota + 1
	StepData
	StepService
	StepEmit
)

func (k StepKind) String() string {
	switch k {
	case StepModel:
		return "model"
	case StepData:
		return "data"
	case StepService:
		return "service"
	case StepEmit:
		return "emit"
	}
	return "unknown"
}

// ModelStep is a model request and its response.
type ModelStep struct {
	Request  *ModelRequest
	Response *ModelResponse // nil when the request failed
}

// DataStep is a data read.
type DataStep struct {
	Text   string
	Result Value
	Cached bool // answered from the run's cache (spec §8.4)
}

// ServiceStep is a service call.
type ServiceStep struct {
	Value, Reply Value
}

// Stats are an app's counters since it was loaded.
type Stats struct {
	Version                 string // the program live now
	Queued, Running         int
	Handled, Failed         uint64 // messages; a message fails when any of its handlers fails
	Reloads, FailedReloads  uint64
	ModelRequests           uint64
	ModelTime               time.Duration
	InputTokens             uint64
	OutputTokens            uint64
	DataReads, ServiceCalls uint64
	Emissions               uint64
}
