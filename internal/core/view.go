package core

// Mode is the permeability of the context membrane: how many connector tokens
// may follow the seeds through.
type Mode string

const (
	ModeMaxSavings Mode = "max_savings"
	ModeBalanced   Mode = "balanced"
	ModeMaxQuality Mode = "max_quality"
)

// FillCap is the connector allowance on top of the seed files, which always
// ship regardless of mode.
func (m Mode) FillCap() int {
	switch m {
	case ModeMaxSavings:
		return 0
	case ModeMaxQuality:
		return 16000
	default:
		return 5000
	}
}

// ParseMode maps client input onto a mode, defaulting to balanced.
func ParseMode(s string) Mode {
	switch Mode(s) {
	case ModeMaxSavings:
		return ModeMaxSavings
	case ModeMaxQuality:
		return ModeMaxQuality
	default:
		return ModeBalanced
	}
}

// SeedResolution records what one identifier from the prompt resolved to.
type SeedResolution struct {
	Query      string  `json:"query"`
	ResolvedID NodeID  `json:"resolved_id,omitempty"`
	Path       string  `json:"path,omitempty"`
	Confidence float64 `json:"confidence"`

	// Speculative marks a seed the prompt never named as code: a plain word
	// offered on the chance the index would recognise it. It resolved, so it is
	// a real file, but the caller did not ask for it by name.
	Speculative bool `json:"speculative,omitempty"`
}

// Coverage claims are deliberately coarse and deliberately pessimistic.
const (
	CoverageNoGap      = "no_recorded_gap"
	CoveragePartial    = "partial"
	CoverageNoSeed     = "no_seed_resolved"
	CoverageNoIdentity = "no_identifiers"

	// CoverageSpeculative is the claim for a packet standing entirely on
	// guesses. Nothing in the prompt was written as code, so every seed is a
	// word the index happened to recognise. There is no recorded gap because
	// nothing was ever named to miss, which is precisely why the absence of a
	// gap says nothing about whether the packet is complete.
	CoverageSpeculative = "speculative_seeds"
)

// CoverageReport tells the agent whether the packet is allowed to be treated
// as the whole answer.
type CoverageReport struct {
	SeedsHit    []string `json:"seeds_hit"`
	SeedsMissed []string `json:"seeds_missed"`
	Claim       string   `json:"claim"`
}

// NewCoverageReport derives the claim from what actually resolved.
func NewCoverageReport(seeds []SeedResolution) CoverageReport {
	report := CoverageReport{SeedsHit: []string{}, SeedsMissed: []string{}}
	guessed := 0
	for _, s := range seeds {
		if s.ResolvedID != "" {
			report.SeedsHit = append(report.SeedsHit, s.Query)
			if s.Speculative {
				guessed++
			}
			continue
		}
		report.SeedsMissed = append(report.SeedsMissed, s.Query)
	}

	switch {
	case len(seeds) == 0:
		report.Claim = CoverageNoIdentity
	case len(report.SeedsHit) == 0:
		report.Claim = CoverageNoSeed
	case len(report.SeedsMissed) > 0:
		report.Claim = CoveragePartial

	// Nothing was missed only because nothing was named. Claiming no gap here
	// reported the packets built on the least evidence as the most complete,
	// and the claim got stronger the more speculative the packet was.
	case guessed == len(report.SeedsHit):
		report.Claim = CoverageSpeculative
	default:
		report.Claim = CoverageNoGap
	}
	return report
}

// NextAction is an instruction to the agent, emitted only when the packet
// knows it is incomplete.
type NextAction struct {
	Tool  string `json:"tool"`
	Query string `json:"query"`
	Why   string `json:"why"`
}

// Budget is the honest accounting of one packet.
type Budget struct {
	Mode       Mode `json:"mode"`
	SeedTokens int  `json:"seed_tokens"`
	FillUsed   int  `json:"fill_used"`
	FillCap    int  `json:"fill_cap"`
	Total      int  `json:"total"`
	OverBudget bool `json:"over_budget"`
}

// PacketFile is one skeletonized file as it ships to the client.
type PacketFile struct {
	Path          string   `json:"path"`
	Language      string   `json:"language,omitempty"`
	Why           string   `json:"why"`
	Tokens        int      `json:"tokens"`
	LineRange     [2]int   `json:"line_range"`
	Skeleton      string   `json:"skeleton"`
	FoldedSymbols []string `json:"folded_symbols"`
	IsSeed        bool     `json:"is_seed"`
}

// PacketSymbol is one ranked symbol referenced by the packet.
type PacketSymbol struct {
	Name      string  `json:"name"`
	Path      string  `json:"path"`
	Signature string  `json:"signature,omitempty"`
	Kind      string  `json:"kind"`
	Score     float64 `json:"score"`
}

// TaskView is the parsed prompt, echoed back so the agent can see what the
// engine actually believed the task was.
type TaskView struct {
	Intent      string   `json:"intent"`
	Identifiers []string `json:"identifiers"`
	FileHints   []string `json:"file_hints"`
	Critical    bool     `json:"critical"`
}

// EvidencePacket is the product of get_context.
type EvidencePacket struct {
	Files   []PacketFile   `json:"files"`
	Symbols []PacketSymbol `json:"symbols"`
}

// ContextView is the full response of get_context.
type ContextView struct {
	ProjectID        ProjectID        `json:"project_id"`
	Task             TaskView         `json:"task"`
	EvidencePacket   EvidencePacket   `json:"evidence_packet"`
	Seeds            []SeedResolution `json:"seeds"`
	Coverage         CoverageReport   `json:"coverage"`
	Budget           Budget           `json:"budget"`
	SeedCallCoverage float64          `json:"seed_call_coverage"`
	WorkspaceTokens  int              `json:"workspace_tokens"`
	ReductionPct     float64          `json:"reduction_pct"`
	Unresolved       []UnresolvedRef  `json:"unresolved"`
	FoldIDs          []string         `json:"fold_ids"`
	NextActions      []NextAction     `json:"next_actions"`
	SelectionMethod  string           `json:"selection_method"`
	ElapsedMS        int64            `json:"elapsed_ms"`
}
