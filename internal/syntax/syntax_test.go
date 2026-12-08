package syntax

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

// parse parses files given as strings; the main file is "main.jeva".
func parse(t *testing.T, files map[string]string) (*Program, []*Error) {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, src := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(src)}
	}
	return Parse(fsys, "main.jeva")
}

func parseOK(t *testing.T, src string) *Program {
	t.Helper()
	prog, errs := parse(t, map[string]string{"main.jeva": src})
	for _, e := range errs {
		t.Errorf("unexpected error: %v", e)
	}
	return prog
}

func errorsOf(t *testing.T, files map[string]string) []string {
	t.Helper()
	_, errs := parse(t, files)
	var out []string
	for _, e := range errs {
		out = append(out, e.Error())
	}
	return out
}

func wantErrors(t *testing.T, src string, want ...string) {
	t.Helper()
	got := errorsOf(t, map[string]string{"main.jeva": src})
	if len(got) != len(want) {
		t.Fatalf("got %d errors, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.Contains(got[i], want[i]) {
			t.Errorf("error %d = %q, want it to contain %q", i, got[i], want[i])
		}
	}
}

// dump prints a syntax tree compactly, without positions.
func dump(x any) string {
	var b strings.Builder
	dumpValue(&b, reflect.ValueOf(x))
	return b.String()
}

func dumpValue(b *strings.Builder, v reflect.Value) {
	switch v.Kind() {
	case reflect.Invalid:
		b.WriteString("nil")
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			b.WriteString("nil")
			return
		}
		dumpValue(b, v.Elem())
	case reflect.Struct:
		t := v.Type()
		b.WriteString(t.Name())
		b.WriteString("{")
		first := true
		for i := 0; i < v.NumField(); i++ {
			f := t.Field(i)
			if f.Name == "Pos" || !f.IsExported() || v.Field(i).IsZero() {
				continue
			}
			if !first {
				b.WriteString(" ")
			}
			first = false
			b.WriteString(f.Name + ":")
			dumpValue(b, v.Field(i))
		}
		b.WriteString("}")
	case reflect.Slice:
		b.WriteString("[")
		for i := 0; i < v.Len(); i++ {
			if i > 0 {
				b.WriteString(" ")
			}
			dumpValue(b, v.Index(i))
		}
		b.WriteString("]")
	case reflect.String:
		fmt.Fprintf(b, "%q", v.String())
	default:
		if s, ok := v.Interface().(fmt.Stringer); ok {
			b.WriteString(s.String())
		} else {
			fmt.Fprint(b, v.Interface())
		}
	}
}

// exprOf parses `let x = <src>` and returns the expression.
func exprOf(t *testing.T, src string) Expr {
	t.Helper()
	prog := parseOK(t, "let x = "+src+"\n")
	if len(prog.Decls) != 1 {
		t.Fatalf("got %d declarations", len(prog.Decls))
	}
	return prog.Decls[0].(*ConstDecl).Value
}

func textOf(t *testing.T, src string) string {
	t.Helper()
	lit, ok := exprOf(t, src).(*TextLit)
	if !ok {
		t.Fatalf("not a text literal: %s", dump(exprOf(t, src)))
	}
	s, ok := lit.Static()
	if !ok {
		t.Fatalf("text has interpolation")
	}
	return s
}

// ---------- Whole programs ----------

func TestExamplePrograms(t *testing.T) {
	files, err := filepath.Glob("testdata/*.jeva")
	if err != nil || len(files) == 0 {
		t.Fatal("no test programs", err)
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			prog, errs := Parse(os.DirFS("testdata"), filepath.Base(f))
			for _, e := range errs {
				t.Errorf("%v", e)
			}
			if prog == nil || len(prog.Decls) == 0 {
				t.Fatal("no declarations")
			}
		})
	}
}

