package value

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"math"
	"strconv"
)

// All iterates over the fields in order.
func (r *Record) All() iter.Seq2[string, Value] {
	return func(yield func(string, Value) bool) {
		for i, n := range r.names {
			if !yield(n, r.vals[i]) {
				return
			}
		}
	}
}

// MarshalJSON writes the record as a JSON object, fields in order.
func (r *Record) MarshalJSON() ([]byte, error) {
	return AppendJSON(nil, r)
}

// UnmarshalJSON reads a JSON object, keeping the order of its fields.
func (r *Record) UnmarshalJSON(b []byte) error {
	v, err := FromJSON(b)
	if err != nil {
		return err
	}
	x, ok := v.(*Record)
	if !ok {
		return fmt.Errorf("jeva: a record must be a JSON object, found %s", Describe(v))
	}
	*r = *x
	return nil
}

// AppendJSON appends the JSON encoding of a data value to b.
func AppendJSON(b []byte, v Value) ([]byte, error) {
	switch x := v.(type) {
	case nil:
		return append(b, "null"...), nil
	case bool:
		return strconv.AppendBool(b, x), nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, errors.New("jeva: a number that is not finite has no JSON form")
		}
		return append(b, FormatNumber(x)...), nil
	case string:
		q, _ := json.Marshal(x)
		return append(b, q...), nil
	case []Value:
		b = append(b, '[')
		for i, e := range x {
			if i > 0 {
				b = append(b, ',')
			}
			var err error
			if b, err = AppendJSON(b, e); err != nil {
				return nil, err
			}
		}
		return append(b, ']'), nil
	case *Record:
		b = append(b, '{')
		for i, n := range x.names {
			if i > 0 {
				b = append(b, ',')
			}
			q, _ := json.Marshal(n)
			b = append(append(b, q...), ':')
			var err error
			if b, err = AppendJSON(b, x.vals[i]); err != nil {
				return nil, err
			}
		}
		return append(b, '}'), nil
	}
	return nil, fmt.Errorf("jeva: %s has no JSON form", Describe(v))
}

// FromJSON reads one JSON value, keeping the order of object fields.
// Numbers become float64; a number too large to be finite is an error.
func FromJSON(b []byte) (Value, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	v, err := readJSON(d, 0)
	if err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("jeva: extra data after a JSON value")
	}
	return v, nil
}

const maxJSONDepth = 1000

func readJSON(d *json.Decoder, depth int) (Value, error) {
	if depth > maxJSONDepth {
		return nil, errors.New("jeva: JSON nested too deeply")
	}
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch t := t.(type) {
	case nil, bool, string:
		return t, nil
	case json.Number:
		f, err := strconv.ParseFloat(string(t), 64)
		if err != nil || math.IsInf(f, 0) {
			return nil, fmt.Errorf("jeva: the number %s is too large", t)
		}
		return f, nil
	case json.Delim:
		switch t {
		case '[':
			list := []Value{}
			for d.More() {
				e, err := readJSON(d, depth+1)
				if err != nil {
					return nil, err
				}
				list = append(list, e)
			}
			_, err := d.Token()
			return list, err
		case '{':
			r := NewRecord()
			for d.More() {
				k, err := d.Token()
				if err != nil {
					return nil, err
				}
				e, err := readJSON(d, depth+1)
				if err != nil {
					return nil, err
				}
				r.Set(k.(string), e)
			}
			_, err := d.Token()
			return r, err
		}
	}
	return nil, fmt.Errorf("jeva: unexpected JSON %v", t)
}
