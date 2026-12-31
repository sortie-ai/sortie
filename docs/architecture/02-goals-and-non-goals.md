## 2. Goals and Non-Goals

### 2.1 Goals

- Poll the issue tracker on a fixed cadence and dispatch work with bounded concurrency.
- Maintain a single authoritative orchestrator state per deployment for dispatch, retries, and reconciliation.
- Create deterministic per-issue workspaces and preserve them across runs.
- Stop active runs when issue state changes make them ineligible.
- Recover from transient failures with exponential backoff.
- Load runtime behavior from a repository-owned `WORKFLOW.md` contract.
- Expose operator-visible observability (at minimum structured logs).
- Survive process restarts without losing retry queues, session metadata, or run history.
- Support pluggable issue tracker adapters without modifying core orchestration logic.
- Support pluggable coding agent runtimes without modifying core orchestration logic.

### 2.2 Non-Goals

- A control plane shared by parties that do not share a trust boundary, or a separately deployed frontend application. Teams and workflows inside one deployment are scopes within one trust boundary, not tenants (Section 3.4).
- Prescribing a specific dashboard or terminal UI implementation.
- General-purpose workflow engine or distributed job scheduler.
- Built-in business logic for how to edit tickets, PRs, or comments. (That logic lives in the workflow prompt and agent tooling.)
- Mandating strong sandbox controls beyond what the coding agent and host OS provide.
- Mandating a single default approval, sandbox, or operator-confirmation posture for all deployments.

