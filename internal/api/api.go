// Package api holds the types shared by the interpreter and the public
// jeva package: model requests and answers, positions and error kinds. The
// jeva package re-exports them as aliases.
package api

import (
	"fmt"

	"github.com/jeva-lang/jeva-go/internal/value"
)

// Value is a Jeva data value.
type Value = value.Value

// Pos is a position in a source file. Line and Column are 1-based.
type Pos struct {
	File         string
	Line, Column int
}

func (p Pos) String() string {
	if p.File == "" {
		return "-"
	}
	return fmt.Sprintf("%s:%d:%d", p.File, p.Line, p.Column)
}

// MessageInfo identifies the message a run is handling.
type MessageInfo struct {
	App, Input, ID, Key string
	Version             string // the program version that ran the message
}

// QuestionKind is noul, choice or score.
type QuestionKind int

const (
	Noul QuestionKind = iota + 1
	Choice
	Score
)

func (k QuestionKind) String() string {
	return [...]string{"", "noul", "choice", "score"}[k]
}

// ModelRequest is one request to a model: one state and one or more
// questions (spec §10.4).
type ModelRequest struct {
	State     Value
	Questions []Question
	Message   MessageInfo
}

// Question is one question of a request, ready to be sent.
type Question struct {
	Name         string
	Kind         QuestionKind
	Instructions Value    // text, or a record of instruction fields (spec §9.2)
	Yes, No      Value    // noul criteria; nil when not given
	Options      []Option // choice, in declared order
	Levels       []Value  // score level descriptions, lowest first
}

// Option is one option of a choice.
type Option struct {
	Name        string
	Description Value // nil when there is none
}

// ModelResponse holds one answer per question, in the order of the request.
type ModelResponse struct {
	Answers []Answer
	Usage   Usage
}

// Answer is a model's answer to one question, as the provider reports it.
type Answer struct {
	Refused       bool      // the model declined; a model error (spec §15.3)
	P             float64   // noul: the probability of yes
	Choice        string    // choice: the selected option
	Score         float64   // score: the probability-weighted level
	Confidence    float64   // choice and score
	Probabilities []float64 // choice: per option in declared order; score: per level
}

// Usage counts the tokens of a request, when the provider reports them.
type Usage struct {
	InputTokens, OutputTokens int
}

// ErrorKind is the kind of a runtime error (spec §15.2).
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
