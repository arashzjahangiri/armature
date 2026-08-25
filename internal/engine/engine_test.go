package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arashzjahangiri/armature/internal/core"
	"github.com/arashzjahangiri/armature/internal/graph"
)

const walletSource = `package wallet

import "example.com/app/internal/ledger"

// Balance is a wallet balance.
type Balance struct {
	Amount int
}

// FetchBalance loads a balance and normalises it.
func FetchBalance(id string) Balance {
	raw := ledger.Load(id)
	if raw < 0 {
		raw = 0
	}
	if raw > 1000000 {
		raw = 1000000
	}
	return Balance{Amount: raw}
}

// unusedHelper exists only to be folded.
func unusedHelper(a, b int) int {
	total := a + b
	total = total * 2
	total = total - 1
	total = total / 3
	return total
}
`

const ledgerSource = `package ledger

// Load reads a raw balance.
func Load(id string) int {
	if id == "" {
		return 0
	}
	return len(id)
}
`

func newWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()

	write := func(rel, content string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("go.mod", "module example.com/app\n\ngo 1.24\n")
	write("internal/wallet/wallet.go", walletSource)
	write("internal/ledger/ledger.go", ledgerSource)
	return root
}

func newIndexedEngine(t *testing.T) *Engine {
	t.Helper()
	e, err := New(Options{Root: newWorkspace(t)})
	if err != nil {
		t.Fatal(err)
	}
	report, err := e.Index()
	if err != nil {
		t.Fatal(err)
	}
	if report.Files != 2 {
		t.Fatalf("indexed %d files, want 2", report.Files)
	}
	return e
}

func TestGetContextShipsSeedsAndFoldsTheRest(t *testing.T) {
	e := newIndexedEngine(t)
	view := e.GetContext("fix FetchBalance so it stops clamping at a million", "balanced")

	if view.Coverage.Claim != core.CoverageNoGap {
		t.Errorf("coverage = %s (missed %v), want %s", view.Coverage.Claim, view.Coverage.SeedsMissed, core.CoverageNoGap)
	}

	var seed *core.PacketFile
	for i := range view.EvidencePacket.Files {
		if view.EvidencePacket.Files[i].IsSeed {
			seed = &view.EvidencePacket.Files[i]
			break
		}
	}
	if seed == nil {
		t.Fatal("the packet has no seed file")
	}
	if seed.Path != "internal/wallet/wallet.go" {
		t.Errorf("seed = %s, want internal/wallet/wallet.go", seed.Path)
	}

	// The targeted function stays open; its long, untargeted neighbour folds.
	if !strings.Contains(seed.Skeleton, "raw := ledger.Load(id)") {
		t.Error("the targeted function body was folded")
	}
	if !strings.Contains(seed.Skeleton, "[armature:fold:") {
		t.Error("no body was folded in the seed file")
	}
	if strings.Contains(seed.Skeleton, "total = total / 3") {
		t.Error("the untargeted helper body survived")
	}
}

func TestPacketFollowsTheImportIntoAConnector(t *testing.T) {
	e := newIndexedEngine(t)
	view := e.GetContext("fix FetchBalance so it stops clamping at a million", "balanced")

	found := false
	for _, file := range view.EvidencePacket.Files {
		if file.Path == "internal/ledger/ledger.go" {
			found = true
		}
	}
	if !found {
		t.Error("the imported ledger package was not pulled in as a connector")
	}
	if view.SeedCallCoverage != 1 {
		t.Errorf("seed call coverage = %.2f, want 1", view.SeedCallCoverage)
	}
}

func TestMaxSavingsShipsSeedsOnly(t *testing.T) {
	e := newIndexedEngine(t)
	view := e.GetContext("fix FetchBalance so it stops clamping at a million", "max_savings")

	if view.Budget.FillCap != 0 || view.Budget.FillUsed != 0 {
		t.Errorf("budget = %+v, want no fill at all", view.Budget)
	}
	for _, file := range view.EvidencePacket.Files {
		if !file.IsSeed {
			t.Errorf("max_savings shipped a connector: %s", file.Path)
		}
	}
}

