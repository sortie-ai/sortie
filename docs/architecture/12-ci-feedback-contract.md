## 11A. CI Feedback Contract

This section defines the CI status provider interface and the orchestrator's CI feedback loop. The CI feedback system is a read-only integration: it queries CI pipeline status for git refs and injects failure context into agent continuation prompts. It does not trigger builds, manage pipelines, or write CI configuration.

### Naming convention

CI status providers use the `*Provider` suffix rather than `*Adapter`. The distinction is intentional: a provider is a read-only, single-method contract (`FetchCIStatus`), while an adapter (tracker, agent) manages a full lifecycle with multiple operations and bidirectional state. The naming signals to implementers that the contract surface is minimal.

### 11A.1 CIStatusProvider interface

```go
type CIStatusProvider interface {
    FetchCIStatus(ctx context.Context, owner, repo, ref string) (CIResult, error)
}
```

- `owner` and `repo` name the repository the pull request lives in. The orchestrator takes them from the SCM metadata carried in the reaction's data, never from the tracker project, because issues may be tracked in one repository while pull requests open in another. A provider reads only the repository named on the call; any `project` in its configuration is ignored.
- `ref` is a git ref string (branch name or commit SHA). Adapters that require a full commit SHA MUST resolve branch names to SHAs internally.
- Returns a `CIResult` on success or a `*CIError` on failure. All error categories are non-fatal from the orchestrator's perspective.
- Implementations MUST be safe for concurrent use. The orchestrator's reconcile loop may call `FetchCIStatus` for multiple workspaces concurrently.

### 11A.2 CIResult structure

```text
CIResult:
  status:        CIStatus         # aggregate pipeline status
  check_runs:    []CheckRun       # individual check runs
  log_excerpt:   string           # failing step's output from first failing check, or the end of its job log
  failing_count: int              # precomputed count of failing check runs
  ref:           string           # echoed git ref for observability
```

`CIStatus` is an enum with three values:

| Value | Meaning |
|-------|---------|
| `pending` | CI checks are still running, no checks have been reported, or a completed check concluded `cancelled` while no check is failing. |
| `passing` | All checks completed successfully. |
| `failing` | At least one check completed with a failure or timed-out conclusion. |

Two completed conclusions are failing: `failure` and `timed_out`. A completed check whose conclusion is `cancelled` reached no result, so it is neither a passing nor a failing statement about the commit: it withholds a passing verdict without asserting a failing one. A `neutral` or `skipped` conclusion is non-failing, and an unmappable platform conclusion maps to `pending`, which is also non-failing. The aggregate answers in that order: failing when any run's conclusion is `failure` or `timed_out`; otherwise pending when a run has not completed or a completed run concluded `cancelled`; otherwise passing. A completed run carrying a `pending` conclusion still counts toward `passing`.

Every forge that exposes both a CI provider and a source-control merge-gate read applies this one aggregation rule, so neither reader can invent its own definition of failing. Only the GitHub and GitLab adapters can produce a `cancelled` conclusion; Gitea's commit-status vocabulary has no equivalent, so the shared rule governs a case two of the three adapters can reach. The two readers can still reach different verdicts when they read different signals: on GitHub the CI provider reads check runs only, while the merge gate reads the combined commit status as well, so a commit whose sole failing signal is a legacy commit status is passing to one and failing to the other. On GitLab the CI provider derives its verdict from the normalized run set. The merge gate answers from the platform's own pipeline aggregate for every status except a pipeline blocked on a manual action, which is the one status resolved from that pipeline's own job set; a `canceled` pipeline answers pending, withholding green without asserting failure, in step with what a cancelled conclusion does to the aggregate. What remains is the shape where the platform reports a settled, non-failing pipeline that carries no run at all: the merge gate answers from the aggregate, and the CI provider answers `pending` from an empty run set.

The two readers are also addressed differently, which is a second reason their answers can differ. `SCMAdapter.GetCIStatus` takes a pull-request identity (`prNumber`, `owner`, `repo`). On GitLab the merge gate answers from the head pipeline only when that pipeline describes the pull request's current head, and defers otherwise; `CIStatusProvider.FetchCIStatus` takes the pull request's repository and a caller-supplied ref string and answers about that ref, which may no longer be the pull request's head.

