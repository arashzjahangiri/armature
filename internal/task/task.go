// Package task turns a natural-language prompt into the two things the mesh
// can actually act on: what the caller means to do, and which identifiers they
// named.
package task

import (
	"regexp"
	"sort"
	"strings"
)

// Task is the parsed prompt.
type Task struct {
	Intent string

	// Identifiers are names the prompt clearly meant as code: quoted, called,
	// dotted, or written in a compound casing English does not use. A miss on
	// one of these is a real coverage gap.
	Identifiers []string

	// Candidates are ordinary words that might also be symbol names. They are
	// tried against the index and kept only if they resolve, so "the fix" never
	// becomes a reported gap.
	Candidates []string

	FileHints []string
	Critical  bool
}

var (
	quotedPattern     = regexp.MustCompile("[`'\"]([A-Za-z_$][\\w$./\\\\-]{1,80})[`'\"]")
	pathPattern       = regexp.MustCompile(`[A-Za-z0-9_./\\-]+\.(?:go|cs|ts|tsx|js|jsx|py|java|kt|php|mjs|cjs)\b`)
	compoundPattern   = regexp.MustCompile(`\b[A-Za-z_$][\w$]*[a-z0-9][A-Z][\w$]*\b`)
	snakePattern      = regexp.MustCompile(`\b[a-z][a-z0-9]*(?:_[a-z0-9]+)+\b`)
	pascalPattern     = regexp.MustCompile(`\b[A-Z][a-z0-9]+(?:[A-Z][a-z0-9]*)+\b`)
	invocationPattern = regexp.MustCompile(`\b([A-Za-z_$][\w$]*)\s*\(\s*\)`)
	dottedPattern     = regexp.MustCompile(`\b([A-Za-z_$][\w$]*)\.([A-Za-z_$][\w$]*)\b`)
)

// intentRules map keywords onto an intent. First match in order wins, so the
// more specific verbs are listed first.
var intentRules = []struct {
	intent   string
	keywords []string
}{
	{"fix", []string{"fix", "bug", "broken", "fails", "failing", "error", "crash", "regression", "wrong"}},
	{"test", []string{"test", "spec", "coverage", "assert", "mock"}},
	{"refactor", []string{"refactor", "rename", "extract", "clean up", "cleanup", "simplify", "restructure", "move"}},
	{"optimize", []string{"optimize", "performance", "slow", "latency", "memory", "faster", "cache"}},
	{"implement", []string{"add", "implement", "create", "build", "support", "introduce", "new"}},
	{"explain", []string{"explain", "how does", "what does", "why", "understand", "walk me", "describe"}},
	{"review", []string{"review", "audit", "check", "verify", "inspect"}},
}

// criticalKeywords force the widest context budget. Getting an auth or
// payment change wrong is not the place to save tokens.
var criticalKeywords = []string{
	"auth", "authentication", "authorization", "login", "password", "credential",
	"token", "secret", "payment", "billing", "invoice", "charge", "refund",
	"encrypt", "decrypt", "permission", "privilege", "session", "oauth", "jwt",
}

// stopWords are English words that survive the identifier patterns but never
// name a symbol.
var stopWords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true, "this": true,
	"from": true, "into": true, "when": true, "then": true, "than": true, "what": true,
	"why": true, "how": true, "does": true, "should": true, "would": true, "could": true,
	"add": true, "fix": true, "make": true, "use": true, "using": true, "code": true,
	"file": true, "files": true, "function": true, "class": true, "method": true,
	"please": true, "need": true, "want": true, "there": true, "where": true,
	"i": true, "we": true, "it": true, "is": true, "are": true, "was": true, "be": true,
	"in": true, "on": true, "at": true, "to": true, "of": true, "a": true, "an": true,
}

// IsStopWord reports whether a word is English filler that never names a
// symbol. Prompt parsing is not the only place that has to tell prose from
// names: a free-text search query is prose too, and a stop word left in it
// would veto every candidate.
func IsStopWord(word string) bool {
	return stopWords[strings.ToLower(word)]
}

// maxIdentifiers caps how many seeds one prompt may open. Beyond a handful the
// packet stops being focused and becomes a dump.
const maxIdentifiers = 12

// maxCandidates bounds the speculative tier, which is cheap but not free.
const maxCandidates = 15

// maxJoinedCandidates bounds the rejoined compounds separately, so a long
// prompt cannot let them crowd out the plain words.
const maxJoinedCandidates = 12

