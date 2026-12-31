## 11B. PR Review Comment Feedback Contract

This section defines the SCM adapter interface for PR review comment fetching and the orchestrator's review comment feedback loop. Review comment routing is a read-only integration: it queries human review comments on Sortie-created PRs and injects structured context into agent continuation prompts. It does not create PRs, approve reviews, or resolve comments.

### Naming convention

SCM adapters use the `*Adapter` suffix rather than `*Provider`. The distinction matches the tracker and agent naming: an adapter manages a broader integration surface with multiple operations and may carry per-instance state (HTTP client, auth token). The adapter today covers both read-only review-comment fetching (this section) and the merge-write surface used by auto-merge (see §11C).

### 11B.1 SCMAdapter interface

`FetchPendingReviews` is the `SCMAdapter` operation this section uses. It returns the review comments of one pull request that ask for changes.

- The pull request number, the repository owner, and the repository name are sourced from `SCMMetadata` (written by the agent to `.sortie/scm.json`), never from the tracker project configuration.
- Returns a non-nil (possibly empty) `[]ReviewComment` on success or a `*SCMError` on failure.
- Implementations MUST be safe for concurrent use.
- Only comments from `CHANGES_REQUESTED` reviews are returned. Approved reviews and comment-only reviews are excluded here. Bot exclusion at this layer is platform-intrinsic only: an implementation excludes an author its platform reports as an automated bot account (`user.type == "Bot"` on GitHub); it does not consult the operator's `bot_usernames` allowlist. The reaction layer applies that second arm on the returned set, before debounce, fingerprint, and dispatch (§11B.4 step g, §11D.2).

**Outdated comment facts.** An adapter that sets `outdated` (Section 11B.2) also offers an optional capability, `OutdatedCommentFactsReader`, because the mark covers a whole thread and does not tell whether a comment is older than the change. For each requested comment the platform still has, it reports two facts: whether the comment answers an earlier one in its thread, and when the platform recorded the change of the thread's code, if the platform tells.

- A failed read returns a `*SCMError`.
- The adapter reports facts and decides nothing. The reaction layer decides which outdated comments reach a run (Section 11B.4 step g).
- The change time is that of the change to the thread's code, so a later push does not move it. When the branch returns to the commit a thread is anchored to and leaves it again, the latest departure counts.
- A wrapper around an SCM adapter MUST forward the capability. A wrapper that hides it loses outdated comments without an error.

**Gitea adapter.** A Gitea SCM adapter registers under kind `gitea`, at parity with the GitHub adapter. It normalizes Gitea's native `REQUEST_CHANGES` review state to the `CHANGES_REQUESTED` decision this contract uses, skips dismissed reviews, and deduplicates comments by identifier. Gitea users carry no `type: Bot` marker, so `FetchPendingReviews` on Gitea cannot exclude a bot-authored changes-requested review the way the GitHub adapter's platform-marker check does; on Gitea, the reaction-layer username allowlist (§11D) is the only classification signal that separates automated-reviewer feedback from human feedback, and it now applies on every provider rather than only where the platform exposes no bot marker. The platform reports the two diff sides as separate line fields rather than one signed offset, so a comment carries the line of the side it is anchored to, and `outdated` stays false because the route exposes no invalidation signal.

**GitLab adapter.** A GitLab SCM adapter registers under kind `gitlab`. GitLab has no review object bundling a verdict with a comment set, so `FetchPendingReviews` composes the selection from two reads: the merge request's dedicated reviewers route supplies each reviewer's review state, and the notes route supplies the comments, joined on the author login. Only a reviewer whose review state is `requested_changes` is kept, and because the platform attaches no comment to a verdict, the returned set is every comment that reviewer wrote on the merge request rather than the comments of one review round. No embedded user object in the API carries a platform bot marker, so a reviewer is classified through a separate per-user lookup cached for the adapter's lifetime; a lookup that fails for any reason other than a deleted account treats the reviewer as not a bot and the read continues. `end_line` is always zero, because a GitLab comment position describes one line, and `outdated` has no platform field: the adapter derives it by comparing the recorded head SHA against the merge request's current head, so a comment carrying no diff position is never outdated.

### 11B.2 ReviewComment structure

