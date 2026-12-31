## 11A. CI Feedback Contract

This section defines the CI status provider interface and the orchestrator's CI feedback loop. The CI feedback system is a read-only integration: it queries CI pipeline status for git refs and injects failure context into agent continuation prompts. It does not trigger builds, manage pipelines, or write CI configuration. With the handoff hold turned on, the same verdicts also decide when the orchestrator makes the handoff (Section 11A.10).

### Naming convention

CI status providers use the `*Provider` suffix rather than `*Adapter`. The distinction is intentional: a provider is a read-only contract (`FetchCIStatus` and `FetchPullRequestChecks`), while an adapter (tracker, agent) manages a full lifecycle with multiple operations and bidirectional state. The naming signals to implementers that the contract surface is minimal.

### 11A.1 CIStatusProvider interface

```go
type CIStatusProvider interface {
    FetchCIStatus(ctx context.Context, owner, repo, ref string, ignore ...string) (CIResult, error)
    FetchPullRequestChecks(ctx context.Context, query PullRequestChecksQuery) (PullRequestChecks, error)
}
```

```text
PullRequestChecksQuery:
  owner, repo:       string         # repository of the pull request
  pr_number:         int
  head_sha:          string         # head commit whose checks are read
  base_branch:       string         # branch whose required checks apply
  ignore:            []string       # check names to leave out

PullRequestChecks:
  result:            CIResult       # every check of the head, each marked required or not
  missing_required:  []string       # required names that nothing reported
  required_unread:   bool           # the list of required checks could not be read
  ignored_seen:      bool           # ignore left out a reported check
  total:             ChecksTotal    # set when single checks cannot be read: passed, running, failed, empty, or refused; empty also for a head known to have none
```

- `owner` and `repo` name the repository the pull request lives in. The orchestrator takes them from the SCM metadata carried in the reaction's data, never from the tracker project, because issues may be tracked in one repository while pull requests open in another. A provider reads only the repository named on the call; any `project` in its configuration is ignored.
- `ref` is a git ref string (branch name or commit SHA). Adapters that require a full commit SHA MUST resolve branch names to SHAs internally.
- `FetchCIStatus` answers about a ref. The names in `ignore`, filled from `reactions.ci_failure.ignore_checks`, are compared exactly with a check's name or status context and are left out before the verdict, the counts, and the log excerpt are computed.
- `FetchPullRequestChecks` answers about a pull request's head commit and says which checks the base branch requires. It only reads. It leaves the `ignore` names out of the checks and of the required names, and its log excerpt comes from the first failing check that has a log, required checks first. The orchestrator uses it while the handoff hold is on (Section 11A.10).
- Each method returns its result on success or a `*CIError` on failure. All error categories are non-fatal from the orchestrator's perspective.
- Every registered provider implements both methods, and a wrapper around a provider forwards both.
- Implementations MUST be safe for concurrent use. The orchestrator's reconcile loop may call them for multiple workspaces concurrently.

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

Every forge that exposes both a CI provider and a source-control merge-gate read applies this one aggregation rule, so neither reader can invent its own definition of failing. Only the GitHub and GitLab adapters can produce a `cancelled` conclusion; Gitea's commit-status vocabulary has no equivalent, so the shared rule governs a case two of the three adapters can reach. The two readers can still reach different verdicts when they read different signals: on GitHub `FetchCIStatus` reads check runs only, while the merge gate and `FetchPullRequestChecks` read commit statuses as well, so a commit whose sole failing signal is a legacy commit status is passing to `FetchCIStatus` and failing to the other readers. On GitLab the CI provider derives its verdict from the normalized run set. The merge gate answers from the platform's own pipeline aggregate for every status except a pipeline blocked on a manual action, which is the one status resolved from that pipeline's own job set; a `canceled` pipeline answers pending, withholding green without asserting failure, in step with what a cancelled conclusion does to the aggregate. What remains is the shape where the platform reports a settled, non-failing pipeline that carries no run at all: the merge gate answers from the aggregate, and the CI provider answers `pending` from an empty run set.

The readers are also addressed differently, which is another reason their answers can differ. `SCMAdapter.GetCIStatus` takes a pull-request identity (`prNumber`, `owner`, `repo`). On GitLab the merge gate answers from the head pipeline only when that pipeline describes the pull request's current head, and defers otherwise; `CIStatusProvider.FetchCIStatus` takes the pull request's repository and a caller-supplied ref string and answers about that ref, which may no longer be the pull request's head.

Each `CheckRun` contains:

- `name`: check name as defined by the CI platform (e.g. `test`, `lint`, `build`).
- `status`: execution status (`queued`, `in_progress`, `completed`).
- `conclusion`: normalized outcome (`success`, `failure`, `cancelled`, `timed_out`, `neutral`, `skipped`, `pending`). Meaningful only when status is `completed`. Unknown or unmappable platform conclusions map to `pending`.
- `details_url`: web URL to the check run's detail page. Empty string when unavailable.
- `required`: the base branch requires this check. Only `FetchPullRequestChecks` sets it, and it is not part of the template map.