// maxJoinWords is how many adjacent words may be glued together. Two covers
// "exchange pack"; three covers "currency exchange pack".
const maxJoinWords = 3

// Parse extracts intent, identifiers, weak candidates and file hints.
func Parse(prompt string) Task {
	lower := strings.ToLower(prompt)
	identifiers := extractIdentifiers(prompt)
	return Task{
		Intent:      detectIntent(lower),
		Critical:    containsAny(lower, criticalKeywords),
		FileHints:   uniqueStrings(pathPattern.FindAllString(prompt, -1)),
		Identifiers: identifiers,
		Candidates:  extractCandidates(prompt, identifiers),
	}
}

var wordPattern = regexp.MustCompile(`\b[A-Za-z_$][\w$]{3,}\b`)

// extractCandidates collects plain words that could name a symbol. A single
// capitalised word like "Skeletonize" is indistinguishable from prose here, so
// the index decides: these are looked up, and dropped silently if absent.
func extractCandidates(prompt string, identifiers []string) []string {
	known := make(map[string]bool, len(identifiers))
	for _, id := range identifiers {
		known[id] = true
	}

	out := make([]string, 0, maxCandidates+maxJoinedCandidates)
	seen := map[string]bool{}
	add := func(value string, limit int) {
		if known[value] || seen[value] || len(out) >= limit {
			return
		}
		seen[value] = true
		out = append(out, value)
	}

	words := wordPattern.FindAllString(prompt, -1)
	for _, word := range words {
		if stopWords[strings.ToLower(word)] {
			continue
		}
		add(word, maxCandidates)
	}

	// Prose spells a compound name with a space. "Exchange pack" is how a
	// person refers to ExchangePack, and neither the single words nor the
	// casing patterns will ever match it, so a perfectly ordinary request
	// resolves to nothing. Rejoining adjacent words costs one index lookup
	// each, and like every other candidate a miss is dropped in silence rather
	// than reported as a gap.
	joinedLimit := len(out) + maxJoinedCandidates
	for i, word := range words {
		if stopWords[strings.ToLower(word)] {
			continue
		}
		joined := word
		for _, next := range words[i+1 : min(i+maxJoinWords, len(words))] {
			if stopWords[strings.ToLower(next)] {
				break
			}
			joined += next
			add(joined, joinedLimit)
		}
	}
	return out
}

func detectIntent(lower string) string {
	for _, rule := range intentRules {
		if containsAny(lower, rule.keywords) {
			return rule.intent
		}
	}
	return "explore"
}

func containsAny(haystack string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}

// extractIdentifiers gathers candidate symbol names, most explicit first: what
// the caller quoted or called outranks what merely looks like an identifier.
func extractIdentifiers(prompt string) []string {
	ranked := newRankedSet()

	for _, m := range quotedPattern.FindAllStringSubmatch(prompt, -1) {
		ranked.add(m[1], 100)
	}
	for _, m := range invocationPattern.FindAllStringSubmatch(prompt, -1) {
		ranked.add(m[1], 90)
	}
	for _, m := range dottedPattern.FindAllStringSubmatch(prompt, -1) {
		ranked.add(m[2], 70)
		ranked.add(m[1], 60)
	}
	for _, m := range pathPattern.FindAllString(prompt, -1) {
		ranked.add(m, 85)
	}
	for _, m := range compoundPattern.FindAllString(prompt, -1) {
		ranked.add(m, 50)
	}
	for _, m := range pascalPattern.FindAllString(prompt, -1) {
		ranked.add(m, 45)
	}
	for _, m := range snakePattern.FindAllString(prompt, -1) {
		ranked.add(m, 40)
	}

	out := ranked.top(maxIdentifiers)
	return out
}

type rankedSet struct {
	scores map[string]int
	order  []string
}

func newRankedSet() *rankedSet {
	return &rankedSet{scores: map[string]int{}}
}

func (r *rankedSet) add(value string, score int) {
	value = strings.Trim(value, ".,;:()[]{}!?")
	if len(value) < 3 || stopWords[strings.ToLower(value)] {
		return
	}
	if existing, seen := r.scores[value]; seen {
		if score > existing {
			r.scores[value] = score
		}
		return
	}
	r.scores[value] = score
	r.order = append(r.order, value)
}

func (r *rankedSet) top(limit int) []string {
	out := make([]string, len(r.order))
	copy(out, r.order)
	sort.SliceStable(out, func(i, j int) bool {
		return r.scores[out[i]] > r.scores[out[j]]
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
