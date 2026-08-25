package mcp

import (
	"fmt"

	"github.com/arashzjahangiri/armature/internal/engine"
	"github.com/arashzjahangiri/armature/internal/graph"
)

// Tool is one callable exposed to the client.
type Tool struct {
	Name        string                                  `json:"name"`
	Description string                                  `json:"description"`
	InputSchema map[string]any                          `json:"inputSchema"`
	Aliases     []string                                `json:"-"`
	Handle      func(*engine.Engine, args) (any, error) `json:"-"`
}

func object(properties map[string]any, required ...string) map[string]any {
	// Both must marshal as empty JSON objects/arrays rather than null: a
	// client validating inputSchema rejects the whole tools/list otherwise.
	if properties == nil {
		properties = map[string]any{}
	}
	if required == nil {
		required = []string{}
	}
	return map[string]any{
		"type":       "object",
		"properties": properties,
		"required":   required,
	}
}

func stringProp(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func intProp(description string, def int) map[string]any {
	return map[string]any{"type": "integer", "description": description, "default": def}
}

// tools is the whole surface of the server. Aliases exist for clients that
// were written against the original tool names.
func tools() []Tool {
	return []Tool{
		{
			Name: "armature_get_context",
			Description: "Start here. Returns a task-conditioned evidence packet: the files that matter for the task, " +
				"skeletonized so untargeted function bodies collapse into reversible [armature:fold:...] markers. " +
				"Read `coverage` before trusting it, and follow `next_actions`.",
			InputSchema: object(map[string]any{
				"task_description": stringProp("What you are trying to do, in plain language. Name the symbols and files you already know about."),
				"mode":             stringProp("max_savings | balanced (default) | max_quality. Critical tasks are upgraded automatically."),
			}, "task_description"),
			Aliases: []string{"activate_context"},
			Handle: func(e *engine.Engine, a args) (any, error) {
				prompt := a.str("task_description", "prompt", "task", "query")
				if prompt == "" {
					return nil, fmt.Errorf("task_description is required")
				}
				return e.GetContext(prompt, a.str("mode")), nil
			},
		},
		{
			Name:        "armature_expand_fold",
			Description: "Return the original body behind a [armature:fold:...] marker. Pass the fold_id printed in the marker.",
			InputSchema: object(map[string]any{
				"fold_id": stringProp("The id from the fold marker, e.g. fold_handle_payment_1."),
				"node_id": stringProp("Alternative to fold_id: the graph node id of the folded symbol."),
				"reason":  stringProp("Optional note on why the body is needed."),
			}),
			Aliases: []string{"expand_context"},
			Handle: func(e *engine.Engine, a args) (any, error) {
				return e.ExpandFold(a.str("fold_id"), a.str("node_id"))
			},
		},
		{
			Name:        "armature_get_file_skeleton",
			Description: "Skeletonize one named file, keeping the listed symbols fully expanded.",
			InputSchema: object(map[string]any{
				"file_path":      stringProp("Workspace-relative path, or any unambiguous suffix of one."),
				"active_symbols": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Symbols to leave unfolded."},
			}, "file_path"),
			Handle: func(e *engine.Engine, a args) (any, error) {
				path := a.str("file_path", "path", "file")
				if path == "" {
					return nil, fmt.Errorf("file_path is required")
				}
				return e.FileSkeleton(path, a.strings("active_symbols"))
			},
		},
		{
			Name:        "armature_search_symbols",
			Description: "Rank symbols and files by name. Use when get_context reports partial or no_seed_resolved coverage.",
			InputSchema: object(map[string]any{
				"query": stringProp("Symbol or file name fragment."),
				"limit": intProp("Maximum hits.", 20),
			}, "query"),
			Aliases: []string{"search_context"},
			Handle: func(e *engine.Engine, a args) (any, error) {
				query := a.str("query", "q", "name")
				if query == "" {
					return nil, fmt.Errorf("query is required")
				}
				return map[string]any{"query": query, "hits": e.Search(query, a.integer("limit", 20))}, nil
			},
		},
		{
			Name:        "armature_get_dependencies",
			Description: "List the typed neighbours of a symbol or file: what it imports, what it calls, and what reaches it.",
			InputSchema: object(map[string]any{
				"query": stringProp("Symbol name or file path."),
			}, "query"),
			Handle: func(e *engine.Engine, a args) (any, error) {
				query := a.str("query", "name", "path", "file_path")
				if query == "" {
					return nil, fmt.Errorf("query is required")
				}
				neighbors, node, err := e.Dependencies(query)
				if err != nil {
					return nil, err
				}
				return map[string]any{"target": node.Name, "target_path": node.Path, "neighbors": neighbors}, nil
			},
		},
		{
			Name:        "armature_trace",
			Description: "Walk call and import chains from a symbol or file. direction=out is what it reaches, in is who reaches it.",
			InputSchema: object(map[string]any{
				"query":     stringProp("Symbol name or file path."),
				"direction": stringProp("out (default) | in | both."),
				"depth":     intProp("How many hops to follow.", 2),
			}, "query"),
			Handle: func(e *engine.Engine, a args) (any, error) {
				query := a.str("query", "name", "path")
				if query == "" {
					return nil, fmt.Errorf("query is required")
				}
				hops, node, err := e.Trace(query, a.str("direction"), a.integer("depth", 2))
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"target":      node.Name,
					"target_path": node.Path,
					"direction":   string(graph.ParseDirection(a.str("direction"))),
					"hops":        hops,
				}, nil
			},
		},
		{
			Name:        "armature_analyze_impact",
			Description: "Blast radius: which files and tests are downstream of a change to this symbol.",
			InputSchema: object(map[string]any{
				"query": stringProp("Symbol name or file path."),
				"depth": intProp("How many hops of callers to follow.", 3),
			}, "query"),
			Handle: func(e *engine.Engine, a args) (any, error) {
				query := a.str("query", "name", "path")
				if query == "" {
					return nil, fmt.Errorf("query is required")
				}
				return e.AnalyzeImpact(query, a.integer("depth", 3))
			},
		},
		{
			Name:        "armature_get_architecture",
			Description: "Languages, packages and entry points of the indexed workspace.",
			InputSchema: object(nil),
			Handle: func(e *engine.Engine, _ args) (any, error) {
				return e.Architecture(), nil
			},
		},
		{
			Name:        "armature_get_stats",
			Description: "Node and edge counts, edge confidence breakdown, and when the index was last built.",
			InputSchema: object(nil),
			Handle: func(e *engine.Engine, _ args) (any, error) {
				return e.Stats(), nil
			},
		},
	}
}
