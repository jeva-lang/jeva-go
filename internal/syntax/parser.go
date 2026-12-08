package syntax

import (
	"fmt"
	"io/fs"
)

// maxErrors stops parsing after this many errors; later ones are mostly noise.
const maxErrors = 100

// Parse reads the program whose main file is main in fsys, with everything
// it includes, and parses it. It returns every error found; the program is
// usable only when there are none.
func Parse(fsys fs.FS, main string) (*Program, []*Error) {
	var errs []*Error
	lx, err := newLexer(fsys, main)
	if err != nil {
		return nil, []*Error{{Pos: Pos{File: &File{Name: main}, Line: 1, Col: 1}, Code: "read",
			Msg: fmt.Sprintf("cannot read %s: %v", main, err)}}
	}
	lx.errs = &errs
	p := &parser{lx: lx, errs: &errs}
	prog := p.program()
	prog.Files = lx.files
	return prog, errs
}

type bailout struct{}
type tooMany struct{}

// parser is a recursive-descent parser. It reads tokens from the lexer, or,
// for the expressions inside ${…}, from a list of tokens.
type parser struct {
	lx   *lexer
	toks []Token // when lx == nil
	eof  Pos

	buf   []Token // lookahead, raw: line breaks included
	last  Token   // the last token consumed
	modes []bool  // true: line breaks are not significant (inside ( ) and [ ])
	errs  *[]*Error
}

// ---------- Errors ----------

func (p *parser) add(e *Error) {
	*p.errs = append(*p.errs, e)
	if len(*p.errs) >= maxErrors {
		panic(tooMany{})
	}
}

func (p *parser) report(t Token) {
	for _, e := range t.Errs {
		p.add(e)
	}
}

// fail reports an error at t and abandons the current statement or
// declaration.
func (p *parser) fail(t Token, code, hint, format string, args ...any) {
	if t.Kind == ILLEGAL && len(t.Errs) > 0 {
		p.report(t)
	} else {
		p.add(&Error{Pos: t.Pos, Code: code, Msg: fmt.Sprintf(format, args...), Hint: hint})
	}
	panic(bailout{})
}

// soft reports an error without abandoning anything.
func (p *parser) soft(pos Pos, code, hint, format string, args ...any) {
	p.add(&Error{Pos: pos, Code: code, Msg: fmt.Sprintf(format, args...), Hint: hint})
}

func describe(t Token) string {
	switch t.Kind {
	case IDENT:
		return fmt.Sprintf("name %q", t.Lit)
	case NUMBER:
		return "number " + t.Lit
	case TEXT:
		return "text"
	case EOF, NEWLINE, ILLEGAL:
		return t.Kind.String()
	}
	return fmt.Sprintf("%q", t.Kind.String())
}

// ---------- Tokens ----------

func (p *parser) rawNext() Token {
	if p.lx != nil {
		return p.lx.next()
	}
	if len(p.toks) == 0 {
		return Token{Kind: EOF, Pos: p.eof}
	}
	t := p.toks[0]
	p.toks = p.toks[1:]
	return t
}

func (p *parser) fill(n int) {
	for len(p.buf) < n {
		p.buf = append(p.buf, p.rawNext())
	}
}

func (p *parser) ignoringNL() bool   { return len(p.modes) > 0 && p.modes[len(p.modes)-1] }
func (p *parser) push(ignoreNL bool) { p.modes = append(p.modes, ignoreNL) }
func (p *parser) pop()               { p.modes = p.modes[:len(p.modes)-1] }

// index returns the buffer index of the k-th significant token.
func (p *parser) index(k int) int {
	ign := p.ignoringNL()
	for i, n := 0, 0; ; i++ {
		p.fill(i + 1)
		if p.buf[i].Kind == NEWLINE && ign {
			continue
		}
		if p.buf[i].Kind == EOF || n == k {
			return i
		}
		n++
	}
}

func (p *parser) peekAt(k int) Token { return p.buf[p.index(k)] }
func (p *parser) peek() Token        { return p.peekAt(0) }

func (p *parser) next() Token {
	i := p.index(0)
	t := p.buf[i]
	if t.Kind != EOF {
		p.buf = p.buf[i+1:]
	}
	p.last = t
	p.report(t)
	return t
}

