# sortie

An agent orchestrator that ships as one statically-linked binary with no runtime dependencies. Most of its structure is enforced by convention rather than by the compiler: `go build` accepts every layering violation listed below.

## Commands

`make help` lists the build, test, and lint targets; they carry the flags CI uses, so prefer one when it fits. Calling the Go toolchain directly is fine when no target does what you need.

## Gotchas

- **Go resolves through the asdf shim** at `~/.asdf/shims/go`. Overriding `GOPATH`, `GOMODCACHE` or the binary path breaks the pinned toolchain; `GOFLAGS` is not such an override and is allowed.
- **Symphony is prior art, not a template.** Sortie derives from OpenAI Symphony but diverges intentionally. Do not port Symphony patterns or Elixir idioms.
- **Generic naming in core code.** Use `agent_*`, `tracker_*`, `session_*` in orchestrator core. Never `jira_*`, `claude_*`, `codex_*` outside their adapter packages.
- **The orchestrator resolves adapters by `kind` through `internal/registry`.** Importing a package that registers a kind in its `init()` is a layering violation there even though `go build` accepts it; a package alongside it that registers none may be imported directly. `cmd/sortie` blank-imports every kind package solely to trigger that registration.
- **`internal/scm/` is an adapter family.** Apply the same boundary rules as `internal/tracker/*/`: no cross-adapter imports, must not import the orchestrator, normalize external responses to domain types at the boundary.
- **Shared adapter helpers go in an `internal/` package named for the concern it serves**, never duplicated per adapter and never in `internal/domain/`. Logic scoped to one adapter family nests under that family instead.
- **Integration tests are env-gated** by a per-adapter `SORTIE_<ADAPTER>_TEST=1`. Without the gate set they must skip cleanly — never fail.
- **Tests wait on events, never on a clock.** A test stops the code after its readiness or completion signal (for `run()`, `runUntilStarted` on the `startupDone` hook), never by handing it a short deadline, and proves a fast path by its result or under `testing/synctest`, not by timing it. Every wait goes through `internal/waittest`: `HangGuard` is the one hang guard, and a live suite passes its measured bound to the same waits, shortened through `waittest.Within` so a hung step fails its own test before the binary's `-timeout` ends every test. No `time.Sleep` for ordering. A raised timeout or a rerun job does not fix a flake.
- **`workflow.Manager.Reload()` is fail-safe.** On parse or validation error the previous `currentConfig` and `currentPrompt` are retained and `LastLoadError()` reports the failure. Preserve that invariant; never `os.Exit` on a bad WORKFLOW.md.
- **Prompt templates render with `Option("missingkey=error")`.** Adding a template variable without wiring its data field is a runtime error, not an empty string.
- **The dashboard draws structure with layout, never with characters.** No Unicode arrows, check marks, bullets or box glyphs to connect or mark values (`a → b`, `✓ done`). A middle dot separates only the parts of one metadata line, and only through `Parts`; anywhere else a column, a second line, a chip or a stepper carries the split. Glyphs come from `web/src/components/icons.tsx`.
- **The dashboard's build output under `internal/server/ui/dist` is committed.** `make ui-build` regenerates it from `web/`; commit it with the sources it was built from, and resolve a conflict in it by rebuilding, never by hand.

## Boundaries

### Always

- Read the document your task touches before implementing; `docs/README.md` names it. Drift from the spec is a bug.
- Implement adapter integrations as new packages behind the existing Go interface — additive only. When a shared mechanism lacks what the adapter needs, extend it with an optional hook (for a per-turn kind, an `agentcore.ForkPerTurnHooks` field) instead of copying it.
- Keep documentation true in the same change. Whenever a spec, plan or code change alters the API or behavior, find every document it makes wrong and correct it there, whether or not the task mentions docs. `CHANGELOG.md` counts. Accepted ADRs in `docs/decisions/*.md` keep their Ask-first protection: report them as stale instead of editing them.
- State each rule once, in the document `docs/README.md` names for its subject. Rewrite the sentence or table row that is no longer true instead of adding one beside it, and remove what the change makes obsolete. Anywhere else, write at most one sentence with a link and without the default, limit or condition. If you find a second full copy of the rule you are changing, replace it with the link in the same change.
- Keep documents readable in parts: one subject per file, aim under 20 KB and never over 40 KB, one idea per paragraph or list item, aim under 100 words and split above 150. No paragraphs in table cells, and no numbers in file names or headings.

### Ask first

- Any change to `docs/decisions/*.md`.
- Adding a dependency beyond what the architecture specifies.

### Never

- Discard, revert, reset, stash, or reformat uncommitted changes outside your current task's file set - the working tree may hold the user's or a parallel agent's work (see the working-agreement rule).
- Use CGo or any library requiring a C toolchain. It breaks the single-binary deployment model.
- Put integration-specific logic (Jira field names, Claude Code CLI flags) in orchestrator core packages.
- Weaken workspace path containment, workspace-key sanitization, or cwd validation before agent launch. These are security boundaries.
- Reference a Markdown page of this repository from source code, from anything the program prints or serves (messages, `docs/openapi.json`, generated pages, the dashboard), or from a file a client copies (`examples/`). Comments also never cite a section number, an ADR number, or a ticket ID. Say the fact itself, or link to the published documentation where a client needs more.
- Downgrade the `go` directive in `go.mod`, or add or modify `toolchain` directives, unless explicitly asked.

## Reference docs

Consult these for the area you are working on, not as a blanket prerequisite:

- `docs/README.md` - the only index of the specification, settings, contracts and adapter notes: one line per document. Open the document it names for your task. The document wins over its index line.
- `docs/decisions/*.md` - accepted ADRs. Read when discussing or revising a prior design choice.
- `RELEASING.md` - the ordered checklist for cutting a release.