func TestCriticalTaskUpgradesTheBudget(t *testing.T) {
	e := newIndexedEngine(t)
	view := e.GetContext("change how FetchBalance authorizes a payment", "max_savings")

	if view.Budget.Mode != core.ModeMaxQuality {
		t.Errorf("mode = %s, want the critical-task upgrade to max_quality", view.Budget.Mode)
	}
}

func TestExpandFoldReturnsTheOriginalBody(t *testing.T) {
	e := newIndexedEngine(t)
	view := e.GetContext("fix FetchBalance so it stops clamping at a million", "balanced")

	if len(view.FoldIDs) == 0 {
		t.Fatal("nothing was folded, so there is nothing to expand")
	}
	fold, err := e.ExpandFold(view.FoldIDs[0], "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fold.Body, "total") {
		t.Errorf("expanded body does not look like the helper:\n%s", fold.Body)
	}

	if _, err := e.ExpandFold("fold_not_real_9", ""); err == nil {
		t.Error("an unknown fold id was accepted")
	}
}

func TestUnresolvedSeedIsReportedNotHidden(t *testing.T) {
	e := newIndexedEngine(t)
	view := e.GetContext("fix ThisSymbolDoesNotExist in the wallet", "balanced")

	if view.Coverage.Claim == core.CoverageNoGap {
		t.Errorf("coverage claims no gap despite a missed seed: %+v", view.Coverage)
	}
	found := false
	for _, action := range view.NextActions {
		if action.Tool == "armature_search_symbols" {
			found = true
		}
	}
	if !found {
		t.Errorf("no search next_action for the missed seed: %+v", view.NextActions)
	}
}

func TestTraceAndImpactWalkOppositeDirections(t *testing.T) {
	e := newIndexedEngine(t)

	hops, _, err := e.Trace("FetchBalance", "out", 2)
	if err != nil {
		t.Fatal(err)
	}
	if !hopsContain(hops, "Load") {
		t.Errorf("outbound trace from FetchBalance missed Load: %+v", hops)
	}

	impact, err := e.AnalyzeImpact("Load", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(impact.AffectedFiles) == 0 {
		t.Error("changing Load appears to affect nothing")
	}
}

func hopsContain(hops []graph.TraceHop, name string) bool {
	for _, hop := range hops {
		if hop.Name == name {
			return true
		}
	}
	return false
}

// An empty packet used to report 100% reduction and 100% call coverage with no
// next action at all: three signals that together read as a clean result on the
// one outcome that is not a result. Silence here is a claim of sufficiency, so
// the packet that found nothing is exactly the one that must speak up.
func TestEmptyPacketReportsFailureNotPerfectScores(t *testing.T) {
	e := newIndexedEngine(t)
	view := e.GetContext("rotate the quarterly vendor settlement receipts", "balanced")

	if len(view.EvidencePacket.Files) != 0 {
		t.Skipf("prompt unexpectedly resolved to %d files", len(view.EvidencePacket.Files))
	}

	if view.ReductionPct != 0 {
		t.Errorf("reduction = %.1f%%, want 0 for a packet that carries nothing", view.ReductionPct)
	}
	if view.SeedCallCoverage != 0 {
		t.Errorf("seed call coverage = %.2f, want 0 when there is no seed to have covered", view.SeedCallCoverage)
	}
	if len(view.NextActions) == 0 {
		t.Fatal("an empty packet was returned with no next action")
	}
	if view.NextActions[0].Tool != "armature_search_symbols" {
		t.Errorf("first next action = %s, want armature_search_symbols", view.NextActions[0].Tool)
	}
}

// A packet that did resolve must not be told it is empty: the emptiness
// instruction is reserved for the case it describes.
func TestPopulatedPacketIsNotToldItIsEmpty(t *testing.T) {
	e := newIndexedEngine(t)
	view := e.GetContext("fix FetchBalance so it stops clamping at a million", "balanced")

	if len(view.EvidencePacket.Files) == 0 {
		t.Fatal("expected a populated packet")
	}
	for _, action := range view.NextActions {
		if strings.Contains(action.Why, "the packet is empty") {
			t.Errorf("a populated packet was given the empty-packet action: %s", action.Why)
		}
	}
}

// A prompt whose words only partially match a symbol resolves no identifier at
// all. That used to skip the fallback search entirely and return nothing, so
// the prompts with the least to go on - including anything the router had just
// flagged critical - were the only ones guaranteed to come back blank.
func TestPromptWithNoResolvedIdentifierStillFallsBack(t *testing.T) {
	e := newIndexedEngine(t)
	view := e.GetContext("make the fetch path safer", "balanced")

	if len(view.EvidencePacket.Files) == 0 {
		t.Fatal("no fallback seed was produced for a prompt that resolved nothing")
	}

	// The guess must still be labelled a guess, in both places an agent looks.
	if view.Coverage.Claim == core.CoverageNoGap {
		t.Errorf("coverage = %s, want the miss still reported", view.Coverage.Claim)
	}
	var labelled bool
	for _, file := range view.EvidencePacket.Files {
		if strings.Contains(file.Why, "fallback") {
			labelled = true
		}
	}
	if !labelled {
		t.Error("a fallback hit was presented without saying it was a fallback")
	}
	if len(view.NextActions) == 0 || view.NextActions[0].Tool != "armature_search_symbols" {
		t.Error("a fallback packet did not lead with an instruction to search")
	}
}

const shopSource = `package catalog

// ShopItemModel is a purchasable item. Nothing in the workspace imports it, so
// no walk from a wallet seed can reach it.
type ShopItemModel struct {
	Price int
}

// Describe renders the item for display.
func Describe(m ShopItemModel) string {
	if m.Price == 0 {
		return "free"
	}
	return "priced"
}
`

// newDisconnectedEngine adds a file no edge leads to, so the only way into it
// is by name.
func newDisconnectedEngine(t *testing.T) *Engine {
	t.Helper()
	root := newWorkspace(t)

	full := filepath.Join(root, filepath.FromSlash("internal/catalog/model.go"))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(shopSource), 0o644); err != nil {
		t.Fatal(err)
	}

	e, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Index(); err != nil {
		t.Fatal(err)
	}
	return e
}

