package graph

import (
	"path"
	"sort"
	"strings"

	"github.com/arashzjahangiri/armature/internal/core"
)

// Hit is one ranked search result.
type Hit struct {
	ID        core.NodeID `json:"id"`
	Name      string      `json:"name"`
	Path      string      `json:"path"`
	Kind      string      `json:"kind"`
	Signature string      `json:"signature,omitempty"`
	LineRange [2]int      `json:"line_range"`
	Score     float64     `json:"score"`
}

// Search ranks nodes against a free-text query. Exact names beat prefixes,
// prefixes beat substrings, and production code beats tests at equal strength.
func (g *Graph) Search(query string, limit int) []Hit {
	g.mu.RLock()
	defer g.mu.RUnlock()

	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	if limit <= 0 {
		limit = 20
	}

	hits := make([]Hit, 0, limit*4)
	for _, node := range g.nodes {
		if score := scoreNode(node, needle); score > 0 {
			hits = append(hits, newHit(node, score))
		}
	}
	sortHits(hits)
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func newHit(node *core.Node, score float64) Hit {
	return Hit{
		ID:        node.ID,
		Name:      node.Name,
		Path:      node.Path,
		Kind:      string(node.Type),
		Signature: node.Signature,
		LineRange: [2]int{node.StartLine, node.EndLine},
		Score:     score,
	}
}

func sortHits(hits []Hit) {
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		if len(hits[i].Path) != len(hits[j].Path) {
			return len(hits[i].Path) < len(hits[j].Path)
		}
		return hits[i].ID < hits[j].ID
	})
}

func scoreNode(node *core.Node, needle string) float64 {
	name := strings.ToLower(node.Name)
	nodePath := strings.ToLower(node.Path)

	score := 0.0
	switch {
	case name == needle:
		score = 100
	case strings.HasPrefix(name, needle):
		score = 70
	case strings.Contains(name, needle):
		score = 45
	case strings.Contains(nodePath, needle):
		score = 25
	default:
		return 0
	}

	if node.IsTest {
		score -= 8
	}
	switch node.Type {
	case core.NodeClass:
		score += 4
	case core.NodeFunction, core.NodeMethod:
		score += 2
	}
	return score
}

// Resolve maps one identifier from a prompt onto a node. Confidence is 1.0
// for an unambiguous hit, lower when the engine had to choose, and the caller
// is expected to surface the difference rather than hide it.
func (g *Graph) Resolve(identifier string) (core.NodeID, float64, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	trimmed := strings.TrimSpace(identifier)
	if trimmed == "" {
		return "", 0, false
	}
	if looksLikePath(trimmed) {
		if id, confidence, ok := g.resolvePathLocked(trimmed); ok {
			return id, confidence, true
		}
	}

	if exact := g.byName[strings.ToLower(trimmed)]; len(exact) > 0 {
		best := g.preferredLocked(exact)
		if len(exact) == 1 {
			return best, 1.0, true
		}
		return best, 0.6, true
	}

	if id, confidence, ok := g.resolvePathLocked(trimmed); ok {
		return id, confidence, true
	}
	return "", 0, false
}

func looksLikePath(s string) bool {
	return strings.ContainsAny(s, "/\\") || path.Ext(s) != ""
}

func (g *Graph) resolvePathLocked(candidate string) (core.NodeID, float64, bool) {
	normalized := strings.ToLower(core.NormalizePath(candidate))

	if id, ok := g.files[core.NormalizePath(candidate)]; ok {
		return id, 1.0, true
	}

	var suffix, stem []core.NodeID
	for filePath, id := range g.files {
		lower := strings.ToLower(filePath)
		switch {
		case strings.HasSuffix(lower, "/"+normalized):
			suffix = append(suffix, id)
		case strings.TrimSuffix(path.Base(lower), path.Ext(lower)) == strings.TrimSuffix(normalized, path.Ext(normalized)):
			stem = append(stem, id)
		}
	}
	if len(suffix) > 0 {
		return g.preferredLocked(suffix), confidenceFor(len(suffix), 1.0, 0.6), true
	}
	if len(stem) > 0 {
		return g.preferredLocked(stem), confidenceFor(len(stem), 0.8, 0.5), true
	}
	return "", 0, false
}

