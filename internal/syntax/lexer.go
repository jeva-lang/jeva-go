package syntax

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"unicode/utf8"
)

// lexer produces tokens on demand. The parser drives it, because unquoted
// items in option and level blocks (§9.6) can only be recognized knowing the
// parser's context: the parser moves the lexer back to just after a ':' or
// '-' and asks for the rest of the line as an item.
type lexer struct {
	fsys  fs.FS
	lines []line
	li    int // current line index
	col   int // byte offset in the current line
	errs  *[]*Error
	files []string
	seen  map[string]bool
}

func newLexer(fsys fs.FS, main string) (*lexer, error) {
	f := &File{Name: main}
	lines, err := readLines(fsys, main, f)
	if err != nil {
		return nil, err
	}
	return &lexer{fsys: fsys, lines: lines, errs: new([]*Error), files: []string{main}, seen: map[string]bool{main: true}}, nil
}

func (lx *lexer) errorf(pos Pos, code, format string, args ...any) {
	*lx.errs = append(*lx.errs, &Error{Pos: pos, Code: code, Msg: fmt.Sprintf(format, args...)})
}

// view is a piece of source text with the means to compute positions in it.
type view struct {
	s    string
	file *File
	line int
	base int // added to every character column
}

func (v view) pos(i int) Pos {
	if i > len(v.s) {
		i = len(v.s)
	}
	return Pos{File: v.file, Line: v.line, Col: utf8.RuneCountInString(v.s[:i]) + 1 + v.base}
}

func (v view) sub(i int, s string) view {
	return view{s: s, file: v.file, line: v.line, base: v.base + utf8.RuneCountInString(v.s[:i])}
}

func (lx *lexer) view(li int) view {
	ln := lx.lines[li]
	return view{s: ln.text, file: ln.file, line: ln.num, base: -ln.shift}
}

func (lx *lexer) eofPos() Pos {
	if n := len(lx.lines); n > 0 {
		return lx.view(n - 1).pos(len(lx.lines[n-1].text))
	}
	return Pos{File: &File{Name: lx.files[0]}, Line: 1, Col: 1}
}

func skipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

// setMark moves the lexer to m.
func (lx *lexer) setMark(m mark) { lx.li, lx.col = m.li, m.col }

// next returns the next token in code.
func (lx *lexer) next() Token {
	for {
		if lx.li >= len(lx.lines) {
			return Token{Kind: EOF, Pos: lx.eofPos(), end: mark{lx.li, 0}}
		}
		ln := lx.lines[lx.li]
		if lx.col == 0 {
			if p, indent, ok, msg := includeDirective(ln.text); ok {
				lx.include(lx.li, p, indent, msg, false)
				continue
			}
		}
		v := lx.view(lx.li)
		i := skipSpace(v.s, lx.col)
		if i >= len(v.s) || strings.HasPrefix(v.s[i:], "//") {
			t := Token{Kind: NEWLINE, Pos: v.pos(i), end: mark{lx.li + 1, 0}}
			lx.li, lx.col = lx.li+1, 0
			return t
		}
		if hashes, ok := blockOpener(v.s[i:]); ok {
			return lx.blockText(i, hashes)
		}
		tok, j := scanToken(v, i)
		tok.end = mark{lx.li, j}
		lx.col = j
		return tok
	}
}

// peekChar returns the first character after spaces at the lexer position,
// or 0 at the end of the line.
func (lx *lexer) peekChar() byte {
	if lx.li >= len(lx.lines) {
		return 0
	}
	s := lx.lines[lx.li].text
	i := skipSpace(s, lx.col)
	if i >= len(s) {
		return 0
	}
	return s[i]
}

// blockOpener reports whether s starts with `"""` or `#…#"""`, and how many
// # it has.
func blockOpener(s string) (int, bool) {
	n := 0
	for n < len(s) && s[n] == '#' {
		n++
	}
	return n, strings.HasPrefix(s[n:], `"""`)
}

