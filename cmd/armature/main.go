// Command armature indexes a workspace into a code mesh and serves it to an
// agent over MCP, or answers the same questions from the terminal.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"

	"github.com/arashzjahangiri/armature/internal/core"
	"github.com/arashzjahangiri/armature/internal/engine"
	"github.com/arashzjahangiri/armature/internal/index"
	"github.com/arashzjahangiri/armature/internal/mcp"
	"github.com/arashzjahangiri/armature/internal/parser"
)

const usage = `armature — a code context engine for AI agents

Usage:
  armature mcp      [flags]            Serve the mesh over MCP (stdio JSON-RPC)
  armature index    [flags]            Index the workspace and report what was built
  armature context  [flags] <task>     Build an evidence packet for a task
  armature search   [flags] <query>    Rank symbols and files by name
  armature trace    [flags] <query>    Walk call and import chains
  armature impact   [flags] <query>    Show the blast radius of a change
  armature skeleton [flags] <path>     Skeletonize one file
  armature arch     [flags]            Languages, packages and entry points
  armature stats    [flags]            Node and edge counts
  armature doctor   [flags]            Check the workspace can be indexed

Flags:
  --root <dir>            Where to start looking for the workspace (default: .)
  --max-files <n>         Cap the number of indexed files (default: automatic)
  --fold-threshold <n>    Shortest body worth folding, in lines (default: 5)
  --mode <mode>           max_savings | balanced | max_quality (context only)
  --direction <dir>       out | in | both (trace only)
  --depth <n>             Hops to follow (trace, impact)
  --limit <n>             Maximum hits (search only)
  --json                  Emit raw JSON instead of a summary
`

type options struct {
	root          string
	maxFiles      int
	foldThreshold int
	mode          string
	direction     string
	depth         int
	limit         int
	asJSON        bool
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("armature: ")

	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}

	command := os.Args[1]
	flags := flag.NewFlagSet(command, flag.ExitOnError)
	flags.Usage = func() { fmt.Fprint(os.Stderr, usage) }

	var opts options
	flags.StringVar(&opts.root, "root", ".", "workspace root")
	flags.IntVar(&opts.maxFiles, "max-files", 0, "maximum files to index")
	flags.IntVar(&opts.foldThreshold, "fold-threshold", 0, "shortest foldable body")
	flags.StringVar(&opts.mode, "mode", "balanced", "context budget mode")
	flags.StringVar(&opts.direction, "direction", "out", "trace direction")
	flags.IntVar(&opts.depth, "depth", 0, "hops to follow")
	flags.IntVar(&opts.limit, "limit", 20, "maximum hits")
	flags.BoolVar(&opts.asJSON, "json", false, "emit raw JSON")
	argument := strings.Join(parseInterspersed(flags, os.Args[2:]), " ")

	if err := run(command, argument, opts); err != nil {
		log.Fatal(err)
	}
}

// parseInterspersed lets flags appear after the positional argument, which the
// standard parser stops at. Without this, `search Wallet --limit 8` would take
// "--limit 8" as part of the query.
func parseInterspersed(flags *flag.FlagSet, arguments []string) []string {
	var positional []string
	for {
		if err := flags.Parse(arguments); err != nil {
			os.Exit(2)
		}
		remaining := flags.Args()
		if len(remaining) == 0 {
			return positional
		}
		positional = append(positional, remaining[0])
		arguments = remaining[1:]
	}
}

func run(command, argument string, opts options) error {
	if command == "help" || command == "-h" || command == "--help" {
		fmt.Print(usage)
		return nil
	}

	e, err := engine.New(engine.Options{
		Root:          opts.root,
		MaxFiles:      opts.maxFiles,
		FoldThreshold: opts.foldThreshold,
	})
	if err != nil {
		return err
	}

	if command == "mcp" {
		return serveMCP(e)
	}
	if command == "doctor" {
		return doctor(e, opts)
	}

	report, err := e.Index()
	if err != nil {
		return err
	}
	if command == "index" {
		return emit(opts, report, func() { printIndex(report) })
	}

	switch command {
	case "context":
		if argument == "" {
			return fmt.Errorf("context needs a task description")
		}
		view := e.GetContext(argument, opts.mode)
		return emit(opts, view, func() { printContext(view) })

	case "search":
		if argument == "" {
			return fmt.Errorf("search needs a query")
		}
		hits := e.Search(argument, opts.limit)
		return emit(opts, hits, func() {
			for _, hit := range hits {
				fmt.Printf("%6.1f  %-10s %s:%d  %s\n", hit.Score, hit.Kind, hit.Path, hit.LineRange[0], hit.Name)
			}
		})

	case "trace":
		hops, node, traceErr := e.Trace(argument, opts.direction, opts.depth)
		if traceErr != nil {
			return traceErr
		}
		return emit(opts, hops, func() {
			fmt.Printf("%s (%s)\n", node.Name, node.Path)
			for _, hop := range hops {
				fmt.Printf("  %s%s --%s--> %s  (%s, %s:%d)\n",
					strings.Repeat("  ", hop.Depth-1), hop.From, hop.Via, hop.Name, hop.Confidence, hop.Path, hop.LineRange[0])
			}
		})

	case "impact":
		impact, impactErr := e.AnalyzeImpact(argument, opts.depth)
		if impactErr != nil {
			return impactErr
		}
		return emit(opts, impact, func() {
			fmt.Printf("%s (%s)\n%d files affected, %d of them tests\n",
				impact.Target, impact.TargetPath, len(impact.AffectedFiles), len(impact.TestsAffected))
			for _, path := range impact.AffectedFiles {
				fmt.Printf("  %s\n", path)
			}
		})

	case "skeleton":
		file, skeletonErr := e.FileSkeleton(argument, nil)
		if skeletonErr != nil {
			return skeletonErr
		}
		return emit(opts, file, func() {
			fmt.Printf("// %s — %d tokens, %d folded\n%s\n", file.Path, file.Tokens, len(file.FoldedSymbols), file.Skeleton)
		})

	case "arch":
		arch := e.Architecture()
		return emit(opts, arch, func() { printArchitecture(arch) })

	case "stats":
		stats := e.Stats()
		return emit(opts, stats, func() { printStats(stats) })

	default:
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", command)
	}
}

