package packet

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/arashzjahangiri/armature/internal/core"
	"github.com/arashzjahangiri/armature/internal/graph"
	"github.com/arashzjahangiri/armature/internal/router"
	"github.com/arashzjahangiri/armature/internal/task"
)

// SourceReader hands back the text of an indexed file.
type SourceReader interface {
	Read(relPath string) (string, error)
}

// Limits on how wide one packet may spread before it stops being evidence and
// starts being a dump.
const (
	maxSeedFiles      = 12
	maxConnectorScan  = 80
	maxPacketSymbols  = 40
	fallbackSeedCount = 3

	// maxNameCandidates bounds the name-search tier. Fill still has to afford
	// them, so this only caps how many are offered, not how many ship.
	maxNameCandidates = 8
)

// Builder turns a prompt into an evidence packet.
type Builder struct {
	graph     *graph.Graph
	source    SourceReader
	registry  *FoldRegistry
	threshold int
}

// NewBuilder wires a builder to a mesh and a way of reading source.
func NewBuilder(g *graph.Graph, source SourceReader, registry *FoldRegistry, threshold int) *Builder {
	if threshold <= 0 {
		threshold = DefaultFoldThreshold
	}
	return &Builder{graph: g, source: source, registry: registry, threshold: threshold}
}

type seedFile struct {
	path   string
	active map[string]bool
	why    string
}

// Build resolves the prompt to seeds, ships those files skeletonized, then
// fills connectors until the mode's budget runs out. Seeds are not optional:
// they ship even if they exceed the fill cap, and the budget says so.
func (b *Builder) Build(prompt, requestedMode string) core.ContextView {
	started := time.Now()

	parsed := task.Parse(prompt)
	decision := router.Gate(requestedMode, parsed)

	seeds, seedFiles := b.resolveSeeds(parsed)
	if len(seedFiles) == 0 {
		seedFiles = b.fallbackSeeds(parsed)
	}

	view := core.ContextView{
		ProjectID: b.graph.ProjectID(),
		Task: core.TaskView{
			Intent:      parsed.Intent,
			Identifiers: parsed.Identifiers,
			FileHints:   parsed.FileHints,
			Critical:    parsed.Critical,
		},
		Seeds:           seeds,
		Coverage:        core.NewCoverageReport(seeds),
		SelectionMethod: "seed_then_fill",
		WorkspaceTokens: b.graph.WorkspaceTokens(),
	}

	inPacket := map[string]bool{}
	seedTokens := 0
	for _, seed := range seedFiles {
		file, folds, ok := b.renderFile(seed.path, seed.active, seed.why, true)
		if !ok {
			continue
		}
		view.EvidencePacket.Files = append(view.EvidencePacket.Files, file)
		view.FoldIDs = append(view.FoldIDs, folds...)
		inPacket[seed.path] = true
		seedTokens += file.Tokens
	}

	// A packet whose seeds are all guesses has no confirmed centre for the walk
	// to spread from, so its neighbourhood is narrow however much budget is
	// left. Offer the files the prompt matches by name as well.
	var nameCandidates []string
	if view.Coverage.Claim == core.CoverageSpeculative {
		nameCandidates = b.nameCandidates(prompt, inPacket)
	}

	fillUsed := b.fill(&view, seedFiles, inPacket, decision.FillCap, parsed, nameCandidates)

	view.Budget = core.Budget{
		Mode:       decision.Mode,
		SeedTokens: seedTokens,
		FillUsed:   fillUsed,
		FillCap:    decision.FillCap,
		Total:      seedTokens + fillUsed,
		OverBudget: fillUsed > decision.FillCap,
	}
	view.EvidencePacket.Symbols = b.rankSymbols(seedFiles, inPacket)
	view.SeedCallCoverage = b.seedCallCoverage(seedFiles, inPacket)
	view.ReductionPct = reduction(view.Budget.Total, view.WorkspaceTokens, len(view.EvidencePacket.Files))
	view.Unresolved = b.unresolvedForSeeds(seedFiles)
	view.NextActions = b.nextActions(view, decision, parsed)
	view.ElapsedMS = time.Since(started).Milliseconds()
	return view
}