Each `CheckRun` contains:

- `name`: check name as defined by the CI platform (e.g. `test`, `lint`, `build`).
- `status`: execution status (`queued`, `in_progress`, `completed`).
- `conclusion`: normalized outcome (`success`, `failure`, `cancelled`, `timed_out`, `neutral`, `skipped`, `pending`). Meaningful only when status is `completed`. Unknown or unmappable platform conclusions map to `pending`.
- `details_url`: web URL to the check run's detail page. Empty string when unavailable.

`log_excerpt` handling:

- The excerpt is the output of the failing step of the first failing check, or the end of that check's job log when the step cannot be located. A log-derived excerpt opens with one Sortie note line saying which: the failing step's name, the same with a remark that other steps ran at the same time and their output is interleaved, the failing step could not be located and these are the last lines of the job log, or the failing step could not be located and the log was not read to its end. A provider whose failure text is not a log, such as Gitea, adds no note.
- CI logs may contain secrets accidentally printed by build scripts. Adapters MUST bound the excerpt to the configured `max_log_lines` log lines, which with the Sortie lines makes at most `max_log_lines` plus three lines, and SHOULD strip ANSI escape sequences. The shared mechanism strips escape sequences and control characters from every line, cuts a line at 4096 bytes, and reads at most 16 MiB of log.
- When the failing step is longer than the budget, the excerpt keeps the opening lines that show the command the step ran (at most one fifth of `max_log_lines`) and the step's last lines, and replaces each cut span with an omission line of the form `[sortie] N lines omitted.`. The step's output ends at the line where it reaches the runner's error, so output of later steps that shares its last second is left out.
- Consumers MUST NOT persist log excerpts to the database or expose them via unauthenticated API endpoints.
- The orchestrator omits the log section from the continuation prompt when `log_excerpt` is empty.

`CIResult.ToTemplateMap()` converts the result to a `map[string]any` with snake_case keys (`status`, `check_runs`, `log_excerpt`, `failing_count`, `ref`) for use as the `ci_failure` prompt template variable (Section 12.1).

### 11A.3 CIError type

```text
CIError:
  kind:    CIErrorKind    # normalized error category
  message: string         # operator-friendly description
  err:     error          # underlying error (may be nil)
```

Error categories:

| Kind | Meaning |
|------|---------|
| `ci_transport_error` | Network or transport failure (connection, DNS, TLS). |
| `ci_auth_error` | Authentication or authorization failure (expired token, insufficient scopes). |
| `ci_api_error` | Non-success HTTP status or API-level error (rate limiting, server error). |
| `ci_not_found` | Requested ref or repository does not exist (HTTP 404). |
| `ci_payload_error` | Malformed or unexpected response structure. |

`CIError` implements `Error()` and `Unwrap()` for use with `errors.Is`/`errors.As`.

Orchestrator behavior on CI errors:

- Log a warning with the ref and error category.
- Re-enqueue the pending CI check entry for the next reconciliation tick.
- Increment `sortie_ci_status_checks_total{result="error"}`.

### 11A.4 Reconcile loop integration

CI status reconciliation runs as Part C of active run reconciliation (Section 8.5), after tracker state refresh. The flow is:

