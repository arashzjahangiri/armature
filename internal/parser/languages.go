package parser

import "regexp"

// Language definitions. Each one is data, not a branch in an engine: the
// registry is what the indexer consults, so adding a language never touches
// the graph, the packet builder, or the MCP layer.

var (
	cLikeComment = Comment{Line: "//", BlockOpen: "/*", BlockClose: "*/"}
	hashComment  = Comment{Line: "#"}
	cLikeQuotes  = "\"'`"
	simpleQuotes = "\"'"
)

func mustAll(patterns ...string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		out = append(out, regexp.MustCompile(p))
	}
	return out
}

func init() {
	registerCSharp()
	registerTypeScript()
	registerPython()
	registerJava()
	registerPHP()
	registerGo()
}

func registerCSharp() {
	Register(Language{
		Name:    "csharp",
		Exts:    []string{".cs"},
		Comment: cLikeComment,
		Extractor: &regexExtractor{
			opts: scanOpts{
				lineComment: "//", blockOpen: "/*", blockClose: "*/",
				quotes: simpleQuotes, verbatimAt: true,
			},
			braceBody: true,
			types: mustAll(
				`(?m)^[ \t]*(?:(?:public|private|protected|internal|static|abstract|sealed|partial|readonly|file)[ \t]+)*(?:class|interface|struct|record|enum)[ \t]+(?P<name>[A-Za-z_]\w*)`,
			),
			funcs: mustAll(
				// Modifier-led member with an explicit return type.
				`(?m)^[ \t]*(?:(?:public|private|protected|internal|static|virtual|override|abstract|sealed|async|extern|unsafe|new|partial)[ \t]+)+[\w<>,\.\[\]\?]+[ \t]+(?P<name>[A-Za-z_]\w*)[ \t]*(?:<[^>()\n]*>)?[ \t]*\(`,
				// Constructor: modifier straight onto a PascalCase name.
				`(?m)^[ \t]*(?:(?:public|private|protected|internal|static)[ \t]+)+(?P<name>[A-Z]\w*)[ \t]*\(`,
			),
			imports: mustAll(
				`(?m)^[ \t]*using[ \t]+(?:static[ \t]+)?(?P<target>[A-Za-z_][\w\.]*)[ \t]*;`,
			),
			keywords: keywordSet("get", "set", "var", "nameof", "value", "this", "base", "add", "remove"),
		},
	})
}

func registerTypeScript() {
	Register(Language{
		Name:    "typescript",
		Exts:    []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts"},
		Comment: cLikeComment,
		Extractor: &regexExtractor{
			opts: scanOpts{
				lineComment: "//", blockOpen: "/*", blockClose: "*/",
				quotes: cLikeQuotes,
			},
			braceBody: true,
			types: mustAll(
				`(?m)^[ \t]*(?:export[ \t]+)?(?:default[ \t]+)?(?:abstract[ \t]+)?(?:class|interface|enum)[ \t]+(?P<name>[A-Za-z_$][\w$]*)`,
			),
			funcs: mustAll(
				`(?m)^[ \t]*(?:export[ \t]+)?(?:default[ \t]+)?(?:async[ \t]+)?function[ \t*]+(?P<name>[A-Za-z_$][\w$]*)[ \t]*(?:<[^>\n]*>)?[ \t]*\(`,
				// Arrow function bound to a declaration.
				`(?m)^[ \t]*(?:export[ \t]+)?(?:const|let|var)[ \t]+(?P<name>[A-Za-z_$][\w$]*)[ \t]*(?::[^=\n]+)?=[ \t]*(?:async[ \t]+)?(?:<[^>\n]*>[ \t]*)?\(`,
				// Class member: indented, no declaration keyword in front.
				`(?m)^[ \t]{2,}(?:(?:public|private|protected|static|async|readonly|override|abstract)[ \t]+)*(?P<name>[A-Za-z_$][\w$]*)[ \t]*(?:<[^>\n]*>)?[ \t]*\(`,
			),
			imports: mustAll(
				`(?m)^[ \t]*import\b[^;'"\n]*['"](?P<target>[^'"\n]+)['"]`,
				`(?m)^[ \t]*export\b[^;'"\n]*\bfrom[ \t]*['"](?P<target>[^'"\n]+)['"]`,
				`\brequire\([ \t]*['"](?P<target>[^'"\n]+)['"]`,
			),
			keywords: keywordSet("constructor", "super", "this", "get", "set", "of", "as", "from", "let", "const", "var", "type"),
		},
	})
}