func TestGenesisShape(t *testing.T) {
	prog, errs := Parse(os.DirFS("testdata"), "genesis.jeva")
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	var kinds []string
	for _, d := range prog.Decls {
		kinds = append(kinds, reflect.TypeOf(d).Elem().Name())
	}
	want := "PortDecl PortDecl ConstDecl QuestionDecl QuestionDecl HandlerDecl"
	if got := strings.Join(kinds, " "); got != want {
		t.Fatalf("declarations = %s, want %s", got, want)
	}
	h := prog.Decls[5].(*HandlerDecl)
	c := h.Body.Stmts[1].(*CaseStmt)
	if len(c.Branches) != 3 || c.Branches[2].Patterns[0].Text != "not_good" {
		t.Fatalf("case = %s", dump(c))
	}
	q := prog.Decls[3].(*QuestionDecl)
	opts := q.Body.Entries[0].(*OptionBlock)
	o := opts.Entries[0].(*Option)
	if got, _ := o.Desc.(*TextLit).Static(); got != "Nothing has been made yet; darkness is upon the face of the deep" {
		t.Fatalf("description = %q", got)
	}
}

// ---------- Text (§6) ----------

func TestSingleLineText(t *testing.T) {
	cases := map[string]string{
		`"plain"`:                  "plain",
		`""`:                       "",
		`"a \"q\" \\ \t\$ \u{41}"`: "a \"q\" \\ \t$ A",
		`"$ alone and $x"`:         "$ alone and $x",
		`"// not a comment"`:       "// not a comment",
	}
	for src, want := range cases {
		if got := textOf(t, src); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
}

func TestInterpolation(t *testing.T) {
	got := dump(exprOf(t, `"Is this about ${topic} and ${ join(xs, ", ") }?"`))
	want := `TextLit{Form:1 Parts:[TextPart{Lit:"Is this about "} TextPart{X:Ident{Name:"topic"}} TextPart{Lit:" and "} ` +
		`TextPart{X:Call{Fun:Ident{Name:"join"} Args:[Ident{Name:"xs"} TextLit{Form:1 Parts:[TextPart{Lit:", "}]}]}} TextPart{Lit:"?"}]}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestBlockText(t *testing.T) {
	src := "\"\"\"\n" +
		"    Does this need a reply?\n" +
		"\n" +
		"    Count \"FYI\" as no. \\n stays.   \n" +
		"      Indented more.\n" +
		"    \"\"\""
	want := "Does this need a reply?\n\nCount \"FYI\" as no. \\n stays.\n  Indented more."
	if got := textOf(t, src); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestBlockTextTrailingLineBreak(t *testing.T) {
	src := "\"\"\"\n  a\n\n  \"\"\""
	if got := textOf(t, src); got != "a\n" {
		t.Errorf("got %q", got)
	}
}

func TestBlockTextThenCode(t *testing.T) {
	prog := parseOK(t, "let x = noul(m, \"\"\"\n    Is it?\n    \"\"\")\n")
	ia := prog.Decls[0].(*ConstDecl).Value.(*InlineAsk)
	if s, _ := ia.Args[1].(*TextLit).Static(); s != "Is it?" {
		t.Errorf("got %q", s)
	}
}

func TestRawText(t *testing.T) {
	if got := textOf(t, `#"A ${x} and \n"#`); got != `A ${x} and \n` {
		t.Errorf("got %q", got)
	}
	if got := textOf(t, `##"say "#hi"##`); got != `say "#hi` {
		t.Errorf("got %q", got)
	}
	src := "#\"\"\"\n    ${name} {{name}} \\\n    \"\"\"\n    \"\"\"#"
	if got := textOf(t, src); got != "${name} {{name}} \\\n\"\"\"" {
		t.Errorf("got %q", got)
	}
}

func TestTextErrors(t *testing.T) {
	wantErrors(t, `let x = "open`+"\n", "main.jeva:1:9: text is missing its closing quote")
	wantErrors(t, `let x = "a \q"`+"\n", `main.jeva:1:12: unknown escape \q`)
	wantErrors(t, "let x = \"\"\" text\n  a\n  \"\"\"\n", `main.jeva:1:12: block text starts on the line after """`)
	wantErrors(t, "let x = \"\"\"\n    a\n  b\n    \"\"\"\n", "main.jeva:3:1: this line of block text is not indented")
	wantErrors(t, "let x = \"\"\"\n  a\n", `main.jeva:1:9: block text has no closing """`)
	wantErrors(t, `let x = "a ${b"`+"\n", "main.jeva:1:12: ${ has no closing }")
}

