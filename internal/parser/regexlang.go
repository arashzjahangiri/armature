package parser

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// declSearchLines bounds how far past a declaration the body opener may sit.
// A parameter list can wrap; a function body cannot start fifteen lines later
// without something already having gone wrong.
const declSearchLines = 15

// maxSignature keeps a pathological generic constraint from becoming the
// whole packet.
const maxSignature = 240

// regexExtractor is the fallback engine for languages without a native Go
// parser. It is deliberately lexical: patterns propose declarations, and the
// code mask plus real brace matching decide whether they are real and where
// they end. That keeps spans honest even though the recogniser is not a
// grammar.
type regexExtractor struct {
	opts      scanOpts
	funcs     []*regexp.Regexp
	types     []*regexp.Regexp
	imports   []*regexp.Regexp
	braceBody bool
	keywords  map[string]bool
}

var callPattern = regexp.MustCompile(`(?:(?P<qual>[A-Za-z_$][\w$]*)[ \t]*(?:\.|->|::)[ \t]*)?(?P<callee>[A-Za-z_$][\w$]*)[ \t]*\(`)

// universalKeywords are never call targets in any language we index.
var universalKeywords = []string{
	"if", "for", "while", "switch", "catch", "return", "foreach", "using",
	"lock", "do", "else", "elif", "function", "def", "class", "struct",
	"interface", "enum", "match", "when", "with", "yield", "await", "throw",
	"typeof", "sizeof", "print", "assert", "not", "and", "or", "in", "is",
	"case", "default", "try", "finally", "fixed", "unsafe", "select",
}

func keywordSet(extra ...string) map[string]bool {
	set := make(map[string]bool, len(universalKeywords)+len(extra))
	for _, k := range universalKeywords {
		set[k] = true
	}
	for _, k := range extra {
		set[k] = true
	}
	return set
}

func (e *regexExtractor) Parse(relPath string, src []byte) (*Result, error) {
	mask := newCodeMask(src, e.opts)
	result := &Result{}

	symbols := e.declarations(mask, src)
	assignParents(symbols)
	result.Symbols = symbols
	result.Imports = e.extractImports(mask, src)
	result.Calls = extractCalls(mask, src, symbols, e.keywords)
	result.TypeRefs = extractTypeRefs(mask, src, symbols, e.keywords)
	return result, nil
}

func (e *regexExtractor) declarations(mask *codeMask, src []byte) []Symbol {
	var out []Symbol
	collect := func(patterns []*regexp.Regexp, kind Kind) {
		for _, re := range patterns {
			nameGroup := re.SubexpIndex("name")
			if nameGroup < 0 {
				continue
			}
			for _, m := range re.FindAllSubmatchIndex(src, -1) {
				if !mask.isCode(m[0]) {
					continue
				}
				nameStart, nameEnd := m[2*nameGroup], m[2*nameGroup+1]
				if nameStart < 0 {
					continue
				}
				name := string(src[nameStart:nameEnd])
				if e.keywords[name] {
					continue
				}
				if sym, ok := e.buildSymbol(mask, src, m[0], m[1], name, kind); ok {
					out = append(out, sym)
				}
			}
		}
	}
	collect(e.types, KindClass)
	collect(e.funcs, KindFunction)
	return dedupeSymbols(out)
}

func (e *regexExtractor) buildSymbol(mask *codeMask, src []byte, declStart, matchEnd int, name string, kind Kind) (Symbol, bool) {
	sym := Symbol{Name: name, Kind: kind, StartLine: mask.lineAt(declStart)}

	// A pattern that ended on "(" hands us the parameter list to skip, so the
	// body search never trips over a default argument value.
	searchFrom := matchEnd
	if matchEnd > 0 && src[matchEnd-1] == '(' {
		close := mask.matchParen(matchEnd - 1)
		if close < 0 {
			return sym, false
		}
		searchFrom = close + 1
	}

	limit := mask.offsetOfLine(sym.StartLine + declSearchLines)
	if e.braceBody {
		return e.braceSpan(mask, sym, declStart, searchFrom, limit)
	}
	return e.indentSpan(mask, src, sym, declStart, searchFrom, limit)
}

