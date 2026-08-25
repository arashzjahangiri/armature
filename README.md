# Armature

**A code context engine for AI coding agents.** Armature indexes a repository
into an in-memory graph of files, symbols, imports, calls and type references,
then answers a plain-language task with an *evidence packet*: the files that
matter, with every untargeted function body collapsed into a reversible one-line
marker.

An armature is the wire skeleton a sculptor builds before adding any clay. That
is what this produces — the structure of your codebase, with the detail left out
until something asks for it.

Written in Go. No cgo, no C toolchain, no external dependencies.

```
prompt
  │
  ▼  identifiers, file hints, intent
seed resolve            ← narrowest scope wins; ambiguity is reported, not guessed
  │
  ▼  seeds always ship, skeletonized
fill connectors         ← ranked by imports, calls and type use, under a budget
  │
  ▼
evidence packet → agent
  │
  └─ expand_fold restores any body verbatim
```

On a 72k-token C# service, a typical packet is ~4.5k tokens — a **94% reduction**
— while still carrying 100% of the files the seed calls into.

## Why

An agent working in a large repository has two bad options: dump whole files
into the context window and pay for thousands of tokens of irrelevant code, or
grep around and miss the thing that actually matters. Armature gives it a third:
a packet that keeps every signature visible so the agent can see the shape of
the code, folds the bodies it did not ask about, and hands back any body on
request. Nothing is discarded — only deferred.

## Install

Requires Go 1.24+.

```sh
go install github.com/arashzjahangiri/armature/cmd/armature@latest
```

Or from a clone:

```sh
go build -o armature ./cmd/armature
```

## Use it from an agent (MCP)

The server speaks JSON-RPC 2.0 over stdio, which is what Claude Code, Cursor,
Cline, Windsurf and Zed launch.

```json
{
  "mcpServers": {
    "armature": {
      "command": "/path/to/armature",
      "args": ["mcp", "--root", "/path/to/your/repo"]
    }
  }
}
```

Indexing starts immediately in the background; `initialize` returns straight
away and the first tool call blocks until the index is ready.

Claude Code can register it from the command line instead:

```sh
claude mcp add armature -- /path/to/armature mcp --root /path/to/your/repo
```

On Windows PowerShell that form fails with `unknown option '--root'`, because
PowerShell consumes the `--` separator before the CLI sees it. Use the JSON
form there, which is unaffected:

```powershell
claude mcp add-json armature '{"command":"C:\\path\\to\\armature.exe","args":["mcp","--root","C:\\path\\to\\your\\repo"]}'
```

### Agent loop

```
armature_get_context(task_description)
  → need a folded body?      armature_expand_fold(fold_id)
  → need the callers?        armature_trace(query, direction="in")
  → coverage was partial?    armature_search_symbols(query)
```

| Tool | Returns |
| :--- | :--- |
| `armature_get_context` | Evidence packet. Start here. |
| `armature_expand_fold` | The original body behind a fold marker |
| `armature_get_file_skeleton` | One file, folded, with chosen symbols kept open |
| `armature_search_symbols` | Ranked symbol and file hits |
| `armature_get_dependencies` | Typed neighbours of a symbol or file |
| `armature_trace` | Call and import chains, in / out / both |
| `armature_analyze_impact` | Blast radius of a change |
| `armature_get_architecture` | Languages, packages, entry points |
| `armature_get_stats` | Node and edge counts, edge confidence |

`activate_context`, `expand_context` and `search_context` are accepted as
aliases for the first, second and fourth of these. They resolve but are not
advertised in `tools/list`.

## Use it from the terminal

```sh
armature index    --root ../my-repo
armature context  --root ../my-repo "fix the balance check in FetchBalanceAsync"
armature search   --root ../my-repo Wallet --limit 10
armature trace    --root ../my-repo FetchBalanceAsync --direction in --depth 3
armature impact   --root ../my-repo WalletStore
armature skeleton --root ../my-repo Services/WalletStore.cs
armature arch     --root ../my-repo
armature doctor   --root ../my-repo
```