func (p *parser) rawPeek() Token { p.fill(1); return p.buf[0] }
func (p *parser) rawDrop() {
	if p.buf[0].Kind != EOF {
		p.last = p.buf[0]
		p.buf = p.buf[1:]
	}
}

// skipNL consumes line breaks.
func (p *parser) skipNL() {
	for p.rawPeek().Kind == NEWLINE {
		p.rawDrop()
	}
}

// skipSeps consumes line breaks and semicolons.
func (p *parser) skipSeps() {
	for k := p.rawPeek().Kind; k == NEWLINE || k == SEMI; k = p.rawPeek().Kind {
		p.rawDrop()
	}
}

func (p *parser) expect(k Kind) Token {
	t := p.peek()
	if t.Kind != k {
		p.fail(t, "syntax", "", "expected %s, found %s", fmtKind(k), describe(t))
	}
	return p.next()
}

func fmtKind(k Kind) string {
	switch k {
	case IDENT:
		return "a name"
	case TEXT:
		return "text"
	}
	return fmt.Sprintf("%q", k.String())
}

// elseFollows reports whether the next token after any line breaks is else.
func (p *parser) elseFollows() bool {
	for i := 0; ; i++ {
		p.fill(i + 1)
		switch p.buf[i].Kind {
		case NEWLINE:
			continue
		case ELSE:
			return true
		default:
			return false
		}
	}
}

// resetLexer drops the lookahead and moves the lexer back to just after the
// last consumed token, so it can lex an unquoted item.
func (p *parser) resetLexer() {
	p.buf = nil
	p.lx.setMark(p.last.end)
}

// ---------- Recovery ----------

func isDeclStart(t Token) bool {
	switch t.Kind {
	case INPUT, OUTPUT, SERVICE, NOUL, CHOICE, SCORE, FN, ON, LET:
		return true
	case IDENT:
		return t.Lit == "data"
	}
	return false
}

// syncDecl skips to the next line that starts a declaration.
func (p *parser) syncDecl() {
	p.modes = p.modes[:0]
	depth := 0
	for {
		t := p.rawPeek()
		switch t.Kind {
		case EOF:
			return
		case NEWLINE:
			p.rawDrop()
			if depth <= 0 && isDeclStart(p.rawPeek()) {
				return
			}
			continue
		case LBRACE:
			depth++
		case RBRACE:
			depth--
		}
		p.rawDrop()
	}
}

// syncStmt skips to the end of the current statement.
func (p *parser) syncStmt(modes int) {
	p.modes = p.modes[:modes]
	depth := 0
	for {
		t := p.rawPeek()
		switch t.Kind {
		case EOF:
			return
		case NEWLINE, SEMI:
			if depth == 0 {
				p.rawDrop()
				return
			}
		case LBRACE:
			depth++
		case RBRACE:
			if depth == 0 {
				return
			}
			depth--
		}
		p.rawDrop()
	}
}

// ---------- Program and declarations ----------

func (p *parser) program() (prog *Program) {
	prog = &Program{}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(tooMany); !ok {
				panic(r)
			}
		}
	}()
	for {
		p.skipSeps()
		if p.peek().Kind == EOF {
			return prog
		}
		if d := p.declSafe(); d != nil {
			prog.Decls = append(prog.Decls, d)
		}
	}
}

func (p *parser) declSafe() (d Decl) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(bailout); !ok {
				panic(r)
			}
			d = nil
			p.syncDecl()
		}
	}()
	d = p.decl()
	if t := p.peek(); t.Kind != NEWLINE && t.Kind != SEMI && t.Kind != EOF {
		p.fail(t, "syntax", "put each declaration on its own line",
			"unexpected %s after the declaration", describe(t))
	}
	return d
}

func (p *parser) decl() Decl {
	t := p.peek()
	switch t.Kind {
	case INPUT:
		return p.portDecl(PortInput)
	case OUTPUT:
		return p.portDecl(PortOutput)
	case SERVICE:
		return p.portDecl(PortService)
	case IDENT:
		if t.Lit == "data" && p.peekAt(1).Kind == IDENT {
			return p.portDecl(PortData)
		}
	case NOUL, CHOICE, SCORE:
		return p.questionDecl()
	case FN:
		return p.funcDecl()
	case ON:
		return p.handlerDecl()
	case LET:
		k := p.next()
		name := p.declName()
		p.expect(ASSIGN)
		return &ConstDecl{Pos: k.Pos, Name: name, Value: p.expr()}
	case IF, FOR, CASE, EMIT, RETURN:
		p.fail(t, "syntax", "statements belong inside a handler: on <input> { … }",
			"%s cannot appear at the top level", describe(t))
	}
	p.fail(t, "syntax", "",
		"expected a declaration (input, output, data, service, noul, choice, score, fn, on or let), found %s",
		describe(t))
	return nil
}

