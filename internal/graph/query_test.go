package graph

import (
	"testing"

	"github.com/arashzjahangiri/armature/internal/core"
)

// An inward trace answers "who reaches this", so it discovers the caller. The
// hop must still describe the edge the way the edge runs - caller calls callee -
// rather than the order the walk visited the two nodes in, or every inward
// result reads as the exact reverse of the truth.
func TestInwardTraceReportsEdgeOrientationNotWalkOrder(t *testing.T) {
	g := New("test")
	ingest(g, "callee.go", declares("Callee"))
	ingest(g, "caller.go", calls("Caller", "Callee", "callee"))
	g.FinalizeLinks()

	callee := core.SymbolNodeID("callee.go", "Callee")
	hops := g.Trace(callee, DirectionIn, 1)

	var found bool
	for _, hop := range hops {
		if hop.Name != "Caller" {
			continue
		}
		found = true
		if hop.From != "Caller" {
			t.Errorf("from = %q, want %q: the caller is the source of a calls edge", hop.From, "Caller")
		}
		if hop.To != "Callee" {
			t.Errorf("to = %q, want %q: the callee is the target of a calls edge", hop.To, "Callee")
		}
	}
	if !found {
		t.Fatal("inward trace from Callee did not discover Caller")
	}
}

// The outward direction must describe the same edge identically: only the node
// the walk discovers changes, never the reported orientation.
func TestOutwardTraceReportsSameOrientationAsInward(t *testing.T) {
	g := New("test")
	ingest(g, "callee.go", declares("Callee"))
	ingest(g, "caller.go", calls("Caller", "Callee", "callee"))
	g.FinalizeLinks()

	hops := g.Trace(core.SymbolNodeID("caller.go", "Caller"), DirectionOut, 1)

	var found bool
	for _, hop := range hops {
		if hop.Name != "Callee" {
			continue
		}
		found = true
		if hop.From != "Caller" || hop.To != "Callee" {
			t.Errorf("outward hop reported %s --> %s, want Caller --> Callee", hop.From, hop.To)
		}
	}
	if !found {
		t.Fatal("outward trace from Caller did not discover Callee")
	}
}