func confidenceFor(count int, unique, ambiguous float64) float64 {
	if count == 1 {
		return unique
	}
	return ambiguous
}

// preferredLocked picks the most likely intent among namesakes: production
// code over tests, then the shallowest path.
func (g *Graph) preferredLocked(ids []core.NodeID) core.NodeID {
	best := ids[0]
	bestNode := g.nodes[best]
	for _, id := range ids[1:] {
		node, ok := g.nodes[id]
		if !ok || bestNode == nil {
			continue
		}
		if betterCandidate(node, bestNode) {
			best, bestNode = id, node
		}
	}
	return best
}

func betterCandidate(candidate, current *core.Node) bool {
	if candidate.IsTest != current.IsTest {
		return !candidate.IsTest
	}
	candidateDepth := strings.Count(candidate.Path, "/")
	currentDepth := strings.Count(current.Path, "/")
	if candidateDepth != currentDepth {
		return candidateDepth < currentDepth
	}
	return len(candidate.Path) < len(current.Path)
}

// TraceHop is one step of a call or import chain.
type TraceHop struct {
	ID         core.NodeID `json:"id"`
	Name       string      `json:"name"`
	Path       string      `json:"path"`
	Kind       string      `json:"kind"`
	Depth      int         `json:"depth"`
	Via        string      `json:"via"`
	Confidence string      `json:"confidence"`

	// From and To name the ends of the edge the way the edge itself is
	// oriented, not the order the walk happened to reach them in. An inward
	// trace discovers the caller, so reporting the walk order would state the
	// dependency backwards.
	From string `json:"from"`
	To   string `json:"to"`

	LineRange [2]int `json:"line_range"`
}

// Direction selects which way a trace walks the mesh.
type Direction string

const (
	DirectionOut  Direction = "out"
	DirectionIn   Direction = "in"
	DirectionBoth Direction = "both"
)

// ParseDirection maps client input onto a direction, defaulting outward.
func ParseDirection(s string) Direction {
	switch Direction(strings.ToLower(strings.TrimSpace(s))) {
	case DirectionIn:
		return DirectionIn
	case DirectionBoth:
		return DirectionBoth
	default:
		return DirectionOut
	}
}

// maxTraceNodes stops a trace on a hub node from returning the whole mesh.
const maxTraceNodes = 400

// Trace walks Calls and Imports edges breadth-first from a seed. Outward
// answers "what does this reach"; inward answers "who reaches this", which is
// the blast radius of a change.
func (g *Graph) Trace(seed core.NodeID, direction Direction, depth int) []TraceHop {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if depth <= 0 {
		depth = 2
	}
	if _, ok := g.nodes[seed]; !ok {
		return nil
	}

	visited := map[core.NodeID]bool{seed: true}
	frontier := []core.NodeID{seed}
	var hops []TraceHop

	for level := 1; level <= depth && len(frontier) > 0 && len(hops) < maxTraceNodes; level++ {
		var next []core.NodeID
		for _, current := range frontier {
			for _, edge := range g.traversableEdgesLocked(current, direction) {
				other := edge.Target
				if other == current {
					other = edge.Source
				}
				if visited[other] {
					continue
				}
				node, ok := g.nodes[other]
				if !ok {
					continue
				}
				visited[other] = true
				hops = append(hops, TraceHop{
					ID:         node.ID,
					Name:       node.Name,
					Path:       node.Path,
					Kind:       string(node.Type),
					Depth:      level,
					Via:        string(edge.Type),
					Confidence: string(edge.Confidence),
					From:       g.displayNameLocked(edge.Source),
					To:         g.displayNameLocked(edge.Target),
					LineRange:  [2]int{node.StartLine, node.EndLine},
				})
				next = append(next, other)
				if len(hops) >= maxTraceNodes {
					return hops
				}
			}
		}
		frontier = next
	}
	return hops
}

// dependencyEdge reports whether an edge is one file or symbol depending on
// another, which is what a trace follows. Containment is structure, not
// dependency, so it is excluded.
func dependencyEdge(t core.EdgeType) bool {
	return t == core.EdgeCalls || t == core.EdgeImports || t == core.EdgeReferences
}

