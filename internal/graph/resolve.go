package graph

import (
	"fmt"
	"path"
	"strings"

	"github.com/arashzjahangiri/armature/internal/core"
)

// maxUnresolved bounds the honesty report so a badly-guessed language cannot
// turn the packet into a list of complaints.
const maxUnresolved = 2000

// indexExtensions are tried when an import names a module rather than a file.
var indexExtensions = []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py", ".go", ".php", ".java", ".kt", ".cs"}

// indexFileNames are the conventional entry points of a directory import.
var indexFileNames = []string{"index", "__init__", "mod", "main"}

// FinalizeLinks resolves the queued references: imports first, because a call
// is far easier to place once the importing file's horizon is known.
//
// The rule throughout is that the narrowest scope containing any candidate
// decides the outcome. If that scope holds exactly one candidate the edge is
// Proven; if it holds several the reference is recorded as unresolved rather
// than attached to every namesake. A name with no candidate anywhere in the
// workspace is external and is passed over in silence.
func (g *Graph) FinalizeLinks() {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.resolveImportsLocked()
	g.resolveCallsLocked()
	g.resolveTypeRefsLocked()

	g.pendingImports = nil
	g.pendingCalls = nil
	g.pendingTypeRefs = nil
}

func (g *Graph) resolveImportsLocked() {
	stems := g.buildStemIndexLocked()
	packages := g.buildPackageIndexLocked()

	for _, imp := range g.pendingImports {
		targets, confidence := g.resolveImportTargetsLocked(imp, stems, packages)
		if len(targets) == 0 {
			continue
		}
		if g.imported[imp.fromFile] == nil {
			g.imported[imp.fromFile] = map[string]bool{}
		}
		for _, target := range targets {
			if target == imp.fromFile {
				continue
			}
			g.imported[imp.fromFile][target] = true
			g.linkLocked(core.FileNodeID(imp.fromFile), core.FileNodeID(target), core.EdgeImports, confidence)
		}
	}
}

// buildPackageIndexLocked groups files by directory. Go, Java, C# and Python
// all import a package rather than a file, so a package import legitimately
// reaches every file in that directory — this is not the ambiguity the unique
// resolve rule guards against.
//
// A directory is indexed under its literal name and, when the two differ, under
// its module form as well. C# and Java projects routinely name a folder for the
// namespace it holds — "Msp.Wallet.Interaction/ComplexTypes" — and the import
// side is already rewritten to slashes, so without the second key a namespace
// import can never match the directory that satisfies it.
func (g *Graph) buildPackageIndexLocked() map[string][]string {
	packages := map[string][]string{}
	add := func(key, filePath string) {
		packages[key] = append(packages[key], filePath)
	}

	for filePath := range g.files {
		dir := path.Dir(filePath)
		if dir == "." {
			continue
		}
		literal := strings.ToLower(dir)
		add(literal, filePath)
		if asModule := moduleToPath(literal); asModule != literal {
			add(asModule, filePath)
		}
	}
	return packages
}

// matchPackage finds the one directory an import path names. The import path
// usually carries a module prefix the workspace path does not have, so a
// suffix match is tried in both directions; anything that matches more than
// one directory is discarded rather than guessed at.
func matchPackage(packages map[string][]string, normalized string) []string {
	if exact := packages[normalized]; len(exact) > 0 {
		return exact
	}
	var matched []string
	found := 0
	for dir, files := range packages {
		if strings.HasSuffix(normalized, "/"+dir) || strings.HasSuffix(dir, "/"+normalized) {
			matched = files
			found++
		}
	}
	if found != 1 {
		return nil
	}
	return matched
}

// buildStemIndexLocked maps every extension-stripped path and bare file stem
// to the files that carry it, which is what module-style imports have to be
// matched against.
func (g *Graph) buildStemIndexLocked() map[string][]string {
	stems := map[string][]string{}
	for filePath := range g.files {
		withoutExt := strings.TrimSuffix(filePath, path.Ext(filePath))
		stems[strings.ToLower(withoutExt)] = append(stems[strings.ToLower(withoutExt)], filePath)

		base := strings.ToLower(path.Base(withoutExt))
		stems["\x00"+base] = append(stems["\x00"+base], filePath)
	}
	return stems
}

