// Package graph is the mesh: nodes for files and symbols, typed edges between
// them, and the resolver that refuses to invent a relationship it cannot
// justify.
package graph

import (
	"fmt"
	"strings"
	"sync"

	"github.com/arashzjahangiri/armature/internal/core"
	"github.com/arashzjahangiri/armature/internal/parser"
)

// FileIngest is one parsed file, ready to become nodes and pending edges.
type FileIngest struct {
	Path     string
	Language string
	IsTest   bool
	Hash     string
	Tokens   int
	Lines    int
	Result   *parser.Result
}

type pendingImport struct {
	fromFile string
	target   string
	line     int
}

type pendingCall struct {
	fromFile   string
	fromSymbol string
	name       string
	qualifier  string
	line       int
}

type pendingTypeRef struct {
	fromFile   string
	fromSymbol string
	name       string
	line       int
}

// Graph holds the whole mesh in memory. Every exported method is safe for
// concurrent use.
type Graph struct {
	mu        sync.RWMutex
	projectID core.ProjectID

	nodes    map[core.NodeID]*core.Node
	edges    map[core.EdgeID]*core.Edge
	outgoing map[core.NodeID][]core.EdgeID
	incoming map[core.NodeID][]core.EdgeID

	byName   map[string][]core.NodeID
	files    map[string]core.NodeID
	children map[core.NodeID][]core.NodeID
	imported map[string]map[string]bool

	pendingImports  []pendingImport
	pendingCalls    []pendingCall
	pendingTypeRefs []pendingTypeRef
	unresolved      []core.UnresolvedRef

	workspaceTokens int
}

// New returns an empty mesh for a project.
func New(projectID core.ProjectID) *Graph {
	return &Graph{
		projectID: projectID,
		nodes:     map[core.NodeID]*core.Node{},
		edges:     map[core.EdgeID]*core.Edge{},
		outgoing:  map[core.NodeID][]core.EdgeID{},
		incoming:  map[core.NodeID][]core.EdgeID{},
		byName:    map[string][]core.NodeID{},
		files:     map[string]core.NodeID{},
		children:  map[core.NodeID][]core.NodeID{},
		imported:  map[string]map[string]bool{},
	}
}

// ProjectID identifies the indexed workspace.
func (g *Graph) ProjectID() core.ProjectID {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.projectID
}

// Ingest adds one file and its symbols, and queues its imports and calls for
// FinalizeLinks. Edges are not resolved here: a call can point at a file that
// has not been walked yet.
func (g *Graph) Ingest(in FileIngest) {
	g.mu.Lock()
	defer g.mu.Unlock()

	path := core.NormalizePath(in.Path)
	fileID := core.FileNodeID(path)
	g.nodes[fileID] = &core.Node{
		ID:        fileID,
		Type:      core.NodeFile,
		Name:      baseName(path),
		Path:      path,
		Language:  in.Language,
		StartLine: 1,
		EndLine:   in.Lines,
		TokenCost: in.Tokens,
		Hash:      in.Hash,
		IsTest:    in.IsTest,
	}
	g.files[path] = fileID
	g.workspaceTokens += in.Tokens

	if in.Result == nil {
		return
	}

	for _, sym := range in.Result.Symbols {
		symID := g.uniqueSymbolID(path, sym.Name)
		g.nodes[symID] = &core.Node{
			ID:        symID,
			Type:      symbolNodeType(sym.Kind),
			Name:      sym.Name,
			Path:      path,
			Language:  in.Language,
			Signature: sym.Signature,
			StartLine: sym.StartLine,
			BodyStart: sym.BodyStart,
			EndLine:   sym.EndLine,
			TokenCost: 0,
			Parent:    fileID,
			Owner:     sym.Parent,
			IsTest:    in.IsTest,
		}
		g.children[fileID] = append(g.children[fileID], symID)
		key := strings.ToLower(sym.Name)
		g.byName[key] = append(g.byName[key], symID)
		g.linkLocked(fileID, symID, core.EdgeContains, core.ConfidenceProven)
	}

	for _, imp := range in.Result.Imports {
		g.pendingImports = append(g.pendingImports, pendingImport{fromFile: path, target: imp.Target, line: imp.Line})
	}
	for _, call := range in.Result.Calls {
		g.pendingCalls = append(g.pendingCalls, pendingCall{
			fromFile:   path,
			fromSymbol: call.From,
			name:       call.Name,
			qualifier:  call.Qualifier,
			line:       call.Line,
		})
	}
	for _, ref := range in.Result.TypeRefs {
		g.pendingTypeRefs = append(g.pendingTypeRefs, pendingTypeRef{
			fromFile:   path,
			fromSymbol: ref.From,
			name:       ref.Name,
			line:       ref.Line,
		})
	}
}

