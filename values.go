package jeva

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"

	"github.com/jeva-lang/jeva-go/internal/value"
)

// ToValue converts a Go value to a Jeva value: strings, numbers of any type,
// bools, nil, slices, maps with string keys (fields sorted by name, as
// encoding/json does), structs (fields in declaration order, honoring json
// tags), json.RawMessage, and anything implementing json.Marshaler.
// Values that are already Jeva values are checked and kept.
func ToValue(x any) (Value, error) {
	switch v := x.(type) {
	case nil, bool, string:
		return v, nil
	case float64:
		return finite(v)
	case float32:
		return finite(float64(v))
	case int:
		return float64(v), nil
	case int8:
		return float64(v), nil
	case int16:
		return float64(v), nil
	case int32:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case uint:
		return float64(v), nil
	case uint8:
		return float64(v), nil
	case uint16:
		return float64(v), nil
	case uint32:
		return float64(v), nil
	case uint64:
		return float64(v), nil
	case []any:
		out := make([]Value, len(v))
		for i, e := range v {
			c, err := ToValue(e)
			if err != nil {
				return nil, err
			}
			out[i] = c
		}
		return out, nil
	case []string:
		out := make([]Value, len(v))
		for i, e := range v {
			out[i] = e
		}
		return out, nil
	case map[string]any:
		names := make([]string, 0, len(v))
		for n := range v {
			names = append(names, n)
		}
		sort.Strings(names)
		r := value.NewRecord()
		for _, n := range names {
			c, err := ToValue(v[n])
			if err != nil {
				return nil, err
			}
			r.Set(n, c)
		}
		return r, nil
	case *Record:
		if v == nil {
			return nil, nil
		}
		for n, e := range v.All() {
			if _, err := ToValue(e); err != nil {
				return nil, fmt.Errorf("jeva: field %s: %w", n, err)
			}
		}
		return v, nil
	case json.RawMessage:
		return value.FromJSON(v)
	}
	b, err := json.Marshal(x)
	if err != nil {
		return nil, fmt.Errorf("jeva: cannot convert %T to a value: %w", x, err)
	}
	return value.FromJSON(b)
}

func finite(f float64) (Value, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, fmt.Errorf("jeva: %v is not a number Jeva can hold", f)
	}
	return f, nil
}

// FromValue converts a Value into a Go value, as json.Unmarshal would. A
// target of type *Value receives the value itself.
func FromValue(v Value, target any) error {
	if t, ok := target.(*Value); ok {
		*t = v
		return nil
	}
	b, err := value.AppendJSON(nil, v)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, target)
}

// ToJSON encodes a value as JSON, keeping the order of record fields.
func ToJSON(v Value) ([]byte, error) { return value.AppendJSON(nil, v) }

// FromJSON decodes JSON into a value, keeping the order of object fields.
func FromJSON(b []byte) (Value, error) { return value.FromJSON(b) }