```text
ReviewComment:
  id:           string      # SCM-platform comment identifier
  file_path:    string      # file the comment is attached to; empty for PR-level comments
  start_line:   int         # first line of commented range; 0 for non-inline comments
  end_line:     int         # last line of commented range; 0 for single-line or non-inline
  reviewer:     string      # username of the comment author
  body:         string      # comment text
  submitted_at: time.Time   # UTC time the reviewer published the comment
  outdated:     bool        # true when the platform reports the code of the comment's thread modified by a push
```

`outdated` is a positive signal only: `true` means the platform reported the code the comment's thread is attached to modified by a subsequent push, and `false` means no such report was made; it does not assert that the code is unchanged. The mark describes the thread, so a reply written after that push carries it too. A provider with no platform signal for anchor invalidation leaves the field false for every comment it returns.

`submitted_at` is the time the reviewer published the comment. Where a platform dates an inline comment from when its draft was saved, the adapter takes the submission time of the review that holds it. The value feeds the debounce window, orders the comment against a change of the code, and places it before or after the upgrade (Section 11B.4 step g). A platform value that is absent or is not a valid RFC 3339 value normalizes to the zero time and does not fail the read. A zero value cannot raise the debounce window's upper bound, so the affected comment set can dispatch up to one debounce interval earlier than it otherwise would. An outdated comment carrying it is dropped, because the zero time precedes the upgrade. Deduplication is unaffected because the fingerprint (§11B.7) is built from comment identifiers.

### 11B.3 SCMError type

```text
SCMError:
  kind:    SCMErrorKind    # normalized error category
  message: string          # operator-friendly description
  err:     error           # underlying error (may be nil)
```

Error categories:

| Kind | Meaning |
|------|---------|
| `scm_transport_error` | Network or transport failure. |
| `scm_auth_error` | Authentication or authorization failure. |
| `scm_api_error` | Non-success HTTP status or API-level error. |
| `scm_not_found` | PR or repository does not exist. |
| `scm_payload_error` | Malformed or unexpected response structure. |
| `scm_conflict_error` | Conflict on the merge write path (HTTP 405 method-not-allowed or HTTP 409 conflict from the merge endpoint). No other operation returns this kind. |

`SCMError` implements `Error()` and `Unwrap()` for use with `errors.Is`/`errors.As`.

Orchestrator behavior on SCM errors:

- Log a warning with the PR number and error category.
- Increment backoff counter and set `PendingRetryAt` with exponential backoff.
- Re-enqueue the pending review entry.
- Increment `sortie_review_checks_total{result="error"}`.

### 11B.4 Reconcile loop integration

Review comment reconciliation runs as Part D of active run reconciliation (Section 8.5), after CI status reconciliation. The flow is:

1. Skip entirely when `reactions.review_comments` is not configured (no `SCMAdapter` constructed).
2. For each entry in `pending_reactions` with kind `review`: a. Remove the entry from the map (prevents reprocessing within the same tick). b. Check the configured watch window: if `reactions.review_comments.watch_window_ms` is positive and the entry's age, counted from its creation or the latest restart of the window (a retry-slot deferral, the next check a hold set, or the return of a watch whose queued review fix left the retry slot), exceeds it, log a WARN record and drop the entry (no re-enqueue). The window never drops an entry whose escalation stands (Section 11B.6). The drop deletes the entry's `reaction_attempts` counter only while the counter is below `max_continuation_turns`; at or above it the counter is kept, so an entry the next worker exit seeds cannot reopen the budget over comments every turn already carried. The drop discards the in-memory copy of the handed-off set (step l1) at any counter value; the persisted set is kept and reloaded on its next use. Default `1800000` (thirty minutes); `0` removes the bound. While the issue has a handoff hold (Section 11A.10) the window does not run out, and after the hold it is measured from the handoff. The window also never drops an entry whose latest check is awaiting approval (step h), so the watch is held past the window for as long as the pull request waits on a required approval. A pass over a held entry past the window drops it on actionable comments, before any dispatch, triage run, or escalation, and on a decision other than `REVIEW_REQUIRED` (step h). c. Respect `PendingRetryAt` poll throttle: if `now < PendingRetryAt`, re-enqueue and continue. c1. If the entry holds a triage run that has not finished (Section 5.3.8), re-enqueue it ready for the next tick and continue. No provider call is made and the pending attempt count is untouched. d. An entry that holds no pull request link reads the pull request once, through the SCM adapter, and keeps the link the provider reports; a failed read is logged at debug level and changes nothing else, with no backoff and no wait reason. An entry whose latest check is awaiting approval reads the pull request's mergeability on every due pass instead, whether or not it holds a link, and keeps the link the provider reports. It drops the entry, with an INFO record, when the pull request is merged, closed, or gone, because a merge that bypasses the approval rule leaves the decision at `REVIEW_REQUIRED`; any other failed read is logged at debug level and the pass goes on. e. Call `SCMAdapter.FetchPendingReviews(ctx, pr_number, owner, repo)`. f. On fetch error: increment backoff, set `PendingRetryAt`, re-enqueue, continue. g. Drop any comment whose author matches `reactions.bot_review.bot_usernames` (§11D.2's allowlist arm), and any outdated comment that does not reach a run under the rule in **Step g** below. A failed facts read is handled as in step f, and a failed store read as a failed load in step j1. Compute max `submitted_at` timestamp over the surviving set for debounce; an excluded comment does not raise `LastEventAt`. h. If no actionable comments: read the review decision once through `SCMAdapter.GetReviewDecision`. The entry is awaiting approval when the value is `REVIEW_REQUIRED`, and no other value counts. A failed decision read logs a WARN record and keeps the previous reading. A pass that finds the entry awaiting approval where its latest check is absent or not awaiting (the turn-on pass) reads the pull request's mergeability unless step d already did in the same pass, and drops the entry, writing no check, when the pull request is merged, closed, or gone; a failed read leaves the previous reading. Past the window, a decision other than `REVIEW_REQUIRED` drops the entry. Otherwise record the check with the awaiting-approval reading, re-enqueue with poll interval delay and continue. i. Build fingerprint: `sha256(sorted(comment_id_1, comment_id_2, ...))` of the surviving IDs. j. Upsert fingerprint in `reaction_fingerprints` (kind `review`). Skip, re-enqueuing with poll interval delay, when no review fix for the issue has ended in this process and the stored fingerprint matches and is marked dispatched. When one has ended, the set it was given is skipped only while a run of the issue is in flight and for one minute after the fix or a later run of the issue ended; after that, and for any other set, the mark does not stop the pass, and step j1 decides. A set whose fingerprint could not be read as the fix ended stands for any set here. j1. Run the handed-off check, also when the fingerprint read failed. Load the handed-off set of the issue and kind when it is not loaded; a load failure logs WARN, re-enqueues the entry at the poll interval, and dispatches, escalates, and marks nothing. A comment is new when its ID is outside the handed-off set and outside the IDs the issue's running turn carries under `review_comments`. When no surviving comment is new, re-enqueue the entry at the poll interval and continue, leaving `CreatedAt`, the counter, and the pending attempt count untouched, sending no event, and starting no triage run. The fingerprint is marked dispatched when the handed-off set alone holds every surviving ID, and left unmarked when the running turn's IDs were needed, so a cut-off run's comments are judged again once the run has exited. k. If `now - LastEventAt < debounce_ms`: set `PendingRetryAt = LastEventAt + debounce_ms`, re-enqueue. l. While the issue is held (parked, for any reason, or at a per-issue budget: `agent.max_sessions`, `agent.max_tokens`, or `agent.max_cost_usd`), defer with the wait `parked`, or `budget` when the issue is not parked: re-enqueue the entry, set `PendingRetryAt` one `reactions.review_comments.poll_interval_ms` ahead, and restart the watch window (step b) from that instant, spending no continuation turn, running no triage, and escalating nothing. Otherwise consult the retry slot (Section 7.5). A non-nil incumbent, or an active run of the issue while `tracker.handoff_state` is set, means the pass defers, re-enqueuing the entry rather than dispatching. The deferral restarts the watch window (step b) and keeps the entry's creation time. l1. On a free slot, decide the continuation budget. Let `turn_count` be `reaction_attempts[issue_id:review]`. When `turn_count` < `max_continuation_turns`, continue to the next step. Otherwise the budget is spent: every set that reaches this step holds a new comment (step j1), so escalate (Section 11B.6) with `turn_count` unchanged and continue to the next entry. The handed-off set holds the ID of every comment a run's first prompt presented under `review_comments` when the run exited with `WorkerExitNormal` (step o). It is persisted in `reaction_handoffs` (Section 19.2), and no path deletes its rows. l2. On a free slot below the budget, run the triage gate (Section 11B.5) before the dispatch counter is incremented, so no pass that dispatches nothing is counted as one. Only a `dispatch-agent` answer, and the absence of a `triage` block, continue to the next step. m. On a free slot: schedule review-fix dispatch with `ContinuationContext{"review_comments": [...]}`. n. Increment `reaction_attempts[issue_id:review]`; the increment is given back when the scheduled fix never starts, or when it starts and stops `blocked` (Section 7.3). The pass records no comment in the handed-off set. o. The fingerprint is marked dispatched in `reaction_fingerprints` later, in `HandleRetryTimer`, after the scheduled retry fires and dispatch succeeds. When the dispatched run exits with `WorkerExitNormal`, the exit handler adds to the handed-off set the IDs its first prompt presented under `review_comments`, before it seeds the reaction entries. The IDs count as presented when the first-turn render differs from a render with `review_comments` set to nil, or that render fails (Section 12.1). A run that fails or is cancelled adds nothing, and a retry dropped before dispatch adds nothing. A review fix that stopped `blocked`, or whose handoff was withheld, adds none of the `review_comments` IDs either.