func (g *Graph) resolveImportTargetsLocked(imp pendingImport, stems, packages map[string][]string) ([]string, core.Confidence) {
	if strings.HasPrefix(imp.target, ".") || strings.HasPrefix(imp.target, "/") {
		if resolved := g.resolveRelativeImportLocked(imp); resolved != "" {
			return []string{resolved}, core.ConfidenceProven
		}
		return nil, ""
	}

	normalized := strings.ToLower(moduleToPath(imp.target))

	// A file is the more specific answer, so it wins over the directory that
	// contains it.
	if matches := suffixMatches(stems, normalized); len(matches) == 1 {
		return matches, core.ConfidenceProven
	}
	if matches := matchPackage(packages, normalized); len(matches) > 0 {
		return matches, core.ConfidenceProven
	}

	// A namespace import whose trailing segment happens to name a single file
	// in the workspace: plausible, not proven.
	last := normalized
	if i := strings.LastIndex(last, "/"); i >= 0 {
		last = last[i+1:]
	}
	if matches := stems["\x00"+last]; len(matches) == 1 && matches[0] != imp.fromFile {
		return matches, core.ConfidenceLikely
	}
	return nil, ""
}

// suffixMatches finds files whose extension-stripped path is, or ends with,
// the requested module path. An exact hit wins outright.
func suffixMatches(stems map[string][]string, normalized string) []string {
	if exact := stems[normalized]; len(exact) > 0 {
		return exact
	}
	var out []string
	for stem, paths := range stems {
		if strings.HasPrefix(stem, "\x00") {
			continue
		}
		if strings.HasSuffix(stem, "/"+normalized) {
			out = append(out, paths...)
		}
	}
	return out
}

func (g *Graph) resolveRelativeImportLocked(imp pendingImport) string {
	base := path.Join(path.Dir(imp.fromFile), imp.target)
	base = core.NormalizePath(path.Clean(base))

	if _, ok := g.files[base]; ok {
		return base
	}
	for _, ext := range indexExtensions {
		if _, ok := g.files[base+ext]; ok {
			return base + ext
		}
	}
	for _, name := range indexFileNames {
		for _, ext := range indexExtensions {
			candidate := base + "/" + name + ext
			if _, ok := g.files[candidate]; ok {
				return candidate
			}
		}
	}
	return ""
}

// moduleToPath rewrites the separator conventions of namespaced languages into
// workspace path form.
func moduleToPath(target string) string {
	replaced := strings.NewReplacer("\\", "/", ".", "/", "::", "/").Replace(target)
	return strings.Trim(strings.TrimSuffix(replaced, "/*"), "/")
}

func (g *Graph) resolveCallsLocked() {
	for _, call := range g.pendingCalls {
		candidates := g.byName[strings.ToLower(call.name)]
		if len(candidates) == 0 {
			// Not defined anywhere in the workspace: a standard library or
			// third-party call, not a resolution failure.
			continue
		}

		scope, confidence := g.narrowestScopeLocked(call.fromFile, candidates)
		if len(scope) > 1 && call.qualifier != "" {
			scope = g.narrowByQualifierLocked(scope, call.qualifier)
		}

		if len(scope) != 1 {
			g.recordUnresolvedLocked(call.name, call.fromSymbol, call.fromFile, core.EdgeCalls, len(scope))
			continue
		}
		g.linkCallLocked(call, scope[0], confidence)
	}
}

// resolveTypeRefsLocked attaches the non-call uses of a type. It runs under the
// same narrowest-scope rule as calls, and additionally only ever considers a
// class: a reference is a claim about coupling to a type, so matching a method
// of the same name would be a different relationship wearing this one's name.
func (g *Graph) resolveTypeRefsLocked() {
	for _, ref := range g.pendingTypeRefs {
		candidates := g.classesNamedLocked(ref.name)
		if len(candidates) == 0 {
			continue
		}

		scope, confidence := g.narrowestScopeLocked(ref.fromFile, candidates)
		if len(scope) != 1 {
			g.recordUnresolvedLocked(ref.name, ref.fromSymbol, ref.fromFile, core.EdgeReferences, len(scope))
			continue
		}
		g.linkTypeRefLocked(ref, scope[0], confidence)
	}
}

func (g *Graph) classesNamedLocked(name string) []core.NodeID {
	var out []core.NodeID
	for _, id := range g.byName[strings.ToLower(name)] {
		if node, ok := g.nodes[id]; ok && node.Type == core.NodeClass {
			out = append(out, id)
		}
	}
	return out
}