func (e *regexExtractor) braceSpan(mask *codeMask, sym Symbol, declStart, searchFrom, limit int) (Symbol, bool) {
	open := mask.findCodeByte(searchFrom, limit, "{;=")
	if open < 0 {
		return sym, false
	}

	// "=>" introduces either an expression body, which ends at the semicolon,
	// or a block, which does not.
	if mask.src[open] == '=' {
		brace := mask.findCodeByte(open, limit, "{")
		semi := mask.findCodeByte(open, limit, ";")
		switch {
		case brace >= 0 && (semi < 0 || brace < semi):
			open = brace
		case semi >= 0:
			sym.EndLine = mask.lineAt(semi)
			sym.Signature = signature(mask, declStart, semi)
			return sym, true
		default:
			return sym, false
		}
	}

	if mask.src[open] == ';' {
		sym.EndLine = mask.lineAt(open)
		sym.Signature = signature(mask, declStart, open)
		return sym, true
	}

	close := mask.matchBrace(open)
	if close < 0 {
		return sym, false
	}
	sym.Signature = signature(mask, declStart, open)
	sym.BodyStart = mask.lineAt(open) + 1
	sym.EndLine = mask.lineAt(close)
	if sym.BodyStart > sym.EndLine {
		// A one-line body has no foldable interior.
		sym.BodyStart = 0
	}
	return sym, true
}

// indentSpan resolves an off-side-rule body: it runs until the first following
// non-blank line indented no deeper than the declaration.
func (e *regexExtractor) indentSpan(mask *codeMask, src []byte, sym Symbol, declStart, searchFrom, limit int) (Symbol, bool) {
	colon := mask.findCodeByte(searchFrom-1, limit, ":")
	if colon < 0 {
		return sym, false
	}
	sym.Signature = signature(mask, declStart, colon+1)

	headerLine := mask.lineAt(colon)
	declIndent := indentOf(mask.lineText(sym.StartLine))

	// "def f(): return 1" is complete on its own line.
	if strings.TrimSpace(string(src[colon+1:mask.lineEnd(colon)])) != "" {
		sym.EndLine = headerLine
		return sym, true
	}

	sym.EndLine = headerLine
	for line := headerLine + 1; line <= mask.totalLines(); line++ {
		text := mask.lineText(line)
		if strings.TrimSpace(text) == "" {
			continue
		}
		if indentOf(text) <= declIndent {
			break
		}
		sym.EndLine = line
	}
	if sym.EndLine > headerLine {
		sym.BodyStart = headerLine + 1
	}
	return sym, true
}

func (e *regexExtractor) extractImports(mask *codeMask, src []byte) []Import {
	var out []Import
	seen := map[string]bool{}
	for _, re := range e.imports {
		group := re.SubexpIndex("target")
		if group < 0 {
			continue
		}
		for _, m := range re.FindAllSubmatchIndex(src, -1) {
			if !mask.isCode(m[0]) {
				continue
			}
			start, end := m[2*group], m[2*group+1]
			if start < 0 {
				continue
			}
			target := string(src[start:end])
			if target == "" || seen[target] {
				continue
			}
			seen[target] = true
			out = append(out, Import{
				Raw:    mask.text(m[0], m[1]),
				Target: target,
				Line:   mask.lineAt(m[0]),
			})
		}
	}
	return out
}

// extractCalls attributes every invocation to the innermost symbol whose body
// contains it. Repeat calls to the same target from the same symbol collapse
// to one edge candidate — the graph is about connectivity, not frequency.
func extractCalls(mask *codeMask, src []byte, symbols []Symbol, keywords map[string]bool) []Call {
	calleeGroup := callPattern.SubexpIndex("callee")
	qualGroup := callPattern.SubexpIndex("qual")

	var out []Call
	seen := map[string]bool{}
	declSites := declarationSites(symbols)

	for _, m := range callPattern.FindAllSubmatchIndex(src, -1) {
		if !mask.isCode(m[0]) || precededByIdentifier(src, m[0]) {
			continue
		}
		name := string(src[m[2*calleeGroup]:m[2*calleeGroup+1]])
		if keywords[name] {
			continue
		}
		line := mask.lineAt(m[0])
		if declSites[declKey(name, line)] {
			continue
		}

		qualifier := ""
		if qs := m[2*qualGroup]; qs >= 0 {
			qualifier = string(src[qs:m[2*qualGroup+1]])
		}
		from := enclosingSymbol(symbols, line)
		key := from + "\x00" + qualifier + "\x00" + name
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Call{Name: name, Line: line, From: from, Qualifier: qualifier})
	}
	return out
}

// typeRefPattern proposes type names by the one convention every language here
// shares: a type is written with a leading capital. The graph decides whether a
// proposal is real, and only ever attaches one to a class it has actually
// indexed, so a constant or an enum member costs nothing but a lookup.
var typeRefPattern = regexp.MustCompile(`[A-Z][A-Za-z0-9_]*`)

