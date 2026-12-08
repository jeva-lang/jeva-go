// Package jeva runs Jeva programs inside a Go application.
//
// A Runtime holds apps. An app is a Jeva program with its bindings: the
// model that answers its questions, and the Go code behind its outputs,
// data sources and services. Messages sent to an app's inputs wait in its
// queue and are handled by its workers, one at a time by default, so an app
// is a single stream of events (spec §3.4).
//
//	rt := jeva.New(jeva.Options{Model: model})
//	defer rt.Close(ctx)
//	app, err := rt.Load(ctx, "support", jeva.AppConfig{
//	    Sources: os.DirFS("agents/support"),
//	    Outputs: map[string]jeva.Output{"reply": jeva.OutputFunc(send)},
//	})
//	err = app.Send(ctx, "inbox", jeva.Message{Body: "Where is my order?"})
//
// Programs are compiled once, to Go closures, and shared by every run. An
// app's program can be replaced while it runs (App.Reload, App.Update,
// AppConfig.Watch) without losing or cutting short any message.
//
// Every exported method is safe for concurrent use.
package jeva

import (
	"github.com/jeva-lang/jeva-go/internal/api"
	"github.com/jeva-lang/jeva-go/internal/value"
)

// Value is a Jeva value in Go:
//
//	text    string
//	number  float64, never NaN or infinite
//	bool    bool
//	null    nil
//	list    []Value
//	record  *Record
//
// Values reaching a binding must not be modified: they may be shared with
// the running program.
type Value = value.Value

// Record is a record: fields with unique names, in order. It encodes to and
// from JSON keeping that order.
type Record = value.Record

// Field is one field of a record.
type Field = value.Field

// NewRecord builds a record. A name given twice keeps its first position and
// its last value.
func NewRecord(fields ...Field) *Record { return value.NewRecord(fields...) }

// Pos is a position in a source file. Line and Column are 1-based.
type Pos = api.Pos

// MessageInfo identifies the message a run is handling. It is passed to
// every binding, so outputs, data sources and services can log or route by
// it.
type MessageInfo = api.MessageInfo

// ModelRequest is one request to a model: a state and one or more
// questions (spec §10.4).
type ModelRequest = api.ModelRequest

// Question is one question of a request, ready to be sent.
type Question = api.Question

// QuestionKind is Noul, Choice or Score.
type QuestionKind = api.QuestionKind

const (
	Noul   = api.Noul
	Choice = api.Choice
	Score  = api.Score
)

// Option is one option of a choice.
type Option = api.Option

// ModelResponse holds one answer per question, in the order of the request.
type ModelResponse = api.ModelResponse

// Answer is a model's answer to one question:
//
//   - noul: P, the probability of yes;
//   - choice: Choice, Confidence, and Probabilities per option in declared
//     order;
//   - score: Score between 0 and the number of levels minus one,
//     Confidence, and Probabilities per level, lowest first.
//
// The runtime checks every answer; one that does not fit its question is a
// model error, so a faulty provider can never produce a false answer.
type Answer = api.Answer

// Usage counts the tokens of a request, when the provider reports them.
type Usage = api.Usage

// ErrorKind is the kind of a runtime error (spec §15.2).
type ErrorKind = api.ErrorKind

const (
	ErrModel   = api.ErrModel
	ErrService = api.ErrService
	ErrData    = api.ErrData
	ErrOutput  = api.ErrOutput
	ErrCase    = api.ErrCase
	ErrValue   = api.ErrValue
	ErrTimeout = api.ErrTimeout
	ErrLimit   = api.ErrLimit
)
