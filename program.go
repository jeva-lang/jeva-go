package jeva

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jeva-lang/jeva-go/internal/api"
	"github.com/jeva-lang/jeva-go/internal/check"
	"github.com/jeva-lang/jeva-go/internal/exec"
	"github.com/jeva-lang/jeva-go/internal/syntax"
)

// Program is a compiled program: immutable, safe to share, not yet
// connected to anything.
type Program struct {
	exec     *exec.Program
	info     *check.Info
	files    []string
	hashes   map[string]string // file → content hash
	version  string
	warnings []Diagnostic
	inputs   map[string]bool
}

// Compile reads main and everything it includes from fsys and compiles it.
// Every file is read once, so a file changing during the compilation cannot
// produce a mix of old and new. On failure the error is a *CompileError
// listing every problem, errors and warnings.
func Compile(fsys fs.FS, main string) (*Program, error) {
	return compile(newSnapshot(fsys), main)
}

func compile(snap *snapshot, main string) (*Program, error) {
	parsed, errs := syntax.Parse(snap, main)
	if len(errs) > 0 {
		return nil, compileError(errs)
	}
	info, diags := check.Check(parsed)
	for _, d := range diags {
		if !d.Warn {
			return nil, compileError(diags)
		}
	}
	ep, cerrs := exec.Compile(info)
	if len(cerrs) > 0 {
		return nil, compileError(append(diags, cerrs...))
	}
	p := &Program{
		exec:   ep,
		info:   info,
		files:  slices.Clone(parsed.Files),
		hashes: map[string]string{},
		inputs: map[string]bool{},
	}
	for _, d := range sortDiagnostics(diags) {
		p.warnings = append(p.warnings, d)
	}
	h := sha256.New()
	for _, f := range p.files {
		b := snap.files[f].data
		sum := sha256.Sum256(b)
		p.hashes[f] = hex.EncodeToString(sum[:])
		fmt.Fprintf(h, "%q %d\n", f, len(b))
		h.Write(b)
	}
	p.version = hex.EncodeToString(h.Sum(nil))[:16]
	for _, in := range info.Inputs {
		p.inputs[in] = true
	}
	return p, nil
}

// Inputs returns the declared inputs, in declaration order.
func (p *Program) Inputs() []string { return slices.Clone(p.info.Inputs) }

// Outputs returns the declared outputs, in declaration order.
func (p *Program) Outputs() []string { return slices.Clone(p.info.Outputs) }

// Data returns the declared data sources, in declaration order.
func (p *Program) Data() []string { return slices.Clone(p.info.Data) }

// Services returns the declared services, in declaration order.
func (p *Program) Services() []string { return slices.Clone(p.info.Services) }

// Warnings returns the compiler's warnings, in source order.
func (p *Program) Warnings() []Diagnostic { return slices.Clone(p.warnings) }

// Files returns every source file read, main first.
func (p *Program) Files() []string { return slices.Clone(p.files) }

// Version is a hash of every source file's name and content: equal sources,
// equal version.
func (p *Program) Version() string { return p.version }

// changed lists the files whose content differs between two programs.
func (p *Program) changed(old *Program) []string {
	var out []string
	for _, f := range p.files {
		if old == nil || old.hashes[f] != p.hashes[f] {
			out = append(out, f)
		}
	}
	if old != nil {
		for _, f := range old.files {
			if _, ok := p.hashes[f]; !ok {
				out = append(out, f)
			}
		}
	}
	return out
}

// ---------- Diagnostics ----------

// CompileError lists every diagnostic of a failed compilation, errors and
// warnings, in source order.
type CompileError struct {
	Diagnostics []Diagnostic
}

// Error writes one line per diagnostic, as the Go compiler does, with a
// hint and include chain indented below it.
func (e *CompileError) Error() string {
	var b strings.Builder
	for i, d := range e.Diagnostics {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(d.String())
	}
	return b.String()
}

// Diagnostic is one compile error or warning.
type Diagnostic struct {
	Severity Severity
	Code     string // stable identifier, such as "case-missing-option"
	Message  string
	Hint     string // a suggested fix, or ""
	Pos      Pos
	Includes []Pos // the #include chain that led to Pos, outermost first
}

func (d Diagnostic) String() string {
	var b strings.Builder
	b.WriteString(d.Pos.String())
	b.WriteString(": ")
	if d.Severity == Warning {
		b.WriteString("warning: ")
	}
	b.WriteString(d.Message)
	for i := len(d.Includes) - 1; i >= 0; i-- {
		b.WriteString("\n\tincluded at " + d.Includes[i].String())
	}
	if d.Hint != "" {
		b.WriteString("\n\t" + d.Hint)
	}
	return b.String()
}

// Severity is Error or Warning.
type Severity int

const (
	Error Severity = iota + 1
	Warning
)

