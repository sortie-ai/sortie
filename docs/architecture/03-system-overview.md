## 3. System Overview

### 3.1 Main Components

1. `Workflow Loader`
   - Reads `WORKFLOW.md`.
   - Parses YAML front matter and prompt body.
   - Returns `{config, prompt_template}`.

2. `Config Layer`
   - Reads the process-level configuration, which owns the process-wide settings (the store, the HTTP server, logging, the workflows with their scopes, and the deployment-wide caps). A deployment with one workflow and no process-level file reads these settings from that workflow's front matter.
   - Exposes typed getters for workflow config values.
   - Applies defaults and environment variable indirection.
   - Performs validation used by the orchestrator before dispatch.

3. `Issue Tracker Client`
   - Adapter interface over one or more issue trackers.
   - Fetches candidate issues in active states.
   - Fetches current states for specific issue IDs (reconciliation).
   - Fetches terminal-state issues during startup cleanup.
   - Normalizes tracker payloads into a stable issue model regardless of the underlying tracker.

4. `Orchestrator`
   - Owns the poll tick.
   - Owns the authoritative runtime state, backed by the deployment's store for durability. It is the deployment's coordinator, the only writer of that store while it runs; an administration command writes identity records only while no coordinator runs (Section 3.4).
   - Decides which issues to dispatch, retry, stop, or release.
   - Tracks session metrics and retry queue state.

5. `Workspace Manager`
   - Maps issue identifiers to workspace paths.
   - Ensures per-issue workspace directories exist.
   - Runs workspace lifecycle hooks.
   - Cleans workspaces for terminal issues, and removes workspaces whose recorded activity has aged past the configured retention window when that opt-in bound is enabled.

6. `Agent Runner`
   - Creates workspace.
   - Builds prompt from issue + workflow template.
   - Launches the coding agent session via the configured agent adapter.
   - Relays agent updates back to the orchestrator.
   - Optionally runs a bounded self-review loop after the coding turn loop completes: configurable verification commands, workspace diff generation, and structured agent feedback for iterative fix cycles. Opt-in; disabled by default.

7. `Persistence Layer`
   - The deployment's store for retry queues, session metadata, workspace registry, token accounting, run history, and identity. It is an embedded SQLite file by default, or a PostgreSQL database the operator selects (Section 19).
   - Enables restart recovery without data loss.

8. `Status Surface`
   - Presents human-readable runtime status (terminal output, dashboard, or other operator-facing view).
   - Enabled by default when a port is configured; not required for orchestrator correctness.

9. `Logging`
   - Emits structured runtime logs to one or more configured sinks.

10. `CI Status Provider`
    - Fetches CI pipeline status for a given git ref.
    - Returns a normalized result including aggregate status, individual check runs, and an optional truncated log excerpt from the first failing check.
    - Read-only, single-method contract (`FetchCIStatus`); does not manage CI pipelines or trigger builds.
    - Activated by `reactions.ci_failure.provider` presence in workflow front matter.

11. `SCM Adapter`
    - Provides read and write access to SCM platform features beyond CI status: human and bot PR review comment fetching, review state queries, merge precondition reads, label-event journal reads, orchestrator-driven PR merge with optional branch deletion, and label removal.
    - Read-write, multi-method contract (`FetchPendingReviews`, `FetchBotReviewComments`, `GetReviewDecision`, `GetCIStatus`, `GetMergeability`, `MergePR`, `DeleteBranch`, `ListLabelEvents`, `RemoveLabel`). The write methods are exercised by two reactions only: the auto-merge reaction performs the merge and the optional branch deletion, and the label-command reactions retract a consumed command label. The merge-completion reaction (Section 11G) reads merge state through this adapter and writes nothing through it.
    - Surfaces an additional error kind, `ErrSCMConflict`, for HTTP 405 and HTTP 409 responses from the merge endpoint (precondition raced, branch protection refused, or PR already merged).
    - Activated by `reactions.review_comments.provider` or `reactions.auto_merge.provider` presence in workflow front matter. Auto-merge activation requires the provider token to carry `pull_requests:write` and, when branch deletion is enabled, `contents:write`.
    - Distinct from CI Status Provider: the CI provider queries pipeline status for a git ref; the SCM adapter queries PR-level data (reviews, comments, mergeability) and performs the merge call for a pull request number.

### 3.2 Abstraction Levels

Sortie is organized into these layers:

1. `Policy Layer` (repo-defined)
   - `WORKFLOW.md` prompt body.
   - Team-specific rules for ticket handling, validation, and handoff.

2. `Configuration Layer` (typed getters)
   - Parses front matter into typed runtime settings.
   - Handles defaults, environment tokens, and path normalization.

3. `Coordination Layer` (orchestrator)
   - Polling loop, issue eligibility, concurrency, retries, reconciliation.

4. `Execution Layer` (workspace + agent subprocess)
   - Filesystem lifecycle, workspace preparation, coding-agent protocol.