func (p *parser) portDecl(kind PortKind) Decl {
	k := p.next()
	return &PortDecl{Pos: k.Pos, Kind: kind, Names: p.nameList()}
}

// nameList is a comma-separated list of declared names.
func (p *parser) nameList() []*Ident {
	names := []*Ident{p.declName()}
	for p.peek().Kind == COMMA {
		p.next()
		p.skipNL()
		names = append(names, p.declName())
	}
	return names
}

// declName is a name being declared: not a keyword, not reserved.
func (p *parser) declName() *Ident {
	t := p.peek()
	if t.Kind != IDENT {
		hint := ""
		if t.Kind.isKeyword() {
			hint = fmt.Sprintf("%q is a keyword and cannot be used as a name", t.Lit)
		}
		p.fail(t, "syntax", hint, "expected a name, found %s", describe(t))
	}
	p.next()
	if reserved[t.Lit] {
		p.soft(t.Pos, "reserved", "choose another name",
			"%q is reserved for future use and cannot be used as a name", t.Lit)
	}
	return &Ident{Pos: t.Pos, Name: t.Lit}
}

// ident is a reference to a name.
func (p *parser) ident() *Ident {
	t := p.expect(IDENT)
	return &Ident{Pos: t.Pos, Name: t.Lit}
}

// fieldIdent is a field name after `.` or in a projection: any word,
// keywords included.
func (p *parser) fieldIdent() *Ident {
	t := p.peek()
	if t.Kind != IDENT && !t.Kind.isKeyword() {
		p.fail(t, "syntax", "", "expected a field name, found %s", describe(t))
	}
	p.next()
	return &Ident{Pos: t.Pos, Name: t.Lit}
}

// fieldName is a field name before `:`: a word or a single-line text.
func (p *parser) fieldName() *FieldName {
	t := p.peek()
	switch {
	case t.Kind == IDENT || t.Kind.isKeyword():
		p.next()
		return &FieldName{Pos: t.Pos, Name: t.Lit}
	case t.Kind == TEXT && t.Text.Form == TextSingle:
		p.next()
		lit := p.textLit(t)
		s, ok := lit.Static()
		if !ok {
			p.soft(t.Pos, "syntax", "", "a field name cannot contain ${…}")
		}
		return &FieldName{Pos: t.Pos, Name: s, Quoted: true}
	}
	p.fail(t, "syntax", "", "expected a field name, found %s", describe(t))
	return nil
}

func (p *parser) paramList() []*Ident {
	p.expect(LPAREN)
	p.push(true)
	params := []*Ident{}
	for p.peek().Kind != RPAREN {
		params = append(params, p.declName())
		if p.peek().Kind == COLON {
			p.fail(p.peek(), "syntax", "Jeva has no type declarations: write just the name",
				"unexpected %q after a parameter", ":")
		}
		if p.peek().Kind != COMMA {
			break
		}
		p.next()
	}
	p.expect(RPAREN)
	p.pop()
	return params
}

func (p *parser) funcDecl() Decl {
	k := p.next()
	d := &FuncDecl{Pos: k.Pos, Name: p.declName()}
	d.Params = p.paramList()
	d.Body = p.block()
	return d
}

func (p *parser) handlerDecl() Decl {
	k := p.next()
	d := &HandlerDecl{Pos: k.Pos, Inputs: p.identList()}
	if p.peek().Kind == AS {
		p.next()
		d.As = p.declName()
	}
	d.Body = p.block()
	return d
}

func (p *parser) identList() []*Ident {
	list := []*Ident{p.ident()}
	for p.peek().Kind == COMMA {
		p.next()
		p.skipNL()
		list = append(list, p.ident())
	}
	return list
}

// ---------- Questions ----------

func questionKind(k Kind) QuestionKind {
	switch k {
	case NOUL:
		return Noul
	case CHOICE:
		return Choice
	case SCORE:
		return Score
	}
	return 0
}