**Verdict of a pull request's head.** One shared function, `FoldChecks`, turns a `PullRequestChecks` value into one outcome and the names behind it. A check is required when the base branch requires it. Checks that share a name all count. When the base branch requires no check, or the required list could not be read, every check is required; leaving a required check out with `ignore` makes no other check required. Failing and unfinished mean what they mean for `CIStatus`, except that a canceled optional check counts as finished. The first row that applies gives the outcome.

| Outcome | Condition |
|---|---|
| `failed` | A check failed or timed out. |
| `running` | A check is unfinished, `total` is `running`, or a required name is missing while `total` is unset or `empty`. |
| `other_app_failed` | `total` is `failed`. |
| `none` | Nothing was reported, and `total` is not `passed`. |
| `other_apps_unreadable` | `total` is `refused`. |
| `passed` | Otherwise. |

*Required passed* is true when the outcome is `passed`, or when at least one check is reported, the required list was read, the forge marks a check as required or `ignore` left a required one out, and every required check that is left was seen green. The status a reaction acts on is `failing` when a required check failed, `passing` when required passed, and `pending` otherwise.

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
  permission: string      # missing right, when the forge refused a read; otherwise empty
```

`permission` names, in the forge's own words, the right whose lack made the forge refuse a `FetchPullRequestChecks` read. A refusal is that answer only: an expired token also fails with `ci_auth_error`, but it is not a refusal.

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
- Re-enqueue the pending CI check entry with backoff.
- For a held issue, a failed read also counts against the limit of the handoff hold, and a second refusal in a row ends the hold (Section 11A.10).
- Increment `sortie_ci_status_checks_total{result="error"}`.

### 11A.4 Reconcile loop integration

CI status reconciliation runs as Part C of active run reconciliation (Section 8.5), after tracker state refresh. The flow is:

1. Skip entirely when `reactions.ci_failure.provider` is not configured (no `CIStatusProvider` constructed), or when no SCM adapter is configured (no `SCMAdapter` constructed).
2. For each entry in `pending_reactions` with kind `ci`: a. Remove the entry from the map (prevents reprocessing within the same tick). A due entry of an issue with a handoff hold takes step b1 and then the check of Section 11A.10 in place of steps c to m, and step b does not apply to it. b. Check the watch window (Section 11A.9): past `watch_window_ms` from the age basis of Section 11A.9, drop the entry and its attempt counter, unless an escalation stands on the entry (Section 11A.7), which the window never drops. b1. If the entry holds a triage run that has not finished (Section 5.3.8), re-enqueue it ready for the next tick and continue. No provider call is made and the pending attempt count is untouched. c. Resolve the pull request's current head via `SCMAdapter.GetMergeability`, passing the pull request number, owner, and repo carried in the entry's data. This runs on every due pass; the ref is never a value captured once at worker exit. d. On an `ErrSCMNotFound` failure: drop the entry and its attempt counter; the watch ends. e. On any other failure: re-enqueue the entry with an exponential backoff delay derived from the poll interval and the pending attempt count; continue. f. If the pull request is merged: drop the entry and its attempt counter; the watch ends. If the pull request is closed without merging: same outcome, except for an entry whose standing escalation has the trigger `pull_request_closed` (Section 11A.7). The merged check runs before the closed check, so a provider whose closed state subsumes merging still ends the watch through the merged branch. g. If the resolved head is empty: re-enqueue with backoff, recording no head and spending no attempt. h. Apply fingerprint deduplication against the resolved head (Section 11A.5). A differing stored head opens a new epoch (Section 11A.9) before the status read. A head the pass skips under Section 11A.5 is deferred for this tick with backoff, skipping the status read, except an entry with a standing escalation, which proceeds to the status read because a triage `escalate` marks its head dispatched and only a passing verdict can then end the escalation. With `reactions.ci_failure.hold_handoff` on, or while the label a handoff hold set is still remembered (Section 11A.7), a skipped head is read too, so a passing status can still remove that label, and the skip still starts no fix. i. Call `CIStatusProvider.FetchCIStatus` with the owner and repo carried in the entry's data, the resolved head, and `ignore_checks`. With `hold_handoff` on, call `FetchPullRequestChecks` for the pull request instead and act on the status of its verdict (Section 11A.2), so only a required check starts a fix or an escalation. j. On fetch error: re-enqueue the entry with an exponential backoff delay derived from the poll interval and the pending attempt count; continue. k. On `passing`: clear `reaction_attempts` for the issue and kind, end a standing escalation (Section 11A.7), remove the label a handoff hold set (Section 11A.7), and keep watching, re-enqueuing the entry rather than retiring it, so a later commit on the same pull request is still observed. l. On `pending`: re-enqueue the entry with the same exponential backoff as the fetch-error path. m. On `failing`: handle CI failure (see Section 11A.6).

Every branch that does not end the watch re-enqueues the entry.

The watch is on hold while its wait is `issue_state`, `parked`, or `budget`. The pass sets `parked` and `budget` (Section 11A.6). The tracker state refresh sets `issue_state` before this pass, on a due entry with no standing escalation whose issue reads outside `tracker.handoff_state` while Sortie does not drive it (Section 8.5 Part B). Each of these restarts the watch window, and a hold that lasts longer than `workspace.retention_days`, when set, ends the watch (Section 7.3).

### 11A.5 Fingerprint and deduplication

The stored fingerprint value is the pull request head this process last evaluated, read live from `PRMergeStatus.HeadSHA` on the same pass, not a ref captured once at worker exit. Unlike the merge-conflict (Section 11E.4) and review (Section 11B.7) fingerprints, which each hash their input with SHA-256, the CI fingerprint is stored as the raw head string with no hashing.

The pass reads the `reaction_fingerprints` row (kind `ci`) before writing it, because the pass needs the previous head to detect a change: an upsert-then-read ordering would always read back the value just written, and no head change would ever be detected. A stored value that differs from the resolved head opens a new epoch (Section 11A.9): the pass upserts the resolved head, which resets `dispatched` to false and re-arms the entry for a fresh CI-fix dispatch, then applies the epoch transition. Whether the pass goes on to the status read depends on whether a CI fix for the issue has ended in this process:

- None has: the stored mark decides. A head equal to the stored head with `dispatched` true is skipped, so the entry is re-enqueued with backoff and CI status is not read.
- One has: the head that fix was given, or the stored head when the record holds no fingerprint, is skipped while a run of the issue is in flight, and for one minute after the fix or a later run of the issue ended, so the forge has time to show a pushed head. After that the pass acts on it, marked or not: a head the fix left failing takes the next try and then the escalation.

An entry with a standing escalation (Section 11A.7) is exempt from this skip and proceeds to the status read.

Fingerprint errors are logged, and the two directions differ. A failed upsert defers the epoch transition: the entry is re-enqueued with backoff and the pass ends without applying it, because the durable head must advance before the runtime boundary does. The transition restarts the watch clock and re-arms the once-per-epoch escalation, so applying it against a record that did not advance repeats both on every later pass, and the age basis never grows old enough for the watch window to elapse. A failed read suppresses epoch detection for that pass rather than fabricate a change: treating a read failure as a head change would reset the retry budget on a database error.

Scheduling a CI fix does not set the `dispatched` flag. `handleCIFailure` (Section 11A.6) schedules the continuation through the shared retry machinery with `ReactionKind` set to `ci`, and the shared retry-dispatch path marks the head once that retry fires and starts the run. A CI fix whose exit leaves the issue parked lifts the mark and keeps the head, so a pass after the release schedules the work again. A triage `handled` or `escalate` answer marks the head in the pass (Section 11A.6).

The fingerprint row is never deleted for kind `ci`. It is the epoch record: neither a `passing` result (Section 11A.4) nor escalation (Section 11A.7) removes it, because doing so would erase the head this process last evaluated and make the next pass read a head change that did not happen.

### 11A.6 CI failure handling

The order in this section applies to an issue without a handoff hold. A held issue follows Section 11A.10, which uses the triage gate and the dispatch below.

The failing verdict describes the head resolved on this same pass (Section 11A.4), never a value captured at worker exit. When CI status is `failing`, the pass first checks whether the issue is held: parked, for any reason, or at a per-issue budget (`agent.max_sessions`, `agent.max_tokens`, or `agent.max_cost_usd`). A held pass re-enqueues the entry with backoff and the wait `parked`, or `budget` when the issue is not parked, restarts the watch window (Section 11A.9), and none of the steps below run. The first due pass after the park is released or the budget clears goes on as usual, with one exception for `agent.max_sessions`: a waiting CI fix starts only when the limit is at least two more than the sessions the issue has used, because the pass appends its `ci_failed` row (step 1 below) before the retry timer reads the count. Each refused try stores one more row, so raising the limit by one at a time never starts the fix. The pass then consults the retry slot (Section 7.5). A non-nil incumbent means the pass defers, and so does an active run of the issue while `tracker.handoff_state` is set: it re-enqueues the pending entry with backoff, and none of the steps below run for this tick: no run-history row is appended, no counter increments, and escalation is not evaluated. The retry-slot deferral and the fingerprint dedup (Section 11A.5) both run before any attempt-counter increment: the fingerprint dedup on the current head's prior pass, and the retry-slot deferral on this pass, so a continuation already queued for the issue cannot spend a second attempt.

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

The reaction's own pass escalates when `reaction_attempts[issue_id:ci]` has reached `reactions.ci_failure.max_retries`, and when a triage command answers `escalate` (Section 11A.6). The end of a handoff hold that needs a person also begins an escalation (Section 11A.10). For the reaction's own pass, the action, the metric label, the claim release, and the entry, counter, and fingerprint post-conditions are the same for both conditions. Only the log message and the event body differ: a triage escalation states that the command asked for a person and does not claim a budget was exhausted.

In every case:

Every escalation emits the `escalation.ci_failure` event (Section 10.4.7) under every posture, in a detached goroutine with a 30-second timeout. For the reaction's own escalation, the event body is a plain-text message listing the ref, the number of CI fixes dispatched, and the names, conclusions, and details URLs of exactly the checks the verdict counted as failing. With `hold_handoff` on, the list also holds a failing check that is not required, because it is read from every check of the head. The end of a handoff hold reports that the issue was handed off without passed checks, or that the tracker refused the move, followed by the reason (Section 10.4.7). The reaction layer applies the same shared classification rather than restating the conclusion set; it MUST NOT import an adapter package. The posture decides whether a label is applied and which destination receives the event without further configuration:

- `escalation: label` (default): add `escalation_label` (default `needs-human`) to the tracker issue via `TrackerAdapter.AddLabel`. The label call runs in its own detached goroutine with a 30-second timeout. The event reaches only destinations that subscribe to `escalation.ci_failure`, so the issue receives no comment unless a `tracker_comment` entry lists it. The event of a handoff hold is the exception: it is also posted as a comment while no `tracker_comment` entry exists.
- `escalation: comment` (deprecated): apply no label; the `tracker_comment` destination receives the event through a subscription Sortie synthesizes from this value. The comment keeps posting and a deprecation advisory names the replacement: `escalation: none` plus `escalation.ci_failure` in the events of a `tracker_comment` entry (Section 5.3.10).
- `escalation: none`: apply no label; the event reaches only destinations subscribed to it.

Escalation is a soft stop that stands until a fact ends it, not a terminal action. When no escalation stands on the entry, the escalation records on it the time of the pass, its trigger (`budget_exhausted`, `triage`, or, from the end of a handoff hold, `handoff_hold` or `pull_request_closed`), and its subject, the pull request head, and stores that record with the counter and the pull request identity. The time is set once, whatever the outcome of the tracker write, and a recheck of a head that stays red never moves it. The configured action applies once per head: when an escalation of a head ends and a later escalation of the same head begins, the entry records a new time and trigger and applies no action. The end of a handoff hold is outside this rule: it announces once per hold (Section 11A.10). After the reaction's own escalation:

- Cancel any pending retry for the issue.
- Delete the persisted retry entry from SQLite.
- Release the claim unless a worker runs for the issue; that worker's exit decides the claim and re-seeds the watches its dispatch consumed (`delete claimed[issue_id]` otherwise).
- The pending entry, its `reaction_attempts` counter, and its reaction fingerprint row for kind `ci` all survive. The counter stays at `max_retries` after a budget escalation, so no further continuation dispatches while the escalation stands, and the fingerprint row is the epoch record. The entry re-enqueues with backoff rather than being dropped, so the watch continues past exhaustion.

These steps belong to the reaction's own escalation only. After the end of a handoff hold that needs a person, the watch stays with a standing escalation (Section 11A.10).

While the escalation stands, the entry dispatches nothing, applies no action, appends no run-history row, starts no triage run, and is never dropped by the watch window (Section 11A.9). Each due pass reads the pull request, the fingerprint row, and the CI status, also of a head the row marks dispatched, so the pass observes the facts that end the escalation. A worker exit that replaces the entry carries the escalation to the new entry.

The escalation ends on any of these facts, and on no other:

- A `passing` verdict (Section 11A.4 step k). A later failing verdict on the same head is judged against the renewed budget and the skip rule of Section 11A.5, and an escalation of that head that begins later records a new time and applies no action. A passing verdict that ends a triage escalation lifts the dispatched mark the answer set, so the next failing verdict on that head reaches the triage gate again.
- A new head, through the epoch transition (Section 11A.9), which clears the escalation with the per-head state.
- For a budget escalation, a reload that raises `reactions.ci_failure.max_retries` above the fixes dispatched, at the next failing verdict.
- A merge, a close, or a missing pull request, and a tracker issue in a terminal state. Each ends the watch, so the pass drops the entry and its counter. A close does not end an escalation with the trigger `pull_request_closed`.
- A handoff hold of the issue starts or goes on (Section 11A.10).
- For the trigger `pull_request_closed`, the tracker deletes the issue (Section 8.5).
- A person moving the issue out of `tracker.handoff_state`, or releasing its park so Sortie runs the issue again, while Sortie does not drive it (Section 8.5 Part B). That reading drops the entry and its counter, so the next run starts the reaction with a fresh budget. The counter stays after an escalation because it guards against Sortie's own next fix on the same work, and kept past a person's answer it would escalate the next run's first failure with no fix.

A restart restores a standing escalation with its time, trigger, subject, and counter (Section 14.3), so Sortie does not spend a second fix budget and escalate again.

**A closed pull request after a handoff hold.** A hold that ends because the pull request was closed without a merge leaves an escalation with the trigger `pull_request_closed`. It stands on the entry until the issue leaves the handoff state or another fact above ends it, so the issue keeps both its label and its attention item. The pass keeps the entry and looks again after the usual backoff with the wait `poll_interval`, also after `hold_handoff` was switched off. It stops at the closed pull request before it reads the head or a check, so no fix, no triage run, no `ci_failed` row, and no second announcement comes from it. No time limit ends it: the watch window skips a standing escalation, and `workspace.retention_days` ends only a watch that waits. The deletion of the issue ends it through the direct read of Section 8.5, and a tracker that answers not found because the token lost access counts as a deletion. A reopened pull request is read as for every standing `ci` escalation, so a passing check or a new head ends it. A closed pull request of any other watch ends the watch as in Section 11A.4.

**The label of a handoff hold.** The escalation record remembers the label that the end of a hold put on the issue, and beginning or ending a later escalation keeps that memory. A passing status removes the label from the issue, also after `hold_handoff` was switched off, and the memory is cleared once the tracker accepts the removal, but after an end with `commit_missing` a passing status of the commit the pull request showed then removes nothing and ends no escalation. When a park of the issue or a standing escalation of another kind uses the same label, only the memory is cleared and the label stays.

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

**Gitea provider.** A Gitea CI status provider registers under kind `gitea`, at parity with the GitHub provider. Gitea exposes no check-runs API, so the provider reads the combined commit status as the single source and maps each status entry to a `CheckRun`. It computes the aggregate from those entries, not from the combined status's top-level state, which Gitea reports as `pending` for a commit that carries no CI at all. The empty case is detected by a zero status count, so a no-CI ref reports `pending` from an empty check set rather than a false `passing` or `failing`. A `warning` status is treated as non-failing, and a `skipped` status is a completed check that concluded `skipped`, for the CI provider and the merge gate alike. The failing-check log excerpt is drawn only from the status description and target URL already present in the authenticated response; the provider never fetches the target URL, so the trust boundary stays at the Gitea API.

`FetchPullRequestChecks` on Gitea takes the commit statuses as the checks and the required contexts from the protection of the base branch, the route the merge preconditions read (Section 11C.5). In a required pattern, `*` matches any characters including `/`, and `?` matches one. A pattern with other glob syntax marks the required list unread, as do an empty base branch and a refused or not-found branch read. A pattern counts as reported when it matches any reported context, an ignored one included.

**GitHub provider.** A GitHub CI status provider registers under kind `github`. Its `FetchCIStatus` reads check runs. The failing-check log excerpt exists only for a check run created by GitHub Actions, whose identifier doubles as the job identifier. The provider reads the job's step list to find the first failing step (or, when none failed, the first cancelled one, which is where a timed-out or cancelled job spent its time), then streams the job log and cuts that step's lines out of it by timestamp and by the runner's own header and error lines, because step times are whole seconds while log lines carry finer timestamps and neighboring steps share their boundary second. A step that ran at the same time as other steps keeps their interleaved lines, has no opening lines, and says so in the note. When the step list cannot be read or the step cannot be located, the excerpt is the end of the job log.

`FetchPullRequestChecks` on GitHub combines these reads of the head commit:

- Check runs, with `filter=latest`, which leaves out the earlier tries of a re-run job and keeps jobs that share a name. Only this read sends that parameter. A check run whose check suite belongs to a replaced workflow run does not count. For apps other than GitHub Actions, the newest run per app and name counts.
- Commit statuses, one check per context with its name and link. The free text of a status never enters a prompt.
- Workflow runs of the commit. A newer run replaces an older one of the same workflow and event, and of the others only `push` and `pull_request` runs are kept. A kept run that is not completed, or concluded `action_required`, is one unfinished check with the workflow's name, which `ignore_checks` can hold. A finished kept run counts only when its check suite has no check run: failed, timed out, and failed to start are a failed check, canceled is a canceled one, and everything else adds nothing. A 404 means that there are no workflow runs.
- The required list, which is every name that rulesets and classic branch protection require on the base branch, compared by name. A refusal or a 404 on either read, or an empty base branch, marks the list unread. Any other failure of any read is an ordinary error, so an outage is never taken for a branch that requires nothing.

A refused read of commit statuses or workflow runs refuses the whole answer, and `permission` names the missing right. A refused read of check runs starts a fallback: names, results, links, and logs come from the jobs of the kept workflow runs (a kept run counts when it has no job) and from the commit statuses, and `total` carries the commit's aggregate state from the GraphQL `statusCheckRollup`. `SUCCESS` is `passed`, `PENDING` and `EXPECTED` are `running`, `FAILURE` and `ERROR` are `failed`, a null rollup without an error is `empty`, and an error at the rollup's path is `refused`. The rollup counts ignored checks too, so when an ignored check has not passed, `running` and `failed` become `refused`.

**GitLab provider.** A GitLab CI status provider registers under kind `gitlab`. Every ref is resolved to a full commit SHA first, through the commit-retrieval route, which accepts a branch or tag name where the commit-status route documents its path segment as a commit hash. The same commit response names the pipeline the read is scoped to, so a superseded pipeline's entries cannot hold a green commit at failing; the scope is applied twice, once as a query parameter and again after decoding, so a deployment that ignores the parameter cannot widen it. Each entry of that pipeline maps to one check run, with `allow_failure` folded into the conclusion. The failing-check log excerpt is a real job trace, which is the capability Gitea has no equivalent for. The trace is streamed up to the read ceiling and anchored on the runner stage in which the job stopped, found through the runner's section markers, so the stages that run after the failure (the after-script, cache and artifact uploads, and cleanup) stay out of the excerpt. A trace without section markers falls back to the end of the trace, and an entry that is an externally reported status rather than a pipeline job has no trace at all, leaving the excerpt empty.

`FetchPullRequestChecks` on GitLab reads the merge request's head pipeline by that pipeline's own commit and ID, so a merged-results pipeline counts when its commit has the merge request's head as a parent. A merge-train pipeline counts without that test, because its commit can leave the head out of its parents. Without a head pipeline there are no checks. A head pipeline that failed without any job or external status, as an invalid CI file makes it, is one failed check named `pipeline`. A head pipeline that describes another commit is one unfinished check named `pipeline`. When that pipeline is neither a merged-results nor a merge-train one, and the head commit has no pipeline of its own, there are no checks and `total` is empty. Every job without `allow_failure` is required.

### 11A.9 The head watch and the feedback epoch

The pull request's current head is the reaction's subject. Every due pass resolves the head live through `SCMAdapter.GetMergeability` (Section 11A.4); there is no ref captured once and frozen for the entry's lifetime.

**Age and the watch window.** The entry's age is measured from `HeadRecordedAt`, the UTC time this process last recorded a head, falling back to the entry's creation time before any head has been recorded. A hold (Section 11A.4) restarts the window, and so does the return of a watch whose queued CI fix left the retry slot: the age is measured from that restart (for a hold, the next check it set) when that is later, so the age of a waiting watch does not build up over the length of the wait. A handoff hold restarts the window on each pass, so the age is measured from the end of the hold. A returned watch also has no recorded head, so its first pass classifies the head it reads as unknown (below) and resets no counter. `reactions.ci_failure.watch_window_ms` bounds that age (default `86400000`, twenty-four hours; `0` removes the clock bound; a value above `9223372036854` is rejected when the typed configuration is built). Past the window, an entry with no standing escalation and its attempt counter are dropped and a warning is logged; the fingerprint row is left intact. The window does not apply to the entry of a held issue (Section 11A.10). A standing escalation is never aged out: the window bounds only an entry with no escalation, and a standing one ends on the facts of Section 11A.7. A hold that lasts longer than `workspace.retention_days`, when set, ends the watch as an elapsed window does, with a warning that names the wait. The watch also ends, whatever the clock says, on merge, on close (except under a `pull_request_closed` escalation, Section 11A.7), on a missing pull request (`ErrSCMNotFound`), when the tracker issue reaches a `tracker.terminal_states` state, on a stage hop, and, while an escalation stands on the entry, when a person moves the issue out of `tracker.handoff_state` (Section 8.5 Part B). Section 7.3 states when the watch returns after a CI fix it started, and which endings leave none.

**The epoch.** An epoch is the span over which the pull request's head is one commit. The `reaction_fingerprints` row for kind `ci` is the durable epoch record: it holds the head this process last evaluated, read before it is written on every pass (Section 11A.5). A stored value that differs from the freshly resolved head closes the current epoch and opens a new one. The reaction re-arms on the transition: the fingerprint upsert clears `dispatched`, so a failing verdict on the new head is not deduplicated against the old one.

**Attribution.** On an epoch transition the orchestrator classifies the change as positively not its own work, or as unknown; there is no third answer, and in particular no answer that names a person. The change is `not_orchestrator` only when no worker session for the issue ran between the recorded head and the read: no live entry in the in-memory running, retry, or claimed state, and no `run_history` row completed inside the interval (excluding `ci_failed` rows, which record a verdict this reaction observed rather than a worker session). Every failure path, including the first observation and any observation immediately after a restart, answers unknown, except for a restored standing escalation (below). The backoff counter (`PendingAttempts`) resets, and the per-head escalation time and the last recorded CI result clear, unconditionally on every transition, because a result for an earlier head describes nothing the reaction now evaluates; the `reaction_attempts` retry budget resets only when the answer is `not_orchestrator` and the issue has no handoff hold. A transition never dispatches by itself: a continuation follows only if the pass's subsequent status read then finds a failing verdict.

**Identity in seeding and recovery.** The reaction's data (`CIReactionData`) carries the pull request number, owner, and repository alongside the branch and the head at worker exit, because resolving a head requires knowing which pull request to ask about. Worker-exit seeding and startup recovery both require this identity in full; a workspace whose SCM metadata names a branch but no pull request gets no CI watch. The one exception is the exit of a CI fix, whose own watch takes the pull request the fix was dispatched for when the run reports no workspace or its metadata names no pull request (Section 7.3). Startup recovery leaves the `ci` watch of a held issue to the handoff hold, which builds it from the pull request in its record (Section 7.3). A recovered entry leaves `HeadRecordedAt` zero, so the first pass after a restart records a baseline and classifies it unknown rather than resetting a counter against a boundary this process never observed. A worker exit that replaces the `ci` entry carries a standing escalation to the new entry and cancels a triage run the replaced entry still has in flight. A recovered entry that takes a standing escalation from its stored record takes `HeadRecordedAt` from the escalation time instead, so a restart does not change how a new head is budgeted: the entry dispatches nothing while the escalation stands, a graceful stop records every run it drains, and the runs completed since the escalation time are exactly the worker sessions that could have made a later head. A person's push after a restart therefore reads `not_orchestrator` and resets the counter as it would without the restart. Only a run cut off by a hard stop, or still running when the drain times out, records no row; its push then also reads `not_orchestrator`, which costs at most one fresh budget.

### 11A.10 Handoff hold

With `reactions.ci_failure.hold_handoff` on (Section 5.3.8), the orchestrator writes `tracker.handoff_state` after the checks of the run's pull request have finished, or when the hold ends for another reason (Section 11A.10). A *handoff hold* keeps back one handoff, and a *held issue* has a hold record. The run ends and frees its slot, and the issue stays in its state. The record is durable, keeps the issue out of dispatch (Section 8.2), and survives a restart (Section 14.3). The checks are a quality signal and not a security boundary, because an agent that can push can also change what they test.

A hold starts at a normal exit on the handoff path that makes no stage hop and whose workspace names a pull request, when a CI provider and an SCM adapter exist and the process does not run with `--once` (Section 7.3). The record keeps the pull request, the commit the run pushed and the head from before the run, the time the hold started, the time its limit counts from, and the fixes used. A run whose workspace is still on its starting commit or on the recorded head pushed nothing and leaves those commits as they were. It stores the state the issue was held in, to tell a person's move, and no handoff state name or log text. While the setting is on, a push by someone else does not renew the fix budget of a held issue. A person who takes the issue back renews it (Section 7.3).

The limit, `reactions.ci_failure.hold_timeout_ms`, counts wall-clock time, so downtime counts, and it never runs out while the issue is parked. It starts when the hold starts and starts again only when a CI fix ends with a new pushed commit. The configuration in force applies it, so a new value applies to existing holds. A hold whose setting is switched off, or that lacks a CI provider or an SCM adapter, or that a `--once` process finds, hands the issue off with the reason `switched_off`. Without a `tracker.handoff_state`, its record is removed instead. A run of a held issue that stops `blocked` (a label command's run excepted), is parked for any reason other than a token limit, or makes a stage hop ends the hold with no tracker write. A hop also writes no handoff, so the next stage can be dispatched.

#### Check of a held head

A due `ci` watch of a held issue runs the check below in place of the pass of Section 11A.4. The watch window does not apply. *Later* means after the watch's usual backoff, and `later(reason)` ends the hold with that reason when the limit has run out and otherwise looks again later, so the checks are read before the limit applies. A check that does not end the hold clears a reason stored by an earlier end.

```text
if the hold is switched off: look again later (the hold pass of Section 7.3 ends it)
if a run of the issue is active, or a fix is queued: look again on the next tick
pr = GetMergeability
  failed or not found: later(limit_reached)
