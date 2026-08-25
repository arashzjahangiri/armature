package packet

import (
	"fmt"
	"sort"
	"strings"

	"github.com/arashzjahangiri/armature/internal/core"
	"github.com/arashzjahangiri/armature/internal/parser"
)

// DefaultFoldThreshold is the shortest body worth folding. Replacing four
// lines with a one-line marker saves almost nothing and costs the reader the
// code.
const DefaultFoldThreshold = 5

// SkeletonRequest is one file about to be folded.
type SkeletonRequest struct {
	Path      string
	Language  string
	Source    string
	Symbols   []*core.Node
	Active    map[string]bool
	Threshold int
	Registry  *FoldRegistry
}

// Skeleton is the folded form of a file.
type Skeleton struct {
	Text      string
	Folded    []string
	FoldIDs   []string
	Tokens    int
	LineCount int
}

// Skeletonize replaces the bodies nobody asked for with reversible markers.
// Signatures always survive, so the shape of the file stays readable, and the
// symbols named in the task stay fully expanded.
func Skeletonize(req SkeletonRequest) Skeleton {
	if req.Threshold <= 0 {
		req.Threshold = DefaultFoldThreshold
	}
	lines := strings.Split(req.Source, "\n")
	comment := parser.CommentFor(req.Language)

	folds := foldableRanges(req, len(lines))
	if len(folds) == 0 {
		return Skeleton{Text: req.Source, Tokens: core.CountTokens(req.Source), LineCount: len(lines)}
	}

	var (
		builder  strings.Builder
		result   Skeleton
		foldIdx  int
		lineNum  = 1
		lineIdx  = 0
		numLines = len(lines)
	)

	for lineIdx < numLines {
		if foldIdx < len(folds) && folds[foldIdx].startLine == lineNum {
			current := folds[foldIdx]
			body := strings.Join(lines[current.startLine-1:current.endLine], "\n")

			id := req.Registry.Register(Fold{
				NodeID:    current.node.ID,
				Path:      req.Path,
				Symbol:    current.node.Name,
				Signature: current.node.Signature,
				StartLine: current.startLine,
				EndLine:   current.endLine,
				Body:      body,
			})

			builder.WriteString(current.indent)
			builder.WriteString(comment.Wrap(foldMarker(id, current.endLine-current.startLine+1, current.node.Signature)))
			builder.WriteString("\n")

			result.Folded = append(result.Folded, current.node.Name)
			result.FoldIDs = append(result.FoldIDs, id)

			skipped := current.endLine - current.startLine + 1
			lineIdx += skipped
			lineNum += skipped
			foldIdx++
			continue
		}

		builder.WriteString(lines[lineIdx])
		builder.WriteString("\n")
		lineIdx++
		lineNum++
	}

	result.Text = strings.TrimRight(builder.String(), "\n")
	result.Tokens = core.CountTokens(result.Text)
	result.LineCount = strings.Count(result.Text, "\n") + 1
	return result
}

func foldMarker(id string, lines int, signature string) string {
	if signature == "" {
		return fmt.Sprintf("[armature:fold:%s | %d lines folded]", id, lines)
	}
	return fmt.Sprintf("[armature:fold:%s | %d lines folded | %s]", id, lines, signature)
}

// foldRange is a resolved, non-overlapping region to replace.
type foldRange struct {
	node      *core.Node
	startLine int
	endLine   int
	indent    string
}

// foldableRanges picks the bodies to fold and drops any that nest inside
// another, so a marker is never written into text that has already vanished.
func foldableRanges(req SkeletonRequest, totalLines int) []foldRange {
	lines := strings.Split(req.Source, "\n")

	var candidates []foldRange
	for _, node := range req.Symbols {
		if !foldable(node, req.Active, req.Threshold, totalLines) {
			continue
		}
		start, end := node.BodyStart, node.EndLine

		// In a brace language the closing brace is structure, not body: keeping
		// it means the skeleton still parses.
		if end <= totalLines && strings.HasPrefix(strings.TrimSpace(lines[end-1]), "}") {
			end--
		}
		if end-start+1 < req.Threshold {
			continue
		}
		candidates = append(candidates, foldRange{
			node:      node,
			startLine: start,
			endLine:   end,
			indent:    leadingWhitespace(lines[start-1]),
		})
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].startLine != candidates[j].startLine {
			return candidates[i].startLine < candidates[j].startLine
		}
		return candidates[i].endLine > candidates[j].endLine
	})

	out := make([]foldRange, 0, len(candidates))
	lastEnd := 0
	for _, candidate := range candidates {
		if candidate.startLine <= lastEnd {
			continue
		}
		out = append(out, candidate)
		lastEnd = candidate.endLine
	}
	return out
}

func foldable(node *core.Node, active map[string]bool, threshold, totalLines int) bool {
	switch node.Type {
	case core.NodeFunction, core.NodeMethod:
	default:
		// A class body is a table of contents for its methods; folding it
		// would hide exactly the structure the packet exists to show.
		return false
	}
	if active[node.Name] || node.BodyStart <= 0 {
		return false
	}
	if node.EndLine > totalLines || node.BodyStart > node.EndLine {
		return false
	}
	return node.BodyLines() >= threshold
}

func leadingWhitespace(line string) string {
	trimmed := strings.TrimLeft(line, " \t")
	return line[:len(line)-len(trimmed)]
}