// resolveSeeds maps each identifier in the prompt to a node, recording the
// misses as carefully as the hits.
func (b *Builder) resolveSeeds(parsed task.Task) ([]core.SeedResolution, []seedFile) {
	queries := parsed.Identifiers
	for _, hint := range parsed.FileHints {
		if !containsString(queries, hint) {
			queries = append(queries, hint)
		}
	}

	seeds := make([]core.SeedResolution, 0, len(queries))
	byPath := map[string]*seedFile{}
	var ordered []*seedFile

	// Named identifiers are reported whether they resolve or not; speculative
	// candidates only appear once the index has confirmed them.
	type attempt struct {
		query    string
		reported bool
	}
	attempts := make([]attempt, 0, len(queries)+len(parsed.Candidates))
	for _, query := range queries {
		attempts = append(attempts, attempt{query: query, reported: true})
	}
	for _, candidate := range parsed.Candidates {
		attempts = append(attempts, attempt{query: candidate})
	}

	for _, current := range attempts {
		query := current.query
		id, confidence, ok := b.graph.Resolve(query)
		if !ok {
			if current.reported {
				seeds = append(seeds, core.SeedResolution{Query: query})
			}
			continue
		}
		node, found := b.graph.Node(id)
		if !found {
			if current.reported {
				seeds = append(seeds, core.SeedResolution{Query: query})
			}
			continue
		}

		seeds = append(seeds, core.SeedResolution{
			Query:       query,
			ResolvedID:  id,
			Path:        node.Path,
			Confidence:  confidence,
			Speculative: !current.reported,
		})

		entry, exists := byPath[node.Path]
		if !exists {
			entry = &seedFile{path: node.Path, active: map[string]bool{}, why: "seed"}
			byPath[node.Path] = entry
			ordered = append(ordered, entry)
		}
		if node.Type != core.NodeFile {
			entry.active[node.Name] = true
			entry.why = "seed: " + node.Name
		}
	}

	out := make([]seedFile, 0, len(ordered))
	for _, entry := range ordered {
		if len(out) >= maxSeedFiles {
			break
		}
		out = append(out, *entry)
	}
	return seeds, out
}

// fallbackSeeds keeps a packet from being empty when nothing resolved. The
// coverage claim still reports the miss, because a plausible file is not an
// answer.
//
// Every term the prompt offered is tried, one at a time. Joining them into a
// single needle matched nothing, since search compares against one substring,
// and skipping the attempt entirely when no identifier was found meant the
// prompts with the least to go on — including a task the router had just
// flagged critical — were the only ones guaranteed to come back blank.
func (b *Builder) fallbackSeeds(parsed task.Task) []seedFile {
	terms := make([]string, 0, len(parsed.Identifiers)+len(parsed.FileHints)+len(parsed.Candidates))
	terms = append(terms, parsed.Identifiers...)
	terms = append(terms, parsed.FileHints...)
	terms = append(terms, parsed.Candidates...)

	out := make([]seedFile, 0, fallbackSeedCount)
	seen := map[string]bool{}
	for _, term := range terms {
		for _, hit := range b.graph.Search(term, fallbackSeedCount) {
			if seen[hit.Path] {
				continue
			}
			seen[hit.Path] = true
			out = append(out, seedFile{
				path:   hit.Path,
				active: map[string]bool{hit.Name: true},
				why:    "fallback search hit — no identifier resolved",
			})
			if len(out) >= fallbackSeedCount {
				return out
			}
		}
	}
	return out
}

// nameCandidates offers the files the prompt matches by name, in rank order.
// The graph walk can only reach what a seed already touches; a request phrased
// entirely in prose ("a shop item") resolves to a data model whose neighbours
// are other data models, and the files that actually do the work are invisible
// to it. Searching the prompt itself reaches them, because adjacent words are
// joined into compounds and "shop item" finds ShopItemModel.
func (b *Builder) nameCandidates(prompt string, inPacket map[string]bool) []string {
	out := make([]string, 0, maxNameCandidates)
	seen := map[string]bool{}
	for _, hit := range b.graph.Search(prompt, maxNameCandidates) {
		if inPacket[hit.Path] || seen[hit.Path] {
			continue
		}
		seen[hit.Path] = true
		out = append(out, hit.Path)
	}
	return out
}

// fill adds connector files in score order until the mode's allowance is
// spent. A candidate too large for the remaining budget is skipped, not
// truncated, and the next one is still considered.
func (b *Builder) fill(view *core.ContextView, seeds []seedFile, inPacket map[string]bool, fillCap int, parsed task.Task, nameCandidates []string) int {
	if fillCap <= 0 {
		return 0
	}

	candidates := b.rankConnectors(seeds, inPacket, parsed, nameCandidates)
	used := 0
	for _, candidate := range candidates {
		if used >= fillCap {
			break
		}
		file, folds, ok := b.renderFile(candidate.path, nil, candidate.why(), false)
		if !ok || used+file.Tokens > fillCap {
			continue
		}
		view.EvidencePacket.Files = append(view.EvidencePacket.Files, file)
		view.FoldIDs = append(view.FoldIDs, folds...)
		inPacket[candidate.path] = true
		used += file.Tokens
	}
	return used
}

type connector struct {
	path    string
	score   float64
	reasons []string
}