func (p *parser) questionDecl() Decl {
	k := p.next()
	d := &QuestionDecl{Pos: k.Pos, Kind: questionKind(k.Kind), Name: p.declName()}
	if p.peek().Kind == LPAREN {
		d.HasParams = true
		d.Params = p.paramList()
	}
	d.Lead, d.Threshold, d.Body = p.questionTail()
	if d.Lead == nil && d.Body == nil {
		p.soft(d.Name.Pos, "question-empty", `write the question, as in noul spam "Is this spam?"`,
			"question %s needs a leading text or a body { … }", d.Name.Name)
	}
	return d
}

// questionTail parses [text] [threshold] [body].
func (p *parser) questionTail() (lead *TextLit, th *Threshold, body *QuestionBody) {
	if t := p.peek(); t.Kind == TEXT {
		p.next()
		lead = p.textLit(t)
	}
	t := p.peek()
	if t.Kind == GT || t.Kind == GE || (t.Kind == IDENT && t.Lit == "confidence") {
		th = p.threshold()
	}
	if p.peek().Kind == LBRACE {
		body = p.questionBody()
	}
	return
}

func (p *parser) threshold() *Threshold {
	th := &Threshold{Pos: p.peek().Pos}
	if t := p.peek(); t.Kind == IDENT && t.Lit == "confidence" {
		p.next()
		th.Confidence = true
	}
	op := p.peek()
	switch op.Kind {
	case GT:
	case GE:
		th.Inclusive = true
	default:
		p.fail(op, "syntax", "write confidence > 0.7 or confidence >= 0.7",
			"expected > or >= in the threshold, found %s", describe(op))
	}
	p.next()
	v := p.peek()
	switch v.Kind {
	case NUMBER:
		p.next()
		th.Value = &Number{Pos: v.Pos, Value: v.Num, Raw: v.Lit}
	case IDENT:
		var x Expr = p.ident()
		for p.peek().Kind == DOT {
			p.next()
			name := p.fieldIdent()
			x = &Member{Pos: name.Pos, X: x, Name: name}
		}
		th.Value = x
	default:
		p.fail(v, "threshold", "", "a threshold is a number or a constant, found %s", describe(v))
	}
	return th
}

func (p *parser) questionBody() *QuestionBody {
	open := p.expect(LBRACE)
	p.push(false)
	b := &QuestionBody{Pos: open.Pos}
	for {
		p.skipNL()
		if p.peek().Kind == RBRACE {
			p.next()
			break
		}
		b.Entries = append(b.Entries, p.bodyEntry())
		p.entrySep()
	}
	p.pop()
	return b
}

// entrySep consumes what separates entries of a record, a question body or
// an ask: a line break, a comma, or a comma and a line break.
func (p *parser) entrySep() {
	switch t := p.peek(); t.Kind {
	case NEWLINE:
		p.skipNL()
	case COMMA:
		p.next()
		p.skipNL()
	case RBRACE:
	default:
		p.fail(t, "syntax", "", "expected a line break or a comma between entries, found %s", describe(t))
	}
}

func (p *parser) bodyEntry() BodyEntry {
	t := p.peek()
	if t.Kind == IDENT && p.peekAt(1).Kind == LBRACE {
		switch t.Lit {
		case "options":
			return p.optionBlock()
		case "levels":
			return p.levelBlock()
		}
	}
	name := p.fieldName()
	p.expect(COLON)
	e := &FieldEntry{Pos: name.Pos, Name: name, Value: p.expr()}
	if t := p.peek(); t.Kind == IDENT && t.Lit == "by" {
		if name.Name != "options" {
			p.fail(t, "syntax", "", "`by` is only used after options:")
		}
		p.next()
		e.By = p.fieldIdent()
	}
	return e
}

