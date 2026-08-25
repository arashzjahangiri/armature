package packet

import (
	"strings"
	"testing"

	"github.com/arashzjahangiri/armature/internal/core"
)

const foldSource = `package main

func keep() {
	alpha()
	bravo()
	charlie()
	delta()
	echo()
}

func drop() {
	alpha()
	bravo()
	charlie()
	delta()
	echo()
}

func tiny() {
	alpha()
}
`

func symbolNode(name string, start, bodyStart, end int) *core.Node {
	return &core.Node{
		ID:        core.SymbolNodeID("main.go", name),
		Type:      core.NodeFunction,
		Name:      name,
		Path:      "main.go",
		Language:  "go",
		Signature: "func " + name + "()",
		StartLine: start,
		BodyStart: bodyStart,
		EndLine:   end,
	}
}

func foldFixture(t *testing.T, active map[string]bool) (Skeleton, *FoldRegistry) {
	t.Helper()
	registry := NewFoldRegistry()
	skeleton := Skeletonize(SkeletonRequest{
		Path:     "main.go",
		Language: "go",
		Source:   foldSource,
		Symbols: []*core.Node{
			symbolNode("keep", 3, 4, 9),
			symbolNode("drop", 11, 12, 17),
			symbolNode("tiny", 19, 20, 21),
		},
		Active:    active,
		Threshold: 5,
		Registry:  registry,
	})
	return skeleton, registry
}

func TestSkeletonizeFoldsOnlyUntargetedBodies(t *testing.T) {
	skeleton, _ := foldFixture(t, map[string]bool{"keep": true})

	if got := strings.Join(skeleton.Folded, ","); got != "drop" {
		t.Errorf("folded = %q, want drop only", got)
	}
	if !strings.Contains(skeleton.Text, "func keep() {\n\talpha()") {
		t.Error("the active symbol's body was folded")
	}
	if strings.Contains(skeleton.Text, "func drop() {\n\talpha()") {
		t.Error("the untargeted body was not folded")
	}
	// A body shorter than the threshold is not worth a marker.
	if !strings.Contains(skeleton.Text, "func tiny() {\n\talpha()") {
		t.Error("a body below the fold threshold was folded anyway")
	}
}

func TestSkeletonKeepsClosingBrace(t *testing.T) {
	skeleton, _ := foldFixture(t, nil)

	opens := strings.Count(skeleton.Text, "{")
	closes := strings.Count(skeleton.Text, "}")
	if opens != closes {
		t.Errorf("skeleton is unbalanced: %d open braces, %d close braces\n%s", opens, closes, skeleton.Text)
	}
}

func TestFoldMarkerUsesLanguageCommentSyntax(t *testing.T) {
	skeleton, _ := foldFixture(t, nil)
	if !strings.Contains(skeleton.Text, "/* [armature:fold:") {
		t.Errorf("marker is not a Go comment:\n%s", skeleton.Text)
	}

	python := Skeletonize(SkeletonRequest{
		Path:     "main.py",
		Language: "python",
		Source:   "def drop():\n    a()\n    b()\n    c()\n    d()\n    e()\n",
		Symbols: []*core.Node{{
			ID: "sym:main.py:drop", Type: core.NodeFunction, Name: "drop",
			Path: "main.py", Signature: "def drop()", StartLine: 1, BodyStart: 2, EndLine: 6,
		}},
		Threshold: 5,
		Registry:  NewFoldRegistry(),
	})
	if !strings.Contains(python.Text, "# [armature:fold:") {
		t.Errorf("marker is not a Python comment:\n%s", python.Text)
	}
}

func TestFoldRoundTripsThroughRegistry(t *testing.T) {
	skeleton, registry := foldFixture(t, map[string]bool{"keep": true})

	if len(skeleton.FoldIDs) != 1 {
		t.Fatalf("fold ids = %v, want exactly one", skeleton.FoldIDs)
	}
	fold, ok := registry.Get(skeleton.FoldIDs[0])
	if !ok {
		t.Fatalf("fold %q is not in the registry", skeleton.FoldIDs[0])
	}

	want := "\talpha()\n\tbravo()\n\tcharlie()\n\tdelta()\n\techo()"
	if fold.Body != want {
		t.Errorf("restored body = %q, want %q", fold.Body, want)
	}
	if fold.Symbol != "drop" || fold.Path != "main.go" {
		t.Errorf("fold points at %s/%s, want main.go/drop", fold.Path, fold.Symbol)
	}
}

func TestFoldIDIsStableAcrossRepeatedFolds(t *testing.T) {
	registry := NewFoldRegistry()
	request := SkeletonRequest{
		Path:      "main.go",
		Language:  "go",
		Source:    foldSource,
		Symbols:   []*core.Node{symbolNode("drop", 11, 12, 17)},
		Threshold: 5,
		Registry:  registry,
	}

	first := Skeletonize(request)
	second := Skeletonize(request)
	if first.FoldIDs[0] != second.FoldIDs[0] {
		t.Errorf("fold id changed between packets: %s then %s", first.FoldIDs[0], second.FoldIDs[0])
	}
	if registry.Len() != 1 {
		t.Errorf("registry holds %d folds, want 1", registry.Len())
	}
}

func TestRegistryClearsOnlyOnProjectChange(t *testing.T) {
	registry := NewFoldRegistry()
	registry.UseProject("project-a")
	id := registry.Register(Fold{NodeID: "sym:a.go:x", Path: "a.go", Symbol: "x", Body: "body"})

	registry.UseProject("project-a")
	if _, ok := registry.Get(id); !ok {
		t.Error("re-indexing the same project discarded a live fold id")
	}

	registry.UseProject("project-b")
	if _, ok := registry.Get(id); ok {
		t.Error("switching projects kept a stale fold id")
	}
}

func TestSkeletonizeLeavesClassBodiesOpen(t *testing.T) {
	source := "class Repo {\n  a();\n  b();\n  c();\n  d();\n  e();\n}\n"
	skeleton := Skeletonize(SkeletonRequest{
		Path:     "repo.ts",
		Language: "typescript",
		Source:   source,
		Symbols: []*core.Node{{
			ID: "sym:repo.ts:Repo", Type: core.NodeClass, Name: "Repo",
			Path: "repo.ts", StartLine: 1, BodyStart: 2, EndLine: 7,
		}},
		Threshold: 5,
		Registry:  NewFoldRegistry(),
	})
	if len(skeleton.Folded) != 0 {
		t.Errorf("a class body was folded: %v", skeleton.Folded)
	}
}
