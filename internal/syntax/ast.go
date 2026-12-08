package syntax

// Node is any syntax tree node.
type Node interface{ Position() Pos }

// Program is a parsed program: its top-level declarations in source order.
type Program struct {
	Decls []Decl
	Files []string // every source file read, main first, each once
}

// ---------- Declarations ----------

// Decl is a top-level declaration.
type Decl interface {
	Node
	declNode()
}

// PortKind is the kind of a PortDecl.
type PortKind int

const (
	PortInput PortKind = iota + 1
	PortOutput
	PortService
	PortData
)

func (k PortKind) String() string {
	return [...]string{"", "input", "output", "service", "data"}[k]
}

// PortDecl declares inputs, outputs, services or data sources (§8.1–8.4).
type PortDecl struct {
	Pos   Pos
	Kind  PortKind
	Names []*Ident
}

// QuestionKind is noul, choice or score.
type QuestionKind int

const (
	Noul QuestionKind = iota + 1
	Choice
	Score
)

func (k QuestionKind) String() string {
	return [...]string{"", "noul", "choice", "score"}[k]
}

// QuestionDecl declares a question (§9.1).
type QuestionDecl struct {
	Pos       Pos
	Kind      QuestionKind
	Name      *Ident
	Params    []*Ident // nil when the question has no parameter list
	HasParams bool     // a parameter list was written, possibly empty
	Lead      *TextLit // the leading text, or nil
	Threshold *Threshold
	Body      *QuestionBody
}

// FuncDecl declares a function (§8.5).
type FuncDecl struct {
	Pos    Pos
	Name   *Ident
	Params []*Ident
	Body   *Block
}

// HandlerDecl declares a handler (§8.6).
type HandlerDecl struct {
	Pos    Pos
	Inputs []*Ident
	As     *Ident // nil without `as`
	Body   *Block
}

// ConstDecl declares a top-level constant (§8.7).
type ConstDecl struct {
	Pos   Pos
	Name  *Ident
	Value Expr
}

func (d *PortDecl) Position() Pos     { return d.Pos }
func (d *QuestionDecl) Position() Pos { return d.Pos }
func (d *FuncDecl) Position() Pos     { return d.Pos }
func (d *HandlerDecl) Position() Pos  { return d.Pos }
func (d *ConstDecl) Position() Pos    { return d.Pos }

func (*PortDecl) declNode()     {}
func (*QuestionDecl) declNode() {}
func (*FuncDecl) declNode()     {}
func (*HandlerDecl) declNode()  {}
func (*ConstDecl) declNode()    {}

// ---------- Questions ----------

// Threshold is `> x`, `>= x`, `confidence > x` or `confidence >= x` (§9.7).
type Threshold struct {
	Pos        Pos
	Confidence bool
	Inclusive  bool // >= rather than >
	Value      Expr // a *Number, or an *Ident or *Member path naming a constant
}

// QuestionBody is the `{ … }` of a question.
type QuestionBody struct {
	Pos     Pos
	Entries []BodyEntry
}

// BodyEntry is a *FieldEntry, an *OptionBlock or a *LevelBlock.
type BodyEntry interface{ Node }

// FieldEntry is `name: expression` in a question body, with an optional
// `by field` after `options:` (§9.3).
type FieldEntry struct {
	Pos   Pos
	Name  *FieldName
	Value Expr
	By    *Ident
}

func (e *FieldEntry) Position() Pos { return e.Pos }

// FieldName is a field name: an identifier or a single-line text.
type FieldName struct {
	Pos    Pos
	Name   string
	Quoted bool
}

func (n *FieldName) Position() Pos { return n.Pos }

// OptionBlock is `options { … }` (§9.3). It is also an expression.
type OptionBlock struct {
	Pos     Pos
	Entries []OptionEntry
}

// OptionEntry is an *Option or a *FromOptions.
type OptionEntry interface{ Node }

// Option is one option: a name and an optional description.
type Option struct {
	Pos  Pos
	Name *FieldName
	Desc Expr // nil when there is none
}