// uniqueSymbolID keeps overloads and repeated names distinct without letting
// the common case grow an ugly suffix.
func (g *Graph) uniqueSymbolID(path, name string) core.NodeID {
	id := core.SymbolNodeID(path, name)
	if _, exists := g.nodes[id]; !exists {
		return id
	}
	for n := 2; ; n++ {
		candidate := core.NodeID(fmt.Sprintf("%s#%d", id, n))
		if _, exists := g.nodes[candidate]; !exists {
			return candidate
		}
	}
}

func symbolNodeType(kind parser.Kind) core.NodeType {
	switch kind {
	case parser.KindClass:
		return core.NodeClass
	case parser.KindMethod:
		return core.NodeMethod
	default:
		return core.NodeFunction
	}
}

// linkLocked creates or strengthens an edge. The caller holds the write lock.
func (g *Graph) linkLocked(source, target core.NodeID, t core.EdgeType, confidence core.Confidence) {
	if source == target {
		return
	}
	id := core.MakeEdgeID(source, target, t)
	if existing, ok := g.edges[id]; ok {
		// Repeated observation is not new information, but a firmer resolution
		// is.
		if confidence == core.ConfidenceProven {
			existing.Confidence = core.ConfidenceProven
		}
		return
	}
	g.edges[id] = &core.Edge{
		ID:         id,
		Source:     source,
		Target:     target,
		Type:       t,
		Confidence: confidence,
		Weight:     t.Attenuation(),
	}
	g.outgoing[source] = append(g.outgoing[source], id)
	g.incoming[target] = append(g.incoming[target], id)
}

// Node returns a node by id.
func (g *Graph) Node(id core.NodeID) (*core.Node, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	n, ok := g.nodes[id]
	return n, ok
}

// FileNode returns the node for a workspace-relative path.
func (g *Graph) FileNode(path string) (*core.Node, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	id, ok := g.files[core.NormalizePath(path)]
	if !ok {
		return nil, false
	}
	n, ok := g.nodes[id]
	return n, ok
}

// SymbolsIn lists the symbols declared in a file, in declaration order.
func (g *Graph) SymbolsIn(path string) []*core.Node {
	g.mu.RLock()
	defer g.mu.RUnlock()
	fileID, ok := g.files[core.NormalizePath(path)]
	if !ok {
		return nil
	}
	return g.nodesByIDLocked(g.children[fileID])
}

func (g *Graph) nodesByIDLocked(ids []core.NodeID) []*core.Node {
	out := make([]*core.Node, 0, len(ids))
	for _, id := range ids {
		if n, ok := g.nodes[id]; ok {
			out = append(out, n)
		}
	}
	return out
}

// Files lists every indexed file node.
func (g *Graph) Files() []*core.Node {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]*core.Node, 0, len(g.files))
	for _, id := range g.files {
		if n, ok := g.nodes[id]; ok {
			out = append(out, n)
		}
	}
	return out
}

// WorkspaceTokens is the token cost of dumping the whole index, which is the
// only honest baseline for a reduction claim.
func (g *Graph) WorkspaceTokens() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.workspaceTokens
}

// Unresolved lists references the resolver declined to guess at.
func (g *Graph) Unresolved() []core.UnresolvedRef {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]core.UnresolvedRef, len(g.unresolved))
	copy(out, g.unresolved)
	return out
}

// Stats summarises the mesh.
type Stats struct {
	Nodes           int            `json:"nodes"`
	Edges           int            `json:"edges"`
	Files           int            `json:"files"`
	Symbols         int            `json:"symbols"`
	NodesByType     map[string]int `json:"nodes_by_type"`
	EdgesByType     map[string]int `json:"edges_by_type"`
	EdgeConfidence  map[string]int `json:"edge_confidence"`
	Languages       map[string]int `json:"languages"`
	Unresolved      int            `json:"unresolved_refs"`
	WorkspaceTokens int            `json:"workspace_tokens"`
}

// Stats reports node and edge counts without exposing the maps themselves.
func (g *Graph) Stats() Stats {
	g.mu.RLock()
	defer g.mu.RUnlock()

	s := Stats{
		Nodes:           len(g.nodes),
		Edges:           len(g.edges),
		Files:           len(g.files),
		NodesByType:     map[string]int{},
		EdgesByType:     map[string]int{},
		EdgeConfidence:  map[string]int{},
		Languages:       map[string]int{},
		Unresolved:      len(g.unresolved),
		WorkspaceTokens: g.workspaceTokens,
	}
	for _, n := range g.nodes {
		s.NodesByType[string(n.Type)]++
		if n.Type != core.NodeFile {
			s.Symbols++
			continue
		}
		s.Languages[n.Language]++
	}
	for _, e := range g.edges {
		s.EdgesByType[string(e.Type)]++
		s.EdgeConfidence[string(e.Confidence)]++
	}
	return s
}

func baseName(path string) string {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}
	return path
}
