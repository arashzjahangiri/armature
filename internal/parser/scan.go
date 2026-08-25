package parser

import (
	"sort"
	"strings"
)

// scanOpts describes the lexical shape of a language: enough to tell code
// bytes from string and comment bytes, and no more. Every regex extractor
// filters its matches through this, so an identifier inside a doc comment
// never becomes a call edge.
type scanOpts struct {
	lineComment    string
	altLineComment string
	blockOpen      string
	blockClose     string
	nestedBlock    bool
	quotes         string
	rawQuote       byte
	verbatimAt     bool
	tripleQuotes   bool
}

// codeMask marks which bytes of a source file are real code.
type codeMask struct {
	src        []byte
	code       []bool
	lineStarts []int
}

func hasAt(src []byte, i int, s string) bool {
	if s == "" || i+len(s) > len(src) {
		return false
	}
	return string(src[i:i+len(s)]) == s
}

func (o scanOpts) lineCommentAt(src []byte, i int) bool {
	return hasAt(src, i, o.lineComment) || (o.altLineComment != "" && hasAt(src, i, o.altLineComment))
}

func newCodeMask(src []byte, o scanOpts) *codeMask {
	m := &codeMask{src: src, code: make([]bool, len(src)), lineStarts: []int{0}}
	for i, b := range src {
		if b == '\n' {
			m.lineStarts = append(m.lineStarts, i+1)
		}
	}

	n := len(src)
	for i := 0; i < n; {
		switch {
		case o.blockOpen != "" && hasAt(src, i, o.blockOpen):
			i = m.skipBlockComment(i, o)

		case o.lineCommentAt(src, i):
			for i < n && src[i] != '\n' {
				i++
			}

		case o.tripleQuotes && (hasAt(src, i, `"""`) || hasAt(src, i, "'''")):
			i = m.skipTripleQuote(i)

		case o.verbatimAt && src[i] == '@' && i+1 < n && src[i+1] == '"':
			i = m.skipVerbatimString(i + 1)

		case strings.IndexByte(o.quotes, src[i]) >= 0:
			i = m.skipString(i, o.rawQuote != 0 && src[i] == o.rawQuote)

		default:
			m.code[i] = true
			i++
		}
	}
	return m
}

func (m *codeMask) skipBlockComment(i int, o scanOpts) int {
	n := len(m.src)
	depth := 1
	j := i + len(o.blockOpen)
	for j < n && depth > 0 {
		if o.nestedBlock && hasAt(m.src, j, o.blockOpen) {
			depth++
			j += len(o.blockOpen)
			continue
		}
		if hasAt(m.src, j, o.blockClose) {
			depth--
			j += len(o.blockClose)
			continue
		}
		j++
	}
	return j
}

func (m *codeMask) skipTripleQuote(i int) int {
	n := len(m.src)
	delim := string(m.src[i : i+3])
	j := i + 3
	for j < n {
		if m.src[j] == '\\' {
			j += 2
			continue
		}
		if hasAt(m.src, j, delim) {
			return j + 3
		}
		j++
	}
	return n
}

func (m *codeMask) skipVerbatimString(i int) int {
	n := len(m.src)
	j := i + 1
	for j < n {
		if m.src[j] != '"' {
			j++
			continue
		}
		if j+1 < n && m.src[j+1] == '"' {
			j += 2
			continue
		}
		return j + 1
	}
	return n
}

func (m *codeMask) skipString(i int, raw bool) int {
	n := len(m.src)
	quote := m.src[i]
	j := i + 1
	for j < n {
		if !raw && m.src[j] == '\\' {
			j += 2
			continue
		}
		if m.src[j] == quote {
			return j + 1
		}
		// An unterminated quote is far more likely to be an apostrophe in prose
		// than a real string, so stop at the newline instead of swallowing the
		// rest of the file.
		if !raw && m.src[j] == '\n' {
			return j
		}
		j++
	}
	return n
}

func (m *codeMask) isCode(i int) bool {
	return i >= 0 && i < len(m.code) && m.code[i]
}

// lineAt returns the 1-based line number containing a byte offset.
func (m *codeMask) lineAt(off int) int {
	if off < 0 {
		return 1
	}
	i := sort.SearchInts(m.lineStarts, off+1)
	if i < 1 {
		return 1
	}
	return i
}

// findCodeByte returns the offset of the next code byte in targets, searching
// forward from `from` and stopping at `limit`. It returns -1 when none is
// found.
func (m *codeMask) findCodeByte(from, limit int, targets string) int {
	if limit > len(m.src) {
		limit = len(m.src)
	}
	for i := from; i < limit; i++ {
		if m.code[i] && strings.IndexByte(targets, m.src[i]) >= 0 {
			return i
		}
	}
	return -1
}

// matchBrace returns the offset of the brace closing the one at `open`, or -1
// when the file is unbalanced.
func (m *codeMask) matchBrace(open int) int {
	depth := 0
	for i := open; i < len(m.src); i++ {
		if !m.code[i] {
			continue
		}
		switch m.src[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// matchParen returns the offset of the paren closing the one at `open`, or -1
// when the file is unbalanced.
func (m *codeMask) matchParen(open int) int {
	depth := 0
	for i := open; i < len(m.src); i++ {
		if !m.code[i] {
			continue
		}
		switch m.src[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// offsetOfLine returns the byte offset where a 1-based line starts, clamped to
// the end of the file.
func (m *codeMask) offsetOfLine(line int) int {
	if line < 1 {
		return 0
	}
	if line > len(m.lineStarts) {
		return len(m.src)
	}
	return m.lineStarts[line-1]
}

// lineText returns one 1-based line without its terminator.
func (m *codeMask) lineText(line int) string {
	if line < 1 || line > len(m.lineStarts) {
		return ""
	}
	start := m.lineStarts[line-1]
	return strings.TrimRight(string(m.src[start:m.lineEnd(start)]), "\r")
}

// lineEnd is the offset just past the end of the line containing off.
func (m *codeMask) lineEnd(off int) int {
	for i := off; i < len(m.src); i++ {
		if m.src[i] == '\n' {
			return i
		}
	}
	return len(m.src)
}

func (m *codeMask) totalLines() int {
	return len(m.lineStarts)
}

// text is the source between two offsets with runs of whitespace collapsed,
// which is how a signature is rendered.
func (m *codeMask) text(from, to int) string {
	if from < 0 || to > len(m.src) || from >= to {
		return ""
	}
	return strings.Join(strings.Fields(string(m.src[from:to])), " ")
}