An entry whose escalation stands (Section 11B.6) takes the standing pass instead of the dispatch path. The pass makes steps c to e and g, reads the pull request's mergeability to observe a merge or a close, and loads the handed-off set (step j1), then decides only whether the escalation ends. It never debounces, consults the retry slot, runs the triage gate, dispatches, escalates again, or marks a fingerprint, and a read that fails backs off as it does for any entry. A `budget_exhausted` escalation ends when no surviving comment is outside the handed-off set and outside the IDs the running turn carries under `review_comments`, an empty set included; a comment that arrives while it stands joins it and applies no action. A `triage` escalation ends when the comment set changes, because a triage run is bound to the set the command judged. A pass that observes no ending fact records its check, re-enqueues the entry at the poll interval with wait `poll_interval`, and leaves `CreatedAt` and the counter untouched.

The watch is on hold while its wait is `issue_state`, `parked`, or `budget`. The tracker state refresh sets `issue_state` before this pass, on a due entry with no standing escalation whose issue reads outside `tracker.handoff_state` while Sortie does not drive it (Section 8.5 Part B), and restarts the watch window. A hold that lasts longer than `workspace.retention_days`, when set, ends the watch as an elapsed window does (step b), with a warning that names the wait (Section 7.3). A handoff hold (Section 11A.10) is not such a wait: the held issue counts as driven, so the watch acts during it (Section 7.3, Reaction watch).

#### Step g: which outdated comments reach a run

A platform can mark a whole thread outdated when its line changes, replies included, so the mark alone does not say that a comment is settled. The rule below decides which outdated comments still reach a run. It is one function of the reaction layer, applied by the `review` pass, the `bot-review` pass (§11D.3), and the fresh-dispatch seed (§11B.5, §11D.6). Only that layer sees which comments runs were given and when runs were live. It names no platform.

- The **change time** is when the platform recorded the change of the thread's code, normally a push.
- A run is **live at the change** when it started at or before the change time and did not end more than one minute before it.
- A comment is **given** when its ID is in the handed-off set of the issue and kind (step o). The IDs the running turn carries and the `bot-review` reported set do not make a comment given.

An outdated comment reaches no run when it was submitted before the cutover, when it is already given, or when the adapter lacks the capability. An unknown cutover lets none through. These checks come before any request to the platform. For each comment left, the facts decide:

| Comment written | Run live at the change | Reply | First comment |
|---|---|---|---|
| change time unknown | any | reaches a run | dropped |
| at or after the change | any | reaches a run | dropped |
| before the change | yes | reaches a run | reaches a run |
| up to one minute before the change | no | reaches a run | dropped |
| more than one minute before the change | no | dropped | dropped |

Only evidence drops a reply, because it may be about the new code. A first comment, the one that opens a thread, is about the code that changed, so it needs a run that was live at the change and may have missed it. When the platform does not tell the change time, a reply reaches a run and a first comment does not.