if pr is merged: end(merged)
if pr is closed: end(pull_request_closed)
if pr has no head: later(limit_reached)
if a pushed commit is known and pr.head is the head from before the run:
  if no other head was accepted since the run ended and this reading has stood for two minutes:
    end(commit_missing)
  later(limit_reached)
record the head as in Section 11A.5, without renewing the fix count
checks = FetchPullRequestChecks
  refused, second time in a row: end(checks_unreadable)
  failed or refused: later(limit_reached)
verdict = FoldChecks(checks)
settled = two minutes have passed since this process first read this head
stuck = settled, pr conflicts with its base, and nothing will resolve the conflict
late = optional_not_passed if required passed, else limit_reached

failed:
  if the issue is parked: look again later, waiting as parked
  if the limit has run out: stop(limit_reached)
  if triage answered for this head: handled, look again later; escalate, end(triage)
  if the mark holds this head (Section 7.3):
    if a fix of the issue has ended in this process: look again later
    else: stop(fixes_used_up)
  if a per-issue budget holds the issue: stop(fix_refused)
  if the retry slot is taken (Section 7.5): look again later
  triage gate (Section 11A.6): waiting or handled, look again later; escalate, end(triage)
  if the fixes used have reached max_retries: stop(fixes_used_up)
  start a CI fix (Section 11A.6)