func serveMCP(e *engine.Engine) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger := log.New(os.Stderr, "armature: ", 0)
	logger.Printf("serving %s over stdio", e.Root())
	return mcp.NewServer(e, logger).Serve(ctx, os.Stdin, os.Stdout)
}

func emit(opts options, payload any, human func()) error {
	if !opts.asJSON {
		human()
		return nil
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(payload)
}

func printIndex(report engine.IndexReport) {
	fmt.Printf("root      %s\nproject   %s\nfiles     %d (%d failed to parse)\nnodes     %d\nedges     %d\nelapsed   %dms\n",
		report.Root, report.ProjectID, report.Files, report.ParseFailures, report.Nodes, report.Edges, report.ElapsedMS)
}

func printContext(view core.ContextView) {
	fmt.Printf("intent      %s\nidentifiers %s\ncoverage    %s\n",
		view.Task.Intent, strings.Join(view.Task.Identifiers, ", "), view.Coverage.Claim)
	fmt.Printf("budget      %d seed + %d fill / %d cap (%s)\n",
		view.Budget.SeedTokens, view.Budget.FillUsed, view.Budget.FillCap, view.Budget.Mode)
	fmt.Printf("reduction   %.1f%% of %d workspace tokens\n", view.ReductionPct, view.WorkspaceTokens)
	fmt.Printf("call cover  %.0f%%\n\nfiles:\n", view.SeedCallCoverage*100)

	for _, file := range view.EvidencePacket.Files {
		marker := " "
		if file.IsSeed {
			marker = "*"
		}
		fmt.Printf(" %s %-60s %6d tok  %2d folded  %s\n", marker, file.Path, file.Tokens, len(file.FoldedSymbols), file.Why)
	}
	if len(view.NextActions) > 0 {
		fmt.Printf("\nnext actions:\n")
		for _, action := range view.NextActions {
			fmt.Printf("  %s(%s) — %s\n", action.Tool, truncate(action.Query, 60), action.Why)
		}
	}
}

func printArchitecture(arch engine.Architecture) {
	fmt.Printf("root %s\n%d files\n\nlanguages:\n", arch.Root, arch.Files)
	for _, language := range sortedByCount(arch.Languages) {
		fmt.Printf("  %-12s %d\n", language.key, language.count)
	}
	fmt.Printf("\npackages:\n")
	for _, pkg := range arch.Packages {
		fmt.Printf("  %-50s %4d  %s\n", pkg.Path, pkg.Files, pkg.Languages)
	}
	if len(arch.EntryPoints) > 0 {
		fmt.Printf("\nentry points:\n")
		for _, entry := range arch.EntryPoints {
			fmt.Printf("  %s\n", entry)
		}
	}
}

func printStats(stats engine.StatsReport) {
	fmt.Printf("project    %s\nindexed    %s (generation %d)\nnodes      %d\nedges      %d\nfiles      %d\nsymbols    %d\nunresolved %d\nopen folds %d\nworkspace  %d tokens\n",
		stats.ProjectID, stats.IndexedAt, stats.Generation, stats.Nodes, stats.Edges,
		stats.Files, stats.Symbols, stats.Unresolved, stats.OpenFolds, stats.WorkspaceTokens)

	fmt.Printf("\nedges by type:\n")
	for _, entry := range sortedByCount(stats.EdgesByType) {
		fmt.Printf("  %-12s %d\n", entry.key, entry.count)
	}
	fmt.Printf("\nedge confidence:\n")
	for _, entry := range sortedByCount(stats.EdgeConfidence) {
		fmt.Printf("  %-12s %d\n", entry.key, entry.count)
	}
}

func doctor(e *engine.Engine, opts options) error {
	fmt.Printf("workspace root   %s\n", e.Root())
	fmt.Printf("languages        %s\n", strings.Join(sorted(parser.Names()), ", "))

	files, err := index.Walk(e.Root(), opts.maxFiles)
	if err != nil {
		return err
	}
	byLanguage := map[string]int{}
	tests := 0
	for _, file := range files {
		byLanguage[file.Language]++
		if file.IsTest {
			tests++
		}
	}
	fmt.Printf("indexable files  %d (%d tests)\n\nby language:\n", len(files), tests)
	for _, entry := range sortedByCount(byLanguage) {
		fmt.Printf("  %-12s %d\n", entry.key, entry.count)
	}
	if len(files) == 0 {
		fmt.Printf("\nNo indexable files found. Point --root at a repository.\n")
	}
	return nil
}

type countEntry struct {
	key   string
	count int
}

func sortedByCount(counts map[string]int) []countEntry {
	out := make([]countEntry, 0, len(counts))
	for key, count := range counts {
		out = append(out, countEntry{key, count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].count != out[j].count {
			return out[i].count > out[j].count
		}
		return out[i].key < out[j].key
	})
	return out
}

func sorted(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	sort.Strings(out)
	return out
}

func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "…"
}