1. Skip entirely when `reactions.ci_failure.provider` is not configured (no `CIStatusProvider` constructed), or when no SCM adapter is configured (no `SCMAdapter` constructed).
2. For each entry in `pending_reactions` with kind `ci`: a. Remove the entry from the map (prevents reprocessing within the same tick). b. Check the watch window (Section 11A.9): past `watch_window_ms` from the age basis of Section 11A.9, drop the entry and its attempt counter, unless an escalation stands on the entry (Section 11A.7), which the window never drops. b1. If the entry holds a triage run that has not finished (Section 5.3.8), re-enqueue it ready for the next tick and continue. No provider call is made and the pending attempt count is untouched. c. Resolve the pull request's current head via `SCMAdapter.GetMergeability`, passing the pull request number, owner, and repo carried in the entry's data. This runs on every due pass; the ref is never a value captured once at worker exit. d. On an `ErrSCMNotFound` failure: drop the entry and its attempt counter; the watch ends. e. On any other failure: re-enqueue the entry with an exponential backoff delay derived from the poll interval and the pending attempt count; continue. f. If the pull request is merged: drop the entry and its attempt counter; the watch ends. If the pull request is closed without merging: same outcome. The merged check runs before the closed check, so a provider whose closed state subsumes merging still ends the watch through the merged branch. g. If the resolved head is empty: re-enqueue with backoff, recording no head and spending no attempt. h. Apply fingerprint deduplication against the resolved head (Section 11A.5). A differing stored head opens a new epoch (Section 11A.9) before the status read. A head the pass skips under Section 11A.5 is deferred for this tick with backoff, skipping the status read, except an entry with a standing escalation, which proceeds to the status read because a triage `escalate` marks its head dispatched and only a passing verdict can then end the escalation. i. Call `CIStatusProvider.FetchCIStatus` with the owner and repo carried in the entry's data and the resolved head. j. On fetch error: re-enqueue the entry with an exponential backoff delay derived from the poll interval and the pending attempt count; continue. k. On `passing`: clear `reaction_attempts` for the issue and kind, end a standing escalation (Section 11A.7), and keep watching, re-enqueuing the entry rather than retiring it, so a later commit on the same pull request is still observed. l. On `pending`: re-enqueue the entry with the same exponential backoff as the fetch-error path. m. On `failing`: handle CI failure (see Section 11A.6).

Every branch that does not end the watch re-enqueues the entry.

The watch is on hold while its wait is `issue_state`, `parked`, or `budget`. The pass sets `parked` and `budget` (Section 11A.6). The tracker state refresh sets `issue_state` before this pass, on a due entry with no standing escalation whose issue reads outside `tracker.handoff_state` while Sortie does not drive it (Section 8.5 Part B). Each of these restarts the watch window, and a hold that lasts longer than `workspace.retention_days`, when set, ends the watch (Section 7.3).

### 11A.5 Fingerprint and deduplication

The stored fingerprint value is the pull request head this process last evaluated, read live from `PRMergeStatus.HeadSHA` on the same pass, not a ref captured once at worker exit. Unlike the merge-conflict (Section 11E.4) and review (Section 11B.7) fingerprints, which each hash their input with SHA-256, the CI fingerprint is stored as the raw head string with no hashing.

The pass reads the `reaction_fingerprints` row (kind `ci`) before writing it, because the pass needs the previous head to detect a change: an upsert-then-read ordering would always read back the value just written, and no head change would ever be detected. A stored value that differs from the resolved head opens a new epoch (Section 11A.9): the pass applies the epoch transition, then upserts the resolved head, which resets `dispatched` to false and re-arms the entry for a fresh CI-fix dispatch. Whether the pass goes on to the status read depends on whether a CI fix for the issue has ended in this process:

- None has: the stored mark decides. A head equal to the stored head with `dispatched` true is skipped, so the entry is re-enqueued with backoff and CI status is not read.
- One has: the head that fix was given is skipped while a run of the issue is in flight, and for one minute after the fix or a later run of the issue ended, so the forge has time to show a pushed head. After that the pass acts on it, marked or not: a head the fix left failing takes the next try and then the escalation.

An entry with a standing escalation (Section 11A.7) is exempt from this skip and proceeds to the status read.

Fingerprint errors are logged, and the two directions differ. A failed upsert defers the epoch transition: the entry is re-enqueued with backoff and the pass ends without applying it, because the durable head must advance before the runtime boundary does. The transition restarts the watch clock and re-arms the once-per-epoch escalation, so applying it against a record that did not advance repeats both on every later pass, and the age basis never grows old enough for the watch window to elapse. A failed read suppresses epoch detection for that pass rather than fabricate a change: treating a read failure as a head change would reset the retry budget on a database error.

The `dispatched` flag is not set anywhere in this reconcile pass. `handleCIFailure` (Section 11A.6) schedules the CI-fix continuation through the shared retry machinery with `ReactionKind` set to `ci`; the flag is marked only once that continuation retry actually fires and dispatches, in the shared retry-dispatch path, not in the CI reconcile pass itself. A CI fix whose exit leaves the issue parked lifts the mark and keeps the head, so a pass after the release schedules the work again. A triage `handled` or `escalate` answer marks the head in the pass (Section 11A.6).