running:
  if stuck and only required names are missing: end(merge_conflict)
  later(late)
none:
  if stuck: end(merge_conflict)
  if pr conflicts with its base: later(merge_conflict)
  if settled and the merge gate reports nothing unfinished or failed: end(no_checks)
  later(no_checks)
  (with total refused, other_apps_unreadable takes the place of no_checks)
any other outcome:
  if a required name is missing, the head is not settled, and the limit has not run out: look again later
  if a required name is missing and the outcome is not other_app_failed: end(other_apps_unreadable)
  end(the outcome)

stop(reason):
  if a required check failed: end(reason)
  if a check is unfinished or a required name is missing: later(late)
  end(optional_not_passed)
```

A conflict is a `dirty` mergeability (Section 11E.2). Nothing will resolve it when the issue has no `merge-conflict` watch, when that watch carries a standing escalation, or when a per-issue budget holds the issue. Otherwise the rebase runs as after a handoff and the hold goes on. The two minutes let a workflow that starts on a push register first.

The merge gate is `SCMAdapter.GetCIStatus`, and a failed read of it looks again later. A `success` answer counts as reporting none, like no answer, because GitLab gives it for a skipped pipeline, which runs no check. It is not asked when `ignored_seen` is true or `total` is set, because it cannot leave names out, cannot read the checks such a token cannot see, and stays pending while a GitLab merge request names the pipeline of an older commit; the pass then counts it as reporting none.

#### End of a hold

| Reason | When | Needs a person |
|---|---|---|
| `passed` | Every required check passed. | No |
| `no_checks` | No check reported. | No |
| `optional_not_passed` | The required checks passed and another check did not. | No |
| `other_app_failed` | A check of another app failed or was canceled, and the token cannot show which. | Unless required passed |
| `other_apps_unreadable` | The visible checks passed, and the token cannot read the checks of other apps, or a required check is not among them. | No |
| `merged` | The pull request was merged. | No |
| `switched_off` | The hold was switched off before the checks finished. | No |
| `moved` | A person moved the issue before its checks passed. | No |
| `limit_reached` | The checks did not pass, or could not be read, within the limit. | Yes |
| `fixes_used_up` | The checks did not pass after the allowed CI fixes. | Yes |
| `fix_refused` | The checks did not pass, and a session, token, or cost limit allows no further CI fix. | Yes |
| `triage` | The triage command asked for a person. | Yes |
| `merge_conflict` | A conflict that nothing will resolve keeps the checks from starting. | Yes |
| `checks_unreadable` | The forge refused to show the checks. | Yes |
| `commit_missing` | The pushed commit did not appear on the pull request. | Yes |
| `pull_request_closed` | The pull request was closed without a merge. | Yes |

When the required list could not be read, the explanation of a reason that needs a person says that every check counted as required.

```text
end(reason):
  issue = FetchIssueByID
    no such issue: remove the record, release the issue as a terminal one, stop
    failed: look again later, stop
  if issue is terminal: remove the record as for a terminal issue, stop
  if issue left the held state, or the held state is unknown and issue is not active:
    a person's move, stop
  store the reason in the record
  TransitionIssue(issue, tracker.handoff_state)
    refused: announce, look again later, stop
    failed: look again later, stop
  finish(reason)

