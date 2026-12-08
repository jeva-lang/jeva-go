# Examples

Complete Go programs that embed Jeva. Each runs offline with a scripted
model; `hello` and `triage` use TypeSafe Jev instead when
`TYPESAFE_API_KEY` is set. Each has a test that checks its output.

| Example | Shows |
|---------|-------|
| [hello](hello/) | Hello, world: the genesis program over seven mornings. Loading an app, an output, messages with context, a scripted model. |
| [triage](triage/) | Support triage: data, a service, two outputs, `Handle` for request and response, workers with ordering keys, and how to test a program. |
| [reload](reload/) | Live updates: watching a source folder, switching versions safely, and a broken edit that never goes live. |

```sh
go run ./examples/hello
TYPESAFE_API_KEY=... go run ./examples/triage
```
