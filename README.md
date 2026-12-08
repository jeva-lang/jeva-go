# Jeva for Go

The Go implementation of [Jeva](https://jeva.alexna.ca), a small language for
programming fast AI judgment with System One models such as TypeSafe's Jev.

> **Status: early.** The lexer and parser (`internal/syntax`), the checker
> (`internal/check`), values (`internal/value`) and the compiler and
> interpreter (`internal/exec`) are written; the public runtime (`jeva`) and
> the model providers are next. The design is in
> [docs/design.md](docs/design.md) and the planned API in [docs/api.md](docs/api.md).
> The language itself is specified in [jeva-lang/jeva](https://github.com/jeva-lang/jeva).

## Goals

- **Easy to embed.** A host program loads a Jeva program, binds its inputs,
  outputs, services and data sources, and delivers messages.
- **No third-party dependencies.** Only the Go standard library.
- **Conformance.** Passes the language's conformance suite.
- **The `jeva` CLI** for running and checking programs from the command line.

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