func (c connector) why() string {
	return "connector: " + strings.Join(c.reasons, ", ")
}

// rankConnectors scores the neighbourhood of the seeds. Outbound edges — what
// the seed reaches — matter more than inbound ones, because an agent editing
// the seed needs its dependencies before it needs its callers.
func (b *Builder) rankConnectors(seeds []seedFile, inPacket map[string]bool, parsed task.Task, nameCandidates []string) []connector {
	scores := map[string]*connector{}

	record := func(path string, points float64, reason string) {
		if inPacket[path] {
			return
		}
		entry, ok := scores[path]
		if !ok {
			entry = &connector{path: path}
			scores[path] = entry
		}
		entry.score += points
		if !containsString(entry.reasons, reason) {
			entry.reasons = append(entry.reasons, reason)
		}
	}

	for _, seed := range seeds {
		related := b.graph.RelatedFilesOf(seed.path)
		for path, edgeType := range related.Outbound {
			switch edgeType {
			case core.EdgeImports:
				record(path, 40, "imported by a seed")
			case core.EdgeReferences:
				record(path, 25, "a type a seed depends on")
			default:
				record(path, 30, "called by a seed")
			}
		}
		for path, edgeType := range related.Inbound {
			switch edgeType {
			case core.EdgeImports:
				record(path, 20, "imports a seed")
			case core.EdgeReferences:
				record(path, 12, "depends on a seed's type")
			default:
				record(path, 15, "calls a seed")
			}
		}
	}

	// A name match is weaker evidence than an edge to a seed, so these fill
	// after the neighbourhood rather than ahead of it. They are also the only
	// candidates a guessed-at seed set has to offer once the walk runs dry,
	// which it does with most of the budget still unspent.
	for _, path := range nameCandidates {
		record(path, 18, "matches the prompt by name")
	}

	wantTests := parsed.Intent == "test"
	out := make([]connector, 0, len(scores))
	for _, entry := range scores {
		if node, ok := b.graph.FileNode(entry.path); ok && node.IsTest && !wantTests {
			entry.score -= 25
		}
		if entry.score <= 0 {
			continue
		}
		out = append(out, *entry)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].path < out[j].path
	})
	if len(out) > maxConnectorScan {
		out = out[:maxConnectorScan]
	}
	return out
}

// renderFile reads a file and folds it. A file that cannot be read is dropped
// from the packet rather than shipped as an empty skeleton.
func (b *Builder) renderFile(path string, active map[string]bool, why string, isSeed bool) (core.PacketFile, []string, bool) {
	node, ok := b.graph.FileNode(path)
	if !ok {
		return core.PacketFile{}, nil, false
	}
	source, err := b.source.Read(path)
	if err != nil {
		return core.PacketFile{}, nil, false
	}

	skeleton := Skeletonize(SkeletonRequest{
		Path:      path,
		Language:  node.Language,
		Source:    source,
		Symbols:   b.graph.SymbolsIn(path),
		Active:    active,
		Threshold: b.threshold,
		Registry:  b.registry,
	})

	folded := skeleton.Folded
	if folded == nil {
		folded = []string{}
	}
	return core.PacketFile{
		Path:          path,
		Language:      node.Language,
		Why:           why,
		Tokens:        skeleton.Tokens,
		LineRange:     [2]int{1, node.EndLine},
		Skeleton:      skeleton.Text,
		FoldedSymbols: folded,
		IsSeed:        isSeed,
	}, skeleton.FoldIDs, true
}