// include replaces the directive at line li with the lines of the file it
// names (§4.2). In block text the lines are indented like the directive and
// marked literal.
func (lx *lexer) include(li int, p, indent, msg string, inText bool) {
	ln := lx.lines[li]
	dpos := Pos{File: ln.file, Line: ln.num, Col: len(indent) + 1 - ln.shift}
	var repl []line
	defer func() {
		lx.lines = append(lx.lines[:li], append(repl, lx.lines[li+1:]...)...)
	}()

	if msg != "" {
		*lx.errs = append(*lx.errs, &Error{Pos: dpos, Code: "include", Msg: msg})
		return
	}
	full, m := resolveInclude(ln.file.Name, p)
	if m != "" {
		*lx.errs = append(*lx.errs, &Error{Pos: dpos, Code: "include", Msg: m})
		return
	}
	for f := ln.file; f != nil; {
		if f.Name == full {
			chain := append(dpos.Includes(), dpos)
			var b strings.Builder
			for _, c := range chain {
				fmt.Fprintf(&b, "%s:%d → ", c.File.Name, c.Line)
			}
			b.WriteString(full)
			*lx.errs = append(*lx.errs, &Error{Pos: dpos, Code: "include-cycle",
				Msg: "#include cycle: " + b.String()})
			return
		}
		if f.From == nil {
			break
		}
		f = f.From.File
	}
	nf := &File{Name: full, From: &dpos}
	lines, err := readLines(lx.fsys, full, nf)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			lx.errorf(dpos, "include", "#include: file %q not found", full)
		} else {
			lx.errorf(dpos, "include", "#include: cannot read %q: %v", full, err)
		}
		return
	}
	if len(lx.lines)+len(lines) > maxLines {
		lx.errorf(dpos, "include", "the program is larger than %d lines after #include", maxLines)
		return
	}
	if !lx.seen[full] {
		lx.seen[full] = true
		lx.files = append(lx.files, full)
	}
	if inText {
		for i := range lines {
			lines[i].text = indent + lines[i].text
			lines[i].shift = len(indent)
			lines[i].literal = true
		}
	}
	repl = lines
}

// blockText lexes a block text starting at byte i of the current line (§6.2,
// §6.4). It consumes every line up to and including the closing quotes.
func (lx *lexer) blockText(i, hashes int) Token {
	v := lx.view(lx.li)
	raw := hashes > 0
	form := TextBlock
	if raw {
		form = TextRaw
	}
	tok := Token{Kind: TEXT, Pos: v.pos(i), Text: &TextToken{Form: form}}
	addErr := func(pos Pos, code, msg, hint string) {
		tok.Errs = append(tok.Errs, &Error{Pos: pos, Code: code, Msg: msg, Hint: hint})
	}

	after := i + hashes + 3
	if rest := strings.TrimLeft(v.s[after:], " \t"); rest != "" && !strings.HasPrefix(rest, "//") {
		addErr(v.pos(after), "text-open", `block text starts on the line after """`,
			`move the text to the next line, or use "…" for a single line`)
	}

	closer := `"""` + strings.Repeat("#", hashes)
	var body []int
	j := lx.li + 1
	for {
		if j >= len(lx.lines) {
			addErr(tok.Pos, "text-unterminated", "block text has no closing "+closer,
				"put "+closer+" on its own line, indented to the text's margin")
			lx.li, lx.col = len(lx.lines), 0
			tok.end = mark{lx.li, 0}
			return tok
		}
		ln := lx.lines[j]
		if !ln.literal && strings.HasPrefix(strings.TrimLeft(ln.text, " \t"), closer) {
			break
		}
		if !raw {
			if p, indent, ok, msg := includeDirective(ln.text); ok {
				lx.include(j, p, indent, msg, true)
				continue
			}
		}
		body = append(body, j)
		j++
	}

	closing := lx.lines[j]
	mlen := len(closing.text) - len(strings.TrimLeft(closing.text, " \t"))
	margin := closing.text[:mlen]

	var parts []TextTokPart
	for k, bj := range body {
		bl := lx.lines[bj]
		bv := lx.view(bj)
		if k > 0 {
			parts = appendLit(parts, "\n", Pos{})
		}
		t := bl.text
		if strings.TrimSpace(t) == "" {
			continue
		}
		var content string
		var start int
		if strings.HasPrefix(t, margin) {
			start = len(margin)
		} else {
			start = len(t) - len(strings.TrimLeft(t, " \t"))
			addErr(bv.pos(0), "text-margin",
				"this line of block text is not indented to the block's margin",
				`indent every line at least as far as the closing """`)
		}
		content = strings.TrimRight(t[start:], " \t")
		cv := bv.sub(start, content)
		if raw {
			parts = appendLit(parts, content, cv.pos(0))
			continue
		}
		ps, errs := textParts(cv)
		tok.Errs = append(tok.Errs, errs...)
		for _, p := range ps {
			if p.Interp {
				parts = append(parts, p)
			} else {
				parts = appendLit(parts, p.Lit, p.Pos)
			}
		}
	}
	tok.Text.Parts = parts

	lx.li = j
	lx.col = mlen + len(closer)
	tok.end = mark{lx.li, lx.col}
	return tok
}