Add `--json` to any command for the raw payload an agent would see.

Sample `context` output:

```
intent      fix
identifiers FetchBalanceAsync
coverage    no_recorded_gap
budget      609 seed + 3896 fill / 5000 cap (balanced)
reduction   93.7% of 71828 workspace tokens
call cover  100%

files:
 * Interaction/WalletHttpClient.cs            396 tok   0 folded  seed: FetchBalanceAsync
 * Domain/Models/Balance.cs                   213 tok   0 folded  seed
   Domain/Models/BaseBalance.cs               626 tok   4 folded  connector: called by a seed
   Interaction/IWalletHttpClient.cs          1005 tok   0 folded  connector: calls a seed
   Domain/Services/CurrencyTransactionService.cs  2007 tok  4 folded  connector: calls a seed
```

## Fold markers

An untargeted body becomes a single comment in the file's own comment syntax:

```go
func newCodeMask(src []byte, o scanOpts) *codeMask {
	/* [armature:fold:fold_newcodemask_1 | 33 lines folded | func newCodeMask(src []byte, o scanOpts) *codeMask] */
}
```

The signature, the doc comment and the closing brace stay, so the skeleton is
still valid source. Pass the id to `armature_expand_fold` to get the body back
byte for byte. Fold ids live for the whole session and survive a reindex of the
same workspace; only switching projects clears them.

## Design commitments

These are the properties the tests actually enforce.

**Structural honesty.** A call edge is `proven` only when exactly one candidate
exists in the narrowest scope that has any — same file, then imported files,
then same directory. If that scope holds several namesakes, the reference is
recorded in `unresolved` rather than attached to all of them. A name defined
nowhere in the workspace is external and is passed over in silence, not reported
as a failure.

**Reversible folds.** Every fold is registered before its marker is written.
Nothing is discarded to save tokens.

**Real budgets.** Seed files always ship. `max_savings` adds 0 connector tokens,
`balanced` 5,000, `max_quality` 16,000, and the packet reports `seed_tokens`,
`fill_used` and `fill_cap` so the number can be checked. A task that mentions
auth, payments or secrets is upgraded to `max_quality` whatever the caller asked
for.

**Honest coverage.** `coverage.claim` is one of five values:

| claim | meaning |
| :--- | :--- |
| `no_recorded_gap` | every identifier the prompt named resolved |
| `partial` | some resolved, some did not; the misses are in `seeds_missed` |
| `speculative_seeds` | the prompt named no identifier; every seed is a plain word the index happened to recognise |
| `no_seed_resolved` | the prompt named identifiers and none of them resolved |
| `no_identifiers` | the prompt named nothing this workspace declares |

`speculative_seeds` exists because an empty `seeds_missed` list is not evidence
of completeness. A prompt phrased entirely in prose names nothing, so it can
miss nothing, and claiming no recorded gap there reported the packets built on
the least evidence as the most complete. Seeds carry a `speculative` flag saying
which of them the caller actually asked for by name.

`next_actions` tells the agent to search whenever the claim is not
`no_recorded_gap`, and a packet that ends up with no files at all always says
so. A fallback file is never presented as an answer: it is labelled as a
fallback in the file's `why`, and the claim still reports the miss.

**Name search widens a guessed packet.** Fill walks the graph outwards from the
seeds, so it can only reach what a seed already touches. A prose request
resolves to whatever data model shares a word with it, whose neighbours are
other data models, and the files that do the work are unreachable — the walk
runs dry with most of the budget unspent. When the claim is
`speculative_seeds`, the files matching the prompt by name are offered to fill
as well, scored below every real edge so they compete for what is left rather
than displacing the neighbourhood. They are labelled `matches the prompt by
name` in the file's `why`.

An empty packet reports `reduction_pct` and `seed_call_coverage` of 0 rather
than the vacuous 100% that "nothing shipped" would otherwise produce.

**Typed coupling.** A `references` edge records one type depending on another —
a field or property type, a parameter type, a base type, a generic argument.
In a codebase built on dependency injection that, and not a call, is most of
the real coupling, so `analyze_impact` on a class or an interface depends on it.
A reference only ever attaches to a class, under the same narrowest-scope rule
as a call.

