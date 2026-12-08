# Jeva for Go: guide

How to run Jeva programs inside a Go application. The complete API is in
the [reference](api.md); runnable programs are in [examples](../examples/).

## Install

```sh
go get github.com/jeva-lang/jeva-go
```

The module needs Go 1.24 or later and has no dependencies outside the
standard library. While the repository is private, set
`GOPRIVATE=github.com/jeva-lang/*` and use a GitHub account with access.

## A first app

A Jeva program declares inputs, outputs and questions, and handles messages:

```jeva
input  inbox
output urgent

noul pressing "Does this need a response today?"

on inbox as message {
    if (pressing()) { emit urgent(message) }
}
```

The Go side creates a runtime with a model, loads the program as an app with
its bindings, and sends it messages:

```go
rt := jeva.New(jeva.Options{
    Model: jev.New(jev.Options{APIKey: os.Getenv("TYPESAFE_API_KEY"), Model: "jev-latest"}),
})
defer rt.Close(ctx)

app, err := rt.Load(ctx, "inbox", jeva.AppConfig{
    Sources: os.DirFS("agents/inbox"), // main.jeva and what it includes
    Outputs: map[string]jeva.Output{
        "urgent": jeva.OutputFunc(func(ctx context.Context, e jeva.Emission) error {
            log.Printf("urgent: %v", e.Value)
            return nil
        }),
    },
})
if err != nil {
    log.Fatal(err) // a *jeva.CompileError prints every problem with its position
}

err = app.Send(ctx, "inbox", jeva.Message{Body: "The site is down for every customer"})
```

`Send` queues the message and returns; the app's worker runs it. `Handle`
does the same and waits for the result.

## Concepts

| | |
|---|---|
| `Runtime` | Holds apps, the logger, and defaults for models, timeouts and limits. Usually one per process. |
| `App` | A program with its bindings, its queue and its workers, under a name. |
| `Program` | A compiled program: immutable and shared by every run. |
| Bindings | The Go code behind a program's outputs, data sources and services, and the model behind its questions. |
| `Message` | One message for an input: a body, an optional context, an ID and an ordering key. |
| Run | One handler handling one message. Each run has its own variables, data cache and limits. |

## Programs and sources

`AppConfig.Sources` is an `fs.FS` and `Main` names the main file
(`main.jeva` by default). `#include` paths are resolved in the same file
system, so a program can be a folder, an `embed.FS` compiled into the
binary, or files held in memory:

```go
//go:embed agent/*.jeva agent/policies/*.md
var agent embed.FS

cfg := jeva.AppConfig{Sources: agent, Main: "agent/main.jeva"}
cfg = jeva.AppConfig{Sources: jeva.Texts(map[string]string{"main.jeva": src})}
```

Programs are compiled once, to Go closures. Compiling also works on its
own, for checks and tools:

```go
p, err := jeva.Compile(os.DirFS("agent"), "main.jeva")
var ce *jeva.CompileError
if errors.As(err, &ce) {
    for _, d := range ce.Diagnostics {
        fmt.Println(d) // main.jeva:14:9: … with the include chain and a hint
    }
}
fmt.Println(p.Inputs(), p.Outputs(), p.Data(), p.Services(), p.Version())
```

`Program.Version` is a hash of every source file: equal sources, equal
version. Warnings, such as an input without a handler, are in
`Program.Warnings` and are logged when the app loads.

## Bindings

Every output, data source and service a program declares must be bound, and
every binding must name something the program declares. Otherwise `Load`
returns a `*jeva.BindError` listing what is missing and what is unknown, so
a typo cannot go unnoticed.

```go
jeva.AppConfig{
    Outputs: map[string]jeva.Output{
        "reply": jeva.OutputFunc(func(ctx context.Context, e jeva.Emission) error {
            return chat.Send(ctx, e.Message.Key, e.Value)
        }),
    },
    Data: map[string]jeva.DataSource{
        "orders": jeva.DataFunc(func(ctx context.Context, r jeva.DataRequest) (jeva.Value, error) {
            return store.Orders(ctx, r.Text) // Go values are converted
        }),
    },
    Services: map[string]jeva.Service{
        "draft": jeva.ServiceFunc(func(ctx context.Context, r jeva.ServiceRequest) (jeva.Value, error) {
            return writer.Draft(ctx, r.Value)
        }),
    },
}
```