// FromOptions is `from list by field` inside an option block.
type FromOptions struct {
	Pos  Pos
	List Expr
	By   *Ident
}

// LevelBlock is `levels { - … }` (§9.4). It is also an expression.
type LevelBlock struct {
	Pos    Pos
	Levels []Expr
}

func (b *OptionBlock) Position() Pos { return b.Pos }
func (o *Option) Position() Pos      { return o.Pos }
func (f *FromOptions) Position() Pos { return f.Pos }
func (b *LevelBlock) Position() Pos  { return b.Pos }

// ---------- Statements ----------

// Stmt is a statement.
type Stmt interface {
	Node
	stmtNode()
}

// Block is `{ statements }`.
type Block struct {
	Pos   Pos
	Stmts []Stmt
}

type LetStmt struct {
	Pos   Pos
	Name  *Ident
	Value Expr
}

type AssignStmt struct {
	Pos   Pos
	Name  *Ident
	Value Expr
}

type IfStmt struct {
	Pos  Pos
	Cond Expr
	Then *Block
	Else Stmt // nil, *IfStmt or *Block
}

type ForStmt struct {
	Pos  Pos
	Var  *Ident
	Iter Expr
	Body *Block
}

type CaseStmt struct {
	Pos      Pos
	Subject  Expr
	Branches []*CaseBranch
	Else     *CaseBranch // Patterns is empty
}

type CaseBranch struct {
	Pos      Pos
	Patterns []*Pattern
	Body     Stmt // a *Block or a single statement
}

// PatternKind is the kind of a case pattern.
type PatternKind int

const (
	PatText PatternKind = iota + 1
	PatNumber
	PatBool
	PatUnsure
)

type Pattern struct {
	Pos  Pos
	Kind PatternKind
	Text string
	Num  float64
	Bool bool
}

type EmitStmt struct {
	Pos    Pos
	Output *Ident
	Value  Expr
}

type ReturnStmt struct {
	Pos   Pos
	Value Expr // nil without a value
}

type ExprStmt struct {
	Pos Pos
	X   Expr
}

func (s *Block) Position() Pos      { return s.Pos }
func (s *LetStmt) Position() Pos    { return s.Pos }
func (s *AssignStmt) Position() Pos { return s.Pos }
func (s *IfStmt) Position() Pos     { return s.Pos }
func (s *ForStmt) Position() Pos    { return s.Pos }
func (s *CaseStmt) Position() Pos   { return s.Pos }
func (b *CaseBranch) Position() Pos { return b.Pos }
func (p *Pattern) Position() Pos    { return p.Pos }
func (s *EmitStmt) Position() Pos   { return s.Pos }
func (s *ReturnStmt) Position() Pos { return s.Pos }
func (s *ExprStmt) Position() Pos   { return s.Pos }

func (*Block) stmtNode()      {}
func (*LetStmt) stmtNode()    {}
func (*AssignStmt) stmtNode() {}
func (*IfStmt) stmtNode()     {}
func (*ForStmt) stmtNode()    {}
func (*CaseStmt) stmtNode()   {}
func (*EmitStmt) stmtNode()   {}
func (*ReturnStmt) stmtNode() {}
func (*ExprStmt) stmtNode()   {}

// ---------- Expressions ----------

// Expr is an expression.
type Expr interface{ Node }

type Ident struct {
	Pos  Pos
	Name string
}

type Number struct {
	Pos   Pos
	Value float64
	Raw   string
}

// TextForm is how a text literal was written.
type TextForm int

const (
	TextSingle   TextForm = iota + 1 // "…"
	TextBlock                        // """…"""
	TextRaw                          // #"…"# or #"""…"""#
	TextUnquoted                     // an unquoted item in an option or level block
)

// TextLit is a text literal: literal runs and interpolated expressions.
type TextLit struct {
	Pos   Pos
	Form  TextForm
	Parts []TextPart
}

