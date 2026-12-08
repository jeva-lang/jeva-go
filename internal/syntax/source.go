// Package syntax reads Jeva source text: it resolves #include directives,
// splits the text into tokens, and parses the tokens into a syntax tree.
//
// Preprocessing and lexing are one pass. An #include inside block text must
// be pasted as text, not as code, so the lexer resolves directives itself,
// line by line, knowing whether it is in code or in text (spec §4.2).
package syntax

import (
	"bytes"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"unicode/utf8"
)

// File is one source file as it appears in the program. A file included
// twice is two Files with the same Name and different From.
type File struct {
	Name string
	From *Pos // the #include directive that pasted this file; nil for the main file
}

// Pos is a position in a source file. Line and Col are 1-based; Col counts
// characters, not bytes.
type Pos struct {
	File *File
	Line int
	Col  int
}

// IsValid reports whether p refers to a source position.
func (p Pos) IsValid() bool { return p.File != nil }

func (p Pos) String() string {
	if p.File == nil {
		return "-"
	}
	return fmt.Sprintf("%s:%d:%d", p.File.Name, p.Line, p.Col)
}

// Includes returns the chain of #include directives that led to p,
// outermost first.
func (p Pos) Includes() []Pos {
	var chain []Pos
	for f := p.File; f != nil && f.From != nil; f = f.From.File {
		chain = append(chain, *f.From)
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

// Error is a compile error found while reading source text.
type Error struct {
	Pos  Pos
	Code string // stable identifier, such as "text-margin"
	Msg  string
	Hint string // a suggested fix, or ""
	Warn bool   // a warning: reported, but the program still runs
}

func (e *Error) Error() string {
	if e.Warn {
		return e.Pos.String() + ": warning: " + e.Msg
	}
	return e.Pos.String() + ": " + e.Msg
}

// line is one line of the program after #include resolution.
type line struct {
	text    string
	file    *File
	num     int  // 1-based line number in file
	shift   int  // bytes of indentation added when the line was pasted into block text
	literal bool // pasted into block text: it is text and can never close the block
}

// maxLines bounds the size of a program after #include resolution, since a
// file is pasted every time it is included (§4.2) and that can grow fast.
const maxLines = 1 << 20

// readLines reads a source file and splits it into lines (§4.1, §4.2 rule 4).
func readLines(fsys fs.FS, name string, file *File) ([]line, error) {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, err
	}
	b = bytes.TrimPrefix(b, []byte("\uFEFF"))
	if !utf8.Valid(b) {
		return nil, fmt.Errorf("%s is not valid UTF-8", name)
	}
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil, nil
	}
	parts := strings.Split(s, "\n")
	lines := make([]line, len(parts))
	for i, t := range parts {
		lines[i] = line{text: t, file: file, num: i + 1}
	}
	return lines, nil
}

// includeDirective reports whether text is an #include line, and if so
// returns the path, the leading whitespace and the column of '#'.
// ok is true for anything that starts with #include, even if malformed;
// msg is then non-empty.
func includeDirective(text string) (p, indent string, ok bool, msg string) {
	trimmed := strings.TrimLeft(text, " \t")
	if !strings.HasPrefix(trimmed, "#include") {
		return "", "", false, ""
	}
	rest := trimmed[len("#include"):]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' && rest[0] != '"' {
		return "", "", false, "" // e.g. #includes: not a directive
	}
	indent = text[:len(text)-len(trimmed)]
	rest = strings.TrimLeft(rest, " \t")
	if !strings.HasPrefix(rest, `"`) {
		return "", indent, true, `#include needs a quoted path, as in #include "file.jeva"`
	}
	end := strings.IndexByte(rest[1:], '"')
	if end < 0 {
		return "", indent, true, "#include path is missing its closing quote"
	}
	p = rest[1 : 1+end]
	if strings.TrimRight(rest[2+end:], " \t") != "" {
		return "", indent, true, "#include must be alone on its line"
	}
	if strings.ContainsAny(p, `\`) || strings.Contains(p, "${") {
		return "", indent, true, "#include paths have no escapes and no interpolation"
	}
	if p == "" {
		return "", indent, true, "#include path is empty"
	}
	return p, indent, true, ""
}

// resolveInclude turns a path written in file `from` into a path in the
// source file system.
func resolveInclude(from, p string) (string, string) {
	if strings.Contains(p, "://") {
		return "", "#include paths must be files, not URLs"
	}
	if strings.HasPrefix(p, "/") {
		return "", "#include paths are relative to the including file; remove the leading /"
	}
	full := path.Join(path.Dir(from), p)
	if !fs.ValidPath(full) {
		return "", fmt.Sprintf("#include %q leaves the program's source directory", p)
	}
	return full, ""
}