// appendLit appends a literal run, merging it with a previous one.
func appendLit(parts []TextTokPart, s string, pos Pos) []TextTokPart {
	if n := len(parts); n > 0 && !parts[n-1].Interp {
		parts[n-1].Lit += s
		return parts
	}
	return append(parts, TextTokPart{Lit: s, Pos: pos})
}

// textParts splits block or unquoted text into literal runs and ${…}
// interpolations. Backslashes and quotes are literal (§6.2 rule 7).
func textParts(v view) ([]TextTokPart, []*Error) {
	var parts []TextTokPart
	var errs []*Error
	start := 0
	for i := 0; i < len(v.s); {
		if v.s[i] == '$' && i+1 < len(v.s) && v.s[i+1] == '{' {
			if i > start {
				parts = appendLit(parts, v.s[start:i], v.pos(start))
			}
			toks, j, err := scanInterp(v, i+2)
			if err != nil {
				errs = append(errs, err)
			}
			parts = append(parts, TextTokPart{Toks: toks, Interp: true, Pos: v.pos(i)})
			i, start = j, j
			continue
		}
		i++
	}
	if start < len(v.s) {
		parts = appendLit(parts, v.s[start:], v.pos(start))
	}
	return parts, errs
}

// scanInterp lexes the tokens of an interpolation that starts at byte i,
// right after "${", up to the matching "}".
func scanInterp(v view, i int) ([]Token, int, *Error) {
	open := v.pos(i - 2)
	var toks []Token
	depth := 0
	for {
		i = skipSpace(v.s, i)
		if i >= len(v.s) {
			return nil, len(v.s), &Error{Pos: open, Code: "interp-unterminated",
				Msg: "${ has no closing } on the same line"}
		}
		if v.s[i] == '}' && depth == 0 {
			if len(toks) == 0 {
				return toks, i + 1, &Error{Pos: open, Code: "interp-empty", Msg: "empty ${}"}
			}
			return toks, i + 1, nil
		}
		if _, ok := blockOpener(v.s[i:]); ok {
			return nil, len(v.s), &Error{Pos: v.pos(i), Code: "interp-block",
				Msg: "block text cannot be written inside ${…}", Hint: "assign it to a variable first"}
		}
		tok, j := scanToken(v, i)
		switch tok.Kind {
		case LBRACE:
			depth++
		case RBRACE:
			depth--
		}
		toks = append(toks, tok)
		i = j
	}
}