// ---------- #include (§4.2) ----------

func TestIncludeCode(t *testing.T) {
	prog, errs := parse(t, map[string]string{
		"main.jeva":         "#include \"shared/q.jeva\"\ninput inbox\n",
		"shared/q.jeva":     "noul spam \"Is this spam?\"\n#include \"more.jeva\"\n",
		"shared/more.jeva":  "output urgent\n",
		"shared/unused.txt": "",
	})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if len(prog.Decls) != 3 {
		t.Fatalf("got %d declarations", len(prog.Decls))
	}
	out := prog.Decls[1].(*PortDecl)
	if out.Pos.String() != "shared/more.jeva:1:1" {
		t.Errorf("position %s", out.Pos)
	}
	chain := out.Pos.Includes()
	if len(chain) != 2 || chain[0].String() != "main.jeva:1:1" || chain[1].String() != "shared/q.jeva:2:1" {
		t.Errorf("include chain %v", chain)
	}
	if got := strings.Join(prog.Files, ","); got != "main.jeva,shared/q.jeva,shared/more.jeva" {
		t.Errorf("files %s", got)
	}
}

func TestIncludeInBlockText(t *testing.T) {
	prog, errs := parse(t, map[string]string{
		"main.jeva": "let policy = \"\"\"\n" +
			"    Use this policy:\n" +
			"\n" +
			"    #include \"policy.md\"\n" +
			"    \"\"\"\n",
		"policy.md": "1. Be kind.\n   Really.\n\"\"\"\nNamed ${who}.\n",
	})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	lit := prog.Decls[0].(*ConstDecl).Value.(*TextLit)
	got := dump(lit)
	want := `TextLit{Form:2 Parts:[TextPart{Lit:"Use this policy:\n\n1. Be kind.\n   Really.\n\"\"\"\nNamed "} TextPart{X:Ident{Name:"who"}} TextPart{Lit:"."}]}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestIncludeNotInRawText(t *testing.T) {
	if got := textOf(t, "#\"\"\"\n  #include \"x.md\"\n  \"\"\"#"); got != `#include "x.md"` {
		t.Errorf("got %q", got)
	}
}

