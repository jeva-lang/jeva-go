// Package value implements Jeva data values and the operations on them
// (spec §7, §12.2, Appendix B). The checker uses it to evaluate constants at
// compile time and the interpreter uses it at run time, so both follow the
// same rules.
//
// A Value is one of: nil (null), bool, float64 (number, never NaN or
// infinite), string (text), []Value (list) or *Record (record). Values are
// immutable once built.
package value

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Value is a Jeva data value.
type Value = any

// Kind is the kind of a data value.
type Kind uint8

const (
	Invalid Kind = iota
	Null
	Bool
	Number
	Text
	List
	RecordKind
)

var kindNames = [...]string{"invalid", "null", "bool", "number", "text", "list", "record"}

func (k Kind) String() string { return kindNames[k] }

// KindOf returns the kind of v, or Invalid if v is not a data value.
func KindOf(v Value) Kind {
	switch v.(type) {
	case nil:
		return Null
	case bool:
		return Bool
	case float64:
		return Number
	case string:
		return Text
	case []Value:
		return List
	case *Record:
		return RecordKind
	}
	return Invalid
}

// Error is an invalid operation on values: a `value` runtime error
// (spec §15.2), or a compile error when it happens in a constant.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func errorf(format string, args ...any) error { return &Error{Msg: fmt.Sprintf(format, args...)} }

// Describer is implemented by values that are not data values, such as
// answers, to name themselves in error messages.
type Describer interface{ Describe() string }

// Describe names a value for an error message: its kind and, for short
// scalars, the value itself.
func Describe(v Value) string {
	switch x := v.(type) {
	case Describer:
		return x.Describe()
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return "the number " + FormatNumber(x)
	case string:
		if utf8.RuneCountInString(x) > 30 {
			r := []rune(x)
			return fmt.Sprintf("the text %q", string(r[:27])+"...")
		}
		return fmt.Sprintf("the text %q", x)
	case []Value:
		return fmt.Sprintf("a list of %d", len(x))
	case *Record:
		return "a record"
	}
	return fmt.Sprintf("a %T", v)
}

// ---------- Records ----------

// Field is one field of a record.
type Field struct {
	Name  string
	Value Value
}

// Record is a record: fields with unique names, in order.
type Record struct {
	names []string
	vals  []Value
	idx   map[string]int // built when the record is large enough to need it
}

const indexAbove = 8

// NewRecord builds a record. A name given twice keeps its first position
// and its last value.
func NewRecord(fields ...Field) *Record {
	r := &Record{names: make([]string, 0, len(fields)), vals: make([]Value, 0, len(fields))}
	for _, f := range fields {
		r.Set(f.Name, f.Value)
	}
	return r
}

// Set adds or replaces a field. It is for building a record; a record that
// has been shared must not be changed.
func (r *Record) Set(name string, v Value) {
	if i, ok := r.find(name); ok {
		r.vals[i] = v
		return
	}
	r.names = append(r.names, name)
	r.vals = append(r.vals, v)
	if r.idx != nil {
		r.idx[name] = len(r.names) - 1
	} else if len(r.names) > indexAbove {
		r.idx = make(map[string]int, len(r.names))
		for i, n := range r.names {
			r.idx[n] = i
		}
	}
}

func (r *Record) find(name string) (int, bool) {
	if r.idx != nil {
		i, ok := r.idx[name]
		return i, ok
	}
	for i, n := range r.names {
		if n == name {
			return i, true
		}
	}
	return 0, false
}

// Len returns the number of fields.
func (r *Record) Len() int { return len(r.names) }

// Get returns the value of a field.
func (r *Record) Get(name string) (Value, bool) {
	if i, ok := r.find(name); ok {
		return r.vals[i], true
	}
	return nil, false
}

// Names returns the field names in order. The slice must not be modified.
func (r *Record) Names() []string { return r.names }

// At returns the i-th field.
func (r *Record) At(i int) (string, Value) { return r.names[i], r.vals[i] }

// ---------- Numbers and text ----------

