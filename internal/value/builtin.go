package value

import (
	"math"
	"strings"
	"unicode/utf8"
)

// Builtin is a built-in function (spec Appendix B). Built-in functions have
// no side effects, so the checker may call them on constants.
type Builtin struct {
	Name     string
	Min, Max int    // number of arguments
	Result   Kind   // the kind of the result
	Usage    string // as shown in error messages
	Fn       func(args []Value) (Value, error)
}

// Builtins are the built-in functions by name.
var Builtins = map[string]*Builtin{}

func init() {
	for _, b := range []*Builtin{
		{"len", 1, 1, Number, "len(x)", builtinLen},
		{"text", 1, 1, Text, "text(x)", builtinText},
		{"number", 1, 1, Number, "number(t)", builtinNumber},
		{"join", 2, 2, Text, "join(list, separator)", builtinJoin},
		{"contains", 2, 2, Bool, "contains(text, part)", builtinContains},
		{"lower", 1, 1, Text, "lower(t)", textFunc("lower", strings.ToLower)},
		{"upper", 1, 1, Text, "upper(t)", textFunc("upper", strings.ToUpper)},
		{"trim", 1, 1, Text, "trim(t)", textFunc("trim", strings.TrimSpace)},
		{"round", 1, 2, Number, "round(n) or round(n, digits)", builtinRound},
		{"min", 2, 2, Number, "min(a, b)", minMax("min", math.Min)},
		{"max", 2, 2, Number, "max(a, b)", minMax("max", math.Max)},
		{"has", 2, 2, Bool, "has(record, name)", builtinHas},
	} {
		Builtins[b.Name] = b
	}
}

func builtinLen(a []Value) (Value, error) {
	switch x := a[0].(type) {
	case string:
		return float64(utf8.RuneCountInString(x)), nil
	case []Value:
		return float64(len(x)), nil
	case *Record:
		return float64(x.Len()), nil
	}
	return nil, errorf("len needs a text, a list or a record, found %s", Describe(a[0]))
}

func builtinText(a []Value) (Value, error) {
	switch x := a[0].(type) {
	case string:
		return x, nil
	case float64, bool:
		s, _ := Interpolate(x)
		return s, nil
	}
	return nil, errorf("text needs a number or a bool, found %s", Describe(a[0]))
}

func builtinNumber(a []Value) (Value, error) {
	if n, ok := ToNumber(a[0]); ok {
		return n, nil
	}
	return nil, errorf("number: %s does not read as a number", Describe(a[0]))
}

func builtinJoin(a []Value) (Value, error) {
	xs, ok := a[0].([]Value)
	if !ok {
		return nil, errorf("join needs a list, found %s", Describe(a[0]))
	}
	sep, ok := a[1].(string)
	if !ok {
		return nil, errorf("join needs a text separator, found %s", Describe(a[1]))
	}
	var b strings.Builder
	for i, x := range xs {
		s, err := Interpolate(x)
		if err != nil {
			return nil, errorf("join: element %d is %s", i, Describe(x))
		}
		if i > 0 {
			b.WriteString(sep)
		}
		b.WriteString(s)
	}
	return b.String(), nil
}

func builtinContains(a []Value) (Value, error) {
	t, ok1 := a[0].(string)
	p, ok2 := a[1].(string)
	if !ok1 || !ok2 {
		return nil, errorf("contains needs two texts, found %s and %s", Describe(a[0]), Describe(a[1]))
	}
	return strings.Contains(t, p), nil
}

func textFunc(name string, f func(string) string) func([]Value) (Value, error) {
	return func(a []Value) (Value, error) {
		t, ok := a[0].(string)
		if !ok {
			return nil, errorf("%s needs a text, found %s", name, Describe(a[0]))
		}
		return f(t), nil
	}
}

func builtinRound(a []Value) (Value, error) {
	n, ok := ToNumber(a[0])
	if !ok {
		return nil, errorf("round needs a number, found %s", Describe(a[0]))
	}
	d := 0.0
	if len(a) == 2 {
		d, ok = ToNumber(a[1])
		if !ok || d != math.Trunc(d) || d < -15 || d > 15 {
			return nil, errorf("round: digits must be a whole number from -15 to 15, found %s", Describe(a[1]))
		}
	}
	if d == 0 {
		return math.Round(n), nil
	}
	p := math.Pow(10, d)
	r := math.Round(n*p) / p
	if math.IsInf(r, 0) || math.IsNaN(r) {
		return n, nil // too large to have digits to round
	}
	return r, nil
}

func minMax(name string, f func(x, y float64) float64) func([]Value) (Value, error) {
	return func(a []Value) (Value, error) {
		x, ok1 := ToNumber(a[0])
		y, ok2 := ToNumber(a[1])
		if !ok1 || !ok2 {
			return nil, errorf("%s needs two numbers, found %s and %s", name, Describe(a[0]), Describe(a[1]))
		}
		return f(x, y), nil
	}
}

func builtinHas(a []Value) (Value, error) {
	r, ok := a[0].(*Record)
	if !ok {
		return nil, errorf("has needs a record, found %s", Describe(a[0]))
	}
	n, ok := a[1].(string)
	if !ok {
		return nil, errorf("has needs a field name as text, found %s", Describe(a[1]))
	}
	_, found := r.Get(n)
	return found, nil
}