func (s Severity) String() string {
	switch s {
	case Error:
		return "error"
	case Warning:
		return "warning"
	}
	return "unknown"
}

func toPos(p syntax.Pos) Pos {
	if p.File == nil {
		return Pos{}
	}
	return api.Pos{File: p.File.Name, Line: p.Line, Column: p.Col}
}

func sortDiagnostics(errs []*syntax.Error) []Diagnostic {
	out := make([]Diagnostic, len(errs))
	for i, e := range errs {
		d := Diagnostic{Severity: Error, Code: e.Code, Message: e.Msg, Hint: e.Hint, Pos: toPos(e.Pos)}
		if e.Warn {
			d.Severity = Warning
		}
		for _, p := range e.Pos.Includes() {
			d.Includes = append(d.Includes, toPos(p))
		}
		out[i] = d
	}
	// Source order: by the outermost position in the main program, then by
	// the positions inside the include chain.
	key := func(d Diagnostic) []Pos { return append(slices.Clone(d.Includes), d.Pos) }
	sort.SliceStable(out, func(i, j int) bool {
		a, b := key(out[i]), key(out[j])
		for k := 0; k < len(a) && k < len(b); k++ {
			if a[k] != b[k] {
				return lessPos(a[k], b[k])
			}
		}
		return len(a) < len(b)
	})
	return out
}

func lessPos(a, b Pos) bool {
	if a.File != b.File {
		return a.File < b.File
	}
	if a.Line != b.Line {
		return a.Line < b.Line
	}
	return a.Column < b.Column
}

func compileError(errs []*syntax.Error) *CompileError {
	return &CompileError{Diagnostics: sortDiagnostics(errs)}
}

// ---------- Sources ----------

// Texts returns an fs.FS whose files are the given strings, keyed by path,
// for programs held in memory.
func Texts(files map[string]string) fs.FS {
	m := memFS{}
	now := time.Now()
	for name, s := range files {
		m[path.Clean(name)] = &memFile{name: path.Base(name), data: []byte(s), mod: now}
	}
	return m
}

type memFS map[string]*memFile

func (m memFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	f, ok := m[name]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &openFile{memFile: f, r: bytes.NewReader(f.data)}, nil
}

func (m memFS) ReadFile(name string) ([]byte, error) {
	f, ok := m[name]
	if !ok || !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	return slices.Clone(f.data), nil
}

type memFile struct {
	name string
	data []byte
	mod  time.Time
}

func (f *memFile) Name() string               { return f.name }
func (f *memFile) Size() int64                { return int64(len(f.data)) }
func (f *memFile) Mode() fs.FileMode          { return 0o444 }
func (f *memFile) ModTime() time.Time         { return f.mod }
func (f *memFile) IsDir() bool                { return false }
func (f *memFile) Sys() any                   { return nil }
func (f *memFile) Info() (fs.FileInfo, error) { return f, nil }

type openFile struct {
	*memFile
	r *bytes.Reader
}

func (f *openFile) Stat() (fs.FileInfo, error) { return f.memFile, nil }
func (f *openFile) Read(b []byte) (int, error) { return f.r.Read(b) }
func (f *openFile) Close() error               { return nil }

// snapshot reads each file of a source file system once and keeps its
// content and what it looked like, so a compilation sees one consistent
// state of the sources and a watcher can tell when they change.
type snapshot struct {
	base  fs.FS
	mu    sync.Mutex
	files map[string]*snapFile
}

type snapFile struct {
	data  []byte
	stamp stamp
	err   error
}

// stamp is what a watcher compares cheaply: size and modification time.
type stamp struct {
	size int64
	mod  time.Time
	ok   bool
}

func newSnapshot(base fs.FS) *snapshot {
	return &snapshot{base: base, files: map[string]*snapFile{}}
}

func (s *snapshot) ReadFile(name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.files[name]; ok {
		return slices.Clone(f.data), f.err
	}
	f := &snapFile{stamp: stampOf(s.base, name)}
	f.data, f.err = fs.ReadFile(s.base, name)
	s.files[name] = f
	return slices.Clone(f.data), f.err
}

func (s *snapshot) Open(name string) (fs.File, error) {
	b, err := s.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return &openFile{memFile: &memFile{name: path.Base(name), data: b}, r: bytes.NewReader(b)}, nil
}

// stamps returns the stamp of every file read, missing files included.
func (s *snapshot) stamps() map[string]stamp {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]stamp, len(s.files))
	for n, f := range s.files {
		out[n] = f.stamp
	}
	return out
}

func (s stamp) same(t stamp) bool {
	return s.ok == t.ok && s.size == t.size && s.mod.Equal(t.mod)
}

func stampOf(fsys fs.FS, name string) stamp {
	fi, err := fs.Stat(fsys, name)
	if err != nil {
		return stamp{}
	}
	return stamp{size: fi.Size(), mod: fi.ModTime(), ok: true}
}