// FormatNumber writes a number in its shortest decimal form that converts
// back to the same value, as JSON does (spec §6.3).
func FormatNumber(f float64) string {
	if f == 0 {
		return "0" // also -0
	}
	abs := math.Abs(f)
	if abs < 1e-6 || abs >= 1e21 {
		s := strconv.FormatFloat(f, 'e', -1, 64)
		// 1e-07 → 1e-7, as JSON writes it
		if n := len(s); n >= 4 && s[n-4] == 'e' && s[n-3] == '-' && s[n-2] == '0' {
			s = s[:n-2] + s[n-1:]
		}
		return s
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// ReadNumber reports whether text reads as a number (spec §7.3): after
// surrounding whitespace is removed, it is a JSON number with a finite value.
func ReadNumber(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if !isJSONNumber(s) {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func isJSONNumber(s string) bool {
	i := 0
	if i < len(s) && s[i] == '-' {
		i++
	}
	switch {
	case i < len(s) && s[i] == '0':
		i++
	case i < len(s) && s[i] >= '1' && s[i] <= '9':
		for i < len(s) && isDigit(s[i]) {
			i++
		}
	default:
		return false
	}
	if i < len(s) && s[i] == '.' {
		i++
		if i == len(s) || !isDigit(s[i]) {
			return false
		}
		for i < len(s) && isDigit(s[i]) {
			i++
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if i == len(s) || !isDigit(s[i]) {
			return false
		}
		for i < len(s) && isDigit(s[i]) {
			i++
		}
	}
	return i == len(s)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// ToNumber returns v as a number where an operation needs one (spec §7.3).
func ToNumber(v Value) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case string:
		return ReadNumber(x)
	}
	return 0, false
}

// Interpolate returns the text inserted for v by ${…} (spec §6.3).
func Interpolate(v Value) (string, error) {
	switch x := v.(type) {
	case string:
		return x, nil
	case float64:
		return FormatNumber(x), nil
	case bool:
		return strconv.FormatBool(x), nil
	}
	return "", errorf("cannot insert %s into text; select a text or number field", Describe(v))
}

// ---------- Operators ----------

// Equal compares two data values with == (spec §7.4).
func Equal(a, b Value) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case float64:
		switch y := b.(type) {
		case float64:
			return x == y
		case string:
			n, ok := ReadNumber(y)
			return ok && x == n
		}
	case string:
		switch y := b.(type) {
		case string:
			return x == y
		case float64:
			n, ok := ReadNumber(x)
			return ok && n == y
		}
	case []Value:
		y, ok := b.([]Value)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !Equal(x[i], y[i]) {
				return false
			}
		}
		return true
	case *Record:
		y, ok := b.(*Record)
		if !ok || x.Len() != y.Len() {
			return false
		}
		for i, n := range x.names {
			w, ok := y.Get(n)
			if !ok || !Equal(x.vals[i], w) {
				return false
			}
		}
		return true
	}
	return false
}

// Op is an arithmetic or ordering operator.
type Op uint8

const (
	Add Op = iota + 1
	Sub
	Mul
	Div
	Mod
	Less
	LessEq
	Greater
	GreaterEq
)

var opNames = [...]string{"", "+", "-", "*", "/", "%", "<", "<=", ">", ">="}

func (o Op) String() string { return opNames[o] }

// Binary applies an arithmetic or ordering operator to two values that must
// be numbers or numeric text (spec §12.2).
func Binary(op Op, a, b Value) (Value, error) {
	x, ok := ToNumber(a)
	if !ok {
		return nil, operandError(op, a)
	}
	y, ok := ToNumber(b)
	if !ok {
		return nil, operandError(op, b)
	}
	return Numbers(op, x, y)
}

// Numbers applies an operator to two numbers.
func Numbers(op Op, x, y float64) (Value, error) {
	var r float64
	switch op {
	case Add:
		r = x + y
	case Sub:
		r = x - y
	case Mul:
		r = x * y
	case Div:
		if y == 0 {
			return nil, errorf("division by zero")
		}
		r = x / y
	case Mod:
		if y == 0 {
			return nil, errorf("remainder by zero")
		}
		r = math.Mod(x, y)
	case Less:
		return x < y, nil
	case LessEq:
		return x <= y, nil
	case Greater:
		return x > y, nil
	case GreaterEq:
		return x >= y, nil
	}
	if math.IsInf(r, 0) || math.IsNaN(r) {
		return nil, errorf("%s %s %s is not a finite number", FormatNumber(x), op, FormatNumber(y))
	}
	return r, nil
}

func operandError(op Op, v Value) error {
	if _, ok := v.(string); ok {
		if op == Add {
			return errorf("%s is not a number; join text with interpolation: \"${a}${b}\"", Describe(v))
		}
		return errorf("%s is not a number", Describe(v))
	}
	return errorf("%s needs numbers, found %s", op, Describe(v))
}

// Negate applies unary minus.
func Negate(v Value) (Value, error) {
	x, ok := ToNumber(v)
	if !ok {
		return nil, errorf("- needs a number, found %s", Describe(v))
	}
	return -x, nil
}

// GetField reads r.name (spec §12.3).
func GetField(v Value, name string) (Value, error) {
	r, ok := v.(*Record)
	if !ok {
		return nil, errorf("cannot read .%s of %s", name, Describe(v))
	}
	f, ok := r.Get(name)
	if !ok {
		return nil, errorf("the record has no field %q%s", name, fieldHint(r))
	}
	return f, nil
}

func fieldHint(r *Record) string {
	if r.Len() == 0 {
		return "; it is empty"
	}
	if r.Len() > 12 {
		return ""
	}
	return "; its fields are " + strings.Join(r.names, ", ")
}

// Index reads xs[i] or r["name"] (spec §12.3).
func Index(v, i Value) (Value, error) {
	switch x := v.(type) {
	case []Value:
		n, ok := i.(float64)
		if !ok {
			return nil, errorf("a list index must be a number, found %s", Describe(i))
		}
		if n != math.Trunc(n) {
			return nil, errorf("a list index must be a whole number, found %s", FormatNumber(n))
		}
		if n < 0 || n >= float64(len(x)) {
			return nil, errorf("index %s is out of range for a list of %d", FormatNumber(n), len(x))
		}
		return x[int(n)], nil
	case *Record:
		s, ok := i.(string)
		if !ok {
			return nil, errorf("a record is indexed by text, found %s", Describe(i))
		}
		return GetField(x, s)
	}
	return nil, errorf("cannot index %s", Describe(v))
}

// Project returns r.{names}: a record with only those fields, missing ones
// null; on a list, every element is projected (spec §12.3).
func Project(v Value, names []string) (Value, error) {
	switch x := v.(type) {
	case *Record:
		r := &Record{names: make([]string, 0, len(names)), vals: make([]Value, 0, len(names))}
		for _, n := range names {
			f, _ := x.Get(n)
			r.Set(n, f)
		}
		return r, nil
	case []Value:
		out := make([]Value, len(x))
		for i, e := range x {
			p, err := Project(e, names)
			if err != nil {
				return nil, errorf("element %d: %s", i, err)
			}
			out[i] = p
		}
		return out, nil
	}
	return nil, errorf("a projection needs a record or a list of records, found %s", Describe(v))
}
