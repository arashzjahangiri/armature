// Package parser turns source text into symbols, imports and calls. Adding a
// language means registering a Language, never editing an engine switch.
package parser

import (
	"path/filepath"
	"strings"
	"sync"
)

// Kind is what a symbol declaration is.
type Kind string

const (
	KindFunction Kind = "function"
	KindMethod   Kind = "method"
	KindClass    Kind = "class"
)

// Symbol is one declaration with real spans. StartLine is the first line of
// the declaration, BodyStart the first line of the body, EndLine the last.
// All 1-based and inclusive; BodyStart is zero for bodiless declarations.
type Symbol struct {
	Name      string
	Kind      Kind
	Signature string
	StartLine int
	BodyStart int
	EndLine   int
	Parent    string
}

// Import is one dependency edge candidate, still in the source's own
// vocabulary. Target is the raw module path; resolution to a workspace file
// happens later, in the graph.
type Import struct {
	Raw    string
	Target string
	Line   int
	Alias  string
}

// Call is one invocation site attributed to its enclosing symbol.
type Call struct {
	Name      string
	Line      int
	From      string
	Qualifier string
}

// TypeRef is one use of a named type that is not an invocation: a field or
// property type, a parameter type, a base type, a generic argument. In a
// language built on dependency injection most coupling between classes is this
// and never a call, so a mesh that records only calls cannot answer what a
// change to a type would break.
type TypeRef struct {
	Name string
	Line int
	From string
}

// Result is everything one file contributed.
type Result struct {
	Symbols  []Symbol
	Imports  []Import
	Calls    []Call
	TypeRefs []TypeRef
}

// Extractor pulls a Result out of source text. Implementations must be safe
// for concurrent use: the indexer parses files in parallel.
type Extractor interface {
	Parse(relPath string, src []byte) (*Result, error)
}

// Comment describes how a language delimits comments, which is also how the
// skeletonizer writes fold markers that stay syntactically valid.
type Comment struct {
	Line       string
	BlockOpen  string
	BlockClose string
}

// Wrap renders text as a comment, preferring the block form so a marker can
// sit inline where a body used to be.
func (c Comment) Wrap(text string) string {
	if c.BlockOpen != "" && c.BlockClose != "" {
		return c.BlockOpen + " " + text + " " + c.BlockClose
	}
	if c.Line != "" {
		return c.Line + " " + text
	}
	return "// " + text
}

// Language binds file extensions to an extractor and a comment style.
type Language struct {
	Name      string
	Exts      []string
	Comment   Comment
	Extractor Extractor
}

var (
	registryMu sync.RWMutex
	byExt      = map[string]Language{}
	byName     = map[string]Language{}
)

// Register adds a language to the registry. Later registrations win, so a
// build tag can swap a regex extractor for a real grammar.
func Register(l Language) {
	registryMu.Lock()
	defer registryMu.Unlock()
	byName[l.Name] = l
	for _, ext := range l.Exts {
		byExt[strings.ToLower(ext)] = l
	}
}

// ForPath returns the language that owns a file extension.
func ForPath(path string) (Language, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	l, ok := byExt[strings.ToLower(filepath.Ext(path))]
	return l, ok
}

// ForName returns a language by its registered name.
func ForName(name string) (Language, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	l, ok := byName[name]
	return l, ok
}

// LanguageOf names the language of a path, or "" when unsupported.
func LanguageOf(path string) string {
	if l, ok := ForPath(path); ok {
		return l.Name
	}
	return ""
}

// CommentFor returns the comment style for a language, falling back to C-style
// so an unknown language still produces a marker that reads as a comment.
func CommentFor(name string) Comment {
	if l, ok := ForName(name); ok {
		return l.Comment
	}
	return Comment{Line: "//", BlockOpen: "/*", BlockClose: "*/"}
}

// Names lists every registered language.
func Names() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]string, 0, len(byName))
	for n := range byName {
		out = append(out, n)
	}
	return out
}