// extractTypeRefs records the uses of a named type that are not invocations.
// An identifier followed by "(" is a call and is already recorded as one; an
// identifier reached through a dot is a member access, which names a field far
// more often than a type. What survives is the position a type actually
// occupies: a declaration, a parameter, a base type, a generic argument.
func extractTypeRefs(mask *codeMask, src []byte, symbols []Symbol, keywords map[string]bool) []TypeRef {
	var out []TypeRef
	seen := map[string]bool{}
	declSites := declarationSites(symbols)

	for _, m := range typeRefPattern.FindAllIndex(src, -1) {
		start, end := m[0], m[1]
		if !mask.isCode(start) || precededByIdentifier(src, start) {
			continue
		}
		name := string(src[start:end])
		if len(name) < 2 || keywords[name] || followedByCallParen(src, end) {
			continue
		}
		line := mask.lineAt(start)
		if declSites[declKey(name, line)] {
			continue
		}

		from := enclosingSymbol(symbols, line)
		key := from + "\x00" + name
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, TypeRef{Name: name, Line: line, From: from})
	}
	return out
}

// followedByCallParen reports whether the next non-space byte opens an argument
// list, which is what separates an invocation from a mention.
func followedByCallParen(src []byte, at int) bool {
	for i := at; i < len(src); i++ {
		switch src[i] {
		case ' ', '\t':
			continue
		case '(':
			return true
		default:
			return false
		}
	}
	return false
}

func declKey(name string, line int) string {
	return name + "\x00" + strconv.Itoa(line)
}

func declarationSites(symbols []Symbol) map[string]bool {
	sites := make(map[string]bool, len(symbols))
	for _, s := range symbols {
		sites[declKey(s.Name, s.StartLine)] = true
	}
	return sites
}

func precededByIdentifier(src []byte, at int) bool {
	if at == 0 {
		return false
	}
	b := src[at-1]
	return b == '_' || b == '$' || b == '.' ||
		(b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// enclosingSymbol finds the innermost symbol whose span covers a line.
func enclosingSymbol(symbols []Symbol, line int) string {
	best := ""
	bestSpan := 1 << 30
	for _, s := range symbols {
		if s.Kind == KindClass || line < s.StartLine || line > s.EndLine {
			continue
		}
		if span := s.EndLine - s.StartLine; span < bestSpan {
			best, bestSpan = s.Name, span
		}
	}
	return best
}

// assignParents nests symbols by containment, promoting contained functions to
// methods.
func assignParents(symbols []Symbol) {
	classes := make([]Symbol, 0, len(symbols))
	for _, s := range symbols {
		if s.Kind == KindClass {
			classes = append(classes, s)
		}
	}
	for i := range symbols {
		sym := &symbols[i]
		bestSpan := 1 << 30
		for _, c := range classes {
			if c.Name == sym.Name && c.StartLine == sym.StartLine {
				continue
			}
			if sym.StartLine < c.StartLine || sym.EndLine > c.EndLine {
				continue
			}
			if span := c.EndLine - c.StartLine; span < bestSpan {
				bestSpan = span
				sym.Parent = c.Name
			}
		}
		if sym.Parent != "" && sym.Kind == KindFunction {
			sym.Kind = KindMethod
		}
	}
}

// dedupeSymbols keeps the widest span when several patterns claim the same
// declaration.
func dedupeSymbols(in []Symbol) []Symbol {
	best := map[string]Symbol{}
	for _, s := range in {
		if s.EndLine < s.StartLine {
			continue
		}
		key := s.Name + "\x00" + strconv.Itoa(s.StartLine)
		if prev, ok := best[key]; ok && prev.EndLine >= s.EndLine {
			continue
		}
		best[key] = s
	}

	out := make([]Symbol, 0, len(best))
	for _, s := range best {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartLine != out[j].StartLine {
			return out[i].StartLine < out[j].StartLine
		}
		return out[i].EndLine > out[j].EndLine
	})
	return out
}

func signature(mask *codeMask, from, to int) string {
	sig := strings.TrimRight(mask.text(from, to), " {:")
	if len(sig) > maxSignature {
		sig = sig[:maxSignature] + "…"
	}
	return sig
}

func indentOf(line string) int {
	width := 0
	for _, ch := range line {
		switch ch {
		case ' ':
			width++
		case '\t':
			width += 4
		default:
			return width
		}
	}
	return width
}