finish(reason):
  create the ci watch if the issue has none
  record the outcome handed_off with the reason, its text, the commit, and the named checks
  reset the stage hop count
  unless the reason is moved: count a successful handoff and release the issue's park
  if the reason needs a person: announce
  if the reason is passed or optional_not_passed: remove the label a hold set
  if the reason is merged: drop the watch
  else if the reason needs a person: leave an escalation standing on the watch
  start merge completion when it is configured (Section 11G)
  remove the record, and the issue from the exhausted-issue set
```

The reason is stored before the write, so a write that timed out but took effect still delivers its reason and label on a later tick. A failed write is repeated by the next check of the head, at most five minutes later, and starts no agent run; the checks are read again first, so the newest verdict gives the reason. A write is refused on `ErrTrackerAuth` and `ErrTrackerPayload`, and `ErrTrackerNotFound` from the write means that the issue is gone.

Announcing happens at most once per hold, whatever the once-per-head rule of Section 11A.7 says. Under `escalation: label` it adds `escalation_label` and remembers it as the hold's label, unless the read before the write already showed that label on the issue. Under every posture it emits `escalation.ci_failure`. The standing escalation has the trigger `budget_exhausted` for `fixes_used_up` with no try left, `triage` for `triage`, `pull_request_closed` for the reason of that name, and `handoff_hold` for the rest. While it stands, the rules of Section 11A.7 for a standing escalation apply.

#### A person's move

A direct read that shows a held issue outside the state it was held in ends the hold, during a tick, at an exit, or before the handoff write. The queued CI, review, bot review, or merge conflict fix is canceled. A hold never undoes the move.

- **To the handoff state:** the hold finishes with a stored reason, or `moved`. After `moved` the `ci` watch stays, and no CI fix starts until it reads another head: the orchestrator marks the hold's commit as handled. It reads that watch no earlier than one minute after the issue's last run ended, so a forge that shows a push late does not lift the mark. A canceled fix of another kind can start again. When the run's commit is unknown, never reached the forge, or appears there later than that minute, a red head reads as another one and starts at most one more CI fix, within `max_retries`.
- **To a state that is neither active nor the handoff state:** the record, the `ci` watch, and the watch of the canceled fix are removed, and a fix that never started returns its try, so no CI fix pulls the issue back. The exit of the next run seeds the watches again. A restart while the issue is in the handoff state rebuilds them as for any handed-off issue.
- **To another active state:** only the record is removed. The watches wait as `issue_state` until the next run starts.