**Safe workspace.** Indexing walks up to a `.git`, `go.mod`, `package.json`,
`*.sln` or similar marker and refuses to index a home directory or a drive root.

## Languages

| Language | Extractor |
| :--- | :--- |
| Go | `go/parser` — exact AST spans, with a lexical fallback for files that do not compile |
| C#, TypeScript/JS, Python, Java/Kotlin, PHP | Lexical: patterns propose declarations, a code mask plus real brace or indentation matching decides where they end |

The lexical extractors build a byte mask of what is genuinely code first, so an
identifier inside a string, a comment, a C# verbatim string or a Python
docstring never becomes a symbol or a call edge.

Adding a language is a `parser.Register(Language{...})` call in
`internal/parser/languages.go` — data, not a branch in an engine. Nothing in the
graph, packet or MCP layers knows the list.

Validated against real repositories in Go and C#. TypeScript, Python, Java and
PHP are covered by unit tests but have not yet been run against a large
production codebase.

### Why not tree-sitter

Every Go tree-sitter binding requires cgo, and this was built where no C
toolchain was available. `Extractor` is a one-method interface and `Register`
lets a later registration win, so a tree-sitter backend can be added behind a
build tag without touching anything downstream. That is the plan — see below.

## Roadmap

Ordered roughly by how much each would improve packet quality per unit of work.

**1. Tree-sitter extractors behind a build tag.** The lexical extractors are
good but not exact; a real grammar would fix the residual span and call-site
errors in C# and TypeScript, and make new languages cheap. `Extractor` and
`Register` already exist for this. Default build stays pure Go.

**2. Feedback and learning.** `armature_record_feedback(task_success,
touched_nodes)` to reinforce the edges an agent actually used after a successful
edit, so co-edited files start surfacing together. Today the packet is
deterministic: the same prompt always produces the same output. This is the
single biggest quality lever left on the table.

**3. Incremental reindex.** Watch the workspace and reparse only changed files
instead of rebuilding the mesh. Content hashes are already stored per file; the
graph needs node eviction and edge invalidation to use them.

**4. Persistent index.** Serialise the mesh to `.armature/` so a cold start on a
large monorepo does not re-parse everything. Generation counters are in place.

**5. Better connector selection.** Today it is a one-hop score over imports and
calls. A Steiner-tree style pass over the seed neighbourhood would find the
cheapest chain that connects several seeds at once, rather than ranking each
seed's neighbours independently. Worth doing only once there are benchmarks to
prove it beats the simple version.

**6. Retrieval benchmarks.** A gold set of (task, files-that-should-be-in-the-packet)
pairs across a few real repositories, so changes to ranking can be measured
instead of eyeballed. Should arguably come before items 1 and 5.

**7. Symbol-level packets.** Ship individual functions rather than whole
skeletonized files when a task is narrow, cutting the seed cost further.

**8. Framework awareness.** Recognise controllers, DI registrations, routes and
migrations so an ASP.NET or Spring endpoint resolves from its route string, not
just its method name.

**9. Prefetch cache** for expand_fold and the likely next packet, and a local
HTTP/SSE endpoint for inspecting the live graph.

## Layout

```
cmd/armature         CLI and MCP entry point
internal/core        Ids, node and edge types, token counter, view types
internal/index       Root detection, workspace walk, file budget
internal/parser      Language registry, code mask, extractors
internal/graph       Ingest, resolve, search, trace
internal/task        Prompt → intent and identifiers
internal/router      Quality gate
internal/packet      Skeletonizer, fold registry, packet builder
internal/engine      Lifecycle; everything above is wired here
internal/mcp         JSON-RPC 2.0 over stdio
```

## Tests

```sh
go test ./...
```

Covers span accuracy per language, code-mask filtering, the resolver's
proven / ambiguous / external branches, fold round-tripping and id stability,
and end-to-end packet construction against a temporary workspace.

## Licence

MIT.
