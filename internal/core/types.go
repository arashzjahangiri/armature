// Package core holds the shared vocabulary of the mesh: identifiers, node and
// edge kinds, and the view types that leave the process. Nothing in here knows
// how a file is parsed or how a packet is built.
package core

import (
	"fmt"
	"strings"
)

// ProjectID identifies one indexed workspace. Changing it invalidates the
// fold registry.
type ProjectID string

// NodeID is a stable, content-independent handle for a node.
type NodeID string

// EdgeID is derived from its endpoints and kind, which makes edges unique by
// construction: ingesting the same relationship twice cannot double-count it.
type EdgeID string

// NodeType classifies what a node represents in the source tree.
type NodeType string

const (
	NodeFile     NodeType = "file"
	NodeClass    NodeType = "class"
	NodeFunction NodeType = "function"
	NodeMethod   NodeType = "method"
	NodeSymbol   NodeType = "symbol"
)

// EdgeType classifies a relationship between two nodes.
type EdgeType string

const (
	EdgeImports    EdgeType = "imports"
	EdgeCalls      EdgeType = "calls"
	EdgeContains   EdgeType = "contains"
	EdgeReferences EdgeType = "references"
	EdgeUsedBy     EdgeType = "used_by"
	EdgeTestedBy   EdgeType = "tested_by"
)

// Attenuation is how much activation survives one hop across this edge kind.
// Imports keep almost everything; a test link barely propagates.
func (t EdgeType) Attenuation() float64 {
	switch t {
	case EdgeImports:
		return 1.0
	case EdgeCalls:
		return 0.85
	case EdgeContains:
		return 0.80
	case EdgeReferences:
		return 0.75
	case EdgeUsedBy:
		return 0.65
	case EdgeTestedBy:
		return 0.50
	default:
		return 0.40
	}
}

// Confidence records how firmly a relationship was resolved. An edge is only
// Proven when exactly one candidate existed in the narrowest scope that had
// any candidate at all; everything weaker stays visible rather than being
// dropped or exploded across every namesake.
type Confidence string

const (
	ConfidenceProven     Confidence = "proven"
	ConfidenceLikely     Confidence = "likely"
	ConfidenceUnresolved Confidence = "unresolved"
)

// Node is one file or one symbol in the mesh.
type Node struct {
	ID        NodeID   `json:"id"`
	Type      NodeType `json:"type"`
	Name      string   `json:"name"`
	Path      string   `json:"path"`
	Language  string   `json:"language,omitempty"`
	Signature string   `json:"signature,omitempty"`

	// StartLine is the first line of the declaration, BodyStart the first line
	// of its body, EndLine the last line of the body. All 1-based inclusive.
	// Zero means "not applicable" (file nodes).
	StartLine int `json:"start_line,omitempty"`
	BodyStart int `json:"body_start,omitempty"`
	EndLine   int `json:"end_line,omitempty"`

	TokenCost int    `json:"token_cost"`
	Hash      string `json:"hash,omitempty"`
	Parent    NodeID `json:"parent,omitempty"`
	IsTest    bool   `json:"is_test,omitempty"`

	// Owner is the declaring class or receiver type, which is what a call
	// qualifier is most often naming.
	Owner string `json:"owner,omitempty"`
}

// Lines is the inclusive line count spanned by the node.
func (n *Node) Lines() int {
	if n.EndLine < n.StartLine {
		return 0
	}
	return n.EndLine - n.StartLine + 1
}

// BodyLines is how many lines would disappear if the body were folded.
func (n *Node) BodyLines() int {
	if n.BodyStart <= 0 || n.EndLine < n.BodyStart {
		return 0
	}
	return n.EndLine - n.BodyStart + 1
}

// Edge is one typed, weighted relationship.
type Edge struct {
	ID         EdgeID     `json:"id"`
	Source     NodeID     `json:"source"`
	Target     NodeID     `json:"target"`
	Type       EdgeType   `json:"type"`
	Confidence Confidence `json:"confidence"`
	Weight     float64    `json:"weight"`
}

// UnresolvedRef is a reference the resolver refused to guess at. Keeping these
// is the point: a silent drop hides a gap, an invented edge fabricates one.
type UnresolvedRef struct {
	Name     string   `json:"name"`
	From     string   `json:"from"`
	FromFile string   `json:"from_file"`
	Kind     EdgeType `json:"kind"`
	Reason   string   `json:"reason"`
}

// NormalizePath renders a path the one way the mesh stores it: forward
// slashes, no leading "./".
func NormalizePath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	return strings.TrimPrefix(p, "./")
}

// FileNodeID is the handle for a file node.
func FileNodeID(path string) NodeID {
	return NodeID("file:" + NormalizePath(path))
}

// SymbolNodeID is the handle for a symbol declared in a file.
func SymbolNodeID(path, symbol string) NodeID {
	return NodeID(fmt.Sprintf("sym:%s:%s", NormalizePath(path), symbol))
}

// MakeEdgeID derives the deduplicating identity of an edge.
func MakeEdgeID(source, target NodeID, t EdgeType) EdgeID {
	return EdgeID(fmt.Sprintf("%s->%s::%s", source, target, t))
}