func (g *Graph) traversableEdgesLocked(id core.NodeID, direction Direction) []*core.Edge {
	var out []*core.Edge
	appendEdges := func(ids []core.EdgeID) {
		for _, edgeID := range ids {
			edge, ok := g.edges[edgeID]
			if !ok || !dependencyEdge(edge.Type) {
				continue
			}
			out = append(out, edge)
		}
	}
	if direction == DirectionOut || direction == DirectionBoth {
		appendEdges(g.outgoing[id])
	}
	if direction == DirectionIn || direction == DirectionBoth {
		appendEdges(g.incoming[id])
	}
	return out
}

func (g *Graph) displayNameLocked(id core.NodeID) string {
	if node, ok := g.nodes[id]; ok {
		return node.Name
	}
	return string(id)
}

// Neighbor is one typed relationship as seen from a node.
type Neighbor struct {
	Direction  string      `json:"direction"`
	Type       string      `json:"type"`
	ID         core.NodeID `json:"id"`
	Name       string      `json:"name"`
	Path       string      `json:"path"`
	Kind       string      `json:"kind"`
	Confidence string      `json:"confidence"`
}

// Neighbors lists the typed edges on both sides of a node.
func (g *Graph) Neighbors(id core.NodeID) []Neighbor {
	g.mu.RLock()
	defer g.mu.RUnlock()

	var out []Neighbor
	collect := func(edgeIDs []core.EdgeID, direction string, pick func(*core.Edge) core.NodeID) {
		for _, edgeID := range edgeIDs {
			edge, ok := g.edges[edgeID]
			if !ok {
				continue
			}
			node, ok := g.nodes[pick(edge)]
			if !ok {
				continue
			}
			out = append(out, Neighbor{
				Direction:  direction,
				Type:       string(edge.Type),
				ID:         node.ID,
				Name:       node.Name,
				Path:       node.Path,
				Kind:       string(node.Type),
				Confidence: string(edge.Confidence),
			})
		}
	}
	collect(g.outgoing[id], "out", func(e *core.Edge) core.NodeID { return e.Target })
	collect(g.incoming[id], "in", func(e *core.Edge) core.NodeID { return e.Source })
	return out
}

// RelatedFiles reports, for a file node, the files it reaches and the files
// that reach it, with the edge type that connects them. The packet builder
// ranks connectors from this.
type RelatedFiles struct {
	Outbound map[string]core.EdgeType
	Inbound  map[string]core.EdgeType
}

// RelatedFilesOf collects the file-level neighbourhood of a file.
func (g *Graph) RelatedFilesOf(filePath string) RelatedFiles {
	g.mu.RLock()
	defer g.mu.RUnlock()

	related := RelatedFiles{Outbound: map[string]core.EdgeType{}, Inbound: map[string]core.EdgeType{}}
	id := core.FileNodeID(filePath)

	for _, edgeID := range g.outgoing[id] {
		if edge, ok := g.edges[edgeID]; ok {
			g.addFileRelationLocked(related.Outbound, edge.Target, edge.Type)
		}
	}
	for _, edgeID := range g.incoming[id] {
		if edge, ok := g.edges[edgeID]; ok {
			g.addFileRelationLocked(related.Inbound, edge.Source, edge.Type)
		}
	}
	return related
}

func (g *Graph) addFileRelationLocked(into map[string]core.EdgeType, id core.NodeID, edgeType core.EdgeType) {
	if !dependencyEdge(edgeType) {
		return
	}
	node, ok := g.nodes[id]
	if !ok || node.Type != core.NodeFile {
		return
	}
	// Imports carry further than calls, so let the stronger relation stand.
	if existing, seen := into[node.Path]; seen && existing == core.EdgeImports {
		return
	}
	into[node.Path] = edgeType
}

// SeedCallTargets lists the files that a file's outbound calls land in, which
// is what seed_call_coverage is measured against.
func (g *Graph) SeedCallTargets(filePath string) []string {
	g.mu.RLock()
	defer g.mu.RUnlock()

	seen := map[string]bool{}
	var out []string
	for _, edgeID := range g.outgoing[core.FileNodeID(filePath)] {
		edge, ok := g.edges[edgeID]
		if !ok || edge.Type != core.EdgeCalls {
			continue
		}
		node, ok := g.nodes[edge.Target]
		if !ok || node.Type != core.NodeFile || seen[node.Path] {
			continue
		}
		seen[node.Path] = true
		out = append(out, node.Path)
	}
	return out
}