func registerPython() {
	Register(Language{
		Name:    "python",
		Exts:    []string{".py", ".pyi"},
		Comment: hashComment,
		Extractor: &regexExtractor{
			opts: scanOpts{
				lineComment: "#", quotes: simpleQuotes, tripleQuotes: true,
			},
			braceBody: false,
			types: mustAll(
				`(?m)^[ \t]*class[ \t]+(?P<name>[A-Za-z_]\w*)[ \t]*\(`,
				`(?m)^[ \t]*class[ \t]+(?P<name>[A-Za-z_]\w*)[ \t]*:`,
			),
			funcs: mustAll(
				`(?m)^[ \t]*(?:async[ \t]+)?def[ \t]+(?P<name>[A-Za-z_]\w*)[ \t]*\(`,
			),
			imports: mustAll(
				`(?m)^[ \t]*from[ \t]+(?P<target>[\w\.]+)[ \t]+import\b`,
				`(?m)^[ \t]*import[ \t]+(?P<target>[\w\.]+)`,
			),
			keywords: keywordSet("self", "cls", "lambda", "raise", "del", "global", "nonlocal", "pass", "str", "int", "len", "range"),
		},
	})
}

func registerJava() {
	Register(Language{
		Name:    "java",
		Exts:    []string{".java", ".kt"},
		Comment: cLikeComment,
		Extractor: &regexExtractor{
			opts: scanOpts{
				lineComment: "//", blockOpen: "/*", blockClose: "*/",
				quotes: simpleQuotes,
			},
			braceBody: true,
			types: mustAll(
				`(?m)^[ \t]*(?:(?:public|private|protected|static|final|abstract|sealed|open|data)[ \t]+)*(?:class|interface|enum|record|object)[ \t]+(?P<name>[A-Za-z_]\w*)`,
			),
			funcs: mustAll(
				`(?m)^[ \t]*(?:@\w+[ \t]*)*(?:(?:public|private|protected|static|final|abstract|synchronized|native|default|suspend|override|open)[ \t]+)+(?:<[^>\n]*>[ \t]*)?[\w<>,\.\[\]\?]+[ \t]+(?P<name>[A-Za-z_]\w*)[ \t]*\(`,
				`(?m)^[ \t]*(?:(?:private|protected|public|internal|open|override|suspend)[ \t]+)*fun[ \t]+(?P<name>[A-Za-z_]\w*)[ \t]*\(`,
			),
			imports: mustAll(
				`(?m)^[ \t]*import[ \t]+(?:static[ \t]+)?(?P<target>[\w\.\*]+)[ \t]*;?`,
			),
			keywords: keywordSet("this", "super", "instanceof", "synchronized", "val", "var"),
		},
	})
}

func registerPHP() {
	Register(Language{
		Name:    "php",
		Exts:    []string{".php"},
		Comment: cLikeComment,
		Extractor: &regexExtractor{
			opts: scanOpts{
				lineComment: "//", altLineComment: "#",
				blockOpen: "/*", blockClose: "*/", quotes: simpleQuotes,
			},
			braceBody: true,
			types: mustAll(
				`(?m)^[ \t]*(?:(?:final|abstract|readonly)[ \t]+)*(?:class|interface|trait|enum)[ \t]+(?P<name>[A-Za-z_]\w*)`,
			),
			funcs: mustAll(
				`(?m)^[ \t]*(?:(?:public|private|protected|static|final|abstract)[ \t]+)*function[ \t]+&?(?P<name>[A-Za-z_]\w*)[ \t]*\(`,
			),
			imports: mustAll(
				`(?m)^[ \t]*use[ \t]+(?P<target>[A-Za-z_\\][\w\\]*)`,
				`(?m)^[ \t]*(?:require|include)(?:_once)?[ \t]*\(?[ \t]*['"](?P<target>[^'"\n]+)['"]`,
			),
			keywords: keywordSet("echo", "isset", "unset", "empty", "array", "list", "die", "exit", "endif", "elseif", "fn"),
		},
	})
}