func (p *parser) optionBlock() *OptionBlock {
	k := p.next() // options
	p.expect(LBRACE)
	p.push(false)
	b := &OptionBlock{Pos: k.Pos}
	for {
		p.skipSeps()
		t := p.peek()
		if t.Kind == RBRACE {
			p.next()
			break
		}
		if t.Kind == IDENT && t.Lit == "from" && p.peekAt(1).Kind != COLON {
			p.next()
			f := &FromOptions{Pos: t.Pos, List: p.expr()}
			if by := p.peek(); by.Kind != IDENT || by.Lit != "by" {
				p.fail(by, "syntax", "write from <list> by <field>",
					"expected by after the list, found %s", describe(by))
			}
			p.next()
			f.By = p.fieldIdent()
			b.Entries = append(b.Entries, f)
		} else {
			name := p.fieldName()
			o := &Option{Pos: name.Pos, Name: name}
			if p.peek().Kind == COLON {
				colon := p.next()
				o.Desc = p.description(name.Pos.Col, colon)
			}
			b.Entries = append(b.Entries, o)
		}
		p.entryEnd()
	}
	p.pop()
	return b
}

func (p *parser) levelBlock() *LevelBlock {
	k := p.next() // levels
	p.expect(LBRACE)
	p.push(false)
	b := &LevelBlock{Pos: k.Pos}
	for {
		p.skipSeps()
		t := p.peek()
		if t.Kind == RBRACE {
			p.next()
			break
		}
		if t.Kind != MINUS {
			p.fail(t, "syntax", "start each level with -, as in - Needs attention today",
				"expected - before a level, found %s", describe(t))
		}
		dash := p.next()
		b.Levels = append(b.Levels, p.description(dash.Pos.Col, dash))
		p.entryEnd()
	}
	p.pop()
	return b
}

// entryEnd checks that an option or level entry ends its line.
func (p *parser) entryEnd() {
	switch t := p.peek(); t.Kind {
	case NEWLINE, SEMI, RBRACE:
	default:
		p.fail(t, "syntax", "put each option or level on its own line",
			"unexpected %s after the entry", describe(t))
	}
}

// description parses an option or level description: an unquoted item, or
// a record, list, text or parenthesized expression (§9.3, §9.6).
func (p *parser) description(entryCol int, after Token) Expr {
	if p.lx == nil {
		return p.primary()
	}
	p.resetLexer()
	switch p.lx.peekChar() {
	case '{', '[', '"', '#', '(':
		return p.primary()
	case 0:
		p.soft(after.Pos, "item-empty", "write a description, or remove the "+after.Lit, "empty description")
		return nil
	}
	t := p.lx.unquoted(entryCol, after.Pos)
	p.last = t
	p.report(t)
	return p.textLit(t)
}

// ---------- Statements ----------

func (p *parser) block() *Block {
	open := p.expect(LBRACE)
	p.push(false)
	modes := len(p.modes)
	b := &Block{Pos: open.Pos}
	for {
		p.skipSeps()
		t := p.peek()
		if t.Kind == RBRACE {
			p.next()
			break
		}
		if t.Kind == EOF {
			p.fail(t, "syntax", "", "missing } to close the block opened at %s", open.Pos)
		}
		if s := p.stmtSafe(modes); s != nil {
			b.Stmts = append(b.Stmts, s)
		}
	}
	p.pop()
	return b
}

func (p *parser) stmtSafe(modes int) (s Stmt) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(bailout); !ok {
				panic(r)
			}
			s = nil
			p.syncStmt(modes)
		}
	}()
	s = p.stmt()
	p.stmtEnd()
	return s
}

func (p *parser) stmtEnd() {
	switch t := p.peek(); t.Kind {
	case NEWLINE, SEMI, RBRACE, EOF:
	default:
		p.fail(t, "syntax", "put each statement on its own line, or separate them with ;",
			"unexpected %s after the statement", describe(t))
	}
}

func (p *parser) stmt() Stmt {
	t := p.peek()
	switch t.Kind {
	case LET:
		p.next()
		s := &LetStmt{Pos: t.Pos, Name: p.declName()}
		if p.peek().Kind == COLON {
			p.fail(p.peek(), "syntax", "Jeva has no type declarations: let name = value",
				"unexpected %q after the name", ":")
		}
		p.expect(ASSIGN)
		s.Value = p.expr()
		return s
	case IF:
		return p.ifStmt()
	case FOR:
		p.next()
		s := &ForStmt{Pos: t.Pos, Var: p.declName()}
		p.expect(IN)
		s.Iter = p.expr()
		s.Body = p.block()
		return s
	case CASE:
		return p.caseStmt()
	case EMIT:
		p.next()
		s := &EmitStmt{Pos: t.Pos, Output: p.ident()}
		p.expect(LPAREN)
		p.push(true)
		s.Value = p.expr()
		p.expect(RPAREN)
		p.pop()
		return s
	case RETURN:
		p.next()
		s := &ReturnStmt{Pos: t.Pos}
		switch p.peek().Kind {
		case NEWLINE, SEMI, RBRACE, EOF:
		default:
			s.Value = p.expr()
		}
		return s
	case IDENT:
		if p.peekAt(1).Kind == ASSIGN {
			name := p.ident()
			p.next()
			return &AssignStmt{Pos: name.Pos, Name: name, Value: p.expr()}
		}
	case ELSE:
		p.fail(t, "syntax", "", "else without if")
	case LBRACE:
		p.fail(t, "syntax", "", "a block must belong to if, for, case or a handler")
	}
	x := p.expr()
	return &ExprStmt{Pos: x.Position(), X: x}
}