The one-minute allowance exists because a platform can record a push late, as GitLab does under load. A reply written in that gap looks older than the change, and the run that pushed can already be over. Every platform gets the same allowance, to keep one rule. Its price is that a reply written at most a minute before the change reaches a run although no run was live, and that a push by someone else within a minute after a run ended brings older comments to a run. A push recorded more than a minute late with no run live can still lose a reply written after it.

Run liveness is read from `state.running`, which holds the live run, and from `run_history` (Section 19.2), which holds the start and end of each ended one, written at its exit before another pass runs. A `ci_failed` row records no worker session and is not a run here. The start bound leaves out a run that began after the change, or every later run would bring settled comments back. Without `state.running`, a check during a run of another kind would drop the comment for a while and could end its escalation. A run that leaves no history row (a crash, a kill, a drain that gives up on it, a failed write) counts as no run, so a comment older than its push is dropped.

The cutover is the time this database was upgraded to hand outdated comments to runs (`outdated_comment_cutover`, Section 19.2). After a start, recovery watches again up to 200 issues with activity in the last 30 days, and without a cutover the upgrade would start a run for each of their pull requests that holds an old outdated comment. The rule reads the cutover at each use. The process start time cannot serve, because a comment that waited through a restart would be lost.

Failures:

- A failed facts read is a failed comment fetch (step f here and in §11D.3).
- A handed-off set, cutover, or run history that cannot be read is handled as a failed handed-off load (step j1, and step h1 of §11D.3): a warning and one poll interval, with nothing dispatched, escalated, or marked.
- At a fresh dispatch, either kind of failure logs a warning and the run starts without that kind's comments.
- A comment whose own time is zero precedes the cutover, so it is dropped when outdated.
- A comment the platform no longer returns has no facts and is dropped.
- A check that drops outdated comments on their facts logs one debug record with their count.

Cost and limits:

- The adapter is asked only while an outdated comment is neither given nor older than the cutover. A comment the rule drops is never given, so every check asks about it again while the watch lasts.
- A delivered comment usually costs one more run, which may find the request already met. A push by someone else during a run settles no older comment.
- Only a normal exit records comments as given, so a run that pushed and then failed or was cancelled gets them again, first comments included, as a retry after an error does.
- An agent that replies in a thread its own push outdates wakes itself: a reply written before the push reaches a run because one was live, and a reply written after it because it follows the change. The loop ends at `max_continuation_turns` in one escalation, as on unchanged lines. It needs an account a reaction listens to: a bot account or one in `bot_usernames` (`bot-review`), or on GitLab the token of a reviewer who requests changes (`review`). With any other account the agent's reply starts no run. The continuation counter is in memory, so a restart in mid-loop allows the budget again, while a standing escalation is stored. A third-party bot's acknowledgment counts the same way. A filter on the identity of Sortie's credential is no way out, because operators run Sortie under their own account.
- A review bot that comments between two pushes of one run, on lines the second push changes, causes one more run, because the run was live at the change. If that happens in every further run, the loop goes on for up to `max_continuation_turns` runs and ends in one escalation. A separate account for the agent does not prevent it.
- A review bot's finding on replaced code is a first comment submitted after the change, so it starts no run. A finding posted between a push and its late record looks older than the change, so with a run live at the change it reaches a run, once.
- A comment no run was given holds an escalation until a fact of §11B.6 or §11D.5 ends it. A person's push ends it only when the rule then drops the comment, so it does not end on a thread that was already outdated, where the platform reports no second change. Comments on unchanged code hold an escalation the same way.

### 11B.5 Review comment handling

When actionable review comments, those step g of Section 11B.4 leaves, are detected and debounce has elapsed:

1. Build a template map from actionable comments (Section 12.1).
2. Defer while the issue is held (Section 11B.4 step l). Otherwise consult the retry slot (Section 7.5). A non-nil incumbent, or an active run of the issue while `tracker.handoff_state` is set, means the pass defers instead of dispatching, leaving the incumbent untouched.
3. On a free slot, decide the continuation budget (Section 11B.4 step l1). A spent budget escalates, because the handed-off check (step j1) has already settled every set that holds no comment a run was not given: the entry stays pending and nothing is dispatched or escalated for such a set. The triage gate and the dispatch are reached only below the budget.
4. On a free slot below the budget, run the triage gate when `reactions.review_comments.triage` is configured. The first pass to reach it with a new fingerprint starts the run and re-enqueues the entry on the poll interval, incrementing no counter and counting no dispatch. A later pass reading `dispatch-agent`, which is also the fallback for every failure mode, continues to the next step. A later pass reading `handled` marks the fingerprint dispatched and re-enqueues on the poll interval, leaving `reaction_attempts` and the dispatch counter untouched. A later pass reading `escalate` marks the fingerprint dispatched and escalates (Section 11B.6) with the un-incremented turn count. The outcome is retained on the entry, so repeated passes over the same fingerprint re-apply the stored answer rather than starting a second run, and a memoized `escalate` re-applies as `handled` so no second escalation is posted. A changed fingerprint discards the retained handle, cancelling the run when it is still in flight, and starts a fresh one.
5. On a free slot with the gate proceeding: schedule a review-fix dispatch carrying the review comment context via `ContinuationContext`.
6. The worker injects the context into the prompt on every turn of the reaction run via `prompt.WithContinuationContext`.
7. A fresh dispatch of the issue, one no reaction caused, is given the pull request's comments too. When `reactions.review_comments` has no `triage` block and the workspace's `.sortie/scm.json` names a pull request with its owner, repository, and branch, the orchestrator fetches the review comments as steps e and g do before it dispatches. When one actionable comment is outside the handed-off set, the dispatch carries `ContinuationContext{"review_comments": [...]}` holding every actionable comment. The first turn presents them only when the template keeps all of its own text with the variable set (Section 12.1); the run's normal exit then adds the presented IDs to the handed-off set (step o), so a later poll that finds only those comments, or fewer, dispatches nothing. A fetch or load error logs WARN and dispatches without the comments, which the pass then handles after the run.

Review-fix dispatches count toward the regular retry machinery but use a fixed delay rather than exponential backoff.

### 11B.6 Escalation behavior

Two conditions reach the escalation: a set holding a new comment (Section 11B.4 step j1) reaching the budget decision while `reaction_attempts[issue_id:review]` is at or above `max_continuation_turns`, and a triage command answering `escalate` (Section 11B.5). A spent budget alone does not escalate: the last continuation usually resolves the comments it carried, and a poll that finds only comments a run was already given is settled by the check and is not an escalation. The action, the metric label, the claim release, and the entry, counter, and fingerprint post-conditions are the same for both. Only the log message and the event body differ: a triage escalation states that the command asked for a person and does not claim a budget was exhausted.

Every escalation emits the `escalation.review_comments` event (Section 10.4.7) under every posture, in a detached goroutine with a 30-second timeout. The event body is a plain-text message:

```
Review fix continuation turns exhausted for PR #{pr_number} on branch {branch}.
{turn_count} continuation turns attempted. Remaining review comments require human attention.
```

The posture decides whether a label is applied and which destination receives the event without further configuration:

- `escalation: label` (default): add `escalation_label` (default `needs-human`) to the tracker issue via `TrackerAdapter.AddLabel`. The label call runs in its own detached goroutine with a 30-second timeout. The event reaches only destinations that subscribe to `escalation.review_comments`, so the issue receives no comment unless a `tracker_comment` entry lists it.
- `escalation: comment` (deprecated): apply no label; the `tracker_comment` destination receives the event through a subscription Sortie synthesizes from this value. The comment keeps posting and a deprecation advisory names the replacement: `escalation: none` plus `escalation.review_comments` in the events of a `tracker_comment` entry (Section 5.3.10).
- `escalation: none`: apply no label; the event reaches only destinations subscribed to it.

After escalation:

- Cancel any pending retry for the issue.
- Delete the persisted retry entry from SQLite.
- Release the claim unless a worker runs for the issue; that worker's exit decides the claim and re-seeds the watches its dispatch consumed (`delete claimed[issue_id]` otherwise).
- Clear the review kind's `reaction_fingerprints` row. The entry stays pending with the escalation recorded on it: the time, the trigger (`budget_exhausted` or `triage`), and the comment set fingerprint as its subject. The entry's `reaction_attempts` counter stays too, and the entry re-enqueues at the poll interval. The handed-off set is kept and nothing is recorded into it, so a comment a run was given is never reported as new. Entries of other reaction kinds for the issue are untouched.