func (g *Graph) linkTypeRefLocked(ref pendingTypeRef, target core.NodeID, confidence core.Confidence) {
	targetNode, ok := g.nodes[target]
	if !ok || targetNode.Path == ref.fromFile {
		// A type used where it is declared is not a dependency between files.
		return
	}

	source := core.FileNodeID(ref.fromFile)
	if ref.fromSymbol != "" {
		if symbolID, found := g.findSymbolLocked(ref.fromFile, ref.fromSymbol); found {
			source = symbolID
		}
	}

	g.linkLocked(source, target, core.EdgeReferences, confidence)
	g.linkLocked(core.FileNodeID(ref.fromFile), core.FileNodeID(targetNode.Path), core.EdgeReferences, confidence)
}

// narrowestScopeLocked returns the candidates from the tightest scope that has
// any, together with the confidence that scope earns.
func (g *Graph) narrowestScopeLocked(fromFile string, candidates []core.NodeID) ([]core.NodeID, core.Confidence) {
	sameDir := path.Dir(fromFile)
	imports := g.imported[fromFile]

	var inFile, inImports, inDir []core.NodeID
	for _, id := range candidates {
		node, ok := g.nodes[id]
		if !ok {
			continue
		}
		switch {
		case node.Path == fromFile:
			inFile = append(inFile, id)
		case imports[node.Path]:
			inImports = append(inImports, id)
		case path.Dir(node.Path) == sameDir:
			inDir = append(inDir, id)
		}
	}

	for _, tier := range [][]core.NodeID{inFile, inImports, inDir} {
		if len(tier) > 0 {
			return tier, core.ConfidenceProven
		}
	}
	// Nothing local: a single global definition is plausible, not proven.
	return candidates, core.ConfidenceLikely
}

// narrowByQualifierLocked uses the receiver text at the call site — a class
// name, a package alias, or a module stem — to pick between namesakes.
func (g *Graph) narrowByQualifierLocked(candidates []core.NodeID, qualifier string) []core.NodeID {
	lower := strings.ToLower(qualifier)
	var out []core.NodeID
	for _, id := range candidates {
		node, ok := g.nodes[id]
		if !ok {
			continue
		}
		stem := strings.ToLower(strings.TrimSuffix(path.Base(node.Path), path.Ext(node.Path)))
		dir := strings.ToLower(path.Base(path.Dir(node.Path)))
		if strings.ToLower(node.Owner) == lower || stem == lower || dir == lower {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return candidates
	}
	return out
}

func (g *Graph) linkCallLocked(call pendingCall, target core.NodeID, confidence core.Confidence) {
	targetNode, ok := g.nodes[target]
	if !ok {
		return
	}

	source := core.FileNodeID(call.fromFile)
	if call.fromSymbol != "" {
		if symbolID, found := g.findSymbolLocked(call.fromFile, call.fromSymbol); found {
			source = symbolID
		}
	}

	g.linkLocked(source, target, core.EdgeCalls, confidence)

	// A file-level mirror of the same relationship keeps packet ranking a
	// single hop rather than a join through every symbol.
	fromFileID := core.FileNodeID(call.fromFile)
	toFileID := core.FileNodeID(targetNode.Path)
	g.linkLocked(fromFileID, toFileID, core.EdgeCalls, confidence)
}

func (g *Graph) findSymbolLocked(filePath, name string) (core.NodeID, bool) {
	fileID := core.FileNodeID(filePath)
	for _, id := range g.children[fileID] {
		if node, ok := g.nodes[id]; ok && node.Name == name {
			return id, true
		}
	}
	return "", false
}

func (g *Graph) recordUnresolvedLocked(name, fromSymbol, fromFile string, kind core.EdgeType, candidates int) {
	if len(g.unresolved) >= maxUnresolved {
		return
	}
	if fromSymbol == "" {
		fromSymbol = "<file>"
	}
	g.unresolved = append(g.unresolved, core.UnresolvedRef{
		Name:     name,
		From:     fromSymbol,
		FromFile: fromFile,
		Kind:     kind,
		Reason:   fmt.Sprintf("ambiguous: %d candidates in the narrowest scope", candidates),
	})
}