func TestIncludeErrors(t *testing.T) {
	got := errorsOf(t, map[string]string{
		"main.jeva": "#include \"a.jeva\"\n#include \"missing.jeva\"\n#include \"../out.jeva\"\n#include \"x\" extra\n",
		"a.jeva":    "#include \"main.jeva\"\n",
	})
	want := []string{
		"a.jeva:1:1: #include cycle: main.jeva:1 → a.jeva:1 → main.jeva",
		`main.jeva:2:1: #include: file "missing.jeva" not found`,
		`main.jeva:3:1: #include "../out.jeva" leaves the program's source directory`,
		"main.jeva:4:1: #include must be alone on its line",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// ---------- Questions (§9) ----------

func TestQuestionDecl(t *testing.T) {
	prog := parseOK(t, `
noul refund(order) "Does the customer ask for a refund of ${order}?" > 0.75 {
    inspect: "`+"`ticket.message`"+`"
    yes: { what: "Asks for money back", examples: ["Refund me"] }
    no:  "Anything else"
}
choice route "Who?" confidence >= thresholds.route {
    options {
        support: Product problems, login issues,
                 and bugs
        "very angry": Shouting, ${level} insults
        billing: { what: "Charges" }
        other
        from teams("active").{id, about} by id
    }
}
score heat confidence > 0.6 {
    focus: "x"
    levels {
        - Calm
        - "Some friction"
        - Hostile, with insults
          or threats
    }
}
`)
	q := prog.Decls[0].(*QuestionDecl)
	if !q.HasParams || len(q.Params) != 1 || q.Threshold.Confidence || q.Threshold.Inclusive ||
		q.Threshold.Value.(*Number).Value != 0.75 || len(q.Body.Entries) != 3 {
		t.Errorf("noul: %s", dump(q))
	}

	r := prog.Decls[1].(*QuestionDecl)
	if !r.Threshold.Confidence || !r.Threshold.Inclusive {
		t.Errorf("threshold: %s", dump(r.Threshold))
	}
	if got := dump(r.Threshold.Value); got != `Member{X:Ident{Name:"thresholds"} Name:Ident{Name:"route"}}` {
		t.Errorf("threshold value: %s", got)
	}
	opts := r.Body.Entries[0].(*OptionBlock).Entries
	if len(opts) != 5 {
		t.Fatalf("options: %s", dump(opts))
	}
	if s, _ := opts[0].(*Option).Desc.(*TextLit).Static(); s != "Product problems, login issues, and bugs" {
		t.Errorf("continued item = %q", s)
	}
	if got := dump(opts[1]); got != `Option{Name:FieldName{Name:"very angry" Quoted:true} Desc:TextLit{Form:4 Parts:[TextPart{Lit:"Shouting, "} TextPart{X:Ident{Name:"level"}} TextPart{Lit:" insults"}]}}` {
		t.Errorf("quoted option: %s", got)
	}
	if _, ok := opts[2].(*Option).Desc.(*RecordLit); !ok {
		t.Errorf("record description: %s", dump(opts[2]))
	}
	if opts[3].(*Option).Desc != nil {
		t.Errorf("bare option: %s", dump(opts[3]))
	}
	if got := dump(opts[4]); got != `FromOptions{List:Project{X:Call{Fun:Ident{Name:"teams"} Args:[TextLit{Form:1 Parts:[TextPart{Lit:"active"}]}]} Fields:[Ident{Name:"id"} Ident{Name:"about"}]} By:Ident{Name:"id"}}` {
		t.Errorf("from: %s", got)
	}

	h := prog.Decls[2].(*QuestionDecl)
	lv := h.Body.Entries[1].(*LevelBlock).Levels
	var levels []string
	for _, l := range lv {
		s, _ := l.(*TextLit).Static()
		levels = append(levels, s)
	}
	if got := strings.Join(levels, "|"); got != "Calm|Some friction|Hostile, with insults or threats" {
		t.Errorf("levels %s", got)
	}
}

func TestOptionsField(t *testing.T) {
	prog := parseOK(t, "choice p \"Which?\" {\n    options: projects(\"active\") by id\n}\n")
	f := prog.Decls[0].(*QuestionDecl).Body.Entries[0].(*FieldEntry)
	if f.Name.Name != "options" || f.By == nil || f.By.Name != "id" {
		t.Errorf("%s", dump(f))
	}
}

func TestQuestionErrors(t *testing.T) {
	wantErrors(t, "noul spam\n", "question spam needs a leading text or a body")
	wantErrors(t, "choice c \"x\" {\n    options {\n        a:\n    }\n}\n", "main.jeva:3:10: empty description")
	wantErrors(t, "noul n(x: text) \"x\"\n", `main.jeva:1:9: unexpected ":" after a parameter`)
}

// ---------- Asking (§10) ----------

func TestAsk(t *testing.T) {
	cases := map[string]string{
		"ask { related, project }": `AskExpr{Entries:[AskEntry{Ref:QuestionRef{Name:Ident{Name:"related"}}} AskEntry{Ref:QuestionRef{Name:Ident{Name:"project"}}}]}`,

		"ask { m: message } {\n  a\n  b: about(\"x\")\n}": `AskExpr{State:RecordLit{Entries:[RecordEntry{Name:FieldName{Name:"m"} Value:Ident{Name:"message"}}]} ` +
			`Entries:[AskEntry{Ref:QuestionRef{Name:Ident{Name:"a"}}} AskEntry{Label:Ident{Name:"b"} Ref:QuestionRef{Name:Ident{Name:"about"} Args:[TextLit{Form:1 Parts:[TextPart{Lit:"x"}]}] HasArgs:true}}]}`,

		"ask situation { polite: noul \"Polite?\" > 0.8 }": `AskExpr{State:Ident{Name:"situation"} Entries:[AskEntry{Label:Ident{Name:"polite"} ` +
			`Inline:InlineQuestion{Kind:noul Lead:TextLit{Form:1 Parts:[TextPart{Lit:"Polite?"}]} Threshold:Threshold{Value:Number{Value:0.8 Raw:"0.8"}}}}]}`,
	}
	for src, want := range cases {
		if got := dump(exprOf(t, src)); got != want {
			t.Errorf("%s\ngot  %s\nwant %s", src, got, want)
		}
	}
}

// ---------- Expressions and statements ----------

func TestPrecedence(t *testing.T) {
	cases := map[string]string{
		"a || b && !c":        "(a || (b && (!c)))",
		"1 + 2 * 3 - 4":       "((1 + (2 * 3)) - 4)",
		"a.b.c[0](x)":         "a.b.c[0](x)",
		"-x.p >= 0.5 == t":    "(((-x.p) >= 0.5) == t)",
		"if (a) 1 else 2 + 3": "if a then 1 else (2 + 3)",
		"xs.{a, b}":           "xs.{a,b}",
		"f(\n  1,\n  2,\n)":   "f(1,2)",
		"1 +\n 2":             "(1 + 2)",
	}
	for src, want := range cases {
		if got := show(exprOf(t, src)); got != want {
			t.Errorf("%q = %s, want %s", src, got, want)
		}
	}
}

// show prints an expression with explicit grouping.
func show(x Expr) string {
	switch x := x.(type) {
	case *Ident:
		return x.Name
	case *Number:
		return x.Raw
	case *Bool:
		return fmt.Sprint(x.Value)
	case *Unary:
		return "(" + x.Op.String() + show(x.X) + ")"
	case *Binary:
		return "(" + show(x.X) + " " + x.Op.String() + " " + show(x.Y) + ")"
	case *Member:
		return show(x.X) + "." + x.Name.Name
	case *Index:
		return show(x.X) + "[" + show(x.Index) + "]"
	case *Call:
		var args []string
		for _, a := range x.Args {
			args = append(args, show(a))
		}
		return show(x.Fun) + "(" + strings.Join(args, ",") + ")"
	case *Project:
		var f []string
		for _, n := range x.Fields {
			f = append(f, n.Name)
		}
		return show(x.X) + ".{" + strings.Join(f, ",") + "}"
	case *IfExpr:
		return "if " + show(x.Cond) + " then " + show(x.Then) + " else " + show(x.Else)
	}
	return dump(x)
}

func TestStatements(t *testing.T) {
	prog := parseOK(t, `
on chat, email as message {
    let p = project()
    task_id = null
    if (spam(message)) { return } else if (x) {
        emit urgent(message)
    }
    else {
        call log(message); emit review(message)
    }
    for day in days {
        if (!exists(day.work)) { emit angels("${day.word}") }
    }
    case (p) {
        "none" => return
        "a", "b" =>
            emit urgent(message)
        unsure => { emit triage(message) }
        else   => emit filed({ message: message, project: p.value })
    }
}
`)
	h := prog.Decls[0].(*HandlerDecl)
	if len(h.Inputs) != 2 || h.As.Name != "message" {
		t.Fatalf("handler %s", dump(h))
	}
	var kinds []string
	for _, s := range h.Body.Stmts {
		kinds = append(kinds, reflect.TypeOf(s).Elem().Name())
	}
	if got := strings.Join(kinds, " "); got != "LetStmt AssignStmt IfStmt ForStmt CaseStmt" {
		t.Fatalf("statements %s", got)
	}
	ifs := h.Body.Stmts[2].(*IfStmt)
	elif := ifs.Else.(*IfStmt)
	if len(elif.Else.(*Block).Stmts) != 2 {
		t.Errorf("else block %s", dump(elif.Else))
	}
	c := h.Body.Stmts[4].(*CaseStmt)
	if len(c.Branches) != 3 || c.Else == nil || len(c.Branches[1].Patterns) != 2 || c.Branches[2].Patterns[0].Kind != PatUnsure {
		t.Errorf("case %s", dump(c))
	}
	if r := c.Branches[0].Body.(*ReturnStmt); r.Value != nil {
		t.Errorf("return %s", dump(r))
	}
}

func TestDeclarations(t *testing.T) {
	prog := parseOK(t, `
input  morning, chat,
       email
output angels
data   days, projects
service draft_reply
fn label(n, m,) {
    return if (n >= 1.5) "urgent" else "normal"
}
let data_value = data.x
`)
	if got := dump(prog.Decls[0]); got != `PortDecl{Kind:input Names:[Ident{Name:"morning"} Ident{Name:"chat"} Ident{Name:"email"}]}` {
		t.Errorf("%s", got)
	}
	if prog.Decls[2].(*PortDecl).Kind != PortData {
		t.Errorf("data %s", dump(prog.Decls[2]))
	}
	if len(prog.Decls[4].(*FuncDecl).Params) != 2 {
		t.Errorf("fn %s", dump(prog.Decls[4]))
	}
}

func TestKeywordFieldNames(t *testing.T) {
	if got := show(exprOf(t, "event.if.time")); got != "event.if.time" {
		t.Errorf("got %s", got)
	}
	if got := dump(exprOf(t, "{ type: 1, \"a b\": 2 }")); got != `RecordLit{Entries:[RecordEntry{Name:FieldName{Name:"type"} Value:Number{Value:1 Raw:"1"}} RecordEntry{Name:FieldName{Name:"a b" Quoted:true} Value:Number{Value:2 Raw:"2"}}]}` {
		t.Errorf("got %s", got)
	}
}

// ---------- Errors and recovery ----------

func TestRecovery(t *testing.T) {
	wantErrors(t, `
input inbox
on inbox as message {
    let = 3
    emit urgent(message)
    let x = 1 + * 2
    if (y) { return }
}
let time = 1
noul ok "fine"
whatever here
let z = 'single'
`,
		`main.jeva:4:9: expected a name, found "="`,
		`main.jeva:6:17: expected an expression, found "*"`,
		`main.jeva:9:5: "time" is reserved`,
		`main.jeva:11:1: expected a declaration`,
		`main.jeva:12:9: unexpected character '\''`,
	)
}

func TestTopLevelStatementHint(t *testing.T) {
	_, errs := parse(t, map[string]string{"main.jeva": "emit x(1)\n"})
	if len(errs) != 1 || !strings.Contains(errs[0].Hint, "inside a handler") {
		t.Fatalf("%v", errs)
	}
}

func TestPositionsAreCharacters(t *testing.T) {
	wantErrors(t, `let x = "привет" + @`+"\n", "main.jeva:1:20: unexpected character")
}

func TestErrorCases(t *testing.T) {
	cases := []struct{ src, want string }{
		{"let имя = 1\n", `"имя" is not a valid name`},
		{"let x = 1abc\n", `unexpected 'a' after number 1`},
		{"let x = 1e999\n", "number 1e999 is out of range"},
		{"let x = #\"open\n", "raw text is missing its closing \"#"},
		{"let x = #foo\n", `unexpected "#"`},
		{"let x = \"\\u{110000}\"\n", `invalid \u escape`},
		{"let x = a & b\n", `unexpected character '&'`},
		{"let x = \"${}\"\n", "empty ${}"},
		{"let x = \"${a b}\"\n", `unexpected name "b" in ${…}`},
		{"let x = if (a) 1\n", "expected else"},
		{"let x = ask { }\n", "ask needs at least one question"},
		{"let x = ask { q: noul }\n", ""},
		{"let x = ask { noul \"q\" }\n", "an inline question in ask needs a label"},
		{"let x = xs.{}\n", "a projection needs at least one field"},
		{"let x = noul\n", "noul here must be followed by ("},
		{"on a {\n  case (x) {\n    support => return\n  }\n}\n", `option names are written as text: "support"`},
		{"on a {\n  case (x) {\n    \"${y}\" => return\n  }\n}\n", "a case pattern is plain single-line text"},
		{"on a {\n  case (x) {\n    else => return\n    else => return\n  }\n}\n", "case has more than one else branch"},
		{"on a {\n  else { }\n}\n", "else without if"},
		{"on a {\n  { }\n}\n", "a block must belong to if, for, case or a handler"},
		{"on a {\n  let x: number = 1\n}\n", `unexpected ":" after the name`},
		{"on a {\n  emit b(1) emit c(2)\n}\n", `unexpected "emit" after the statement`},
		{"on a {\n  emit b(1)\n", "missing } to close the block"},
		{"noul q \"x\" { focus: 1 by id }\n", "`by` is only used after options:"},
		{"noul q \"x\" > high\n", ""},
		{"noul q \"x\" > \"high\"\n", "a threshold is a number or a constant"},
		{"noul q \"x\" confidence 0.5\n", "expected > or >= in the threshold"},
		{"choice q \"x\" {\n  options {\n    from xs id\n  }\n}\n", "expected by after the list"},
		{"choice q \"x\" {\n  options {\n    a: \"x\" b\n  }\n}\n", "unexpected name \"b\" after the entry"},
		{"score q \"x\" {\n  levels {\n    low\n  }\n}\n", "expected - before a level"},
		{"input a b\n", `unexpected name "b" after the declaration`},
		{"input if\n", `"if" is a keyword and cannot be used as a name`},
		{"let x = { \"a${b}\": 1 }\n", "a field name cannot contain ${…}"},
	}
	for _, c := range cases {
		_, errs := parse(t, map[string]string{"main.jeva": c.src})
		if c.want == "" {
			if len(errs) > 0 {
				t.Errorf("%q: unexpected errors %v", c.src, errs)
			}
			continue
		}
		found := false
		for _, e := range errs {
			if strings.Contains(e.Msg, c.want) || strings.Contains(e.Hint, c.want) {
				found = true
			}
		}
		if !found {
			t.Errorf("%q: want an error containing %q, got %v", c.src, c.want, errs)
		}
	}
}

func TestSourceNormalization(t *testing.T) {
	prog, errs := parse(t, map[string]string{"main.jeva": "\uFEFFinput a\r\noutput b\rdata c\r\n"})
	if len(errs) > 0 || len(prog.Decls) != 3 {
		t.Fatalf("decls %d, errors %v", len(prog.Decls), errs)
	}
	if p := prog.Decls[2].Position(); p.Line != 3 || p.Col != 1 {
		t.Errorf("position %v", p)
	}
}

func TestUnquotedInterpolationAcrossLines(t *testing.T) {
	prog := parseOK(t, "choice c \"x\" {\n    options {\n        a: First ${one}\n           then ${two}.\n        b\n    }\n}\n")
	o := prog.Decls[0].(*QuestionDecl).Body.Entries[0].(*OptionBlock).Entries[0].(*Option)
	got := dump(o.Desc)
	want := `TextLit{Form:4 Parts:[TextPart{Lit:"First "} TextPart{X:Ident{Name:"one"}} TextPart{Lit:" then "} TextPart{X:Ident{Name:"two"}} TextPart{Lit:"."}]}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestTooManyErrors(t *testing.T) {
	src := strings.Repeat("let = 1\n", 500)
	_, errs := parse(t, map[string]string{"main.jeva": src})
	if len(errs) != maxErrors {
		t.Errorf("got %d errors, want %d", len(errs), maxErrors)
	}
}

func TestMissingMainFile(t *testing.T) {
	_, errs := parse(t, map[string]string{"other.jeva": ""})
	if len(errs) != 1 || errs[0].Code != "read" {
		t.Fatalf("%v", errs)
	}
}

// FuzzParse checks that no input makes the parser panic or loop.
func FuzzParse(f *testing.F) {
	files, _ := filepath.Glob("testdata/*.jeva")
	for _, name := range files {
		b, _ := os.ReadFile(name)
		f.Add(string(b))
	}
	f.Add("let x = \"\"\"\n  a ${b}\n  \"\"\"\n")
	f.Add("choice c \"x\" {\n options {\n  a: b\n }\n}\n")
	f.Fuzz(func(t *testing.T, src string) {
		fsys := fstest.MapFS{
			"main.jeva":  &fstest.MapFile{Data: []byte(src)},
			"inc.jeva":   &fstest.MapFile{Data: []byte("noul q \"x\"\n")},
			"policies/p": &fstest.MapFile{Data: []byte("text ${x}\n")},
		}
		Parse(fsys, "main.jeva")
	})
}
