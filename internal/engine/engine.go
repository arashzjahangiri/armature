// Package engine owns the lifecycle: it indexes a workspace into a mesh and
// answers the questions the MCP and CLI layers forward to it. Those layers
// hold no state of their own.
package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/arashzjahangiri/armature/internal/core"
	"github.com/arashzjahangiri/armature/internal/graph"
	"github.com/arashzjahangiri/armature/internal/index"
	"github.com/arashzjahangiri/armature/internal/packet"
	"github.com/arashzjahangiri/armature/internal/parser"
)

// Options configure an engine.
type Options struct {
	Root          string
	MaxFiles      int
	FoldThreshold int
	Workers       int
}

// Engine is the indexed workspace.
type Engine struct {
	mu       sync.RWMutex
	root     string
	options  Options
	mesh     *graph.Graph
	builder  *packet.Builder
	registry *packet.FoldRegistry

	indexedAt  time.Time
	fileCount  int
	parseFail  int
	generation uint64
}

// New resolves the workspace root and returns an unindexed engine.
func New(options Options) (*Engine, error) {
	root, err := index.FindRoot(options.Root)
	if err != nil {
		return nil, err
	}
	if options.Workers <= 0 {
		options.Workers = runtime.NumCPU()
	}
	if options.FoldThreshold <= 0 {
		options.FoldThreshold = packet.DefaultFoldThreshold
	}

	e := &Engine{root: root, options: options, registry: packet.NewFoldRegistry()}
	e.swap(graph.New(projectIDFor(root)))
	return e, nil
}

// Root is the resolved workspace root.
func (e *Engine) Root() string {
	return e.root
}

func projectIDFor(root string) core.ProjectID {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(root))))
	return core.ProjectID(hex.EncodeToString(sum[:8]))
}

func (e *Engine) swap(mesh *graph.Graph) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.mesh = mesh
	e.builder = packet.NewBuilder(mesh, &fileSource{root: e.root}, e.registry, e.options.FoldThreshold)
}

func (e *Engine) graph() *graph.Graph {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.mesh
}

func (e *Engine) packetBuilder() *packet.Builder {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.builder
}

// IndexReport summarises one indexing pass.
type IndexReport struct {
	Root          string         `json:"root"`
	ProjectID     core.ProjectID `json:"project_id"`
	Files         int            `json:"files"`
	ParseFailures int            `json:"parse_failures"`
	Nodes         int            `json:"nodes"`
	Edges         int            `json:"edges"`
	ElapsedMS     int64          `json:"elapsed_ms"`
	Generation    uint64         `json:"generation"`
}

type parsedFile struct {
	file   index.File
	source string
	result *parser.Result
	err    error
}

// Index walks the workspace, parses every supported file in parallel, then
// ingests and resolves serially. The new mesh replaces the old one only once
// it is complete, so a query during a reindex sees the previous mesh rather
// than a half-built one.
func (e *Engine) Index() (IndexReport, error) {
	started := time.Now()

	files, err := index.Walk(e.root, e.options.MaxFiles)
	if err != nil {
		return IndexReport{}, err
	}

	mesh := graph.New(projectIDFor(e.root))
	parsed := e.parseAll(files)

	failures := 0
	for _, item := range parsed {
		if item.err != nil {
			failures++
			continue
		}
		mesh.Ingest(graph.FileIngest{
			Path:     item.file.Rel,
			Language: item.file.Language,
			IsTest:   item.file.IsTest,
			Hash:     hashOf(item.source),
			Tokens:   core.CountTokens(item.source),
			Lines:    strings.Count(item.source, "\n") + 1,
			Result:   item.result,
		})
	}
	mesh.FinalizeLinks()

	e.swap(mesh)
	e.registry.UseProject(mesh.ProjectID())

	stats := mesh.Stats()
	e.mu.Lock()
	e.indexedAt = time.Now()
	e.fileCount = len(files) - failures
	e.parseFail = failures
	e.generation++
	generation := e.generation
	e.mu.Unlock()

	return IndexReport{
		Root:          e.root,
		ProjectID:     mesh.ProjectID(),
		Files:         len(files) - failures,
		ParseFailures: failures,
		Nodes:         stats.Nodes,
		Edges:         stats.Edges,
		ElapsedMS:     time.Since(started).Milliseconds(),
		Generation:    generation,
	}, nil
}

// parseAll parses files across a bounded worker pool. Parsing is the only
// genuinely parallel stage; ingestion is serial because the mesh is a single
// shared structure and the lock contention would erase the gain.
func (e *Engine) parseAll(files []index.File) []parsedFile {
	out := make([]parsedFile, len(files))
	work := make(chan int)

	var wg sync.WaitGroup
	for worker := 0; worker < e.options.Workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				out[i] = parseOne(files[i])
			}
		}()
	}
	for i := range files {
		work <- i
	}
	close(work)
	wg.Wait()
	return out
}

func parseOne(file index.File) parsedFile {
	source, err := readSource(file.Abs)
	if err != nil {
		return parsedFile{file: file, err: err}
	}
	language, ok := parser.ForPath(file.Rel)
	if !ok {
		return parsedFile{file: file, err: fmt.Errorf("no extractor for %s", file.Rel)}
	}
	result, err := language.Extractor.Parse(file.Rel, []byte(source))
	if err != nil {
		return parsedFile{file: file, source: source, err: err}
	}
	return parsedFile{file: file, source: source, result: result}
}

// readSource normalises line endings so that every line number in the mesh
// means the same thing on every platform.
func readSource(abs string) (string, error) {
	raw, err := os.ReadFile(abs)
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n"), nil
}

func hashOf(source string) string {
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:8])
}