func (p *parser) parenExpr() Expr {
	p.expect(LPAREN)
	p.push(true)
	x := p.expr()
	p.expect(RPAREN)
	p.pop()
	return x
}

func (p *parser) ifStmt() *IfStmt {
	t := p.next()
	s := &IfStmt{Pos: t.Pos, Cond: p.parenExpr(), Then: p.block()}
	if p.elseFollows() {
		p.skipNL()
		p.next()
		if p.peek().Kind == IF {
			s.Else = p.ifStmt()
		} else {
			s.Else = p.block()
		}
	}
	return s
}

func (p *parser) caseStmt() *CaseStmt {
	t := p.next()
	s := &CaseStmt{Pos: t.Pos, Subject: p.parenExpr()}
	open := p.expect(LBRACE)
	p.push(false)
	for {
		p.skipSeps()
		k := p.peek()
		if k.Kind == RBRACE {
			p.next()
			break
		}
		if k.Kind == EOF {
			p.fail(k, "syntax", "", "missing } to close the case opened at %s", open.Pos)
		}
		br := &CaseBranch{Pos: k.Pos}
		if k.Kind == ELSE {
			p.next()
			if s.Else != nil {
				p.soft(k.Pos, "case-else", "", "case has more than one else branch")
			}
			s.Else = br
		} else {
			for {
				br.Patterns = append(br.Patterns, p.pattern())
				if p.peek().Kind != COMMA {
					break
				}
				p.next()
				p.skipNL()
			}
			s.Branches = append(s.Branches, br)
		}
		p.expect(ARROW)
		p.skipNL()
		if p.peek().Kind == LBRACE {
			br.Body = p.block()
		} else {
			br.Body = p.stmt()
		}
		p.stmtEnd()
	}
	p.pop()
	return s
}

func (p *parser) pattern() *Pattern {
	t := p.peek()
	switch t.Kind {
	case TEXT:
		p.next()
		lit := p.textLit(t)
		s, ok := lit.Static()
		if !ok || lit.Form != TextSingle {
			p.soft(t.Pos, "pattern", "", "a case pattern is plain single-line text, without ${…}")
		}
		return &Pattern{Pos: t.Pos, Kind: PatText, Text: s}
	case NUMBER:
		p.next()
		return &Pattern{Pos: t.Pos, Kind: PatNumber, Num: t.Num}
	case TRUE, FALSE:
		p.next()
		return &Pattern{Pos: t.Pos, Kind: PatBool, Bool: t.Kind == TRUE}
	case IDENT:
		if t.Lit == "unsure" {
			p.next()
			return &Pattern{Pos: t.Pos, Kind: PatUnsure}
		}
		p.fail(t, "pattern", fmt.Sprintf(`option names are written as text: "%s"`, t.Lit),
			"expected a case pattern, found %s", describe(t))
	}
	p.fail(t, "pattern", "", "expected a case pattern (text, a number, true, false or unsure), found %s", describe(t))
	return nil
}

// ---------- Expressions ----------

func (p *parser) expr() Expr { return p.binary(1) }

func precedence(k Kind) int {
	switch k {
	case OR:
		return 1
	case AND:
		return 2
	case EQ, NE:
		return 3
	case LT, LE, GT, GE:
		return 4
	case PLUS, MINUS:
		return 5
	case STAR, SLASH, PERCENT:
		return 6
	}
	return 0
}