The fingerprint row is never deleted for kind `ci`. It is the epoch record: neither a `passing` result (Section 11A.4) nor escalation (Section 11A.7) removes it, because doing so would erase the head this process last evaluated and make the next pass read a head change that did not happen.

### 11A.6 CI failure handling

The failing verdict describes the head resolved on this same pass (Section 11A.4), never a value captured at worker exit. When CI status is `failing`, the pass first checks whether the issue is held: parked, for any reason, or at a per-issue budget (`agent.max_sessions`, `agent.max_tokens`, or `agent.max_cost_usd`). A held pass re-enqueues the entry with backoff and the wait `parked`, or `budget` when the issue is not parked, restarts the watch window (Section 11A.9), and none of the steps below run. The first due pass after the park is released or the budget clears goes on as usual, with one exception for `agent.max_sessions`: a waiting CI fix starts only when the limit is at least two more than the sessions the issue has used, because the pass appends its `ci_failed` row (step 1 below) before the retry timer reads the count. Each refused try stores one more row, so raising the limit by one at a time never starts the fix. The pass then consults the retry slot (Section 7.5). A non-nil incumbent means the pass defers: it re-enqueues the pending entry with backoff, and none of the steps below run for this tick: no run-history row is appended, no counter increments, and escalation is not evaluated. The retry-slot deferral and the fingerprint dedup (Section 11A.5) both run before any attempt-counter increment: the fingerprint dedup on the current head's prior pass, and the retry-slot deferral on this pass, so a continuation already queued for the issue cannot spend a second attempt.

A failing verdict on an entry with a standing escalation (Section 11A.7) skips all of this: the pass records the check, re-enqueues the entry with backoff, and consults no retry slot, runs no triage, dispatches nothing, appends no run-history row, and applies no escalation action. The one exception is a budget escalation whose ceiling no longer counts the fixes as spent, which happens when a reload raises `reactions.ci_failure.max_retries` above `reaction_attempts[issue_id:ci]`. That failing verdict ends the escalation, and the pass then goes on as for an entry with none: the hold check, the retry slot, the triage gate, and the steps below.

On a free slot the pass runs the triage gate before anything below, because step 1 writes a durable row that a resuming pass would write twice. The gate is inert when `reactions.ci_failure.triage` is absent, and otherwise resolves as follows.

- The first pass to reach it with a new head starts the triage run and re-enqueues the entry. No run-history row is appended, no counter increments, and no continuation is scheduled.
- A later pass reading `dispatch-agent`, which is also the fallback for every failure mode, falls through to the steps below unchanged.
- A later pass reading `handled` marks the fingerprint dispatched and re-enqueues the entry with the delay a skipped head takes (Section 11A.5). `reaction_attempts` is untouched, no run-history row is appended, and no continuation is scheduled. The answer also makes the pass forget an ended CI fix of the issue, so the stored mark alone decides and later passes skip the handled head (Section 11A.5).
- A later pass reading `escalate` marks the fingerprint dispatched and escalates (Section 11A.7) with the un-incremented value of `reaction_attempts[issue_id:ci]`.
- The outcome is retained on the entry, so repeated passes over the same head re-apply the stored answer rather than starting a second run. A memoized `escalate` re-applies as `handled`, so a stored answer cannot post a second escalation. A new head discards the retained handle, cancelling the run when it is still in flight, and starts a fresh one.

Nothing re-checks a `handled` answer, and on this kind nothing ages one out either once the script pushes. The watch window is measured from the last recorded head, and a push records a new one, so a script that answers `handled` on each of a succession of heads it pushed itself restarts the window its own answer would otherwise expire against. Such an entry spends no attempt, appends no run-history row, fires no escalation, and never expires, so a failing build stays neither fixed nor reported. The bound is the operator's to supply in the script; the orchestrator imposes none.

On a free slot with the gate proceeding:

1. Read `reaction_attempts[issue_id:ci]`, the number of CI fixes dispatched. Persist a CI-failure run history entry (`status: ci_failed`). A pass over a standing escalation never reaches this step, so a recheck of a head that stays red appends no row that would count against `agent.max_sessions`.
2. If the count has reached `reactions.ci_failure.max_retries`: escalate (Section 11A.7) with that count, and end the pass. The counter is not incremented.
3. Otherwise increment `reaction_attempts[issue_id:ci]` and dispatch: a. Convert `CIResult` to a template map via `ToTemplateMap()`. b. Schedule a CI-fix dispatch carrying the CI failure context. The retry entry's `ContinuationContext` field carries the map through the timer to the worker goroutine. c. The worker injects the context into the prompt on every turn of the reaction run via `prompt.WithContinuationContext`.

CI-fix dispatches count toward the regular retry machinery but use a fixed delay rather than exponential backoff. The increment of step 3 is given back when the scheduled fix never starts, or when it starts and stops `blocked` (Section 7.3).

### 11A.7 Escalation behavior

Two conditions reach the escalation: `reaction_attempts[issue_id:ci]` having reached `reactions.ci_failure.max_retries`, and a triage command answering `escalate` (Section 11A.6). The action, the metric label, the claim release, and the entry, counter, and fingerprint post-conditions are the same for both. Only the log message and the event body differ: a triage escalation states that the command asked for a person and does not claim a budget was exhausted.

In either case:

Every escalation emits the `escalation.ci_failure` event (Section 10.4.7) under every posture, in a detached goroutine with a 30-second timeout. The event body is a plain-text message listing the ref, the number of CI fixes dispatched, and the names, conclusions, and details URLs of exactly the checks the verdict counted as failing. The reaction layer applies the same shared classification rather than restating the conclusion set; it MUST NOT import an adapter package. The posture decides whether a label is applied and which destination receives the event without further configuration:

- `escalation: label` (default): add `escalation_label` (default `needs-human`) to the tracker issue via `TrackerAdapter.AddLabel`. The label call runs in its own detached goroutine with a 30-second timeout. The event reaches only destinations that subscribe to `escalation.ci_failure`, so the issue receives no comment unless a `tracker_comment` entry lists it.
- `escalation: comment` (deprecated): apply no label; the `tracker_comment` destination receives the event through a subscription Sortie synthesizes from this value. The comment keeps posting and a deprecation advisory names the replacement: `escalation: none` plus `escalation.ci_failure` in the events of a `tracker_comment` entry (Section 5.3.10).
- `escalation: none`: apply no label; the event reaches only destinations subscribed to it.

Escalation is a soft stop that stands until a fact ends it, not a terminal action. When no escalation stands on the entry, the escalation records on it the time of the pass, its trigger (`budget_exhausted` or `triage`), and its subject, the pull request head, and stores that record with the counter and the pull request identity. The time is set once, whatever the outcome of the tracker write, and a recheck of a head that stays red never moves it. The configured action applies once per head: when an escalation of a head ends and a later escalation of the same head begins, the entry records a new time and trigger and applies no action. After escalation:

- Cancel any pending retry for the issue.
- Delete the persisted retry entry from SQLite.
- Release the claim unless a worker runs for the issue; that worker's exit decides the claim and re-seeds the watches its dispatch consumed (`delete claimed[issue_id]` otherwise).
- The pending entry, its `reaction_attempts` counter, and its reaction fingerprint row for kind `ci` all survive. The counter stays at `max_retries` after a budget escalation, so no further continuation dispatches while the escalation stands, and the fingerprint row is the epoch record. The entry re-enqueues with backoff rather than being dropped, so the watch continues past exhaustion.

While the escalation stands, the entry dispatches nothing, applies no action, appends no run-history row, starts no triage run, and is never dropped by the watch window (Section 11A.9). Each due pass reads the pull request, the fingerprint row, and the CI status, also of a head the row marks dispatched, so the pass observes the facts that end the escalation. A worker exit that replaces the entry carries the escalation to the new entry.

The escalation ends on any of these facts, and on no other:

