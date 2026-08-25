package parser

import (
	"go/ast"
	goparser "go/parser"
	"go/token"
	"strconv"
	"strings"
)

// goExtractor uses the real Go parser, so Go spans are exact rather than
// inferred. When a file does not compile — mid-edit, generated, or using a
// newer syntax than this binary knows — it degrades to the lexical extractor
// instead of dropping the file, because a half-indexed file still answers
// better than a missing one.
type goExtractor struct {
	fallback Extractor
}

func registerGo() {
	Register(Language{
		Name:    "go",
		Exts:    []string{".go"},
		Comment: cLikeComment,
		Extractor: &goExtractor{
			fallback: &regexExtractor{
				opts: scanOpts{
					lineComment: "//", blockOpen: "/*", blockClose: "*/",
					quotes: cLikeQuotes, rawQuote: '`',
				},
				braceBody: true,
				types: mustAll(
					`(?m)^[ \t]*type[ \t]+(?P<name>[A-Za-z_]\w*)[ \t]+(?:struct|interface)\b`,
				),
				funcs: mustAll(
					`(?m)^func[ \t]*(?:\([^)\n]*\)[ \t]*)?(?P<name>[A-Za-z_]\w*)[ \t]*(?:\[[^\]\n]*\])?[ \t]*\(`,
				),
				imports: mustAll(
					`(?m)^[ \t]*(?:import[ \t]+)?(?:[A-Za-z_\.]\w*[ \t]+)?"(?P<target>[\w\./\-]+)"`,
				),
				keywords: keywordSet("go", "defer", "make", "len", "cap", "append", "copy", "delete", "panic", "recover", "func", "chan", "map", "range", "var"),
			},
		},
	})
}

func (g *goExtractor) Parse(relPath string, src []byte) (*Result, error) {
	fset := token.NewFileSet()
	file, err := goparser.ParseFile(fset, relPath, src, goparser.SkipObjectResolution)
	if file == nil {
		if err != nil {
			return g.fallback.Parse(relPath, src)
		}
		return &Result{}, nil
	}

	lineOf := func(p token.Pos) int { return fset.Position(p).Line }
	offsetOf := func(p token.Pos) int { return fset.Position(p).Offset }

	result := &Result{}
	for _, spec := range file.Imports {
		path, unquoteErr := strconv.Unquote(spec.Path.Value)
		if unquoteErr != nil {
			continue
		}
		imp := Import{Raw: spec.Path.Value, Target: path, Line: lineOf(spec.Pos())}
		if spec.Name != nil {
			imp.Alias = spec.Name.Name
		}
		result.Imports = append(result.Imports, imp)
	}

	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			result.Symbols = append(result.Symbols, goFuncSymbol(d, src, lineOf, offsetOf))
			result.Calls = append(result.Calls, goCalls(d, symbolName(d), lineOf)...)
			result.TypeRefs = append(result.TypeRefs, goTypeRefs(d, symbolName(d), lineOf)...)
		case *ast.GenDecl:
			symbols := goTypeSymbols(d, src, lineOf, offsetOf)
			result.Symbols = append(result.Symbols, symbols...)
			result.TypeRefs = append(result.TypeRefs, goDeclTypeRefs(d, lineOf)...)
		}
	}
	result.Calls = dedupeCalls(result.Calls)
	result.TypeRefs = dedupeTypeRefs(result.TypeRefs)
	return result, nil
}

// goTypeRefs collects the types a function mentions in a position that is not a
// call: its parameters and results, the types of its local declarations, and
// the types of any composite literal it builds.
func goTypeRefs(d *ast.FuncDecl, from string, lineOf func(token.Pos) int) []TypeRef {
	var out []TypeRef
	record := func(expr ast.Expr) {
		for _, name := range typeIdents(expr) {
			out = append(out, TypeRef{Name: name, Line: lineOf(expr.Pos()), From: from})
		}
	}

	if d.Recv != nil {
		for _, field := range d.Recv.List {
			record(field.Type)
		}
	}
	ast.Inspect(d, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.Field:
			record(node.Type)
		case *ast.ValueSpec:
			if node.Type != nil {
				record(node.Type)
			}
		case *ast.CompositeLit:
			if node.Type != nil {
				record(node.Type)
			}
		case *ast.TypeAssertExpr:
			if node.Type != nil {
				record(node.Type)
			}
		}
		return true
	})
	return out
}

// goDeclTypeRefs collects the types a type or variable declaration mentions:
// struct field types, interface method signatures, embedded types and aliases.
func goDeclTypeRefs(d *ast.GenDecl, lineOf func(token.Pos) int) []TypeRef {
	var out []TypeRef
	for _, spec := range d.Specs {
		switch s := spec.(type) {
		case *ast.TypeSpec:
			ast.Inspect(s.Type, func(n ast.Node) bool {
				field, ok := n.(*ast.Field)
				if !ok {
					return true
				}
				for _, name := range typeIdents(field.Type) {
					out = append(out, TypeRef{Name: name, Line: lineOf(field.Pos()), From: s.Name.Name})
				}
				return true
			})
		case *ast.ValueSpec:
			if s.Type == nil {
				continue
			}
			for _, name := range typeIdents(s.Type) {
				out = append(out, TypeRef{Name: name, Line: lineOf(s.Pos())})
			}
		}
	}
	return out
}