func (p *parser) binary(min int) Expr {
	x := p.unary()
	for {
		t := p.peek()
		prec := precedence(t.Kind)
		if prec == 0 || prec < min {
			return x
		}
		p.next()
		p.skipNL()
		y := p.binary(prec + 1)
		x = &Binary{Pos: t.Pos, Op: t.Kind, X: x, Y: y}
	}
}

func (p *parser) unary() Expr {
	if t := p.peek(); t.Kind == NOT || t.Kind == MINUS {
		p.next()
		return &Unary{Pos: t.Pos, Op: t.Kind, X: p.unary()}
	}
	return p.postfix()
}

func (p *parser) postfix() Expr {
	x := p.primary()
	for {
		t := p.peek()
		switch t.Kind {
		case DOT:
			p.next()
			if p.peek().Kind == LBRACE {
				p.next()
				p.push(true)
				pr := &Project{Pos: t.Pos, X: x}
				for p.peek().Kind != RBRACE {
					pr.Fields = append(pr.Fields, p.fieldIdent())
					if p.peek().Kind != COMMA {
						break
					}
					p.next()
				}
				p.expect(RBRACE)
				p.pop()
				if len(pr.Fields) == 0 {
					p.soft(t.Pos, "syntax", "", "a projection needs at least one field: x.{a, b}")
				}
				x = pr
			} else {
				name := p.fieldIdent()
				x = &Member{Pos: name.Pos, X: x, Name: name}
			}
		case LBRACKET:
			p.next()
			p.push(true)
			idx := p.expr()
			p.expect(RBRACKET)
			p.pop()
			x = &Index{Pos: t.Pos, X: x, Index: idx}
		case LPAREN:
			x = &Call{Pos: x.Position(), Fun: x, Args: p.args()}
		default:
			return x
		}
	}
}

// args parses ( expr, … ) with an optional trailing comma.
func (p *parser) args() []Expr {
	p.expect(LPAREN)
	p.push(true)
	args := []Expr{}
	for p.peek().Kind != RPAREN {
		args = append(args, p.expr())
		if p.peek().Kind != COMMA {
			break
		}
		p.next()
	}
	p.expect(RPAREN)
	p.pop()
	return args
}

func (p *parser) primary() Expr {
	t := p.peek()
	switch t.Kind {
	case NUMBER:
		p.next()
		return &Number{Pos: t.Pos, Value: t.Num, Raw: t.Lit}
	case TEXT:
		p.next()
		return p.textLit(t)
	case TRUE, FALSE:
		p.next()
		return &Bool{Pos: t.Pos, Value: t.Kind == TRUE}
	case NULL:
		p.next()
		return &Null{Pos: t.Pos}
	case IDENT:
		if p.peekAt(1).Kind == LBRACE {
			switch t.Lit {
			case "options":
				return p.optionBlock()
			case "levels":
				return p.levelBlock()
			}
		}
		p.next()
		return &Ident{Pos: t.Pos, Name: t.Lit}
	case LBRACE:
		return p.recordLit()
	case LBRACKET:
		p.next()
		p.push(true)
		l := &ListLit{Pos: t.Pos, Elems: []Expr{}}
		for p.peek().Kind != RBRACKET {
			l.Elems = append(l.Elems, p.expr())
			if p.peek().Kind != COMMA {
				break
			}
			p.next()
		}
		p.expect(RBRACKET)
		p.pop()
		return l
	case LPAREN:
		return p.parenExpr()
	case ASK:
		return p.askExpr()
	case NOUL, CHOICE, SCORE:
		p.next()
		if p.peek().Kind != LPAREN {
			p.fail(p.peek(), "syntax", fmt.Sprintf(`ask in place with %s(state, "question", …), or declare the question at the top level`, t.Lit),
				"%s here must be followed by (", t.Lit)
		}
		return &InlineAsk{Pos: t.Pos, Kind: questionKind(t.Kind), Args: p.args()}
	case CALL:
		p.next()
		s := &ServiceCall{Pos: t.Pos, Name: p.ident()}
		p.expect(LPAREN)
		p.push(true)
		s.Arg = p.expr()
		p.expect(RPAREN)
		p.pop()
		return s
	case IF:
		return p.ifExpr()
	}
	p.fail(t, "syntax", "", "expected an expression, found %s", describe(t))
	return nil
}