// rankSymbols surfaces the declarations worth naming, with the ones the task
// actually asked for at the top.
func (b *Builder) rankSymbols(seeds []seedFile, inPacket map[string]bool) []core.PacketSymbol {
	var out []core.PacketSymbol
	for _, seed := range seeds {
		if !inPacket[seed.path] {
			continue
		}
		for _, node := range b.graph.SymbolsIn(seed.path) {
			score := 20.0
			switch {
			case seed.active[node.Name]:
				score = 100
			case node.Type == core.NodeClass:
				score = 45
			}
			out = append(out, core.PacketSymbol{
				Name:      node.Name,
				Path:      node.Path,
				Signature: node.Signature,
				Kind:      string(node.Type),
				Score:     score,
			})
		}
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > maxPacketSymbols {
		out = out[:maxPacketSymbols]
	}
	if out == nil {
		return []core.PacketSymbol{}
	}
	return out
}

// seedCallCoverage is the fraction of the files the seeds call into that the
// packet actually carries. It is the single most useful honesty signal: a high
// number means the agent can reason without another round trip.
//
// With no seed at all there is nothing to have covered. Reporting 1 there would
// be vacuously true and read as success on the packets least deserving of it.
func (b *Builder) seedCallCoverage(seeds []seedFile, inPacket map[string]bool) float64 {
	if len(seeds) == 0 {
		return 0
	}

	targets := map[string]bool{}
	for _, seed := range seeds {
		for _, target := range b.graph.SeedCallTargets(seed.path) {
			targets[target] = true
		}
	}
	if len(targets) == 0 {
		return 1
	}

	covered := 0
	for target := range targets {
		if inPacket[target] {
			covered++
		}
	}
	return float64(covered) / float64(len(targets))
}

func (b *Builder) unresolvedForSeeds(seeds []seedFile) []core.UnresolvedRef {
	wanted := map[string]bool{}
	for _, seed := range seeds {
		wanted[seed.path] = true
	}

	out := []core.UnresolvedRef{}
	for _, ref := range b.graph.Unresolved() {
		if wanted[ref.FromFile] {
			out = append(out, ref)
		}
	}
	return out
}

// nextActions tell the agent what to do about the gaps this packet knows it
// has. Silence here is a claim that the packet is sufficient, so nothing is
// emitted speculatively.
func (b *Builder) nextActions(view core.ContextView, decision router.Decision, parsed task.Task) []core.NextAction {
	actions := []core.NextAction{}

	switch view.Coverage.Claim {
	case core.CoverageNoIdentity:
		// The packet knows it found nothing at all. This is the case that most
		// needs an instruction and was the only one that never produced one.
		actions = append(actions, core.NextAction{
			Tool:  "armature_search_symbols",
			Query: searchQuery(parsed),
			Why:   "nothing in the prompt named a symbol this workspace declares — search by name before treating this packet as an answer",
		})
	case core.CoverageNoSeed:
		actions = append(actions, core.NextAction{
			Tool:  "armature_search_symbols",
			Query: strings.Join(view.Task.Identifiers, " "),
			Why:   "no identifier from the prompt resolved — the files below are a guess, not an answer",
		})
	case core.CoveragePartial:
		actions = append(actions, core.NextAction{
			Tool:  "armature_search_symbols",
			Query: strings.Join(view.Coverage.SeedsMissed, " "),
			Why:   fmt.Sprintf("%d identifier(s) did not resolve", len(view.Coverage.SeedsMissed)),
		})
	case core.CoverageSpeculative:
		actions = append(actions, core.NextAction{
			Tool:  "armature_search_symbols",
			Query: searchQuery(parsed),
			Why:   "nothing in the prompt was written as code, so every seed is a word the index recognised rather than a symbol you named — confirm by name before treating this packet as the whole answer",
		})
	}

	// Whatever the claim says, a packet with no files in it is never sufficient
	// and must never be handed over in silence.
	if len(view.EvidencePacket.Files) == 0 && len(actions) == 0 {
		actions = append(actions, core.NextAction{
			Tool:  "armature_search_symbols",
			Query: searchQuery(parsed),
			Why:   "the packet is empty — nothing resolved to a file that could be read",
		})
	}

	if len(view.FoldIDs) > 0 {
		actions = append(actions, core.NextAction{
			Tool:  "armature_expand_fold",
			Query: strings.Join(firstN(view.FoldIDs, 5), ", "),
			Why:   fmt.Sprintf("%d bodies are folded; expand any you need to read in full", len(view.FoldIDs)),
		})
	}

	if view.SeedCallCoverage < 0.6 && len(view.EvidencePacket.Files) > 0 {
		actions = append(actions, core.NextAction{
			Tool:  "armature_trace",
			Query: view.EvidencePacket.Files[0].Path,
			Why:   fmt.Sprintf("only %.0f%% of the seeds' call targets fit the %s budget", view.SeedCallCoverage*100, decision.Mode),
		})
	}
	return actions
}

// reduction is only meaningful about a packet that carries something. An empty
// packet has not reduced the workspace by 100%, it has failed to answer, and
// printing a perfect score next to that failure is how a retrieval miss gets
// read as a result.
func reduction(packetTokens, workspaceTokens, packetFiles int) float64 {
	if workspaceTokens <= 0 || packetFiles == 0 {
		return 0
	}
	pct := (1 - float64(packetTokens)/float64(workspaceTokens)) * 100
	if pct < 0 {
		return 0
	}
	return pct
}

// searchQuery is the best handle the prompt gave us to search on, preferring
// what the caller clearly meant as code over what merely might have been.
func searchQuery(parsed task.Task) string {
	for _, source := range [][]string{parsed.Identifiers, parsed.FileHints, parsed.Candidates} {
		if len(source) > 0 {
			return strings.Join(firstN(source, 5), " ")
		}
	}
	return ""
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

func firstN(in []string, n int) []string {
	if len(in) <= n {
		return in
	}
	return in[:n]
}
