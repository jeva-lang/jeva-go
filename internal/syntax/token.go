package syntax

// Kind is the kind of a token.
type Kind int

const (
	EOF Kind = iota
	NEWLINE
	ILLEGAL
	IDENT
	NUMBER
	TEXT

	// Keywords (§5.4). Contextual keywords are lexed as IDENT.
	AS
	ASK
	CALL
	CASE
	CHOICE
	ELSE
	EMIT
	FALSE
	FN
	FOR
	IF
	IN
	INPUT
	LET
	NOUL
	NULL
	ON
	OUTPUT
	RETURN
	SCORE
	SERVICE
	TRUE

	// Operators and punctuation (§5.6).
	PLUS     // +
	MINUS    // -
	STAR     // *
	SLASH    // /
	PERCENT  // %
	EQ       // ==
	NE       // !=
	LT       // <
	LE       // <=
	GT       // >
	GE       // >=
	AND      // &&
	OR       // ||
	NOT      // !
	ASSIGN   // =
	ARROW    // =>
	COLON    // :
	COMMA    // ,
	SEMI     // ;
	DOT      // .
	LPAREN   // (
	RPAREN   // )
	LBRACKET // [
	RBRACKET // ]
	LBRACE   // {
	RBRACE   // }
)

var keywords = map[string]Kind{
	"as": AS, "ask": ASK, "call": CALL, "case": CASE, "choice": CHOICE,
	"else": ELSE, "emit": EMIT, "false": FALSE, "fn": FN, "for": FOR,
	"if": IF, "in": IN, "input": INPUT, "let": LET, "noul": NOUL,
	"null": NULL, "on": ON, "output": OUTPUT, "return": RETURN,
	"score": SCORE, "service": SERVICE, "true": TRUE,
}

// reserved words may not be used as names of variables, parameters or
// declarations (§5.4). They may still be record fields.
var reserved = map[string]bool{
	"box": true, "image": true, "state": true, "memory": true, "when": true,
	"every": true, "while": true, "break": true, "continue": true,
	"import": true, "match": true, "time": true, "type": true,
}

var kindNames = [...]string{
	EOF: "end of file", NEWLINE: "line break", ILLEGAL: "illegal token",
	IDENT: "name", NUMBER: "number", TEXT: "text",
	PLUS: "+", MINUS: "-", STAR: "*", SLASH: "/", PERCENT: "%",
	EQ: "==", NE: "!=", LT: "<", LE: "<=", GT: ">", GE: ">=",
	AND: "&&", OR: "||", NOT: "!", ASSIGN: "=", ARROW: "=>",
	COLON: ":", COMMA: ",", SEMI: ";", DOT: ".",
	LPAREN: "(", RPAREN: ")", LBRACKET: "[", RBRACKET: "]",
	LBRACE: "{", RBRACE: "}",
}

func (k Kind) String() string {
	for word, kw := range keywords {
		if kw == k {
			return word
		}
	}
	if int(k) < len(kindNames) && kindNames[k] != "" {
		return kindNames[k]
	}
	return "token"
}

// isKeyword reports whether k is a keyword token.
func (k Kind) isKeyword() bool { return k >= AS && k <= TRUE }

// mark is a lexer position: a line index and a byte offset in that line.
type mark struct{ li, col int }

// Token is a lexical token.
type Token struct {
	Kind Kind
	Pos  Pos
	Lit  string // identifier or keyword spelling, number text, operator
	Num  float64

	Text *TextToken // for TEXT
	Errs []*Error   // lexical errors carried by this token, reported when parsed

	end mark // lexer position right after the token
}

// TextToken is a lexed text literal: literal runs and interpolations.
type TextToken struct {
	Form  TextForm
	Parts []TextTokPart
}

// TextTokPart is a literal run (Toks == nil) or an interpolation.
type TextTokPart struct {
	Lit    string
	Toks   []Token // the tokens of ${…}, without the braces
	Interp bool
	Pos    Pos
}