5. `Integration Layer` (tracker adapters, agent adapters, CI status providers, and SCM adapters)
   - API calls and normalization for tracker data; session lifecycle for agent runtimes; CI pipeline status queries; PR review comment fetching.
   - Multiple adapters per dimension: tracker adapters (Jira, GitHub, GitLab, Gitea, Linear, …), agent adapters (Claude Code, Codex CLI, …), CI status providers (GitHub, Gitea, GitLab, …), and SCM adapters (GitHub, Gitea, GitLab, …).

6. `Observability Layer` (logs + status surface)
   - Operator visibility into orchestrator and agent behavior.

### 3.3 External Dependencies

This section names what the system depends on outside its own process, by role. Concrete library choices are recorded in the decision records, not here, because a name repeated in two places rots in one of them.

- Issue tracker API, reached through whichever tracker adapter the `tracker.kind` names. Each adapter carries its own protocol and dialect; the core depends on the contract in Section 11, not on any one vendor.
- Local filesystem for workspaces and logs.
- Optional workspace population tooling, for example a version-control client invoked from a hook.
- Coding agent CLI or executable, reached through the configured agent adapter.
- Host environment authentication for the issue tracker and the coding agent.
- SQL storage, embedded and in-process with no external server by default, or a PostgreSQL server the operator selects as the store. See ADR-0002 and ADR-0045.
- Filesystem event notification, for live reload of the workflow file. Pure Go, no CGo, no external daemon. See ADR-0006.
- Metrics exposition, for the Prometheus scrape endpoint when the HTTP server is enabled. Pure Go; it does not require an external metrics server to be present. See ADR-0008.
- CI platform API, reached through whichever CI status provider is configured. Required only when CI feedback is configured.
- Source-control platform API, reached through whichever SCM adapter is configured. Required only when a reaction that observes or writes to a pull request is configured.

### 3.4 Deployment Model

A deployment is one store and one active coordinator. The coordinator is the orchestrator process. It polls, claims, dispatches, retries, and reconciles for every workflow of the deployment, and it is the only process that writes the store while it runs. While no coordinator runs, an administration command MAY write identity records, and it holds the same single-writer guard while it does. A single Sortie process with no remote execution configured is a deployment whose coordinator is also its only execution host. See ADR-0045.

- **Scope tree.** Every record belongs to a scope. The deployment scope is the root, team scopes sit below it, and workflow scopes below those. A default team scope always exists, so a deployment that names no team behaves as one with a single team, and an API route without a scope means the default scope. Caps, spend budgets, secret references, host pools, and role bindings attach to scopes.
- **Workflow identifier.** Each workflow has an identifier generated once when the workflow is first registered and persisted in the store. It is globally unique and never derived from the workflow file's name or path. A starting process finds it by comparing its tracker project, workflow path, and issue filter with what the store recorded, and no single one of these facts decides. A workflow the store does not know gets a new identifier and starts with empty state of its own. Every issue-keyed record carries it, so workflows whose trackers number issues identically never share a row, and issue records of different deployments never collide. A merge of stores remaps only store-local keys and recomputes derived totals.
- **Trust boundary.** The deployment boundary is the trust boundary. Everything in one deployment shares the coordinator, which holds every scope's tracker and forge credentials, one store administrator, one upgrade, and one fault domain. An organization runs one deployment and splits into several only where a group's credentials or data must stay out of another group's reach, where its upgrade schedule or fault domain must be independent, or where its network cannot reach the shared coordinator.
- **Execution hosts.** Agent sessions run on execution hosts, which are the coordinator's own host, SSH hosts (Appendix A), and resident workers. An execution host MUST NOT write the store or hold the writer lease; every fact it produces reaches the store through the coordinator, and a process on an execution host that reads the store opens it as a reader. Each dispatched session has an execution lease, a store row naming the host that holds it. A lease on a session the coordinator supervises itself has no expiry; the coordinator's writer lease fences it. Where a standby is declared, a coordinator that cannot renew its writer lease MUST stop every session it supervises before that lease can expire, and a standby that takes over treats every lease without expiry from the previous coordinator as ended. A coordinator paused past its writer lease can still overlap its successor until it resumes, finds the lease lost, and stops its sessions; in that window the lease generation rejects its store writes, but nothing stops its agents from acting on the tracker or forge. A resident worker's lease expires unless the worker's heartbeat renews it, and an expired lease returns the issue to dispatch. A resident worker MAY open the connection to its coordinator when the coordinator cannot route into the worker's network; the coordinator never requires a route into a worker's network. That channel is internal to the deployment and is not a push to an aggregator.
- **Standby.** There is never more than one active coordinator per store, and a second one refuses to start. On a PostgreSQL store an operator MAY declare a second coordinator a standby, which waits and takes over when the active coordinator's writer lease expires (Section 19.4).
- **Across deployments.** A hub, a separate process with its own inventory store, gives a view across deployments by pull, meaning that the hub opens the connection and starts every request and the deployment only answers. The hub reads each deployment through its public API, forwards operator actions through the same API, and never opens a deployment's store. A deployment never opens a connection to a hub or any other aggregator, and exposes a stable deployment identity on its existing surfaces. An unreachable deployment shows as stale since its last successful read.