// fileSource reads indexed files back off disk for the packet builder.
type fileSource struct {
	root string
}

func (s *fileSource) Read(rel string) (string, error) {
	return readSource(filepath.Join(s.root, filepath.FromSlash(rel)))
}

// GetContext is the product: a task-conditioned evidence packet.
func (e *Engine) GetContext(prompt, mode string) core.ContextView {
	return e.packetBuilder().Build(prompt, mode)
}

// ExpandFold returns the body behind a fold marker. Either the fold id from
// the marker or the node id of the symbol will do.
func (e *Engine) ExpandFold(foldID, nodeID string) (packet.Fold, error) {
	if foldID != "" {
		if fold, ok := e.registry.Get(foldID); ok {
			return fold, nil
		}
	}
	if nodeID != "" {
		if fold, ok := e.registry.GetByNode(core.NodeID(nodeID)); ok {
			return fold, nil
		}
	}
	return packet.Fold{}, fmt.Errorf("unknown fold %q: it was issued for a different project, or the packet that created it was never sent", firstNonEmpty(foldID, nodeID))
}

// FileSkeleton folds one named file, keeping the requested symbols expanded.
func (e *Engine) FileSkeleton(path string, activeSymbols []string) (core.PacketFile, error) {
	mesh := e.graph()
	node, ok := mesh.FileNode(path)
	if !ok {
		resolved, _, found := mesh.Resolve(path)
		if !found {
			return core.PacketFile{}, fmt.Errorf("file %q is not in the index", path)
		}
		if node, ok = mesh.Node(resolved); !ok || node.Type != core.NodeFile {
			return core.PacketFile{}, fmt.Errorf("file %q is not in the index", path)
		}
	}

	source, err := (&fileSource{root: e.root}).Read(node.Path)
	if err != nil {
		return core.PacketFile{}, err
	}

	active := map[string]bool{}
	for _, name := range activeSymbols {
		active[name] = true
	}
	skeleton := packet.Skeletonize(packet.SkeletonRequest{
		Path:      node.Path,
		Language:  node.Language,
		Source:    source,
		Symbols:   mesh.SymbolsIn(node.Path),
		Active:    active,
		Threshold: e.options.FoldThreshold,
		Registry:  e.registry,
	})

	folded := skeleton.Folded
	if folded == nil {
		folded = []string{}
	}
	return core.PacketFile{
		Path:          node.Path,
		Language:      node.Language,
		Why:           "requested file",
		Tokens:        skeleton.Tokens,
		LineRange:     [2]int{1, node.EndLine},
		Skeleton:      skeleton.Text,
		FoldedSymbols: folded,
	}, nil
}

// Search ranks symbols and files against a query.
func (e *Engine) Search(query string, limit int) []graph.Hit {
	hits := e.graph().Search(query, limit)
	if hits == nil {
		return []graph.Hit{}
	}
	return hits
}

// Dependencies lists the typed neighbours of whatever a query resolves to.
func (e *Engine) Dependencies(query string) ([]graph.Neighbor, *core.Node, error) {
	mesh := e.graph()
	node, err := e.resolveNode(query)
	if err != nil {
		return nil, nil, err
	}
	neighbors := mesh.Neighbors(node.ID)
	if neighbors == nil {
		neighbors = []graph.Neighbor{}
	}
	return neighbors, node, nil
}

// Trace walks call and import chains from whatever a query resolves to.
func (e *Engine) Trace(query, direction string, depth int) ([]graph.TraceHop, *core.Node, error) {
	node, err := e.resolveNode(query)
	if err != nil {
		return nil, nil, err
	}
	hops := e.graph().Trace(node.ID, graph.ParseDirection(direction), depth)
	if hops == nil {
		hops = []graph.TraceHop{}
	}
	return hops, node, nil
}

// Impact is the blast radius of changing a node.
type Impact struct {
	Target        string           `json:"target"`
	TargetPath    string           `json:"target_path"`
	Depth         int              `json:"depth"`
	AffectedFiles []string         `json:"affected_files"`
	Callers       []graph.TraceHop `json:"callers"`
	TestsAffected []string         `json:"tests_affected"`
}

// AnalyzeImpact traces inbound edges and summarises what would have to be
// re-checked.
func (e *Engine) AnalyzeImpact(query string, depth int) (Impact, error) {
	if depth <= 0 {
		depth = 3
	}
	hops, node, err := e.Trace(query, string(graph.DirectionIn), depth)
	if err != nil {
		return Impact{}, err
	}

	impact := Impact{
		Target:        node.Name,
		TargetPath:    node.Path,
		Depth:         depth,
		Callers:       hops,
		AffectedFiles: []string{},
		TestsAffected: []string{},
	}

	seen := map[string]bool{}
	mesh := e.graph()
	for _, hop := range hops {
		if hop.Path == "" || seen[hop.Path] {
			continue
		}
		seen[hop.Path] = true
		impact.AffectedFiles = append(impact.AffectedFiles, hop.Path)
		if fileNode, ok := mesh.FileNode(hop.Path); ok && fileNode.IsTest {
			impact.TestsAffected = append(impact.TestsAffected, hop.Path)
		}
	}
	sort.Strings(impact.AffectedFiles)
	sort.Strings(impact.TestsAffected)
	return impact, nil
}

func (e *Engine) resolveNode(query string) (*core.Node, error) {
	mesh := e.graph()
	if id, _, ok := mesh.Resolve(query); ok {
		if node, found := mesh.Node(id); found {
			return node, nil
		}
	}
	if hits := mesh.Search(query, 1); len(hits) > 0 {
		if node, found := mesh.Node(hits[0].ID); found {
			return node, nil
		}
	}
	return nil, fmt.Errorf("nothing in the index matches %q", query)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