- A `passing` verdict (Section 11A.4 step k). A later failing verdict on the same head is judged against the renewed budget and the skip rule of Section 11A.5, and an escalation of that head that begins later records a new time and applies no action. A passing verdict that ends a triage escalation lifts the dispatched mark the answer set, so the next failing verdict on that head reaches the triage gate again.
- A new head, through the epoch transition (Section 11A.9), which clears the escalation with the per-head state.
- For a budget escalation, a reload that raises `reactions.ci_failure.max_retries` above the fixes dispatched, at the next failing verdict.
- A merge, a close, or a missing pull request, and a tracker issue in a terminal state. Each ends the watch, so the pass drops the entry and its counter.
- A person moving the issue out of `tracker.handoff_state`, or releasing its park so Sortie runs the issue again, while Sortie does not drive it (Section 8.5 Part B). That reading drops the entry and its counter, so the next run starts the reaction with a fresh budget. The counter stays after an escalation because it guards against Sortie's own next fix on the same work, and kept past a person's answer it would escalate the next run's first failure with no fix.

A restart restores a standing escalation with its time, trigger, subject, and counter (Section 14.3), so Sortie does not spend a second fix budget and escalate again.

Escalation failures are logged and counted (`sortie_ci_escalations_total{action="error"}`) but do not block claim release. Under `comment` and `none`, the counter records `comment` when the `tracker_comment` destination accepted the event, `error` when it failed, and `none` when it was not a destination of the event.

### 11A.8 Adapter registration

CI status providers register via the CI provider registry using `init()` functions, following the same pattern as tracker and agent adapters:

```go
func init() {
    registry.CIProviders.Register("github", NewGitHubCIProvider)
}
```

The `CIProviderConstructor` signature is:

```go
type CIProviderConstructor func(maxLogLines int, adapterConfig map[string]any) (domain.CIStatusProvider, error)
```

The `maxLogLines` parameter comes from `reactions.ci_failure.max_log_lines`. The `adapterConfig` parameter comes from the `extensions` sub-object keyed by `reactions.ci_failure.provider`. Startup merges tracker credentials (API key, project, endpoint) into that config only when `tracker.kind` and `reactions.ci_failure.provider` match. No provider reads `project`, because the repository arrives on every call.

**Gitea provider.** A Gitea CI status provider registers under kind `gitea`, at parity with the GitHub provider. Gitea exposes no check-runs API, so the provider reads the combined commit status as the single source and maps each status entry to a `CheckRun`. It computes the aggregate from those entries, not from the combined status's top-level state, which Gitea reports as `pending` for a commit that carries no CI at all. The empty case is detected by a zero status count, so a no-CI ref reports `pending` from an empty check set rather than a false `passing` or `failing`. A `warning` status is treated as non-failing. The failing-check log excerpt is drawn only from the status description and target URL already present in the authenticated response; the provider never fetches the target URL, so the trust boundary stays at the Gitea API.

**GitHub provider.** A GitHub CI status provider registers under kind `github` and reads check runs. The failing-check log excerpt exists only for a check run created by GitHub Actions, whose identifier doubles as the job identifier. The provider reads the job's step list to find the first failing step (or, when none failed, the first cancelled one, which is where a timed-out or cancelled job spent its time), then streams the job log and cuts that step's lines out of it by timestamp and by the runner's own header and error lines, because step times are whole seconds while log lines carry finer timestamps and neighboring steps share their boundary second. A step that ran at the same time as other steps keeps their interleaved lines, has no opening lines, and says so in the note. When the step list cannot be read or the step cannot be located, the excerpt is the end of the job log.

**GitLab provider.** A GitLab CI status provider registers under kind `gitlab`. Every ref is resolved to a full commit SHA first, through the commit-retrieval route, which accepts a branch or tag name where the commit-status route documents its path segment as a commit hash. The same commit response names the pipeline the read is scoped to, so a superseded pipeline's entries cannot hold a green commit at failing; the scope is applied twice, once as a query parameter and again after decoding, so a deployment that ignores the parameter cannot widen it. Each entry of that pipeline maps to one check run, with `allow_failure` folded into the conclusion. The failing-check log excerpt is a real job trace, which is the capability Gitea has no equivalent for. The trace is streamed up to the read ceiling and anchored on the runner stage in which the job stopped, found through the runner's section markers, so the stages that run after the failure (the after-script, cache and artifact uploads, and cleanup) stay out of the excerpt. A trace without section markers falls back to the end of the trace, and an entry that is an externally reported status rather than a pipeline job has no trace at all, leaving the excerpt empty.

### 11A.9 The head watch and the feedback epoch

