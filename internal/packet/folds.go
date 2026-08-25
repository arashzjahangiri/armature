// Package packet composes the evidence packet: it decides which files ship,
// folds the bodies nobody asked for, and keeps every fold reversible.
package packet

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/arashzjahangiri/armature/internal/core"
)

// Fold is one body that was replaced by a marker, kept verbatim so it can be
// handed back.
type Fold struct {
	ID        string      `json:"fold_id"`
	NodeID    core.NodeID `json:"node_id,omitempty"`
	Path      string      `json:"path"`
	Symbol    string      `json:"symbol"`
	Signature string      `json:"signature,omitempty"`
	StartLine int         `json:"start_line"`
	EndLine   int         `json:"end_line"`
	Body      string      `json:"body"`
}

// LineCount is how many source lines the fold stands in for.
func (f Fold) LineCount() int {
	if f.EndLine < f.StartLine {
		return 0
	}
	return f.EndLine - f.StartLine + 1
}

// FoldRegistry holds every fold issued for the current project. It lives for
// the whole session rather than a single request, because an agent expands a
// fold turns after it received the packet that produced it. Only a change of
// project clears it.
type FoldRegistry struct {
	mu        sync.RWMutex
	projectID core.ProjectID
	byID      map[string]Fold
	byNode    map[core.NodeID]string
	counters  map[string]int
}

// NewFoldRegistry returns an empty registry.
func NewFoldRegistry() *FoldRegistry {
	return &FoldRegistry{
		byID:     map[string]Fold{},
		byNode:   map[core.NodeID]string{},
		counters: map[string]int{},
	}
}

// UseProject clears the registry only when the project actually changed, so
// re-indexing the same workspace does not invalidate fold ids the agent is
// still holding.
func (r *FoldRegistry) UseProject(id core.ProjectID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.projectID == id {
		return
	}
	r.projectID = id
	r.byID = map[string]Fold{}
	r.byNode = map[core.NodeID]string{}
	r.counters = map[string]int{}
}

var unsafeIDChars = regexp.MustCompile(`[^a-zA-Z0-9]+`)

// Register stores a fold and returns its id. Re-folding the same node reuses
// the id, so a fold id stays valid across repeated get_context calls.
func (r *FoldRegistry) Register(fold Fold) string {
	r.mu.Lock()
	defer r.mu.Unlock()

	if fold.NodeID != "" {
		if existing, ok := r.byNode[fold.NodeID]; ok {
			fold.ID = existing
			r.byID[existing] = fold
			return existing
		}
	}

	slug := strings.ToLower(unsafeIDChars.ReplaceAllString(fold.Symbol, "_"))
	slug = strings.Trim(slug, "_")
	if slug == "" {
		slug = "body"
	}
	r.counters[slug]++
	id := fmt.Sprintf("fold_%s_%d", slug, r.counters[slug])

	fold.ID = id
	r.byID[id] = fold
	if fold.NodeID != "" {
		r.byNode[fold.NodeID] = id
	}
	return id
}

// Get returns a fold by id.
func (r *FoldRegistry) Get(id string) (Fold, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	fold, ok := r.byID[id]
	return fold, ok
}

// GetByNode returns the fold issued for a node, if any.
func (r *FoldRegistry) GetByNode(id core.NodeID) (Fold, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	foldID, ok := r.byNode[id]
	if !ok {
		return Fold{}, false
	}
	fold, ok := r.byID[foldID]
	return fold, ok
}

// Len is how many folds are outstanding.
func (r *FoldRegistry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.byID)
}
