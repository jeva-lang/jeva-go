# Jeva for Go

The Go implementation of [Jeva](https://jeva.alexna.ca), a small language for
programming fast AI judgment with System One models such as TypeSafe's Jev.

> **Status: early.** The compiler (`internal/…`), the public runtime
> (`jeva`: apps, queue and workers, bindings, timeouts, traces, live reload)
> and the models (`model/jev` for TypeSafe Jev, `model/decisions` for the
> OpenAI Decisions API, `model/mock` for tests) are written. Next are the
> ready-made outputs and data sources, `jevatest` and the CLI. The design is
> in [docs/design.md](docs/design.md) and the API in [docs/api.md](docs/api.md).
> The language itself is specified in [jeva-lang/jeva](https://github.com/jeva-lang/jeva).

## Goals

- **Easy to embed.** A host program loads a Jeva program, binds its inputs,
  outputs, services and data sources, and delivers messages.
- **No third-party dependencies.** Only the Go standard library.
- **Conformance.** Passes the language's conformance suite.
- **The `jeva` CLI** for running and checking programs from the command line.

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