func packetHas(view core.ContextView, path string) bool {
	for _, file := range view.EvidencePacket.Files {
		if file.Path == path {
			return true
		}
	}
	return false
}

// A prompt written entirely in prose resolves a word or two by luck, misses
// nothing because it named nothing, and used to come back claiming no recorded
// gap - the packets built on the least evidence reporting the most confidence.
func TestProsePromptDoesNotClaimNoGap(t *testing.T) {
	e := newDisconnectedEngine(t)
	view := e.GetContext("how does the balance change after buying a shop item", "balanced")

	if view.Coverage.Claim != core.CoverageSpeculative {
		t.Errorf("claim = %s, want %s: the prompt named no identifier", view.Coverage.Claim, core.CoverageSpeculative)
	}
	if len(view.Coverage.SeedsHit) == 0 {
		t.Fatal("expected at least one speculative word to resolve, or this asserts nothing")
	}

	var told bool
	for _, action := range view.NextActions {
		if action.Tool == "armature_search_symbols" {
			told = true
		}
	}
	if !told {
		t.Error("a packet standing on guesses must say so with a next action, not stay silent")
	}
}

// The graph walk can only reach what a seed already touches. A file nothing
// imports is invisible to it however much budget is left, and name search is
// the only way in.
func TestNameSearchReachesWhatTheWalkCannot(t *testing.T) {
	e := newDisconnectedEngine(t)
	view := e.GetContext("how does the balance change after buying a shop item", "balanced")

	if !packetHas(view, "internal/catalog/model.go") {
		var got []string
		for _, file := range view.EvidencePacket.Files {
			got = append(got, file.Path)
		}
		t.Errorf("the disconnected shop file was not recovered by name; packet = %v", got)
	}
}

// The name tier is for packets with no confirmed centre. A prompt that named a
// real symbol has one, so the tier must stay out of the way rather than widen
// every packet.
func TestNamedIdentifierKeepsNoGapAndSkipsNameSearch(t *testing.T) {
	e := newDisconnectedEngine(t)
	view := e.GetContext("fix FetchBalance so it stops clamping at a million", "balanced")

	if view.Coverage.Claim != core.CoverageNoGap {
		t.Errorf("claim = %s, want %s: FetchBalance is named and resolves", view.Coverage.Claim, core.CoverageNoGap)
	}
	if packetHas(view, "internal/catalog/model.go") {
		t.Error("the unrelated shop file was pulled in for a prompt that named a symbol: the name tier must not run when the packet is grounded")
	}
}
