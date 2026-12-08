# jeva-go API

**Status:** the `jeva` package and the models (`model/jev`,
`model/decisions`, `model/mock`) are implemented as described here. The
other packages of §12 are not written yet.

This is the public API of `github.com/jeva-lang/jeva-go`, written as Go
declarations with their documentation. Method bodies and unexported fields
are left out. The reasons behind it are in [design.md](design.md).

Contents:

1. [Programs](#1-programs)
2. [The runtime](#2-the-runtime)
3. [Apps](#3-apps)
4. [Messages and results](#4-messages-and-results)
5. [Values](#5-values)
6. [Bindings](#6-bindings)
7. [Models](#7-models)
8. [Errors](#8-errors)
9. [Traces and stats](#9-traces-and-stats)
10. [Timeouts and limits](#10-timeouts-and-limits)
11. [Live updates](#11-live-updates)
12. [Packages with implementations](#12-packages-with-implementations)
13. [Thread safety and lifecycle](#13-thread-safety-and-lifecycle)
14. [A complete example](#14-a-complete-example)
15. [Open points](#15-open-points)

## 1. Programs

A `Program` is a compiled Jeva program: immutable, safe to share, not yet
connected to anything. Compiling without running is useful for checking
(`jeva check`) and for finding out what a program needs bound.

```go
package jeva

// Compile reads main and everything it includes from fsys and compiles it.
// On failure the error is a *CompileError listing every problem.
func Compile(fsys fs.FS, main string) (*Program, error)

type Program struct{ /* unexported */ }

func (p *Program) Inputs() []string      // declared inputs, in declaration order
func (p *Program) Outputs() []string     // declared outputs
func (p *Program) Data() []string        // declared data sources
func (p *Program) Services() []string    // declared services
func (p *Program) Warnings() []Diagnostic
func (p *Program) Files() []string       // every source file read, main first
func (p *Program) Version() string       // a hash of every source file's content; equal sources, equal version
```

For programs held in memory:

```go
// Texts returns an fs.FS whose files are the given strings, keyed by path.
func Texts(files map[string]string) fs.FS
```

## 2. The runtime

```go
// New creates a runtime. It starts no goroutines until an app is loaded.
func New(opts Options) *Runtime

type Options struct {
    Logger   *slog.Logger // nil: slog.Default()
    Model    Model        // default model for apps that set none
    Timeouts Timeouts     // defaults for every app; zero fields use the built-in defaults
    Limits   Limits       // likewise
}

type Runtime struct{ /* unexported */ }

// Load compiles an app's program, checks its bindings, starts its workers,
// and registers it under name. Errors: *CompileError, *BindError,
// ErrAppExists, ErrClosed.
func (rt *Runtime) Load(ctx context.Context, name string, cfg AppConfig) (*App, error)

func (rt *Runtime) App(name string) (*App, bool)
func (rt *Runtime) Apps() []*App // sorted by name

// Unload stops the app accepting messages, lets queued and running messages
// finish until ctx ends, and removes it.
func (rt *Runtime) Unload(ctx context.Context, name string) error

// Close unloads every app. After Close, Load returns ErrClosed.
func (rt *Runtime) Close(ctx context.Context) error
```

## 3. Apps

```go
type AppConfig struct {
    Sources fs.FS  // where program files come from; nil: os.DirFS(".")
    Main    string // the main file; "": "main.jeva"

    Model    Model                 // nil: Options.Model; one of them is required
    Outputs  map[string]Output     // one per declared output
    Data     map[string]DataSource // one per declared data source
    Services map[string]Service    // one per declared service
    Resolver Resolver              // binds names the maps above do not; for programs that change (§11)

    Watch  time.Duration          // poll the sources this often and reload on change; 0: off (§11)
    Verify func(*Program) error   // a last check before a new version goes live; nil: none

    Workers   int   // messages running at once; 0: 1, a single stream (spec §3.4)
    QueueSize int   // capacity of the built-in queue; 0: 1000
    Queue     Queue // a custom queue instead of the built-in one

    Timeouts Timeouts     // zero fields inherit from Options
    Limits   Limits       // likewise
    Logger   *slog.Logger // nil: the runtime's logger, with app=<name>

    OnError  func(*RuntimeError) // called after every failed run
    OnTrace  func(*Trace)        // called after every run; nil: no tracing
    OnReload func(ReloadEvent)   // called after every reload attempt, successful or not
}

type App struct{ /* unexported */ }

func (a *App) Name() string
func (a *App) Program() *Program // the program currently running

// Send queues a message for an input and returns. If the queue is full it
// waits until there is room or ctx ends. ctx governs only the waiting: once
// queued, the message runs under the app's own timeouts.
// Errors: ErrUnknownInput, ErrClosed, ctx.Err().
func (a *App) Send(ctx context.Context, input string, m Message) error

// TrySend is Send without waiting: ErrQueueFull when the queue is full.
func (a *App) TrySend(input string, m Message) error

// Handle queues a message like Send and waits until it has run. It returns
// what the run emitted. If the run failed, the error is a *RuntimeError and
// the Result still holds what was emitted before the failure. If ctx ends
// first, Handle stops waiting and returns ctx.Err(); the run continues.
func (a *App) Handle(ctx context.Context, input string, m Message) (*Result, error)

// Reload recompiles the program from the app's sources and, if it is valid,
// puts it live without losing or breaking any message (§11). On failure the
// current version keeps running and the error is returned. Reloading
// unchanged sources does nothing.
func (a *App) Reload(ctx context.Context) error

// Update is Reload with a new configuration: new bindings, sources, workers,
// timeouts. The same guarantees apply.
func (a *App) Update(ctx context.Context, cfg AppConfig) error

// Version is the version of the program currently live.
func (a *App) Version() string

func (a *App) Stats() Stats
```

## 4. Messages and results

```go
type Message struct {
    Body    any    // the message itself: a Value, or any Go value ToValue accepts
    Context any    // its surroundings; nil when there are none
    ID      string // "": generated
    Key     string // ordering key, used when Workers > 1 (spec §3.4)
}

// MessageInfo identifies the message a run is handling. It is passed to
// every binding, so outputs, data sources and services can log or route by it.
type MessageInfo struct {
    App, Input, ID, Key string
    Version             string // the program version that ran the message
}

type Result struct {
    Message   MessageInfo
    Emissions []Emission // in the order they were emitted
}

type Emission struct {
    Output  string
    Value   Value
    Message MessageInfo
    Pos     Pos // the emit statement
}
```

## 5. Values

Jeva values in Go:

| Jeva | Go |
|---|---|
| text | `string` |
| number | `float64` (never NaN or infinite) |
| bool | `bool` |
| null | `nil` |
| list | `[]Value` |
| record | `*Record` |

```go
// Value is one of the types above. Values reaching a binding must not be
// modified: they may be shared with the running program.
type Value = any

// Record is a record with ordered fields.
type Record struct{ /* unexported */ }

func NewRecord(fields ...Field) *Record
type Field struct {
    Name  string
    Value Value
}

func (r *Record) Len() int
func (r *Record) Get(name string) (Value, bool)
func (r *Record) Names() []string                   // in order
func (r *Record) All() iter.Seq2[string, Value]     // in order
func (r *Record) MarshalJSON() ([]byte, error)      // keeps the order
func (r *Record) UnmarshalJSON(b []byte) error      // keeps the order

// ToJSON and FromJSON encode and decode values, keeping record field order.
func ToJSON(v Value) ([]byte, error)
func FromJSON(b []byte) (Value, error)

// ToValue converts a Go value: strings, numbers of any type, bools, nil,
// slices, maps with string keys (fields sorted by name, as encoding/json
// does), structs (fields in declaration order, honoring json tags),
// json.RawMessage, and anything implementing json.Marshaler.
func ToValue(x any) (Value, error)

// FromValue converts a Value into a Go value, as json.Unmarshal would.
func FromValue(v Value, target any) error
```

## 6. Bindings

Every binding receives a context carrying its timeout. It is cancelled when
the timeout expires or the app is unloaded. Bindings must be safe for
concurrent use when `Workers > 1`.

Each interface has a function type that implements it, in the style of
`http.HandlerFunc`, so a binding can be a single closure.

```go
type Output interface {
    Emit(ctx context.Context, e Emission) error
}
type OutputFunc func(ctx context.Context, e Emission) error

type DataSource interface {
    Read(ctx context.Context, r DataRequest) (Value, error)
}
type DataFunc func(ctx context.Context, r DataRequest) (Value, error)

type DataRequest struct {
    Source  string // the data name in the program, so one provider can serve several
    Text    string // the program's request text; "" when called without one
    Message MessageInfo
}
// A DataSource must not return nil: no data is "", an empty list, or an
// empty record (spec §8.4). nil is a data error.

type Service interface {
    Call(ctx context.Context, r ServiceRequest) (Value, error)
}
type ServiceFunc func(ctx context.Context, r ServiceRequest) (Value, error)

type ServiceRequest struct {
    Service string
    Value   Value
    Message MessageInfo
}

// Queue replaces the built-in in-memory queue, for example with a durable one.
type Queue interface {
    Put(ctx context.Context, q Queued) error
    Take(ctx context.Context) (Queued, error) // blocks until a message is available or ctx ends
    Done(ctx context.Context, q Queued) error // the message has finished, successfully or not
}
type Queued struct {
    Input   string
    Message Message
}
```

Data sources and services may also return plain Go values, such as `int`
or `map[string]any`; the runtime converts them with `ToValue`. A queue
that can refuse a message at once implements `TryPutter`, which `TrySend`
uses; for other custom queues `TrySend` waits as `Send` does:

```go
type TryPutter interface {
    TryPut(q Queued) error // ErrQueueFull when full
}
```

`Load` returns a `*BindError` when a declared output, data source or service
has no binding, or when a binding names something the program does not
declare (usually a typo).

## 7. Models

A model receives one request per `ask`, question call or inline question.
The runtime builds the request from the program; the model turns it into its
API's format (spec Appendix A).

```go
type Model interface {
    Ask(ctx context.Context, r *ModelRequest) (*ModelResponse, error)
}
type ModelFunc func(ctx context.Context, r *ModelRequest) (*ModelResponse, error)

type ModelRequest struct {
    State     Value
    Questions []Question
    Message   MessageInfo
}

type QuestionKind int

const (
    Noul QuestionKind = iota + 1
    Choice
    Score
)

type Question struct {
    Name         string
    Kind         QuestionKind
    Instructions Value    // text, or a record of instruction fields (spec §9.2)
    Yes, No      Value    // noul criteria; nil when not given
    Options      []Option // choice, in declared order
    Levels       []Value  // score level descriptions, lowest first
}

type Option struct {
    Name        string
    Description Value // nil when there is none
}

// ModelResponse holds one answer per question, in the order of the request.
type ModelResponse struct {
    Answers []Answer
    Usage   Usage
}

type Answer struct {
    Refused       bool      // the model declined; a model error (spec §15.3)
    P             float64   // noul: the probability of yes
    Choice        string    // choice: the selected option
    Score         float64   // score: the probability-weighted level
    Confidence    float64   // choice and score
    Probabilities []float64 // choice: per option in declared order; score: per level
}

type Usage struct {
    InputTokens, OutputTokens int
}
```

The runtime checks every response: one answer per question, probabilities
and confidence between 0 and 1, a known option, a score inside the levels.
Anything else is a `model` error, so a faulty provider can never produce a
false answer.

## 8. Errors

```go
var (
    ErrAppExists    = errors.New("jeva: app already loaded")
    ErrUnknownInput = errors.New("jeva: unknown input")
    ErrQueueFull    = errors.New("jeva: queue full")
    ErrClosed       = errors.New("jeva: closed")
    ErrNoModel      = errors.New("jeva: no model: set AppConfig.Model or Options.Model")
)

// CompileError lists every diagnostic of a failed compilation, errors and
// warnings, in source order.
type CompileError struct {
    Diagnostics []Diagnostic
}
func (e *CompileError) Error() string // one line per diagnostic, as the Go compiler prints them

type Diagnostic struct {
    Severity Severity
    Code     string // stable identifier, e.g. "case-missing-option"
    Message  string
    Hint     string // a suggested fix, or ""
    Pos      Pos
    Includes []Pos  // the #include chain that led to Pos, outermost first
}

type Severity int

const (
    Error Severity = iota + 1
    Warning
)

type Pos struct {
    File         string
    Line, Column int // 1-based
}
func (p Pos) String() string // "file:line:column"

// BindError reports bindings that do not match the program.
type BindError struct {
    Missing []string // declared but not bound, e.g. "output review"
    Unknown []string // bound but not declared, e.g. "data projcts"
    Errs    []error  // errors returned by the Resolver
}

// RuntimeError is a failed run of a handler (spec §15.2). When several
// handlers of one message fail, Handle returns their errors joined
// (errors.Join); errors.As finds the first.
type RuntimeError struct {
    Kind    ErrorKind
    Message string
    Pos     Pos         // where in the program
    Run     MessageInfo // which message
    Err     error       // the cause, if any; for errors.Is and errors.As
}
func (e *RuntimeError) Error() string // "app support, message 42: model: …  (support.jeva:14:9)"
func (e *RuntimeError) Unwrap() error

type ErrorKind string

const (
    ErrModel   ErrorKind = "model"
    ErrService ErrorKind = "service"
    ErrData    ErrorKind = "data"
    ErrOutput  ErrorKind = "output"
    ErrCase    ErrorKind = "case"
    ErrValue   ErrorKind = "value"
    ErrTimeout ErrorKind = "timeout"
    ErrLimit   ErrorKind = "limit"
)
```

Every runtime error is also logged at error level with `app`, `input`,
`message_id`, `kind` and `pos`, and passed to `OnError`.

## 9. Traces and stats

```go
// Trace records one run of a handler, for debugging and audit: why did the
// agent do that? A message with several handlers produces several traces.
type Trace struct {
    Message  MessageInfo
    Handler  Pos // the handler that ran
    Start    time.Time
    Duration time.Duration
    Steps    []Step
    Err      *RuntimeError // nil when the run succeeded
}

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

type StepKind int

const (
    StepModel StepKind = iota + 1
    StepData
    StepService
    StepEmit
)

type ModelStep struct {
    Request  *ModelRequest
    Response *ModelResponse // nil when the request failed
}
type DataStep struct {
    Text   string
    Result Value
    Cached bool // answered from the run's cache (spec §8.4)
}
type ServiceStep struct {
    Value, Reply Value
}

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
```

## 10. Timeouts and limits

```go
type Timeouts struct {
    Run     time.Duration // one whole run of a handler        default 2m
    Model   time.Duration // one model request, with retries   default 30s
    Data    time.Duration // one data read                     default 10s
    Service time.Duration // one service call                  default 30s
    Output  time.Duration // one emission                      default 10s
}

type Limits struct {
    ModelRequests int // per run          default 50
    Emissions     int // per run          default 100
    TextBytes     int // largest text     default 1 MiB
}
```

A zero field inherits: from `Options` for an app, from the built-in default
for `Options`. There is no way to set an infinite timeout. Exceeding a
timeout is an `ErrTimeout` runtime error; exceeding a limit is `ErrLimit`.

## 11. Live updates

Programs change while they run: in a real deployment, agents edit their own
Jeva code constantly. Updating an app is therefore an ordinary, safe
operation, not maintenance.

### 11.1 Guarantees

1. **Nothing is lost.** Messages queued during an update stay queued. Intake
   never stops.
2. **Nothing is cut short.** A run that has started finishes on the version
   it started with.
3. **One version at a time.** The new version goes live only after every run
   of the old version has finished. Two versions never handle messages at the
   same moment, so the app stays one stream of events (spec §3.4), even with
   several workers.
4. **A bad version never goes live.** It must compile, its bindings must be
   complete, and `Verify` must accept it. Otherwise the current version keeps
   running, the error is returned, and `OnReload` reports it.
5. **Every message knows its version.** `MessageInfo.Version` appears in
   results, errors, traces and logs.

### 11.2 How an update proceeds

1. **Snapshot.** Read every source file once. The new version is compiled
   from that snapshot, so a file changing in the middle cannot produce a mix
   of old and new.
2. **Skip if unchanged.** If the snapshot has the same version as the live
   program, stop.
3. **Compile, bind, verify.** All of this happens while the old version keeps
   handling messages.
4. **Switch.** Workers finish the runs they have, then take no new message
   until the switch. The live program is replaced, and workers continue with
   the next queued message on the new version. The pause lasts as long as the
   longest run in progress, bounded by the run timeout.
5. **Report.** `OnReload` receives the outcome.

Updates of one app are serialized: each one waits for the one before it.

`Queue` and `QueueSize` are fixed when the app is loaded; `Update` ignores
them, since replacing the queue could lose messages. Every other field of
`AppConfig` can change, `Workers` included.

A message already queued for an input that the new version no longer
declares is dropped: it is logged, counted as failed, and `Handle` returns
`ErrUnknownInput`.

**Reloading from inside a run.** A service may edit the app's own program
and call `Reload` with the context it was given. The switch has to wait for
that very run, so `Reload` then returns as soon as the new version is
compiled, bound and verified, and the switch happens when the run ends.

```go
type ReloadEvent struct {
    App          string
    From, To     string        // versions; To is "" when the update failed
    Changed      []string      // files that differ from the live version
    Err          error         // *CompileError, *BindError, the Verify error, or nil
    Wait         time.Duration // how long the switch waited for running runs
}
```

### 11.3 Binding names that appear later

An agent editing its program may declare a new output or data source. Fixed
maps would make that update fail until a person changed the configuration. A
`Resolver` binds such names when they appear:

```go
type Resolver interface {
    Output(name string) (Output, error)
    Data(name string) (DataSource, error)
    Service(name string) (Service, error)
}
```

The maps in `AppConfig` are consulted first, then the resolver. A resolver
that returns an error, or no binding, makes the update fail as a
`*BindError`, and the old version keeps running. For example, a resolver
can bind every data name to a folder of the same name, so a new
`data glossary` works as soon as `glossary/` exists. Services are bound
only by explicit configuration unless the resolver chooses otherwise, since
they act on the world.

### 11.4 Watching sources

With `Watch` set, the app checks its sources at that interval and reloads
when they change. `fs.FS` has no change notifications, so watching compares
modification times and sizes, then content, of the files in
`Program.Files()` and of any file newly included. It needs no dependency.
Hosts that already have notifications call `Reload` themselves.

Writers should replace files atomically (write a temporary file, then
rename) so that a half-written file is never read. If one is read anyway, it
almost always fails to compile, and the current version keeps running until
the next check.

### 11.5 Verify

`Verify` is the place for checks a compiler cannot make, before a new
version goes live: running the app's test messages against a mock model,
requiring that certain inputs still have handlers, or rejecting changes
that remove an output. With `jevatest`, a verify function can replay
recorded messages and compare emissions.

## 12. Packages with implementations

```go
package output

func Stdout() jeva.Output                 // one JSON line per emission; writes serialized
func Writer(w io.Writer) jeva.Output      // likewise, to any writer
func Chan(ch chan<- jeva.Emission) jeva.Output
func HTTP(url string, opts HTTPOptions) jeva.Output   // POSTs the emission as JSON
func App(rt *jeva.Runtime, app, input string) jeva.Output // sends the value to another app's input
func Discard() jeva.Output

type HTTPOptions struct {
    Client  *http.Client
    Headers http.Header
}
```

```go
package data

// Files reads the file named by the request: .json as its value, .jsonl as a
// list, .csv as a list of records, anything else as text. A missing file is
// an error.
func Files(fsys fs.FS) jeva.DataSource

// Memory returns the value stored under the request text.
func Memory(values map[string]any) jeva.DataSource

// List returns the records matching the request: "" for all, or
// "field=value" pairs separated by commas.
func List(records []any) jeva.DataSource

// SQL runs the query that queries chooses for the request and returns its
// rows as records, columns in select order. It uses only database/sql: the
// host opens db with its own driver.
func SQL(db *sql.DB, queries func(r jeva.DataRequest) (query string, args []any, err error)) jeva.DataSource

// Queries is a simple chooser for SQL: the request text names a query.
func Queries(named map[string]string) func(jeva.DataRequest) (string, []any, error)

// HTTP GETs baseURL with the request text in the query parameter "q" and
// returns the JSON response.
func HTTP(baseURL string, opts HTTPOptions) jeva.DataSource
```

```go
package jev // github.com/jeva-lang/jeva-go/model/jev: TypeSafe Jev

func New(opts Options) *Model // implements jeva.Model; panics without APIKey or Model

type Options struct {
    APIKey        string       // required
    Model         string       // required
    BaseURL       string       // "": https://api.typesafe.ai
    Headers       http.Header  // added to every request
    Client        *http.Client // nil: a client with sane defaults
    MaxConcurrent int          // requests in flight; 0: 8
    Retries       int          // 0: 2; negative: none
}

type HTTPError struct { Provider string; Status int; Message, Body string }
```

```go
package decisions // github.com/jeva-lang/jeva-go/model/decisions: the OpenAI Decisions API

func New(opts Options) *Model // implements jeva.Model; panics without Model or authentication

type Options struct {
    APIKey        string            // a bearer token; "" when Headers authenticate
    Model         string            // the model, or the deployment name on Azure
    BaseURL       string            // "": https://api.openai.com; Azure or a gateway otherwise
    Headers       http.Header       // e.g. "api-key" for Azure instead of a bearer token
    Client        *http.Client
    MaxConcurrent int
    Retries       int
}
```

Both providers share one HTTP client:

- **Retries** cover network errors, HTTP 408, 429 and 5xx, with
  exponential backoff and jitter. They honor `Retry-After`, and they stop
  when the request's context has no time left. Other statuses fail at
  once. Every error is an `*HTTPError` carrying the API's explanation.
- **`MaxConcurrent`** bounds the requests in flight for each provider
  value, across every app that uses it.
- **Responses** are limited to 16 MiB.
- **Answers are read strictly.** A missing answer, a wrong type, or a
  missing field or probability is an error. The runtime then checks the
  values (§7).
- **Values the APIs do not accept as they are:**
  - Jev takes text, objects and arrays as `state` and as descriptions. Other
    values go as their JSON form, as text; a level without a description
    goes as `""`.
  - Decisions takes text. The state, structured instructions and
    descriptions go as their JSON form; text goes as it is.
- **Refusals:** a Decisions answer of type `refusal` becomes a refused
  answer, which is a `model` error in the program. Jev has no refusals.

For Azure, set `BaseURL` to `https://<resource>.openai.azure.com/openai` and
pass the key as `Headers: http.Header{"Api-Key": {key}}`.

```go
package mock // github.com/jeva-lang/jeva-go/model/mock: scripted answers

// New answers each question by its name. Questions with no scripted answer
// get the default: noul 0.5, the first option, the lowest level.
func New(answers map[string]jeva.Answer) *Model
func Func(f func(q jeva.Question, state jeva.Value) jeva.Answer) *Model
func (m *Model) Set(question string, a jeva.Answer)
func (m *Model) Requests() []*jeva.ModelRequest

func Noul(p float64) jeva.Answer
func Choice(option string, confidence float64) jeva.Answer
func Score(level, confidence float64) jeva.Answer
func Refuse() jeva.Answer
```

```go
package jevatest // test helpers

// Load compiles files and loads them into a fresh runtime with a mock model
// and capturing outputs. It fails the test on any compile or bind error.
func Load(t testing.TB, files map[string]string, opts ...Option) *Harness

func Answers(a map[string]jeva.Answer) Option
func Data(name string, d jeva.DataSource) Option
func Service(name string, s jeva.Service) Option

type Harness struct{ /* unexported */ }

func (h *Harness) Handle(input string, body any) *jeva.Result // fails the test on a runtime error
func (h *Harness) HandleErr(input string, body any) (*jeva.Result, error)
func (h *Harness) Emitted(output string) []jeva.Value         // everything emitted to output so far
```

## 13. Thread safety and lifecycle

- Every exported method of `Runtime`, `App` and `Program` is safe for
  concurrent use.
- `Load` starts the app's workers immediately. With `Workers: 1` there is one
  worker and messages run in queue order. With more, messages with the same
  `Key` still run in order (spec §3.4).
- `Reload`, `Update` and watching never lose a message, never cut a run
  short, and never run two versions at once (§11).
- A compiled program is immutable. Each run has its own frame and its own
  data cache, so runs share nothing that changes.
- Bindings are called from worker goroutines, possibly at the same time when
  `Workers > 1`.
- `Unload` and `Close` stop intake, drain the built-in queue, and wait for
  running runs until their context ends; runs still going then are cancelled
  and end with `ErrTimeout`, and messages still queued are dropped (callers
  of `Handle` get `ErrClosed`). A custom `Queue` is not drained: the app
  stops taking from it and its messages stay there.
- Calling `Unload` or `Close` from inside one of the app's own runs waits
  for that run, until the context ends.
- A panic inside a binding is recovered and becomes a runtime error of that
  binding's kind. A panic inside the runtime itself is a bug; it is recovered,
  logged with a stack trace, and reported as `ErrValue` so the app keeps
  serving.

## 14. A complete example

```go
package main

import (
    "context"
    "database/sql"
    "log"
    "log/slog"
    "os"
    "strings"

    "github.com/jeva-lang/jeva-go"
    "github.com/jeva-lang/jeva-go/data"
    "github.com/jeva-lang/jeva-go/model/jev"
    "github.com/jeva-lang/jeva-go/output"
)

func main() {
    ctx := context.Background()
    db, err := sql.Open("pgx", os.Getenv("DATABASE_URL")) // the host's own driver
    if err != nil {
        log.Fatal(err)
    }

    rt := jeva.New(jeva.Options{
        Logger: slog.Default(),
        Model:  jev.New(jev.Options{APIKey: os.Getenv("TYPESAFE_API_KEY"), Model: "jev-latest"}),
    })
    defer rt.Close(ctx)

    app, err := rt.Load(ctx, "projects", jeva.AppConfig{
        Sources: os.DirFS("agents/projects"),
        Main:    "projects.jeva",
        Outputs: map[string]jeva.Output{
            "filed":  output.Stdout(),
            "triage": output.HTTP("https://hub.example/triage", output.HTTPOptions{}),
        },
        Data: map[string]jeva.DataSource{
            "projects": data.SQL(db, data.Queries(map[string]string{
                "active": "SELECT id, name, about, goals FROM projects WHERE active",
            })),
            "tasks": data.SQL(db, tasksQuery),
        },
        OnError: func(e *jeva.RuntimeError) { slog.Error("jeva", "err", e) },
    })
    if err != nil {
        log.Fatal(err) // a *CompileError prints every problem with its position
    }

    if err := app.Send(ctx, "inbox", jeva.Message{Body: "The login page is down again"}); err != nil {
        log.Fatal(err)
    }
}

// tasksQuery serves requests like "open tasks of <project id>".
func tasksQuery(r jeva.DataRequest) (string, []any, error) {
    id := strings.TrimPrefix(r.Text, "open tasks of ")
    return "SELECT id, title, notes FROM tasks WHERE project = $1 AND open", []any{id}, nil
}
```

## 15. Open points

1. ~~`Program` separate from `App`~~: decided. `Compile` stands alone;
   `Load` compiles from the app's sources.
2. ~~Map order in `ToValue`~~: decided, sorted by name.
3. ~~`Handle` and cancellation~~: decided, the run continues.
4. ~~Unknown bindings~~: decided, an error.
5. ~~Switching waits for running runs~~: decided, wait (§11.1).
6. **The CLI.** `jeva check` and `jeva run` need a way to bind outputs and
   data without Go code, probably a small JSON configuration file. To be
   designed separately.
