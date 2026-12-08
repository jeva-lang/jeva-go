package value

// Limits on options and levels (spec §9.3, §9.4).
const (
	MaxOptions = 255
	MinLevels  = 2
	MaxLevels  = 10
)

// OptionsFrom makes one option per record of a list, named by the record's
// field `by`; the rest of the record is the description, or null when
// nothing is left (spec §9.3, `from list by field`).
func OptionsFrom(list Value, by string) ([]Field, error) {
	xs, ok := list.([]Value)
	if !ok {
		return nil, errorf("options from: needs a list of records, found %s", Describe(list))
	}
	out := make([]Field, 0, len(xs))
	for i, x := range xs {
		r, ok := x.(*Record)
		if !ok {
			return nil, errorf("options from: element %d is %s, not a record", i, Describe(x))
		}
		v, ok := r.Get(by)
		if !ok {
			return nil, errorf("options from: element %d has no field %q", i, by)
		}
		var name string
		switch n := v.(type) {
		case string:
			name = n
		case float64:
			name = FormatNumber(n)
		default:
			return nil, errorf("options from: the %q of element %d is %s; an option name is text or a number", by, i, Describe(v))
		}
		var desc Value
		if r.Len() > 1 {
			d := &Record{names: make([]string, 0, r.Len()-1), vals: make([]Value, 0, r.Len()-1)}
			for j, n := range r.names {
				if n != by {
					d.Set(n, r.vals[j])
				}
			}
			desc = d
		}
		out = append(out, Field{Name: name, Value: desc})
	}
	return out, nil
}

// OptionsOf reads `options: expr`: a list of text (names only) or a record
// from names to descriptions (spec §9.3).
func OptionsOf(v Value) ([]Field, error) {
	switch x := v.(type) {
	case []Value:
		out := make([]Field, len(x))
		for i, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, errorf("options: element %d is %s; a list of options holds their names as text", i, Describe(e))
			}
			out[i] = Field{Name: s}
		}
		return out, nil
	case *Record:
		out := make([]Field, x.Len())
		for i := range x.names {
			out[i] = Field{Name: x.names[i], Value: x.vals[i]}
		}
		return out, nil
	}
	return nil, errorf("options must be a list of names or a record, found %s", Describe(v))
}

// CheckOptions checks the final options of a choice: 1 to 255 of them,
// with unique names. It returns the first repeated name, if any.
func CheckOptions(opts []Field) error {
	if len(opts) == 0 || len(opts) > MaxOptions {
		return errorf("a choice has 1 to %d options, found %d", MaxOptions, len(opts))
	}
	seen := make(map[string]bool, len(opts))
	for _, o := range opts {
		if seen[o.Name] {
			return errorf("option %q appears twice", o.Name)
		}
		seen[o.Name] = true
	}
	return nil
}

// LevelsOf reads `levels: expr`: a list of 2 to 10 descriptions (spec §9.4).
func LevelsOf(v Value) ([]Value, error) {
	xs, ok := v.([]Value)
	if !ok {
		return nil, errorf("levels must be a list, found %s", Describe(v))
	}
	if err := CheckLevels(len(xs)); err != nil {
		return nil, err
	}
	return xs, nil
}

// CheckLevels checks the number of levels of a score.
func CheckLevels(n int) error {
	if n < MinLevels || n > MaxLevels {
		return errorf("a score has %d to %d levels, found %d", MinLevels, MaxLevels, n)
	}
	return nil
}