The escalation stands until a fact ends it, and while it stands the entry dispatches nothing, applies no action, appends no run-history row, starts no triage run, and is never dropped by the watch window. The orchestrator stores the escalation, so it survives a restart with its time, trigger, subject, and counter (Section 14.3). It ends on any of these facts, and on no other:

- For a `budget_exhausted` escalation, the actionable set (Section 11B.4 step g) holds no comment that no run was given.
- For a `triage` escalation, the comment set changes.
- The pull request merges, closes, or is missing, or the tracker issue reaches a terminal state. Each ends the watch, so the pass drops the entry and its counter.
- A person moves the issue out of `tracker.handoff_state`, or releases its park so Sortie runs the issue again, while Sortie does not drive it (Section 8.5 Part B). The reading drops the entry and its counter, so the next run starts the reaction with a fresh budget.

When the escalation ends by a changed or emptied set, the entry deletes its counter, so the next dispatch starts a fresh budget, and the pass goes on as for an entry with no escalation. The stored record keeps the comment set fingerprint of the last escalation, so an escalation of the same set applies no action again.

Escalation failures are logged and counted (`sortie_review_escalations_total{action="error"}`) but do not block claim release. Under `comment` and `none`, the counter records `comment` when the `tracker_comment` destination accepted the event, `error` when it failed, and `none` when it was not a destination of the event.

### 11B.7 Fingerprint and debounce

The fingerprint is a deterministic hash of the current set of actionable review comments:

```text
fingerprint = sha256(sorted(comment_id_1, comment_id_2, ...))
```

The hash covers the comments Section 11B.4 step g leaves, so the ID of an outdated comment is included only while the comment reaches a run. This means:

- A new comment → fingerprint changes → the handed-off check finds it new → dispatch triggered with every remaining actionable comment, below the budget.
- A comment leaving the set, or a set recurring after a larger one → fingerprint changes, but the check finds no new comment → no dispatch and no escalation. The fingerprint is marked dispatched and the entry re-enqueues at the poll interval, below the budget and at it. A comment left unaddressed returns with the next new comment.
- Same comments, no changes → fingerprint unchanged → skip when marked, under the rule of Section 11B.4 step j.

The fingerprint deduplicates a set from poll to poll. Whether a changed set needs a turn is decided by the handed-off check (Section 11B.4 step j1).

The fingerprint is stored in `reaction_fingerprints` (Section 19.2) with kind `review`.

Debounce uses `PendingRetryAt`: the same mechanism as CI pending backoff. When review comments are detected but the newest comment timestamp is within the debounce window (`reactions.review_comments.debounce_ms`):

1. Set `LastEventAt` to the maximum `submitted_at` among the comments Section 11B.4 step g leaves.
2. Set `PendingRetryAt = LastEventAt + debounce_ms`.
3. Re-enqueue the entry. The next reconcile tick re-checks after the debounce window expires. An operator request (Section 13.7.2) can bring that check earlier. The check applies the window again, so the reaction dispatches no earlier than the window allows.

### 11B.8 Adapter registration

Each SCM adapter package registers its constructor in the SCM adapter registry under its kind, from an `init()` function.

The constructor receives the merged config: `reactions.review_comments.Extra` plus tracker credentials (API key, endpoint) when `tracker.kind` and the review comments provider match.

### 11B.9 Scope filtering

Review comment reconciliation only processes PRs created by Sortie:

1. An entry is created only when `SCMMetadata` reports `pr_number > 0` and non-empty `owner`, `repo`, and `branch`, except that the watch a review fix's exit restores takes the pull request the fix was dispatched for when the run reports no workspace or its metadata names none (Section 7.3). Since `.sortie/scm.json` is written by the agent inside a Sortie-managed workspace, this is inherently scoped.
2. Runtime scope: review polling processes entries in `pending_reactions`. Normal worker exit can create those entries while the issue is still claimed, a review fix's watch returns when the fix ends or leaves the retry slot (Section 7.3), and startup recovery can recreate them for recent handoff-stage issues after the claim has been released, and for held issues in any non-terminal state (Section 11A.10).

Future reaction kinds whose lifecycle outlives active tracker states MUST define restart recovery and kind-specific `.sortie/scm.json` metadata validation before they can be polled after handoff.