// TextPart is a literal run (X == nil) or an interpolation.
type TextPart struct {
	Lit string
	X   Expr
}

// Static returns the literal value of a text without interpolation.
func (t *TextLit) Static() (string, bool) {
	s := ""
	for _, p := range t.Parts {
		if p.X != nil {
			return "", false
		}
		s += p.Lit
	}
	return s, true
}

type Bool struct {
	Pos   Pos
	Value bool
}

type Null struct{ Pos Pos }

type RecordLit struct {
	Pos     Pos
	Entries []*RecordEntry
}

type RecordEntry struct {
	Pos   Pos
	Name  *FieldName
	Value Expr
}

type ListLit struct {
	Pos   Pos
	Elems []Expr
}

type Unary struct {
	Pos Pos
	Op  Kind // NOT or MINUS
	X   Expr
}

type Binary struct {
	Pos  Pos
	Op   Kind
	X, Y Expr
}

// Member is x.name.
type Member struct {
	Pos  Pos
	X    Expr
	Name *Ident
}

// Project is x.{a, b} (§12.3).
type Project struct {
	Pos    Pos
	X      Expr
	Fields []*Ident
}

type Index struct {
	Pos   Pos
	X     Expr
	Index Expr
}

type Call struct {
	Pos  Pos
	Fun  Expr
	Args []Expr
}

// ServiceCall is `call name(value)`.
type ServiceCall struct {
	Pos  Pos
	Name *Ident
	Arg  Expr
}

// AskExpr is `ask [state] { entries }` (§10.1).
type AskExpr struct {
	Pos     Pos
	State   Expr // nil: the default state (§10)
	Entries []*AskEntry
}

// AskEntry is one question in an ask: a reference to a declared question
// or an inline question, with an optional label.
type AskEntry struct {
	Pos    Pos
	Label  *Ident
	Ref    *QuestionRef
	Inline *InlineQuestion
}

type QuestionRef struct {
	Pos     Pos
	Name    *Ident
	Args    []Expr
	HasArgs bool
}

type InlineQuestion struct {
	Pos       Pos
	Kind      QuestionKind
	Lead      *TextLit
	Threshold *Threshold
	Body      *QuestionBody
}

// InlineAsk is noul(…), choice(…) or score(…) (§10.3).
type InlineAsk struct {
	Pos  Pos
	Kind QuestionKind
	Args []Expr
}

// IfExpr is `if (c) a else b` (§12.6).
type IfExpr struct {
	Pos              Pos
	Cond, Then, Else Expr
}

func (e *Ident) Position() Pos          { return e.Pos }
func (e *Number) Position() Pos         { return e.Pos }
func (e *TextLit) Position() Pos        { return e.Pos }
func (e *Bool) Position() Pos           { return e.Pos }
func (e *Null) Position() Pos           { return e.Pos }
func (e *RecordLit) Position() Pos      { return e.Pos }
func (e *RecordEntry) Position() Pos    { return e.Pos }
func (e *ListLit) Position() Pos        { return e.Pos }
func (e *Unary) Position() Pos          { return e.Pos }
func (e *Binary) Position() Pos         { return e.Pos }
func (e *Member) Position() Pos         { return e.Pos }
func (e *Project) Position() Pos        { return e.Pos }
func (e *Index) Position() Pos          { return e.Pos }
func (e *Call) Position() Pos           { return e.Pos }
func (e *ServiceCall) Position() Pos    { return e.Pos }
func (e *AskExpr) Position() Pos        { return e.Pos }
func (e *AskEntry) Position() Pos       { return e.Pos }
func (e *QuestionRef) Position() Pos    { return e.Pos }
func (e *InlineQuestion) Position() Pos { return e.Pos }
func (e *InlineAsk) Position() Pos      { return e.Pos }
func (e *IfExpr) Position() Pos         { return e.Pos }
func (t *Threshold) Position() Pos      { return t.Pos }
func (b *QuestionBody) Position() Pos   { return b.Pos }
