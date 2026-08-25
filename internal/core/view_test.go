package core

import "testing"

// A prompt that named nothing has nothing to miss, so an empty SeedsMissed list
// is not evidence of completeness. The claim has to distinguish "you asked for
// these and we found them all" from "you asked for nothing in particular and we
// recognised a couple of words".
func TestSpeculativeHitsDoNotClaimNoGap(t *testing.T) {
	report := NewCoverageReport([]SeedResolution{
		{Query: "balance", ResolvedID: "sym:a:Balance", Speculative: true},
		{Query: "item", ResolvedID: "sym:b:Item", Speculative: true},
	})

	if report.Claim != CoverageSpeculative {
		t.Errorf("claim = %s, want %s: every seed was a guess", report.Claim, CoverageSpeculative)
	}
	if len(report.SeedsMissed) != 0 {
		t.Errorf("SeedsMissed = %v, want empty: nothing was named to miss", report.SeedsMissed)
	}
}

// One identifier the caller actually wrote as code is enough to ground the
// packet, even alongside speculative words.
func TestOneNamedHitEarnsNoGap(t *testing.T) {
	report := NewCoverageReport([]SeedResolution{
		{Query: "FetchBalance", ResolvedID: "sym:a:FetchBalance"},
		{Query: "balance", ResolvedID: "sym:a:Balance", Speculative: true},
	})

	if report.Claim != CoverageNoGap {
		t.Errorf("claim = %s, want %s: a named identifier resolved", report.Claim, CoverageNoGap)
	}
}

// A miss outranks speculation: the caller named something that is not there,
// which is the more urgent thing to report.
func TestAMissIsStillPartial(t *testing.T) {
	report := NewCoverageReport([]SeedResolution{
		{Query: "FetchBalance", ResolvedID: "sym:a:FetchBalance"},
		{Query: "NoSuchThing"},
	})

	if report.Claim != CoveragePartial {
		t.Errorf("claim = %s, want %s", report.Claim, CoveragePartial)
	}
	if len(report.SeedsMissed) != 1 || report.SeedsMissed[0] != "NoSuchThing" {
		t.Errorf("SeedsMissed = %v, want [NoSuchThing]", report.SeedsMissed)
	}
}

func TestClaimsForNothingResolved(t *testing.T) {
	if claim := NewCoverageReport(nil).Claim; claim != CoverageNoIdentity {
		t.Errorf("claim = %s, want %s when the prompt named nothing at all", claim, CoverageNoIdentity)
	}

	report := NewCoverageReport([]SeedResolution{{Query: "NoSuchThing"}})
	if report.Claim != CoverageNoSeed {
		t.Errorf("claim = %s, want %s when every named identifier missed", report.Claim, CoverageNoSeed)
	}
}
