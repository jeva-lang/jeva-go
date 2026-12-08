# jeva-go design

**Status:** draft for discussion. Nothing here is implemented.

jeva-go is a runtime for Jeva programs that runs inside a Go application. It
implements the language as specified in
[jeva-lang/jeva](https://github.com/jeva-lang/jeva) (`spec/jeva.md`).

## 1. Goals

1. **Embeddable.** One import, one `Runtime`, any number of apps.
2. **Fast after loading.** Programs are compiled once, when loaded, into an
   immutable internal form; each message runs that form directly.
3. **Safe for concurrent use.** Every public method can be called from any
   goroutine. A compiled program is never mutated, so many messages can run
   it at once.
4. **Configurable, with sensible defaults.** Sources default to the file
   system, concurrency to one worker, timeouts to finite values.
5. **No third-party dependencies.** The module uses only the Go standard
   library. The lexer and parser are written by hand. Optional integrations
   that would need a dependency live in separate modules (§10).

## 2. Concepts

| Concept | What it is |
|---|---|
| `Runtime` | The container. Holds apps, shared defaults, the logger. Usually one per process. |
| `App` | One loaded Jeva program with its configuration, identified by a name. |
| Source | Where program files come from: the main file and everything it `#include`s. An `fs.FS`. |
| Queue | Each app's inbox of messages waiting to be handled. |
| Output | Where `emit` delivers values. An interface; several implementations. |
| Data source | What `data` names read from. An interface; several implementations. |
| Service | What `call` reaches. An interface. |
| Model | The System One model that answers questions. An interface; Jev is the main implementation. |

Inputs need no configuration. The host sends a message to an input by
name, and it goes into the app's queue.

## 3. API sketch

The exact API, with every type and signature, is in [api.md](api.md).

```go
rt := jeva.New(jeva.Options{
    Logger:   slog.Default(),
    Timeouts: jeva.Timeouts{Model: 15 * time.Second},   // runtime-wide defaults
})
defer rt.Close(ctx)

app, err := rt.Load(ctx, "support", jeva.AppConfig{
    Main:    "support.jeva",
    Sources: os.DirFS("./agents"),                       // default: the working directory

    Model: jev.New(jev.Options{
        APIKey: os.Getenv("TYPESAFE_API_KEY"),
        Model:  "…",
    }),

    Outputs: map[string]jeva.Output{
        "urgent": output.Stdout(),
        "review": output.Func(func(ctx context.Context, e jeva.Emission) error { … }),
    },
    Data: map[string]jeva.DataSource{
        "texts":    data.Files(os.DirFS("./texts")),
        "projects": data.SQL(db, data.Queries{"active": "SELECT id, name, about FROM projects WHERE active"}),
    },
    Services: map[string]jeva.Service{ … },

    Workers: 4,        // 1 = one message at a time, in order
    Queue:   1000,     // queued messages before Send blocks
})
if err != nil {
    var ce *jeva.CompileError
    if errors.As(err, &ce) {
        for _, d := range ce.Diagnostics { … }       // every error, with file, line, column
    }
    return err
}

app.Send(ctx, "inbox", jeva.Message{Body: "Where is my order?"})
```

`Load` fails if the program has a compile error or if any declared name
(input with no handler is only a warning; output, data source or service with
no binding is an error) is left unbound, as the spec requires (§3.3).

Other operations:

- `rt.App(name)`, `rt.Apps()`: look up loaded apps.
- `app.Reload(ctx)`: recompile from the sources and swap atomically. Messages
  already running finish on the old program; new ones use the new program.
  If the new program does not compile, the old one keeps running and
  `Reload` returns the errors.
- `app.Unload(ctx)`, `rt.Close(ctx)`: stop accepting messages, drain the
  queue, wait for running handlers until the context ends.
- `app.Warnings()`: compile warnings.
- `app.Stats()`: counters (§8).

## 4. Sources

The source provider is a standard `io/fs.FS`, which is already the Go
interface for "return a file by its path":

- `os.DirFS(dir)`: the file system. The default is the working directory.
- `embed.FS`: programs compiled into the Go binary.
- `jeva.Texts(map[string]string{"main.jeva": "…"})`: programs held as
  strings in memory, for tests and for programs stored elsewhere.

`#include` paths resolve against the including file inside the same `fs.FS`.
Paths cannot escape it, so a program can never read files outside its
sources.

## 5. Messages and the queue

```go
type Message struct {
    Body    any       // the message itself
    Context any       // its surroundings; nil when none
    ID      string    // optional; generated if empty; appears in errors and logs
    Key     string    // optional ordering key (see below)
}
```

`Body` and `Context` accept Jeva values (§7) or any Go value that encodes to
JSON, such as structs with `json` tags.

The queue is in memory: messages still queued when the process stops are
lost. It sits behind an interface, so a durable queue (a database, a message
broker) can replace it later without changing anything else:

```go
type Queue interface {
    Put(ctx context.Context, m Queued) error
    Take(ctx context.Context) (Queued, error)
    Done(ctx context.Context, m Queued) error   // the message finished, with or without an error
}
```

`AppConfig.Queue` takes either a size for the built-in queue or an
implementation of this interface.

Sending:

- `app.Send(ctx, input, msg) error` queues the message and returns. If the
  queue is full it waits, until the context ends.
- `app.TrySend(input, msg) error` returns `ErrQueueFull` instead of waiting.
- `app.Handle(ctx, input, msg) (Result, error)` runs the message and waits for
  it: returns what was emitted and the error, if any. Useful for request and
  response flows and for tests.

**Concurrency and order.** `Workers` sets how many messages of one app run
at the same time.

- `Workers: 1` (the default): messages run one at a time, in the order they
  were sent. This is the behavior the spec currently describes.
- `Workers: n`: up to `n` messages run in parallel. Messages with the same
  `Key` (for example, a conversation ID) still run one at a time, in order;
  messages with different keys run in parallel. A message with no key has no
  ordering guarantee.

The `Key` rule is what makes parallelism safe for System 1 programs: a
conversation is always seen in order, while different conversations proceed
independently. It will matter even more once programs have memory.

## 6. Bindings

All bindings take a `context.Context` that carries the timeout and is
cancelled when the runtime shuts down. Implementations must be safe for
concurrent use.

```go
type Output interface {
    Emit(ctx context.Context, e Emission) error
}
type Emission struct {
    App, Output string
    Value       Value
    Message     MessageInfo   // the message being handled: ID, input, key
}

type DataSource interface {
    Read(ctx context.Context, request string) (Value, error)
}

type Service interface {
    Call(ctx context.Context, v Value) (Value, error)
}

type Model interface {
    Ask(ctx context.Context, r ModelRequest) (ModelResponse, error)
}
```

Each interface has a function adapter (`output.Func`, `data.Func`,
`service.Func`, `model.Func`), so a binding can be a single closure.

### Outputs included

| Output | Behavior |
|---|---|
| `output.Stdout()`, `output.Writer(w)` | one JSON line per emission: app, output, message ID, value. Writes are serialized. |
| `output.Func(f)` | calls a Go function |
| `output.Chan(ch)` | sends to a Go channel |
| `output.HTTP(url, opts)` | POSTs the emission as JSON |
| `output.App(rt, "name", "input")` | sends the value as a message to another loaded app, so apps can be chained |
| `output.Discard()` | accepts and drops, for tests |

### Data sources included

| Data source | Request means | Returns |
|---|---|---|
| `data.Files(fsys)` | a path | `.json`: the parsed value; `.jsonl`: a list; `.csv`: a list of records; anything else: text. A missing file is a `data` error, since it is usually a typo. |
| `data.Memory(map[string]any)` | a key | the stored value |
| `data.List(records)` | a filter `field=value`, or empty for all | a list of records |
| `data.SQL(db, queries)` | a query name | a list of records from `database/sql` |
| `data.HTTP(url, opts)` | appended to the URL or sent as a parameter | the JSON response |
| `data.Func(f)` | whatever `f` decides | whatever `f` returns |

`data.SQL` uses only the standard `database/sql` interfaces. The host opens
the `*sql.DB` with whatever driver it already uses, so jeva-go itself never
depends on a database driver.

Following the spec, a data source never returns `nil`: no data is an empty
text, list or record, and any error stops the handler with a `data` error.

### Models included

| Model | Notes |
|---|---|
| `jev.New(opts)` | TypeSafe Jev, `POST /v1/systemone`. |
| `decisions.New(opts)` | the OpenAI Decisions API, `POST /v1/decisions`: OpenAI (GPT-6 Luna), Azure (GPT-6 Luna, Microsoft-Decision-1), and gateways that serve other models in this format. Base URL and auth are configurable. |
| `mock.New(answers)` | scripted answers, for tests and offline runs |

Both real providers retry transport failures and 5xx responses with backoff,
never retry a 4xx or a refusal, and limit concurrent requests. A refusal is a
`model` error (spec §15.3). The mappings are in the spec's Appendix A.

## 7. Values

Jeva values in Go:

| Jeva | Go |
|---|---|
| text | `string` |
| number | `float64` |
| bool | `bool` |
| null | `nil` |
| list | `[]Value` |
| record | `*Record`: ordered fields, as the spec requires |

`Value` is `any` restricted to those types. `jeva.ToValue(x)` converts any
JSON-encodable Go value; `jeva.FromValue(v, &target)` converts back.
`Record` keeps field order, and its JSON encoding preserves it.

## 8. Errors, logs and traces

### Compile errors

`Load` and `Reload` return `*CompileError`, which holds every diagnostic,
not just the first:

```go
type Diagnostic struct {
    Severity Severity      // Error or Warning
    Code     string        // stable identifier, such as "case-missing-option"
    Message  string
    Hint     string        // suggested fix, when there is one
    Pos      Pos           // file, line, column
    Includes []Pos         // the #include chain, outermost first
}
```

`CompileError.Error()` prints them the way the Go compiler does:
`agents/support.jeva:14:9: missing case for option "billing"`.

### Runtime errors

A runtime error stops one handler run (spec §15). It is a `*RuntimeError`:

```go
type RuntimeError struct {
    App, Input, MessageID string
    Kind    ErrorKind      // model, service, data, output, case, value, timeout
    Message string
    Pos     Pos            // where in the program
    Err     error          // the underlying cause, for errors.Is and errors.As
}
```

It reaches the host in three ways:

1. `AppConfig.OnError func(*RuntimeError)`, called for every failed run;
2. the logger, at error level;
3. the return value of `app.Handle`.

### Logging

The runtime logs through `log/slog`, the standard library's structured
logger. Every record carries `app`, `input` and `message_id`.

Applications that use zerolog keep using it: zerolog can receive slog
records through a small adapter (a `slog.Handler` that writes to a
`zerolog.Logger`). We ship that adapter as a separate module,
`github.com/jeva-lang/jeva-go/zerolog`, so that only programs that want
zerolog import zerolog. The core stays dependency-free.

### Traces

`AppConfig.Trace func(Trace)` receives a record of each run: the message,
every model request with its state, questions and answers, every data read,
every emission, the time each took, and the error, if any. This is how one
answers "why did the agent do that?" A trace can be logged, stored or
shown in a UI. Tracing is off unless configured.

### Stats

`app.Stats()` returns counters: messages handled, failed, queued; model
requests and their total time; data reads; emissions.

## 9. Timeouts and limits

```go
type Timeouts struct {
    Handler time.Duration   // one whole run of a handler       default 2m
    Model   time.Duration   // one model request, with retries  default 30s
    Data    time.Duration   // one data read                    default 10s
    Service time.Duration   // one service call                 default 30s
    Output  time.Duration   // one emission                     default 10s
}

type Limits struct {
    ModelRequests int        // per handler run                 default 50
    Emissions     int        // per handler run                 default 100
    TextBytes     int        // largest text a run may build    default 1 MiB
}
```

Set on the `Runtime` as defaults, overridable per app. A zero field means
"use the default"; no timeout is ever infinite. Exceeding a timeout or a limit
is a `timeout` or `value` runtime error. The language already bounds loops
and forbids recursion; these limits bound what the outside world costs.

## 10. Packages

```
github.com/jeva-lang/jeva-go
  jeva            Runtime, App, configuration, Message, Value, errors
  output/         Output implementations
  data/           data source implementations
  service/        service adapters
  model/jev/      TypeSafe Jev
  model/decisions/ the OpenAI Decisions API
  model/mock/     scripted answers
  jevatest/       test helpers: load from strings, run, assert on emissions
  cmd/jeva/       the CLI: run, check, and later fmt
  internal/       lexer, parser, checker, compiler, interpreter

github.com/jeva-lang/jeva-go/zerolog   separate module: slog → zerolog adapter
```

## 11. Inside: compiling and running

1. **Preprocess** (`#include`), keeping a map from every line back to its
   file and include chain, so all positions point at the original source.
2. **Lex and parse** by hand into a syntax tree. A hand-written
   recursive-descent parser gives the best error messages and needs no
   dependency.
3. **Check**: names, `case` exhaustiveness, thresholds, state paths,
   arguments, the other static rules. Collect every diagnostic.
4. **Compile** to closures: each expression and statement becomes a Go
   function that takes the run's frame. Variables are resolved to slot
   numbers at compile time, constants are folded, and questions without
   parameters or data are turned into ready-made request fragments once.
   Closure compilation is typically several times faster than walking the
   syntax tree, and much simpler than a bytecode machine.
5. **Run**: each message gets its own frame and its own per-run cache of
   data reads. The compiled program is shared and read-only, which is what
   makes concurrent runs safe without locks.

## 12. Open questions

1. ~~Other model providers~~: decided. Two real providers, TypeSafe Jev and
   the OpenAI Decisions API. No emulation on chat models.
2. ~~Missing files in `data.Files`~~: decided, a `data` error.
3. ~~Persistent queue~~: decided, in memory, behind a `Queue` interface.
4. ~~Order with several workers~~: decided. One worker by default, a single
   stream of events; `Workers: n` is opt-in, ordered per `Key`. The spec
   describes this in §3.4.
5. **The minimum Go version.** Proposed: Go 1.24.
