package engine

import (
	"path"
	"sort"
	"strings"
	"time"

	"github.com/arashzjahangiri/armature/internal/core"
	"github.com/arashzjahangiri/armature/internal/graph"
)

// Package is one top-level unit of the workspace.
type Package struct {
	Path      string `json:"path"`
	Files     int    `json:"files"`
	Languages string `json:"languages"`
}

// Architecture is the shape of the workspace at a glance.
type Architecture struct {
	Root        string         `json:"root"`
	ProjectID   core.ProjectID `json:"project_id"`
	Files       int            `json:"files"`
	Languages   map[string]int `json:"languages"`
	Packages    []Package      `json:"packages"`
	EntryPoints []string       `json:"entry_points"`
}

// entryNames are the conventional entry points across the languages indexed.
var entryNames = map[string]bool{
	"main": true, "program": true, "index": true, "app": true,
	"startup": true, "server": true, "__main__": true, "cli": true,
}

// maxPackages keeps the overview an overview.
const maxPackages = 25

// Architecture summarises languages, top-level packages and entry points.
func (e *Engine) Architecture() Architecture {
	mesh := e.graph()
	files := mesh.Files()

	arch := Architecture{
		Root:        e.root,
		ProjectID:   mesh.ProjectID(),
		Files:       len(files),
		Languages:   map[string]int{},
		Packages:    []Package{},
		EntryPoints: []string{},
	}

	counts := map[string]int{}
	packageLanguages := map[string]map[string]bool{}
	for _, file := range files {
		arch.Languages[file.Language]++

		dir := path.Dir(file.Path)
		if dir == "." {
			dir = "(root)"
		}
		counts[dir]++
		if packageLanguages[dir] == nil {
			packageLanguages[dir] = map[string]bool{}
		}
		packageLanguages[dir][file.Language] = true

		if isEntryPoint(file.Path) {
			arch.EntryPoints = append(arch.EntryPoints, file.Path)
		}
	}

	for dir, count := range counts {
		arch.Packages = append(arch.Packages, Package{
			Path:      dir,
			Files:     count,
			Languages: strings.Join(sortedKeys(packageLanguages[dir]), ", "),
		})
	}
	sort.Slice(arch.Packages, func(i, j int) bool {
		if arch.Packages[i].Files != arch.Packages[j].Files {
			return arch.Packages[i].Files > arch.Packages[j].Files
		}
		return arch.Packages[i].Path < arch.Packages[j].Path
	})
	if len(arch.Packages) > maxPackages {
		arch.Packages = arch.Packages[:maxPackages]
	}
	sort.Strings(arch.EntryPoints)
	return arch
}

func isEntryPoint(filePath string) bool {
	base := path.Base(filePath)
	stem := strings.ToLower(strings.TrimSuffix(base, path.Ext(base)))
	if !entryNames[stem] {
		return false
	}
	// An "index.ts" six directories deep is a barrel file, not an entry point.
	return strings.Count(filePath, "/") <= 2
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// StatsReport is the mesh plus the state of the index that produced it.
type StatsReport struct {
	graph.Stats
	Root          string         `json:"root"`
	ProjectID     core.ProjectID `json:"project_id"`
	IndexedAt     string         `json:"indexed_at"`
	Generation    uint64         `json:"generation"`
	ParseFailures int            `json:"parse_failures"`
	OpenFolds     int            `json:"open_folds"`
	Indexed       bool           `json:"indexed"`
}

// Stats reports the mesh and index state together, because a node count means
// nothing without knowing when it was taken.
func (e *Engine) Stats() StatsReport {
	mesh := e.graph()

	e.mu.RLock()
	indexedAt := e.indexedAt
	generation := e.generation
	parseFailures := e.parseFail
	e.mu.RUnlock()

	report := StatsReport{
		Stats:         mesh.Stats(),
		Root:          e.root,
		ProjectID:     mesh.ProjectID(),
		Generation:    generation,
		ParseFailures: parseFailures,
		OpenFolds:     e.registry.Len(),
		Indexed:       !indexedAt.IsZero(),
	}
	if report.Indexed {
		report.IndexedAt = indexedAt.Format(time.RFC3339)
	}
	return report
}