func (p *parser) recordLit() *RecordLit {
	open := p.expect(LBRACE)
	p.push(false)
	r := &RecordLit{Pos: open.Pos, Entries: []*RecordEntry{}}
	for {
		p.skipNL()
		if p.peek().Kind == RBRACE {
			p.next()
			break
		}
		name := p.fieldName()
		p.expect(COLON)
		r.Entries = append(r.Entries, &RecordEntry{Pos: name.Pos, Name: name, Value: p.expr()})
		p.entrySep()
	}
	p.pop()
	return r
}

func (p *parser) ifExpr() Expr {
	t := p.next()
	e := &IfExpr{Pos: t.Pos, Cond: p.parenExpr(), Then: p.expr()}
	if p.elseFollows() {
		p.skipNL()
	}
	if p.peek().Kind != ELSE {
		p.fail(p.peek(), "if-else", "an if expression needs else: if (c) a else b",
			"expected else, found %s", describe(p.peek()))
	}
	p.next()
	e.Else = p.expr()
	return e
}

// askExpr parses ask [state] { entries } (§10.1).
func (p *parser) askExpr() Expr {
	t := p.next()
	a := &AskExpr{Pos: t.Pos}
	if p.peek().Kind == LBRACE {
		if p.twoBraceGroups() {
			a.State = p.recordLit()
		}
	} else {
		a.State = p.expr()
	}
	open := p.expect(LBRACE)
	p.push(false)
	for {
		p.skipNL()
		if p.peek().Kind == RBRACE {
			p.next()
			break
		}
		e := &AskEntry{Pos: p.peek().Pos}
		if p.peek().Kind == IDENT && p.peekAt(1).Kind == COLON {
			e.Label = p.ident()
			p.next()
		}
		k := p.peek()
		switch k.Kind {
		case NOUL, CHOICE, SCORE:
			if e.Label == nil {
				p.soft(k.Pos, "ask-label", `write label: noul "…"`, "an inline question in ask needs a label")
			}
			p.next()
			q := &InlineQuestion{Pos: k.Pos, Kind: questionKind(k.Kind)}
			q.Lead, q.Threshold, q.Body = p.questionTail()
			e.Inline = q
		default:
			name := p.ident()
			ref := &QuestionRef{Pos: name.Pos, Name: name}
			if p.peek().Kind == LPAREN {
				ref.HasArgs = true
				ref.Args = p.args()
			}
			e.Ref = ref
		}
		a.Entries = append(a.Entries, e)
		p.entrySep()
	}
	p.pop()
	if len(a.Entries) == 0 {
		p.soft(open.Pos, "ask-empty", "", "ask needs at least one question")
	}
	return a
}

// twoBraceGroups reports whether the lookahead is { … } immediately
// followed by {, which makes the first group the state of an ask.
func (p *parser) twoBraceGroups() bool {
	depth := 0
	for i := 0; ; i++ {
		p.fill(i + 1)
		switch p.buf[i].Kind {
		case EOF:
			return false
		case LBRACE:
			depth++
		case RBRACE:
			depth--
			if depth == 0 {
				p.fill(i + 2)
				return p.buf[i+1].Kind == LBRACE
			}
		}
	}
}

// ---------- Text ----------

// textLit turns a text token into a TextLit, parsing its interpolations.
func (p *parser) textLit(t Token) *TextLit {
	lit := &TextLit{Pos: t.Pos, Form: t.Text.Form}
	for _, part := range t.Text.Parts {
		if !part.Interp {
			lit.Parts = append(lit.Parts, TextPart{Lit: part.Lit})
			continue
		}
		if x := p.subExpr(part.Toks, part.Pos); x != nil {
			lit.Parts = append(lit.Parts, TextPart{X: x})
		}
	}
	if len(lit.Parts) == 0 {
		lit.Parts = []TextPart{{Lit: ""}}
	}
	return lit
}

// subExpr parses the tokens of one ${…}.
func (p *parser) subExpr(toks []Token, pos Pos) (x Expr) {
	if len(toks) == 0 {
		return nil
	}
	sp := &parser{toks: toks, eof: pos, errs: p.errs, modes: []bool{true}}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(bailout); !ok {
				panic(r)
			}
			x = nil
		}
	}()
	x = sp.expr()
	if t := sp.peek(); t.Kind != EOF {
		sp.fail(t, "syntax", "", "unexpected %s in ${…}", describe(t))
	}
	return x
}
