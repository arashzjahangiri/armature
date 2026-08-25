package packet

import "testing"

// Reduction is a claim about how much of the workspace the packet spared the
// agent from reading. A packet with no files spared it everything and told it
// nothing, so the honest figure there is zero, not a perfect score.
func TestReductionIsZeroForAnEmptyPacket(t *testing.T) {
	if got := reduction(0, 71828, 0); got != 0 {
		t.Errorf("reduction of an empty packet = %.1f, want 0", got)
	}
}

func TestReductionIsComputedForAPopulatedPacket(t *testing.T) {
	got := reduction(4503, 71828, 6)
	if got < 93 || got > 94 {
		t.Errorf("reduction = %.2f, want the real figure near 93.7", got)
	}
}

// A packet larger than the workspace it came from is a bug elsewhere, but it
// must never surface as a negative reduction.
func TestReductionNeverGoesNegative(t *testing.T) {
	if got := reduction(900, 500, 2); got != 0 {
		t.Errorf("reduction = %.1f, want 0", got)
	}
}