The pull request's current head is the reaction's subject. Every due pass resolves the head live through `SCMAdapter.GetMergeability` (Section 11A.4); there is no ref captured once and frozen for the entry's lifetime.

**Age and the watch window.** The entry's age is measured from `HeadRecordedAt`, the UTC time this process last recorded a head, falling back to the entry's creation time before any head has been recorded. A hold (Section 11A.4) restarts the window, and so does the return of a watch whose queued CI fix left the retry slot: the age is measured from that restart (for a hold, the next check it set) when that is later, so the age of a waiting watch does not build up over the length of the wait. A returned watch also has no recorded head, so its first pass classifies the head it reads as unknown (below) and resets no counter. `reactions.ci_failure.watch_window_ms` bounds that age (default `86400000`, twenty-four hours; `0` removes the clock bound; a value above `9223372036854` is rejected when the typed configuration is built). Past the window, an entry with no standing escalation and its attempt counter are dropped and a warning is logged; the fingerprint row is left intact. A standing escalation is never aged out: the window bounds only an entry with no escalation, and a standing one ends on the facts of Section 11A.7. A hold that lasts longer than `workspace.retention_days`, when set, ends the watch as an elapsed window does, with a warning that names the wait. The watch also ends, whatever the clock says, on merge, on close, on a missing pull request (`ErrSCMNotFound`), when the tracker issue reaches a `tracker.terminal_states` state, on a stage hop, and, while an escalation stands on the entry, when a person moves the issue out of `tracker.handoff_state` (Section 8.5 Part B). Section 7.3 states when the watch returns after a CI fix it started, and which endings leave none.

**The epoch.** An epoch is the span over which the pull request's head is one commit. The `reaction_fingerprints` row for kind `ci` is the durable epoch record: it holds the head this process last evaluated, read before it is written on every pass (Section 11A.5). A stored value that differs from the freshly resolved head closes the current epoch and opens a new one. The reaction re-arms on the transition: the fingerprint upsert clears `dispatched`, so a failing verdict on the new head is not deduplicated against the old one.

**Attribution.** On an epoch transition the orchestrator classifies the change as positively not its own work, or as unknown; there is no third answer, and in particular no answer that names a person. The change is `not_orchestrator` only when no worker session for the issue ran between the recorded head and the read: no live entry in the in-memory running, retry, or claimed state, and no `run_history` row completed inside the interval (excluding `ci_failed` rows, which record a verdict this reaction observed rather than a worker session). Every failure path, including the first observation and any observation immediately after a restart, answers unknown, except for a restored standing escalation (below). The backoff counter (`PendingAttempts`) resets, and the per-head escalation time and the last recorded CI result clear, unconditionally on every transition, because a result for an earlier head describes nothing the reaction now evaluates; the `reaction_attempts` retry budget resets only when the answer is `not_orchestrator`. A transition never dispatches by itself: a continuation follows only if the pass's subsequent status read then finds a failing verdict.

**Identity in seeding and recovery.** The reaction's data (`CIReactionData`) carries the pull request number, owner, and repository alongside the branch and the head at worker exit, because resolving a head requires knowing which pull request to ask about. Worker-exit seeding and startup recovery both require this identity in full; a workspace whose SCM metadata names a branch but no pull request gets no CI watch. The one exception is the exit of a CI fix, whose own watch takes the pull request the fix was dispatched for when the run reports no workspace or its metadata names no pull request (Section 7.3). A recovered entry leaves `HeadRecordedAt` zero, so the first pass after a restart records a baseline and classifies it unknown rather than resetting a counter against a boundary this process never observed. A worker exit that replaces the `ci` entry carries a standing escalation to the new entry and cancels a triage run the replaced entry still has in flight. A recovered entry that takes a standing escalation from its stored record takes `HeadRecordedAt` from the escalation time instead, so a restart does not change how a new head is budgeted: the entry dispatches nothing while the escalation stands, a graceful stop records every run it drains, and the runs completed since the escalation time are exactly the worker sessions that could have made a later head. A person's push after a restart therefore reads `not_orchestrator` and resets the counter as it would without the restart. Only a run cut off by a hard stop, or still running when the drain times out, records no row; its push then also reads `not_orchestrator`, which costs at most one fresh budget.

