package task

import "testing"

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func TestParseExtractsNamedIdentifiers(t *testing.T) {
	parsed := Parse("fix the AuthTokenValidator in auth/token.go so refresh_token stops expiring early")

	if parsed.Intent != "fix" {
		t.Errorf("intent = %q, want fix", parsed.Intent)
	}
	for _, want := range []string{"AuthTokenValidator", "refresh_token", "auth/token.go"} {
		if !contains(parsed.Identifiers, want) {
			t.Errorf("identifiers %v missing %q", parsed.Identifiers, want)
		}
	}
	if !contains(parsed.FileHints, "auth/token.go") {
		t.Errorf("file hints = %v, want auth/token.go", parsed.FileHints)
	}
}

func TestCriticalTasksAreFlagged(t *testing.T) {
	if !Parse("refactor the payment capture flow").Critical {
		t.Error("a payment task was not flagged critical")
	}
	if Parse("rename the sidebar component").Critical {
		t.Error("an ordinary task was flagged critical")
	}
}

// TestPlainWordsStayCandidates is what keeps coverage honest: a single
// capitalised word may be a symbol, so it is tried, but it must not be able to
// register as a missed seed.
func TestPlainWordsStayCandidates(t *testing.T) {
	parsed := Parse("the Skeletonize step folds too aggressively")

	if contains(parsed.Identifiers, "Skeletonize") {
		t.Error("a single capitalised word was promoted to a named identifier")
	}
	if !contains(parsed.Candidates, "Skeletonize") {
		t.Errorf("candidates %v missing Skeletonize", parsed.Candidates)
	}
	if contains(parsed.Candidates, "the") {
		t.Error("a stop word became a candidate")
	}
}

func TestQuotedAndInvokedNamesOutrankProse(t *testing.T) {
	parsed := Parse("something is wrong in `handlePayment` — probably where it calls validate()")

	if len(parsed.Identifiers) < 2 {
		t.Fatalf("identifiers = %v, want at least handlePayment and validate", parsed.Identifiers)
	}
	if parsed.Identifiers[0] != "handlePayment" {
		t.Errorf("first identifier = %q, want the quoted handlePayment", parsed.Identifiers[0])
	}
	if !contains(parsed.Identifiers, "validate") {
		t.Errorf("identifiers %v missing the invoked validate", parsed.Identifiers)
	}
}

func TestIntentDetection(t *testing.T) {
	cases := map[string]string{
		"add a retry to the uploader":       "implement",
		"write tests for the parser":        "test",
		"why is the queue draining slowly":  "optimize",
		"explain how the scheduler decides": "explain",
		"show me the config loader":         "explore",
	}
	for prompt, want := range cases {
		if got := Parse(prompt).Intent; got != want {
			t.Errorf("Parse(%q).Intent = %q, want %q", prompt, got, want)
		}
	}
}