// unquoted lexes an unquoted item starting at the lexer position, plus the
// lines that continue it (§9.6). entryCol is the column of the entry's start.
func (lx *lexer) unquoted(entryCol int, at Pos) Token {
	tok := Token{Kind: TEXT, Pos: at, Text: &TextToken{Form: TextUnquoted}}
	if lx.li >= len(lx.lines) {
		tok.Errs = append(tok.Errs, &Error{Pos: at, Code: "item-empty", Msg: "empty item"})
		return tok
	}
	v := lx.view(lx.li)
	i := skipSpace(v.s, lx.col)
	first := strings.TrimRight(v.s[i:], " \t")
	if first == "" {
		tok.Errs = append(tok.Errs, &Error{Pos: v.pos(i), Code: "item-empty",
			Msg: "empty item", Hint: "write a description after it, or remove the colon"})
		lx.col = len(v.s)
		tok.end = mark{lx.li, lx.col}
		return tok
	}
	tok.Pos = v.pos(i)
	ps, errs := textParts(v.sub(i, first))
	parts := ps
	tok.Errs = append(tok.Errs, errs...)

	j := lx.li + 1
	for ; j < len(lx.lines); j++ {
		ln := lx.lines[j]
		if ln.literal || strings.TrimSpace(ln.text) == "" {
			break
		}
		lead := len(ln.text) - len(strings.TrimLeft(ln.text, " \t"))
		if lead <= entryCol-1 {
			break
		}
		if _, _, ok, _ := includeDirective(ln.text); ok {
			break
		}
		content := strings.TrimRight(ln.text[lead:], " \t")
		cv := lx.view(j).sub(lead, content)
		ps, errs := textParts(cv)
		tok.Errs = append(tok.Errs, errs...)
		parts = appendLit(parts, " ", Pos{})
		for _, p := range ps {
			if p.Interp {
				parts = append(parts, p)
			} else {
				parts = appendLit(parts, p.Lit, p.Pos)
			}
		}
	}
	tok.Text.Parts = parts
	lx.li = j - 1
	lx.col = len(lx.lines[lx.li].text)
	tok.end = mark{lx.li, lx.col}
	return tok
}