// typeIdents flattens a type expression down to the names it is built from, so
// map[string][]*Wallet reports Wallet.
func typeIdents(expr ast.Expr) []string {
	switch t := expr.(type) {
	case *ast.Ident:
		return []string{t.Name}
	case *ast.StarExpr:
		return typeIdents(t.X)
	case *ast.ArrayType:
		return typeIdents(t.Elt)
	case *ast.Ellipsis:
		return typeIdents(t.Elt)
	case *ast.ChanType:
		return typeIdents(t.Value)
	case *ast.ParenExpr:
		return typeIdents(t.X)
	case *ast.MapType:
		return append(typeIdents(t.Key), typeIdents(t.Value)...)
	case *ast.IndexExpr:
		return append(typeIdents(t.X), typeIdents(t.Index)...)
	case *ast.SelectorExpr:
		// Package-qualified: the selector names the type, the receiver names
		// the package, which is already an import edge.
		return []string{t.Sel.Name}
	case *ast.IndexListExpr:
		out := typeIdents(t.X)
		for _, index := range t.Indices {
			out = append(out, typeIdents(index)...)
		}
		return out
	default:
		return nil
	}
}

func dedupeTypeRefs(in []TypeRef) []TypeRef {
	seen := make(map[string]bool, len(in))
	out := make([]TypeRef, 0, len(in))
	for _, ref := range in {
		key := ref.From + "\x00" + ref.Name
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, ref)
	}
	return out
}

func symbolName(d *ast.FuncDecl) string {
	return d.Name.Name
}

func goFuncSymbol(d *ast.FuncDecl, src []byte, lineOf func(token.Pos) int, offsetOf func(token.Pos) int) Symbol {
	sym := Symbol{
		Name:      d.Name.Name,
		Kind:      KindFunction,
		StartLine: lineOf(d.Pos()),
		EndLine:   lineOf(d.End()),
	}
	if d.Recv != nil && len(d.Recv.List) > 0 {
		sym.Kind = KindMethod
		sym.Parent = receiverTypeName(d.Recv.List[0].Type)
	}
	if d.Body != nil {
		sym.Signature = collapse(src, offsetOf(d.Pos()), offsetOf(d.Body.Lbrace))
		sym.BodyStart = lineOf(d.Body.Lbrace) + 1
		sym.EndLine = lineOf(d.Body.Rbrace)
		if sym.BodyStart > sym.EndLine {
			sym.BodyStart = 0
		}
		return sym
	}
	sym.Signature = collapse(src, offsetOf(d.Pos()), offsetOf(d.End()))
	return sym
}

func goTypeSymbols(d *ast.GenDecl, src []byte, lineOf func(token.Pos) int, offsetOf func(token.Pos) int) []Symbol {
	if d.Tok != token.TYPE {
		return nil
	}
	var out []Symbol
	for _, spec := range d.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok {
			continue
		}
		sym := Symbol{
			Name:      ts.Name.Name,
			Kind:      KindClass,
			StartLine: lineOf(ts.Pos()),
			EndLine:   lineOf(ts.End()),
			Signature: collapse(src, offsetOf(ts.Pos()), offsetOf(ts.Type.Pos())),
		}
		if brace := typeBodyBrace(ts.Type); brace.IsValid() {
			sym.BodyStart = lineOf(brace) + 1
			if sym.BodyStart > sym.EndLine {
				sym.BodyStart = 0
			}
		}
		if sym.Signature == "" {
			sym.Signature = "type " + sym.Name
		}
		out = append(out, sym)
	}
	return out
}

func typeBodyBrace(expr ast.Expr) token.Pos {
	switch t := expr.(type) {
	case *ast.StructType:
		return t.Fields.Opening
	case *ast.InterfaceType:
		return t.Methods.Opening
	default:
		return token.NoPos
	}
}

func receiverTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return receiverTypeName(t.X)
	case *ast.IndexExpr:
		return receiverTypeName(t.X)
	case *ast.IndexListExpr:
		return receiverTypeName(t.X)
	case *ast.Ident:
		return t.Name
	default:
		return ""
	}
}

func goCalls(d *ast.FuncDecl, from string, lineOf func(token.Pos) int) []Call {
	var out []Call
	ast.Inspect(d, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fn := call.Fun.(type) {
		case *ast.Ident:
			out = append(out, Call{Name: fn.Name, Line: lineOf(fn.Pos()), From: from})
		case *ast.SelectorExpr:
			qualifier := ""
			if ident, isIdent := fn.X.(*ast.Ident); isIdent {
				qualifier = ident.Name
			}
			out = append(out, Call{Name: fn.Sel.Name, Line: lineOf(fn.Sel.Pos()), From: from, Qualifier: qualifier})
		}
		return true
	})
	return out
}

func dedupeCalls(in []Call) []Call {
	seen := make(map[string]bool, len(in))
	out := make([]Call, 0, len(in))
	for _, c := range in {
		key := c.From + "\x00" + c.Qualifier + "\x00" + c.Name
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
	}
	return out
}

func collapse(src []byte, from, to int) string {
	if from < 0 || to > len(src) || from >= to {
		return ""
	}
	sig := strings.Join(strings.Fields(string(src[from:to])), " ")
	if len(sig) > maxSignature {
		return sig[:maxSignature] + "…"
	}
	return sig
}