- **Outputs** receive an `Emission`: the output's name, the value, the
  message it came from (`MessageInfo`: app, input, ID, key, version) and the
  position of the `emit`.
- **Data sources** receive the source name and the program's request text:
  `orders("open orders of c-17")` reads `orders` with that text. A run reads
  each source and text once; later reads in the same run use the cache. No
  data is `""`, an empty list or an empty record: `nil` is a `data` error.
- **Services** receive one value and return one value.
- Data sources and services may return any Go value `jeva.ToValue` accepts:
  structs, maps, slices, numbers.
- Every binding gets a context with its own timeout. Bindings must be safe
  for concurrent use when an app has several workers.
- A panic in a binding becomes a runtime error of that binding's kind; the
  app keeps serving.

A `Resolver` binds names the maps do not, which matters when programs change
while they run (see [Live updates](#live-updates)): a program that starts
declaring `data glossary` can be bound to a folder of that name without a
configuration change.

## Models

A model answers questions. The runtime sends one request per `ask`, question
call or inline question, and checks every answer: one per question,
probabilities and confidence between 0 and 1, a known option, a score
within the levels. Anything else is a `model` error, so a faulty provider can
never produce a false answer.

**TypeSafe Jev:**

```go
jev.New(jev.Options{APIKey: key, Model: "jev-latest"})
```

**OpenAI Decisions**, from OpenAI or Azure:

```go
decisions.New(decisions.Options{APIKey: key, Model: "gpt-6-luna"})

decisions.New(decisions.Options{
    BaseURL: "https://my-resource.openai.azure.com/openai",
    Model:   "gpt-6-luna", // the deployment name
    Headers: http.Header{"Api-Key": {key}},
})
```

Both providers retry network errors, rate limits (429, honoring
`Retry-After`) and server errors, twice by default, within the request's
timeout. `MaxConcurrent` (default 8) bounds the requests in flight across
every app that shares the provider. API errors are `*jev.HTTPError` and
`*decisions.HTTPError`, with the status and the API's explanation.

**Scripted answers**, for tests and for running without a provider:

```go
m := mock.New(map[string]jeva.Answer{
    "spam":  mock.Noul(0.9),
    "route": mock.Choice("billing", 0.95),
    "heat":  mock.Score(1.5, 0.8),
    "risky": mock.Refuse(),
})
m.Requests() // every request received, to check what the program asked
```

Questions are scripted by name; inline questions are named after their
kind. `mock.Func` answers with a function of the question and the state.

`Options.Model` is the default for every app; `AppConfig.Model` overrides
it.

## Messages

```go
type Message struct {
    Body    any    // the message: a Jeva value or any Go value ToValue accepts
    Context any    // its surroundings; nil when there are none
    ID      string // "": generated
    Key     string // ordering key, with several workers
}
```

- `app.Send(ctx, input, m)` queues the message. When the queue is full it
  waits, until `ctx` ends.
- `app.TrySend(input, m)` returns `jeva.ErrQueueFull` instead of waiting.
- `app.Handle(ctx, input, m)` queues the message and waits until it has run.
  It returns a `*jeva.Result` with every emission, in order, and the error
  if a handler failed. If `ctx` ends first, `Handle` stops waiting; the run
  goes on.

The body and context are converted when the message is sent, so a message
that cannot be converted is refused at once. Every handler listening on the
input runs, in declaration order; a failed handler does not stop the
others.

## Workers and order

By default an app has one worker: messages run one at a time, in the order
they were sent, and the app is a single stream of events.

With `Workers: n`, up to `n` messages run at the same time. Messages with
the same `Key`, such as a conversation or customer ID, still run one at a
time and in order; messages with different keys run in parallel. A message
without a key has no ordering guarantee.

The built-in queue holds `QueueSize` messages (default 1000) in memory. A
`Queue` implementation, such as one backed by a database, replaces it.

## Errors and logging

A run that fails ends with a `*jeva.RuntimeError`:

| Kind | Cause |
|---|---|
| `model` | The request failed, the model refused, or its answer was invalid. |
| `data` | A data source failed or returned nil or a non-value. |
| `service` | A service failed or returned a non-value. |
| `output` | An output failed. |
| `case` | No `case` branch matched. |
| `value` | An operation on values of the wrong kind, such as text plus a number. |
| `timeout` | A binding or the whole run took too long. |
| `limit` | A run made too many model requests or emissions, or built too large a text. |

Each error carries its position in the program and the message it was
handling, and `errors.Is` and `errors.As` reach the cause. Every error is
logged through `log/slog` at error level with `app`, `input`, `message_id`,
`version`, `kind` and `pos`, and passed to `AppConfig.OnError`.

`Options.Logger` sets the logger (default `slog.Default()`); each app's
records carry `app=<name>`. Applications that use zerolog can route slog
records to it with an adapter.

## Timeouts and limits

| | Default | |
|---|---|---|
| `Timeouts.Run` | 2m | one run of a handler |
| `Timeouts.Model` | 30s | one model request, with its retries |
| `Timeouts.Data` | 10s | one data read |
| `Timeouts.Service` | 30s | one service call |
| `Timeouts.Output` | 10s | one emission |
| `Limits.ModelRequests` | 50 | model requests per run |
| `Limits.Emissions` | 100 | emissions per run |
| `Limits.TextBytes` | 1 MiB | the largest text a run may build |

Set them in `Options` for every app, or in `AppConfig` for one; zero fields
inherit. There is no infinite timeout. The language itself has no
unbounded loops and no recursion, so these bound what the outside world
costs.

## Traces and stats

`AppConfig.OnTrace` receives a `*jeva.Trace` after every run: the message,
the handler, and every step in order: each model request with its questions
and answers, each data read (marked when served from the cache), each
service call and each emission, with times and errors. It answers "why did
the agent do that?" Tracing is off unless `OnTrace` is set.

`app.Stats()` returns counters: messages queued, running, handled and
failed; reloads; model requests, model time and tokens; data reads, service
calls and emissions.

## Live updates

Programs change while they run; agents may edit their own code. Updating an
app is an ordinary, safe operation:

- `app.Reload(ctx)` recompiles from the app's sources;
- `app.Update(ctx, cfg)` does the same with new bindings, sources, workers,
  timeouts or callbacks;
- `AppConfig.Watch` checks the source files at an interval and reloads when
  one changes, appears or disappears.

The guarantees:

1. **Nothing is lost.** Messages keep queueing during an update.
2. **Nothing is cut short.** A run finishes on the version it started with.
3. **One version at a time.** The new version goes live after every run of
   the old one has finished, so two versions never handle messages at once.
4. **A bad version never goes live.** It must compile, its bindings must be
   complete, and `AppConfig.Verify` must accept it. Otherwise the current
   version keeps running and the error is returned and reported to
   `OnReload`.
5. **Every message knows its version**: `MessageInfo.Version` is in results,
   errors, traces and logs.

Reloading unchanged sources does nothing. Writers should replace files
atomically (write a temporary file, then rename it). A broken file is
reported once, not on every check.

A service may edit the app's own program and call `Reload` with the context
it was given. The switch must wait for that very run, so `Reload` returns
as soon as the new version is valid, and the switch happens when the run
ends.

## Stopping

`rt.Unload(ctx, name)` and `rt.Close(ctx)` stop accepting messages, run what
is queued, and wait for running messages until `ctx` ends. Runs still going
then are cancelled and fail with `timeout`; messages still in the built-in
queue are dropped and logged, and callers of `Handle` get `jeva.ErrClosed`.
A custom queue keeps its messages.

## Values

| Jeva | Go |
|---|---|
| text | `string` |
| number | `float64`, never NaN or infinite |
| bool | `bool` |
| null | `nil` |
| list | `[]jeva.Value` |
| record | `*jeva.Record`, fields in order |

`jeva.ToValue` converts Go values: numbers of any type, slices, maps with
string keys (fields sorted by name), structs (fields in declaration order,
with `json` tags). `jeva.FromValue` converts back, as `json.Unmarshal`
would. `jeva.ToJSON` and `jeva.FromJSON` keep the order of record fields.
Values reaching a binding must not be modified: they may be shared with the
running program.

## Testing programs

Load the program with a scripted model, send a message with `Handle`, and
check what it emitted:

```go
model := mock.New(map[string]jeva.Answer{"topic": mock.Choice("other", 0.9)})
rt := jeva.New(jeva.Options{Model: model})
defer rt.Close(ctx)
app, err := rt.Load(ctx, "triage", cfg)
res, err := app.Handle(ctx, "inbox", jeva.Message{Body: Message{"c-1", "Hello"}})
// res.Emissions[0].Output == "people"
```

The [triage example](../examples/triage/) has a complete test. A `Verify`
function can run such checks before every new version goes live.