// scanToken scans one code token at byte i of v. Block text is handled by
// the lexer, not here.
func scanToken(v view, i int) (Token, int) {
	s := v.s
	pos := v.pos(i)
	c := s[i]
	switch {
	case isLetter(c):
		j := i
		for j < len(s) && (isLetter(s[j]) || isDigit(s[j])) {
			j++
		}
		if j < len(s) && s[j] >= utf8.RuneSelf {
			return illegalWord(v, i, pos)
		}
		w := s[i:j]
		if k, ok := keywords[w]; ok {
			return Token{Kind: k, Pos: pos, Lit: w}, j
		}
		return Token{Kind: IDENT, Pos: pos, Lit: w}, j
	case isDigit(c):
		return scanNumber(v, i, pos)
	case c == '"':
		return scanSingle(v, i)
	case c == '#':
		return scanRawSingle(v, i)
	case c >= utf8.RuneSelf:
		return illegalWord(v, i, pos)
	}

	two := ""
	if i+1 < len(s) {
		two = s[i : i+2]
	}
	switch two {
	case "==":
		return Token{Kind: EQ, Pos: pos, Lit: two}, i + 2
	case "!=":
		return Token{Kind: NE, Pos: pos, Lit: two}, i + 2
	case "<=":
		return Token{Kind: LE, Pos: pos, Lit: two}, i + 2
	case ">=":
		return Token{Kind: GE, Pos: pos, Lit: two}, i + 2
	case "&&":
		return Token{Kind: AND, Pos: pos, Lit: two}, i + 2
	case "||":
		return Token{Kind: OR, Pos: pos, Lit: two}, i + 2
	case "=>":
		return Token{Kind: ARROW, Pos: pos, Lit: two}, i + 2
	}
	var k Kind
	switch c {
	case '+':
		k = PLUS
	case '-':
		k = MINUS
	case '*':
		k = STAR
	case '/':
		k = SLASH
	case '%':
		k = PERCENT
	case '<':
		k = LT
	case '>':
		k = GT
	case '!':
		k = NOT
	case '=':
		k = ASSIGN
	case ':':
		k = COLON
	case ',':
		k = COMMA
	case ';':
		k = SEMI
	case '.':
		k = DOT
	case '(':
		k = LPAREN
	case ')':
		k = RPAREN
	case '[':
		k = LBRACKET
	case ']':
		k = RBRACKET
	case '{':
		k = LBRACE
	case '}':
		k = RBRACE
	default:
		msg := fmt.Sprintf("unexpected character %q", c)
		hint := ""
		switch c {
		case '&':
			hint = "use && for and"
		case '|':
			hint = "use || for or"
		case '\'':
			hint = `text is written in double quotes: "…"`
		case '?':
			hint = "for a conditional value, write if (c) a else b"
		}
		return Token{Kind: ILLEGAL, Pos: pos, Lit: string(c),
			Errs: []*Error{{Pos: pos, Code: "char", Msg: msg, Hint: hint}}}, i + 1
	}
	return Token{Kind: k, Pos: pos, Lit: string(c)}, i + 1
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' }
func isDigit(c byte) bool  { return c >= '0' && c <= '9' }

func illegalWord(v view, i int, pos Pos) (Token, int) {
	j := i
	for j < len(v.s) {
		r, n := utf8.DecodeRuneInString(v.s[j:])
		if r == ' ' || r == '\t' || (r < utf8.RuneSelf && !isLetter(byte(r)) && !isDigit(byte(r))) {
			break
		}
		j += n
	}
	if j == i {
		j = i + 1
	}
	w := v.s[i:j]
	return Token{Kind: ILLEGAL, Pos: pos, Lit: w, Errs: []*Error{{Pos: pos, Code: "ident-ascii",
		Msg:  fmt.Sprintf("%q is not a valid name: names use ASCII letters, digits and _", w),
		Hint: `write names in ASCII; use "…" for option names in other scripts`}}}, j
}

func scanNumber(v view, i int, pos Pos) (Token, int) {
	s := v.s
	j := i
	for j < len(s) && isDigit(s[j]) {
		j++
	}
	if j+1 < len(s) && s[j] == '.' && isDigit(s[j+1]) {
		j++
		for j < len(s) && isDigit(s[j]) {
			j++
		}
	}
	if j < len(s) && (s[j] == 'e' || s[j] == 'E') {
		k := j + 1
		if k < len(s) && (s[k] == '+' || s[k] == '-') {
			k++
		}
		if k < len(s) && isDigit(s[k]) {
			for k < len(s) && isDigit(s[k]) {
				k++
			}
			j = k
		}
	}
	raw := s[i:j]
	f, err := strconv.ParseFloat(raw, 64)
	tok := Token{Kind: NUMBER, Pos: pos, Lit: raw, Num: f}
	if err != nil {
		tok.Errs = append(tok.Errs, &Error{Pos: pos, Code: "number", Msg: fmt.Sprintf("number %s is out of range", raw)})
	}
	if j < len(s) && (isLetter(s[j]) || isDigit(s[j])) {
		tok.Errs = append(tok.Errs, &Error{Pos: v.pos(j), Code: "number",
			Msg: fmt.Sprintf("unexpected %q after number %s", s[j], raw)})
	}
	return tok, j
}

// scanSingle scans a single-line text literal (§6.1).
func scanSingle(v view, i int) (Token, int) {
	s := v.s
	tok := Token{Kind: TEXT, Pos: v.pos(i), Text: &TextToken{Form: TextSingle}}
	var lit strings.Builder
	litPos := v.pos(i + 1)
	flush := func() {
		if lit.Len() > 0 {
			tok.Text.Parts = appendLit(tok.Text.Parts, lit.String(), litPos)
			lit.Reset()
		}
	}
	j := i + 1
	for j < len(s) {
		c := s[j]
		switch {
		case c == '"':
			flush()
			if len(tok.Text.Parts) == 0 {
				tok.Text.Parts = []TextTokPart{{Lit: "", Pos: litPos}}
			}
			return tok, j + 1
		case c == '$' && j+1 < len(s) && s[j+1] == '{':
			flush()
			toks, k, err := scanInterp(v, j+2)
			tok.Text.Parts = append(tok.Text.Parts, TextTokPart{Toks: toks, Interp: true, Pos: v.pos(j)})
			if err != nil {
				// The rest of the line went into the broken ${…}; one error is enough.
				tok.Errs = append(tok.Errs, err)
				return tok, len(s)
			}
			j = k
			litPos = v.pos(j)
		case c == '\\':
			r, n, err := escape(v, j)
			if err != nil {
				tok.Errs = append(tok.Errs, err)
			} else {
				lit.WriteRune(r)
			}
			j += n
		default:
			lit.WriteByte(c)
			j++
		}
	}
	flush()
	tok.Errs = append(tok.Errs, &Error{Pos: tok.Pos, Code: "text-unterminated",
		Msg:  "text is missing its closing quote",
		Hint: `close it on the same line, or use """ block text for several lines`})
	return tok, len(s)
}

// escape decodes the escape sequence at s[i] == '\\'.
func escape(v view, i int) (rune, int, *Error) {
	s := v.s
	if i+1 >= len(s) {
		return 0, 1, &Error{Pos: v.pos(i), Code: "escape", Msg: `\ at the end of the line`}
	}
	switch s[i+1] {
	case '"':
		return '"', 2, nil
	case '\\':
		return '\\', 2, nil
	case 'n':
		return '\n', 2, nil
	case 't':
		return '\t', 2, nil
	case 'r':
		return '\r', 2, nil
	case '$':
		return '$', 2, nil
	case 'u':
		if i+2 < len(s) && s[i+2] == '{' {
			end := strings.IndexByte(s[i+3:], '}')
			if end >= 1 && end <= 6 {
				hex := s[i+3 : i+3+end]
				n, err := strconv.ParseUint(hex, 16, 32)
				if err == nil && utf8.ValidRune(rune(n)) {
					return rune(n), 4 + end, nil
				}
			}
		}
		return 0, 2, &Error{Pos: v.pos(i), Code: "escape",
			Msg: `invalid \u escape`, Hint: `write \u{` + "1F600" + `} with one to six hex digits`}
	}
	r, n := utf8.DecodeRuneInString(s[i+1:])
	return 0, 1 + n, &Error{Pos: v.pos(i), Code: "escape",
		Msg:  fmt.Sprintf(`unknown escape \%c`, r),
		Hint: `use \\ for a backslash, or raw text #"…"# to keep backslashes as written`}
}

// scanRawSingle scans #"…"# with one or more # (§6.4).
func scanRawSingle(v view, i int) (Token, int) {
	s := v.s
	pos := v.pos(i)
	n := 0
	for i+n < len(s) && s[i+n] == '#' {
		n++
	}
	if i+n >= len(s) || s[i+n] != '"' {
		hint := ""
		if strings.HasPrefix(s[i:], "#include") {
			hint = "#include must be alone on its line"
		}
		return Token{Kind: ILLEGAL, Pos: pos, Lit: "#", Errs: []*Error{{Pos: pos, Code: "char",
			Msg: `unexpected "#"`, Hint: hint}}}, i + n
	}
	closer := `"` + strings.Repeat("#", n)
	start := i + n + 1
	end := strings.Index(s[start:], closer)
	tok := Token{Kind: TEXT, Pos: pos, Text: &TextToken{Form: TextRaw}}
	if end < 0 {
		tok.Text.Parts = []TextTokPart{{Lit: s[start:], Pos: v.pos(start)}}
		tok.Errs = []*Error{{Pos: pos, Code: "text-unterminated",
			Msg: "raw text is missing its closing " + closer}}
		return tok, len(s)
	}
	tok.Text.Parts = []TextTokPart{{Lit: s[start : start+end], Pos: v.pos(start)}}
	return tok, start + end + len(closer)
}
