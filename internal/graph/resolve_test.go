package graph

import (
	"testing"

	"github.com/arashzjahangiri/armature/internal/core"
	"github.com/arashzjahangiri/armature/internal/parser"
)

func ingest(g *Graph, path string, result *parser.Result) {
	g.Ingest(FileIngest{
		Path:     path,
		Language: "go",
		Hash:     "hash",
		Tokens:   100,
		Lines:    50,
		Result:   result,
	})
}

func declares(name string) *parser.Result {
	return &parser.Result{
		Symbols: []parser.Symbol{{Name: name, Kind: parser.KindFunction, StartLine: 1, BodyStart: 2, EndLine: 10}},
	}
}

func calls(from, name string, imports ...string) *parser.Result {
	result := &parser.Result{
		Symbols: []parser.Symbol{{Name: from, Kind: parser.KindFunction, StartLine: 1, BodyStart: 2, EndLine: 10}},
		Calls:   []parser.Call{{Name: name, Line: 3, From: from}},
	}
	for _, target := range imports {
		result.Imports = append(result.Imports, parser.Import{Target: target, Line: 1})
	}
	return result
}

func edgeBetween(t *testing.T, g *Graph, source, target core.NodeID, edgeType core.EdgeType) (*core.Edge, bool) {
	t.Helper()
	g.mu.RLock()
	defer g.mu.RUnlock()
	edge, ok := g.edges[core.MakeEdgeID(source, target, edgeType)]
	return edge, ok
}

// TestImportedScopeBeatsNamesakes is the core of the resolver: two files
// declare Handle, and only the imported one may receive the call edge.
func TestImportedScopeBeatsNamesakes(t *testing.T) {
	g := New("test")
	ingest(g, "a/handler.go", declares("Handle"))
	ingest(g, "b/handler.go", declares("Handle"))
	ingest(g, "caller.go", calls("Run", "Handle", "a/handler"))
	g.FinalizeLinks()

	wanted := core.SymbolNodeID("a/handler.go", "Handle")
	edge, ok := edgeBetween(t, g, core.SymbolNodeID("caller.go", "Run"), wanted, core.EdgeCalls)
	if !ok {
		t.Fatal("no call edge to the imported Handle")
	}
	if edge.Confidence != core.ConfidenceProven {
		t.Errorf("confidence = %s, want proven", edge.Confidence)
	}

	unwanted := core.SymbolNodeID("b/handler.go", "Handle")
	if _, exists := edgeBetween(t, g, core.SymbolNodeID("caller.go", "Run"), unwanted, core.EdgeCalls); exists {
		t.Error("the call was also attached to the namesake in an unimported file")
	}
}

// TestAmbiguousCallIsRecordedNotGuessed is the honesty guarantee: with no way
// to choose, the reference must surface as unresolved rather than fan out.
func TestAmbiguousCallIsRecordedNotGuessed(t *testing.T) {
	g := New("test")
	ingest(g, "a/handler.go", declares("Handle"))
	ingest(g, "b/handler.go", declares("Handle"))
	ingest(g, "lonely.go", calls("Run", "Handle"))
	g.FinalizeLinks()

	unresolved := g.Unresolved()
	if len(unresolved) != 1 {
		t.Fatalf("unresolved = %d, want 1: %+v", len(unresolved), unresolved)
	}
	if unresolved[0].Name != "Handle" || unresolved[0].FromFile != "lonely.go" {
		t.Errorf("unresolved = %+v, want Handle from lonely.go", unresolved[0])
	}

	source := core.SymbolNodeID("lonely.go", "Run")
	for _, target := range []string{"a/handler.go", "b/handler.go"} {
		if _, exists := edgeBetween(t, g, source, core.SymbolNodeID(target, "Handle"), core.EdgeCalls); exists {
			t.Errorf("an ambiguous call was attached to %s anyway", target)
		}
	}
}

func TestSameFileWinsOverEverything(t *testing.T) {
	g := New("test")
	ingest(g, "other.go", declares("Handle"))

	local := &parser.Result{
		Symbols: []parser.Symbol{
			{Name: "Run", Kind: parser.KindFunction, StartLine: 1, BodyStart: 2, EndLine: 10},
			{Name: "Handle", Kind: parser.KindFunction, StartLine: 12, BodyStart: 13, EndLine: 20},
		},
		Calls:   []parser.Call{{Name: "Handle", Line: 3, From: "Run"}},
		Imports: []parser.Import{{Target: "other", Line: 1}},
	}
	ingest(g, "local.go", local)
	g.FinalizeLinks()

	if _, ok := edgeBetween(t, g, core.SymbolNodeID("local.go", "Run"), core.SymbolNodeID("local.go", "Handle"), core.EdgeCalls); !ok {
		t.Error("a call resolved past the definition in its own file")
	}
}

