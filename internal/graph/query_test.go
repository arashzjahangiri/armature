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

func hitByName(hits []Hit, name string) (Hit, bool) {
	for _, hit := range hits {
		if hit.Name == name {
			return hit, true
		}
	}
	return Hit{}, false
}

// Prose spells a compound name with a space and no identifier ever contains
// one, so matching only the literal query string meant that every multi-word
// search returned nothing at all - including the one the agent loop tells the
// caller to run when packet coverage came back partial.
func TestMultiWordQueryReachesCompoundName(t *testing.T) {
	g := New("test")
	ingest(g, "wallet/matchers.go", declares("WalletBalanceMatcher"))
	ingest(g, "shop/store.go", declares("ShopStore"))
	g.FinalizeLinks()

	hits := g.Search("wallet balance", 10)

	if _, ok := hitByName(hits, "WalletBalanceMatcher"); !ok {
		t.Errorf("search for %q did not find WalletBalanceMatcher; got %d hits", "wallet balance", len(hits))
	}
	if _, ok := hitByName(hits, "ShopStore"); ok {
		t.Error("ShopStore matched neither word and must not be returned: a second word narrows the search, it does not widen it")
	}
}

// The words have to be required, not merely preferred. If any one of them were
// enough, adding a word would pull in everything that matched only the other.
func TestEveryTermMustMatch(t *testing.T) {
	g := New("test")
	ingest(g, "wallet/matchers.go", declares("WalletBalanceMatcher"))
	ingest(g, "wallet/store.go", declares("WalletStore"))
	g.FinalizeLinks()

	hits := g.Search("wallet balance", 10)

	if _, ok := hitByName(hits, "WalletBalanceMatcher"); !ok {
		t.Error("WalletBalanceMatcher matched both words and must be returned")
	}
	if hit, ok := hitByName(hits, "WalletStore"); ok {
		t.Errorf("WalletStore matched only %q and must not be returned, scored %v", "wallet", hit.Score)
	}
}

// A stop word is prose, not a name. Left in the required set it would match
// nothing and veto every candidate, which is the original bug wearing a
// different query.
func TestStopWordsDoNotVetoTheQuery(t *testing.T) {
	g := New("test")
	ingest(g, "wallet/matchers.go", declares("WalletBalanceMatcher"))
	g.FinalizeLinks()

	if hits := g.Search("the balance from the wallet", 10); len(hits) == 0 {
		t.Error("a query padded with stop words returned nothing; stop words must not be required to match")
	}
}

// A name that matched the query as written is better evidence than one whose
// words merely co-occur, and must rank above it.
func TestWrittenCompoundOutranksScatteredWords(t *testing.T) {
	g := New("test")
	ingest(g, "a/written.go", declares("WalletBalance"))
	ingest(g, "b/scattered.go", declares("BalanceOfWallet"))
	g.FinalizeLinks()

	hits := g.Search("wallet balance", 10)

	written, okWritten := hitByName(hits, "WalletBalance")
	scattered, okScattered := hitByName(hits, "BalanceOfWallet")
	if !okWritten || !okScattered {
		t.Fatalf("expected both nodes to match, got written=%v scattered=%v", okWritten, okScattered)
	}
	if written.Score <= scattered.Score {
		t.Errorf("written compound scored %v, scattered words %v: the compound must rank higher", written.Score, scattered.Score)
	}
}

// The single-word path is the one that already worked. It must keep scoring
// exactly as strictly as before, or the fix has traded one regression for
// another.
func TestSingleWordQueryKeepsExactScoring(t *testing.T) {
	g := New("test")
	ingest(g, "wallet/matchers.go", declares("WalletBalanceMatcher"))
	g.FinalizeLinks()

	exact := g.Search("walletbalancematcher", 10)
	if len(exact) == 0 {
		t.Fatal("exact single-word query returned nothing")
	}
	hit, ok := hitByName(exact, "WalletBalanceMatcher")
	if !ok {
		t.Fatal("exact single-word query did not find the symbol")
	}
	if hit.Score != 102 {
		t.Errorf("exact name on a function scored %v, want 102 (100 exact + 2 declaration)", hit.Score)
	}

	if _, ok := hitByName(g.Search("nomatchanywhere", 10), "WalletBalanceMatcher"); ok {
		t.Error("a single word that appears nowhere must not match")
	}
}

// The whole query is not the only compound in it. "Currency exchange pack"
// names two types and matches neither as a single glued string, so adjacent
// runs of words have to be offered too - the same rule the prompt parser uses.
func TestAdjacentWordsFormCompounds(t *testing.T) {
	g := New("test")
	ingest(g, "domain/exchange.go", declares("CurrencyExchange"))
	ingest(g, "domain/pack.go", declares("ExchangePack"))
	ingest(g, "domain/unrelated.go", declares("ShopStore"))
	g.FinalizeLinks()

	hits := g.Search("currency exchange pack", 10)

	for _, want := range []string{"CurrencyExchange", "ExchangePack"} {
		if _, ok := hitByName(hits, want); !ok {
			t.Errorf("search for %q did not find %s", "currency exchange pack", want)
		}
	}
	if _, ok := hitByName(hits, "ShopStore"); ok {
		t.Error("ShopStore shares no word with the query and must not be returned")
	}
}
