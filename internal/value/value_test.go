package value

import (
	"math"
	"testing"
)

func TestFormatNumber(t *testing.T) {
	for f, want := range map[float64]string{
		2: "2", 1.5: "1.5", 0.85: "0.85", -3: "-3", math.Copysign(0, -1): "0",
		1e21: "1e+21", 1e-7: "1e-7", 123456789012: "123456789012", 1.0 / 3: "0.3333333333333333",
	} {
		if got := FormatNumber(f); got != want {
			t.Errorf("FormatNumber(%v) = %q, want %q", f, got, want)
		}
	}
}

func TestReadNumber(t *testing.T) {
	yes := map[string]float64{"42": 42, " 0.85 ": 0.85, "-1e3": -1000, "0": 0, "1E+2": 100}
	for s, want := range yes {
		if got, ok := ReadNumber(s); !ok || got != want {
			t.Errorf("ReadNumber(%q) = %v, %v", s, got, ok)
		}
	}
	for _, s := range []string{"ten", "1,000", "+5", "", "01", "1.", ".5", "1e", "0x10", "1e999", "NaN", "Infinity"} {
		if _, ok := ReadNumber(s); ok {
			t.Errorf("ReadNumber(%q) should fail", s)
		}
	}
}

func TestEqual(t *testing.T) {
	r1 := NewRecord(Field{"a", 1.0}, Field{"b", "x"})
	r2 := NewRecord(Field{"b", "x"}, Field{"a", "1"})
	cases := []struct {
		a, b Value
		want bool
	}{
		{"5", 5.0, true}, {5.0, "5", true}, {"5", "5.0", false}, {"true", true, false},
		{nil, "", false}, {nil, nil, true}, {[]Value{1.0, "a"}, []Value{"1", "a"}, true},
		{r1, r2, true}, {r1, NewRecord(Field{"a", 1.0}), false},
	}
	for _, c := range cases {
		if got := Equal(c.a, c.b); got != c.want {
			t.Errorf("Equal(%v, %v) = %v", c.a, c.b, got)
		}
	}
}

func TestBinary(t *testing.T) {
	if v, err := Binary(Add, "2", 3.0); err != nil || v != 5.0 {
		t.Errorf("\"2\" + 3 = %v, %v", v, err)
	}
	if v, err := Binary(Greater, "10", 9.0); err != nil || v != true {
		t.Errorf("\"10\" > 9 = %v, %v", v, err)
	}
	for _, c := range []struct {
		op   Op
		a, b Value
	}{{Add, "a", 1.0}, {Div, 1.0, 0.0}, {Mod, 1.0, 0.0}, {Mul, 1e300, 1e300}, {Less, true, 1.0}} {
		if _, err := Binary(c.op, c.a, c.b); err == nil {
			t.Errorf("%v %s %v should fail", c.a, c.op, c.b)
		}
	}
}

func TestRecord(t *testing.T) {
	r := NewRecord()
	for i := 0; i < 20; i++ {
		r.Set(string(rune('a'+i)), float64(i))
	}
	r.Set("c", "again")
	if v, _ := r.Get("c"); v != "again" || r.Len() != 20 {
		t.Errorf("Set on an indexed record: %v %d", v, r.Len())
	}
	if v, ok := r.Get("t"); !ok || v != 19.0 {
		t.Errorf("Get t = %v", v)
	}
	p, _ := Project([]Value{r}, []string{"b", "zz"})
	pr := p.([]Value)[0].(*Record)
	if pr.Len() != 2 || pr.Names()[1] != "zz" {
		t.Errorf("projection: %v", pr.Names())
	}
	if z, _ := pr.Get("zz"); z != nil {
		t.Errorf("missing field should be null")
	}
}

func TestIndex(t *testing.T) {
	xs := []Value{"a", "b"}
	if v, err := Index(xs, 1.0); err != nil || v != "b" {
		t.Errorf("xs[1] = %v %v", v, err)
	}
	for _, i := range []Value{2.0, -1.0, 0.5, "0"} {
		if _, err := Index(xs, i); err == nil {
			t.Errorf("xs[%v] should fail", i)
		}
	}
}

func TestBuiltins(t *testing.T) {
	call := func(name string, args ...Value) (Value, error) { return Builtins[name].Fn(args) }
	check := func(want Value, name string, args ...Value) {
		t.Helper()
		got, err := call(name, args...)
		if err != nil || !Equal(got, want) || KindOf(got) != KindOf(want) {
			t.Errorf("%s%v = %v, %v; want %v", name, args, got, err, want)
		}
	}
	check(3.0, "len", "héé")
	check(2.0, "len", []Value{1.0, 2.0})
	check("1.5", "text", 1.5)
	check(42.0, "number", " 42 ")
	check("a, 1, true", "join", []Value{"a", 1.0, true}, ", ")
	check(true, "contains", "hello", "ell")
	check("ABC", "upper", "abc")
	check("x", "trim", "  x ")
	check(3.0, "round", 2.5)
	check(-3.0, "round", -2.5)
	check(1.24, "round", 1.235, 2.0)
	check(1.0, "min", 1.0, "2")
	check(true, "has", NewRecord(Field{"a", nil}), "a")
	for _, c := range [][]Value{{"len", 5.0}, {"number", "x"}, {"join", "a", ","}, {"has", "a", "a"}, {"round", 1.0, 0.5}} {
		if _, err := call(c[0].(string), c[1:]...); err == nil {
			t.Errorf("%v should fail", c)
		}
	}
}

func TestOptions(t *testing.T) {
	list := []Value{
		NewRecord(Field{"id", "a"}, Field{"about", "x"}),
		NewRecord(Field{"id", 7.0}),
	}
	opts, err := OptionsFrom(list, "id")
	if err != nil || len(opts) != 2 || opts[1].Name != "7" || opts[1].Value != nil {
		t.Fatalf("OptionsFrom: %v %v", opts, err)
	}
	if d := opts[0].Value.(*Record); d.Len() != 1 || d.Names()[0] != "about" {
		t.Errorf("description: %v", d.Names())
	}
	if err := CheckOptions([]Field{{Name: "a"}, {Name: "a"}}); err == nil {
		t.Error("duplicate options accepted")
	}
	if _, err := LevelsOf([]Value{"a"}); err == nil {
		t.Error("one level accepted")
	}
}