func TestExternalCallsAreSilent(t *testing.T) {
	g := New("test")
	ingest(g, "main.go", calls("Run", "Println"))
	g.FinalizeLinks()

	if len(g.Unresolved()) != 0 {
		t.Errorf("a standard-library call was reported as a failure: %+v", g.Unresolved())
	}
}

// TestPackageImportReachesEveryFile covers Go, Java and C#, where an import
// names a directory rather than a file.
func TestPackageImportReachesEveryFile(t *testing.T) {
	g := New("test")
	ingest(g, "internal/store/read.go", declares("Read"))
	ingest(g, "internal/store/write.go", declares("Write"))
	ingest(g, "main.go", calls("Run", "Write", "example.com/app/internal/store"))
	g.FinalizeLinks()

	for _, target := range []string{"internal/store/read.go", "internal/store/write.go"} {
		if _, ok := edgeBetween(t, g, core.FileNodeID("main.go"), core.FileNodeID(target), core.EdgeImports); !ok {
			t.Errorf("no import edge to %s", target)
		}
	}
	if _, ok := edgeBetween(t, g, core.SymbolNodeID("main.go", "Run"), core.SymbolNodeID("internal/store/write.go", "Write"), core.EdgeCalls); !ok {
		t.Error("the call into the imported package did not resolve")
	}
}

func TestEdgesAreUniqueByConstruction(t *testing.T) {
	g := New("test")
	ingest(g, "target.go", declares("Handle"))

	repeated := calls("Run", "Handle", "target")
	repeated.Calls = append(repeated.Calls, parser.Call{Name: "Handle", Line: 7, From: "Run"})
	ingest(g, "caller.go", repeated)
	g.FinalizeLinks()

	stats := g.Stats()
	if stats.EdgesByType["calls"] != 2 {
		t.Errorf("calls edges = %d, want 2 (one symbol-level, one file-level)", stats.EdgesByType["calls"])
	}
}

func TestSymbolNamesakesInOneFileGetDistinctNodes(t *testing.T) {
	g := New("test")
	overloaded := &parser.Result{Symbols: []parser.Symbol{
		{Name: "Send", Kind: parser.KindMethod, StartLine: 1, BodyStart: 2, EndLine: 5},
		{Name: "Send", Kind: parser.KindMethod, StartLine: 7, BodyStart: 8, EndLine: 12},
	}}
	ingest(g, "client.cs", overloaded)

	if got := len(g.SymbolsIn("client.cs")); got != 2 {
		t.Errorf("symbols = %d, want 2 overloads kept apart", got)
	}
}

// C# and Java projects habitually name a folder for the namespace it holds, so
// the import side arrives as slashes and the directory side still carries dots.
// Without matching the two forms a namespace import resolves to nothing, and on
// a real C# service that silently cost 99% of the import edges.
func TestNamespaceImportMatchesDottedDirectory(t *testing.T) {
	g := New("test")
	ingest(g, "Msp.Wallet.Interaction/ComplexTypes/Balance.cs", declares("Balance"))
	ingest(g, "Msp.Wallet.Domain/Service.cs", calls("Run", "Balance", "Msp.Wallet.Interaction.ComplexTypes"))
	g.FinalizeLinks()

	from := core.FileNodeID("Msp.Wallet.Domain/Service.cs")
	to := core.FileNodeID("Msp.Wallet.Interaction/ComplexTypes/Balance.cs")
	edge, ok := edgeBetween(t, g, from, to, core.EdgeImports)
	if !ok {
		t.Fatal("no import edge from the dotted namespace to the directory that holds it")
	}
	if edge.Confidence != core.ConfidenceProven {
		t.Errorf("confidence = %s, want proven", edge.Confidence)
	}
}

// The literal directory name must keep working: a language whose import path is
// already a path must not be made worse by the module-form key.
func TestPlainDirectoryImportStillResolves(t *testing.T) {
	g := New("test")
	ingest(g, "internal/store/store.go", declares("Load"))
	ingest(g, "main.go", calls("Run", "Load", "internal/store"))
	g.FinalizeLinks()

	from := core.FileNodeID("main.go")
	to := core.FileNodeID("internal/store/store.go")
	if _, ok := edgeBetween(t, g, from, to, core.EdgeImports); !ok {
		t.Fatal("a plain directory import stopped resolving")
	}
}
