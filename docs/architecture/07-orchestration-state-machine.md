## 7. Orchestration State Machine

The orchestrator is the only component that mutates scheduling state. All worker outcomes are reported back to it and converted into explicit state transitions.

### 7.1 Issue Orchestration States

This is not the same as tracker states (`To Do`, `In Progress`, etc.). This is the service's internal claim state.

1. `Unclaimed`
   - Issue is not running and has no retry scheduled.

2. `Claimed`
   - Orchestrator has reserved the issue to prevent duplicate dispatch.
   - In practice, claimed issues are either `Running` or `RetryQueued`.

3. `Running`
   - Worker task exists and the issue is tracked in `running` map.

4. `RetryQueued`
   - Worker is not running, but a retry timer exists in `retry_attempts`.

5. `Released`
   - Claim removed because issue is terminal, non-active, missing, or retry path completed without re-dispatch.

Important nuance:

- A successful worker exit does not mean the issue is done forever.
- The worker may continue through multiple back-to-back coding-agent turns before it exits.
- After each normal turn completion, the worker re-checks the tracker issue state.
- If the issue is still in an active state, the worker should start another turn on the same live coding-agent thread in the same workspace, up to `agent.max_turns`.
- The first turn should use the full rendered task prompt.
- Continuation turns should send only continuation guidance to the existing thread, not resend the original task prompt that is already present in thread history.
- With the comment feed on (`comment_feed.enabled`), every turn, continuation turns included, also carries the issue comments the conversation has not been given: the template places them through `comment_feed`, or the feed appends them after the prompt guidance for that turn. With the feed off, continuation turns read no comments.
- Once the worker exits normally with the issue still active and no handoff state configured, the orchestrator schedules a short continuation retry (about 1 second) so it can re-check whether the issue remains active and needs another worker session. Section 7.3 gives the full set of exit dispositions and the order they are evaluated in.
- With `reactions.ci_failure.hold_handoff` on, a run can end with its handoff not yet written. The claim is released as after a handoff, and the handoff hold keeps the issue out of dispatch (Section 7.3, Handoff hold).

### 7.2 Run Attempt Lifecycle

A run attempt transitions through these phases:

1. `PreparingWorkspace`
2. `BuildingPrompt`
3. `LaunchingAgentProcess`
4. `InitializingSession`
5. `StreamingTurn`
6. `SelfReviewing`, entered only when `self_review.enabled` is true and the coding turn loop completed successfully (not on turn failure). The loop leaves that state in three ways this phase admits: exhausting the configured turn budget, the agent writing the completion signal to the status file, and the agent declaring that the requested outcome already held and nothing needed changing. Read after a coding turn, a `blocked` signal never admits the run to this state; it remains an immediate exit regardless of configuration. A `blocked` signal the agent writes during a phase turn instead ends the phase and gives the run the blocked disposition of Section 7.3, on any of the three admissions above. A declared run's admission does not by itself confirm the declaration: the phase's own verification commands and review turn are what can falsify it, and any outcome other than exactly one recorded iteration ending on a `pass` verdict with no failing verification result retracts the declaration and returns the run to the disposition it would have taken had it exhausted its turn budget with no status file written.
7. `Finishing`
8. `Succeeded`
9. `Failed`
10. `TimedOut`
11. `Stalled`
12. `CanceledByReconciliation`

Distinct terminal reasons are important because retry logic and logs differ.

**Comment delivery.** With the comment feed on, the worker selects the pending comments at the start of every turn of the attempt (the first turn, each continuation turn, each reaction turn, and each self-review review and fix turn), renders that turn's prompt with them, and appends the feed's block unless the template placed them (Section 12.1). The worker takes the feed's configuration from the snapshot read when the attempt began. Once a turn has started with its prompt, whatever the turn's outcome, the worker reports the comments that prompt delivered to the orchestrator through a per-turn callback, and the orchestrator, which is the only writer of the given-comment record, writes them on its event loop. A report is applied only while the issue still has a running entry for the same dispatch, and a pending cleanup does not prevent it, because the agent received the prompt. Every report queued before a worker result is applied before that result is handled, on the normal path and in the drain at shutdown, so a run's last turn is recorded before its exit disposition runs. A report that is never recorded (the run context ended first, or the write failed) causes those comments to be delivered once more in a later run and loses none. A turn that never starts reports nothing, and the next boundary selects its comments again. A read or store failure at a boundary sends that turn's prompt without comments and never fails the turn.

### 7.3 Transition Triggers

- `Poll Tick`
  - Validate config, which forces a defensive reload, then apply the result to runtime state.
  - Reconcile active runs.
  - Run the periodic workspace sweep when due (Section 8.7).
  - Evaluate the instance spend ceiling (Section 8.4), whether or not validation succeeded.
  - Fetch candidate issues.
  - Dispatch until slots are exhausted, unless a spend window holds dispatch (Section 8.4). Dispatch is the only step gated on validation success.
  - Dispatched workers perform the optional dispatch-time in-progress transition (via `tracker.in_progress_state`) as their first step, before workspace preparation. Once it succeeds, the running entry holds the written state under the written-state rule (Section 11.1). No run of a held issue makes this transition (Handoff hold, below).

- `Worker Exit (normal)`
  - On a recognized status value, the worker leaves the coding turn loop rather than returning from it. The `SelfReviewing` phase runs first when its gate admits the exit (Section 7.2), followed by session teardown, the `after_run` hook, and only then the exit disposition below. The disposition itself is unchanged for both recognized values: what changes is the work performed ahead of it.
  - Unconditional steps, taken on every normal exit: remove the running entry and update aggregate runtime totals. Every exit also persists exactly one completed run attempt to SQLite after any handoff-evidence verdict needed for its status is known and before scheduling a retry. The normal exit-kind mapping supplies the status, unless the policy withholds the transition and the withheld verdict's own verification read (disposition 3 below) does not find the issue terminal: in that case the run instead records `failed`, with the evidence verdict named as the cause (§19.2). A withheld verdict whose verification read does find the issue terminal keeps the exit-kind mapping's status.
  - The exit then takes exactly one disposition. The conditions are evaluated in the order below and the first match wins, so an earlier disposition overrides every later one:

    1. The agent reported itself blocked through a soft stop. Suppress the continuation retry. Where the dispatch drives issue state, park the issue instead of merely releasing the claim: cancel any pending retry, release the claim, record a durable park keyed by issue ID, and apply the configured parking label to the issue through the tracker adapter. The park holds the issue out of dispatch until a later poll tick observes either a change in the issue's tracker state or the removal of a parking label the orchestrator has confirmed reached the tracker (§14.2). Where the dispatch does not drive issue state, cancel any pending retry and release the claim without recording a park. Blocked work has nowhere to continue to either way.
    2. The freshest tracker observation for the issue reports a terminal state, resolved with precedence reconciliation's observation, then the worker's own per-turn observation, then the state the running entry holds, each under the written-state rule (Section 11.1), or the withheld path's own verification read below reports one instead. Suppress the handoff transition and the continuation retry, cancel any pending retry, record the terminal outcome (Section 4.1.8), and release the claim. A terminal state is a decision already made about this issue; overwriting it with the handoff state would undo it.
    3. A handoff state is configured, the issue is still in an active state, the exit is not a blocked soft stop, and the dispatch drives issue state. Only where all four conditions hold, apply the run's frozen `tracker.handoff_evidence` policy as a fifth condition:
       - Under `off`, compute no verdict and preserve the previous handoff behavior.
       - `Work observed` permits the handoff. It also resets the issue's consecutive-absence count to zero immediately, even if the later tracker write fails.
       - `Absence of work observed` withholds the handoff.
       - `Evidence not determinable` permits the handoff under `observed` and withholds it under `strict`, where it is treated as an absence for the failure disposition and consecutive count. The verdict is recorded in either policy.
       - A run that declared the requested outcome already held, and whose declaration stood through the self-review phase where that phase ran, is tested ahead of the four branches above and always yields `work observed`, under every policy value including `off`: it runs no workspace inspection and cannot be withheld or classified as undeterminable. Under `off`, where no verdict is otherwise computed, the declaration still selects the transition target. The transition target for a declared run is `tracker.no_change_state` where that field is configured, and `tracker.handoff_state` otherwise; an undeclared run always targets `tracker.handoff_state`.

A verdict that permits the write first tries the hop when the run's rule carries `next` in the configuration in force at the exit, and performs the handoff transition (Section 11.5), or holds it (Handoff hold, below), when the rule carries none or the hop is not made. A hop replaces the handoff transition with a stage label write:

- The hop runs after the same verification read that precedes the handoff transition, so a terminal result suppresses it and the exit takes disposition 2.
- If the run's rule no longer exists or no longer carries `next`, if the rule `next` names no longer exists, or if that rule no longer carries a stage label, no hop is due: the exit reaches no hop decision, logs no warning, records no result, publishes no stage event, and performs the handoff transition.
- If the issue's consecutive hop count has reached `dispatch.max_consecutive_hops`, the hop is not made. The decision's result is `ceiling`, one warning is logged, and the exit publishes `stage.not_advanced` and records the result on the run's row before it performs the handoff transition. The count, which is durable and per issue, is checked before any tracker call.
- The orchestrator adds the next rule's stage label through the tracker adapter. If the add fails, the hop is not made. The decision's result is `failed`, and the exit publishes `stage.not_advanced` and records the result on the run's row before it performs the handoff transition. A failed hop is not retried by re-running the stage, because that spends a full agent run to repeat one label write.
- After a successful add, the orchestrator records the hop durably (the new count, the source and target rules, the target label, the outcome, and the source dispatch), which also deletes the issue's persisted retry entry in the same transaction. It then releases the issue's runtime state: the queued retry, whichever reaction kind owns it, and its persisted row, every pending reaction entry, every watch set aside for a queued fix and the record of ended fixes (Reaction watch, below), the reaction attempt counters, the comment caches, the handoff hold of a held issue, and the claim. The retry slot's incumbent is not kept, because the hop starts a new claim boundary.
- It then removes every other configured stage label that the dispatch read showed on the issue, deduplicated under the stage label comparison. A removal that fails leaves the label in place and logs a warning; the hop stands.
- A made hop records its result on the run's row, `advanced` or, when a removal failed, `partial`, together with the target rule, and publishes `stage.advanced` once the removals are done. It writes no tracker state, publishes the events a normal exit publishes with no retry pending, does not increment the handoff transition counter, and seeds no reaction entries. The issue stays in its active state. Its next dispatch is a fresh claim with a fresh session on the next rule, performed by the poll tick, which holds the issue out of every other rule until a read shows the label the hop added (Section 8.1).

The consecutive hop count resets when the handoff transition succeeds, at a worker exit or at the end of a handoff hold, when the exit takes disposition 2 or the issue is no longer active at exit, when a park is recorded, and when a park is released. Reconciliation, the retry handler, and the dispatch hold reset it when they observe the issue in a terminal state or in any state outside the active states (Section 8.5). A stage label change while the issue stays active, a failed handoff write, a withheld verdict, and a reload do not reset it.

A successful handoff transition records the handoff outcome with the state it wrote, or the terminal outcome when that target is a configured terminal state (Section 4.1.8). On a successful handoff transition, release the claim, unless the retry slot (Section 7.5) is occupied by an incumbent, in which case the incumbent is kept and the claim stays so the poll loop cannot clear it. On transition failure, a soft-stop exit releases the claim; a non-soft-stop exit schedules the continuation retry instead, unless the retry slot is already occupied, in which case the exit defers to the incumbent.

A verdict that withholds the write is, immediately before any of its effects, checked once more against the tracker: a `fetch_issue_states_by_ids` read for the issue, gated the same way the permit path's own pre-write read is gated. When that read reports a terminal state, the exit takes disposition 2 above instead. Only when it does not—because no terminal states are configured, the read reports an active state, the issue is absent from the response, or the read fails—does the withheld verdict make no tracker transition and leave the issue in its active state. Record the unsuccessful attempt, increment the consecutive-absence count, and use the ordinary failure path with exponential backoff and retry-slot arbitration—not the short continuation path. When the count reaches its ceiling, park the issue and stop the sequence as specified in §14.2.
    4. Any other soft stop. Suppress the continuation retry, cancel any pending retry, and release the claim. An unrecognized soft-stop reason is logged before taking this path.
    5. The issue is still in an active state and the dispatch drives issue state. Schedule the continuation retry (attempt `1`) so the next tick can re-check whether the issue needs another worker session, unless the retry slot is already occupied, in which case the exit defers to the incumbent instead.
    6. Otherwise the issue is no longer in an active state. Cancel any pending retry and release the claim, unless the retry slot is occupied by a foreign incumbent, in which case the incumbent is kept and the claim stays to protect it; with no handoff state, this protects a fix queued during the session, since the issue may have left the active states while a sibling reaction was still queued for it. With one, no fix is queued during a run (Section 7.5), and the retry queued then is that of a stalled run.
  - Reaction entries are enqueued only when the issue was claimed at the moment of exit, the exit either took the handoff disposition or left the issue still claimed, the exit was not suppressed by a terminal observation, and the exit did not make a hop. A made hop releases the issue's reaction state and seeds none. Because dispositions 3 and 6 can now retain the claim solely to protect a foreign retry-slot incumbent, the predicate is evaluated as if that claim had been released whenever it is retained for that reason alone, so protecting an incumbent never widens which reaction kinds a later exit seeds. A label-command dispatch still never satisfies this predicate: it takes disposition 6, and under this rule its retained claim counts as released for the predicate's purposes exactly as an ordinary released claim would.
  - Subject to that predicate, each configured reaction kind records its own pending entry when the workspace SCM metadata (§9.5) satisfies that kind's field requirements. The kinds are independent: several fire from one exit. An exit that holds the handoff counts as the handoff disposition here and seeds no `merge-completion` entry (Handoff hold, below). Every kind except the CI kind creates its entry only when no entry of that kind already exists, which preserves in-progress debounce state; the CI entry is rewritten on each exit so it always carries the ref the latest run pushed, and the rewrite cancels an unfinished triage run of the entry it replaces.
  - A reaction continuation's exit widens only the head watches (CI, review, bot-review, auto-merge, and merge-conflict). A continuation dispatched while the issue reads as the handoff state releases its claim at exit, so it passes neither clause of the predicate above; its start removed the watch that scheduled it, and its push may give the pull request a new head. A normal exit of a known read-write reaction kind (every kind but `label-review`) that the issue was claimed for, that did not end blocked, that did not find the issue terminal, and that made no hop therefore seeds each configured head watch from the workspace metadata exactly as a handoff exit would. A soft stop other than blocked (for example `needs_human_review`) counts as a normal exit here, so the watch that would see the next conflict or failure on the head is always back. It seeds no `label-review`, `label-fix`, or `merge-completion` entry.
  - A CI, review, bot review, or merge conflict fix also gets the watch of its own kind back at its exit, whatever the exit kind (Reaction watch, below).

- `Worker Exit (abnormal)`
  - Remove running entry.
  - Update aggregate runtime totals.
  - Persist completed run attempt to SQLite.
  - For a retryable error, schedule an exponential-backoff retry when the retry slot (Section 7.5) is free; defer to the incumbent already occupying it otherwise, keeping the claim. A refusal by a provider usage limit with a reset in the future follows the usage-limit hold instead (Section 8.4). A launch failure (`agent_not_found`, `invalid_workspace_cwd`) is retryable, so the issue recovers once the host is repaired; under `--once` it schedules no retry and releases the claim.
  - For a non-retryable error, schedule no retry. A run that ended at a token limit (`turn_token_limit`), whose dispatch drives issue state and whose freshest tracker observation is not terminal, parks the issue with reason `turn_token_limit` (§14.2): the park releases the claim, cancels any retry the slot holds, stores the park record, and applies the parking label. The state the park records follows the written-state rule (Section 11.1). An ordinary run, one with no reaction kind, parks the issue on the same terms when it ends `turn_refused` (reason `agent_refused`), `turn_input_required` (`input_required`), or `turn_outcome_unknown` (`outcome_unknown`). Every other non-retryable exit releases the claim and records no park, a token limit in a label-command run and these three errors in a reaction run included.
  - While an issue is parked, for any reason, the CI, review comment, bot review, and merge conflict triggers start no run for it, and a park that ends a fix puts the fix's watch back and lifts its mark (Reaction watch, below). A park does not hold label commands, because a person issues them; a per-issue budget ceiling does (Section 11F).

- `Agent Update Event`
  - Update live session fields, token counters, and the agent kind's usage windows.
  - Every agent update and self-review progress message a worker delivered before its exit is applied before that exit is handled, so no message from one run is applied after its exit or to a later run of the same issue. A usage figure applied this way for a run whose exit is being handled or already waiting is evaluated against neither an in-flight ceiling (token or money) nor the token warning threshold, because that run has already ended; the run's recorded total carries the figure to the next dispatch decision.

- `Retry Timer Fired`
  - While an instance spend window holds dispatch, re-arm the retry one `polling.interval_ms` ahead and start nothing, leaving its attempt count, claim, and persisted entry unchanged (Section 8.4).
  - Otherwise re-fetch active candidates and attempt re-dispatch, or release claim if no longer eligible.
  - A retry that starts a fix marks the fix's fingerprint dispatched and removes that kind's watch. A retry dropped without starting a run leaves the watch to Reaction watch, below. A CI fix of a held issue also stores its count of fixes in the handoff hold.

- `Reconciliation State Refresh`
  - Stop runs whose issue states are terminal or no longer active.
  - Put back the watches whose queued fix is gone, run the hold pass over the held issues (Handoff hold, below), and hold the due watches of an issue that reads outside the handoff state (Reaction watch, below).

- `Stall Timeout`
  - Kill the worker unconditionally, then either schedule an exponential-backoff retry when the retry slot (Section 7.5) is free, or defer to the incumbent already occupying it.

- `CI Status Failing`
  - The `ci` entry of a held issue takes its own check instead of the steps below (Handoff hold, below). While `reactions.ci_failure.hold_handoff` is on, a failing status after a handoff means that a required check failed (Section 11A).
  - If an escalation stands on the entry (Section 11A.7), re-enqueue it with backoff and take none of the actions below: no retry-slot consult, run-history row, counter increment, dispatch, or escalation action. The escalation ends on a passing verdict, a new head, a `reactions.ci_failure.max_retries` reloaded above the fixes dispatched, a merge, a close, a missing pull request, or a person's answer (the issue moved out of `tracker.handoff_state`, or its park released so Sortie runs it again). A close does not end an escalation with the trigger `pull_request_closed` (Reaction watch, below). Only a budget escalation ended by a reload goes on to the steps below on that pass.
  - If the issue is parked, or a per-issue ceiling holds it (Reaction watch, below), defer: re-enqueue the entry with backoff and the wait `parked` or `budget`, restart its watch window, and take none of the actions below.
  - Consult the retry slot (Section 7.5) first. If an incumbent occupies it, or a run of the issue is active while a handoff state is configured, defer: re-enqueue the pending entry with backoff, leaving its creation time unchanged, and take none of the actions below on this tick: no run-history row, no counter increment, no dispatch, and no escalation.
  - On a free slot: persist CI failure run history (Section 11A.6).
  - If the CI fix counter is below `reactions.ci_failure.max_retries`: increment it and schedule a CI-fix dispatch with failure context injected into the prompt.
  - If the counter has reached `reactions.ci_failure.max_retries`: escalate with that count of fixes dispatched (apply the label or emit the escalation event per the `escalation` posture, Section 5.3.8), cancel retry, release the claim unless a worker runs for the issue (that worker's exit decides it). The entry stays pending with the escalation recorded on it, and the counter stays at the budget while the escalation stands.

- `Review Comments Detected`
  - Compute fingerprint from the IDs of the actionable review comments. An outdated comment is one of them only when it reaches a run (Section 11B.4 step g).
  - If the fingerprint's dispatched mark, or the fix that just ended, holds the subject back (Reaction watch, below): skip.
  - If no surviving comment is new, that is, every one was given to an earlier run of the issue (the persisted handed-off set) or is carried by the issue's running turn: take no action, keep watching, and mark the fingerprint dispatched when the handed-off set alone covers the set. A set that only lost members, or one that recurs after a larger set, settles here. For `reactions.bot_review`, the reported set counts with the handed-off set.
  - If within debounce window: defer to next tick.
  - If the issue is parked, or a per-issue ceiling holds it, defer with the wait `parked` or `budget` and restart the watch window (Reaction watch, below).
  - If the retry slot is occupied by an incumbent, or a run of the issue is active while a handoff state is configured, defer instead (Section 7.5).
  - On a free slot, decide the continuation budget after the slot arbitration. Below `reactions.review_comments.max_continuation_turns`, schedule a review-fix dispatch with review comment context injected into the prompt.
  - If continuation turns are exhausted: escalate (apply the label or emit the escalation event per the `escalation` posture, Section 5.3.8), cancel retry, release the claim unless a worker runs for the issue (that worker's exit decides it), recording nothing in the handed-off set. The entry stays pending with the escalation recorded on it, and so does its counter, until the escalation ends (Section 11B.6); a standing escalation dispatches nothing and is never aged out. The set holds a new comment, because the check above settles every other set. For `reactions.bot_review`, only a new inline comment escalates, and its escalation leaves the claim and the retry in place (Section 11D.5).

- `Merge Completion Observed`
  - Observed on the reconcile tick for an issue still parked in `tracker.handoff_state` and not currently claimed by the orchestrator.
  - While the pull request remains unmerged, wait without aging the missing-identifier condition. The first `Merged == true` response without a commit identifier starts a persisted thirty-minute grace period; retry that condition with pending backoff, then, if it remains unresolved, begin a `missing_merge_commit` escalation: attempt the configured escalation and keep the entry pending, watching for the commit identifier, with no transition. Successful delivery is recorded once; a failed delivery is retried once by the first pass after a restart or by a later fresh pending entry, and never by restarting the grace period.
  - Latch idempotency on the merge commit identifier; a commit already latched and dispatched is dropped without a transition.
  - Transition the issue to `reactions.merge_completion.target_state`, the last orchestrator-driven tracker-state write in an issue's life, after the optional dispatch-time in-progress transition and the handoff transition, on worker exit or at the end of a handoff hold (§11G).
  - On failure, route by tracker error kind (§11G.5): a transport or API failure, or any other kind, retries with backoff bounded by `reactions.merge_completion.max_retries`, then escalates; an auth or payload failure escalates immediately, consuming no retry budget, and an escalation keeps the entry pending and makes no further transition call until it ends (a restart resumes one call, Section 11G.6); a not-found issue stops, marks the fingerprint dispatched, and logs a warning, with no escalation.
  - No orchestration-state transition occurs: the claim was already released when the issue entered the handoff state.

#### Reaction watch

A *fix* is a continuation run that the CI, review comment, bot review, or merge conflict reaction schedules, and these are the *fix kinds*. A label command is not a fix kind. The *watch* of a fix kind is its `pending_reactions` entry, the *mark* is the dispatched flag on the kind's `reaction_fingerprints` row, a *try* is one count in `reaction_attempts`, and the *subject* is what a fix is scheduled for: the head commit, or the comment set for the review kinds.

A fix kind's watch is away only while its own fix is queued or running. It comes back when that fix ends or leaves the retry slot, unless the issue is gone, terminal, or handed to its next stage, or a person moved a held issue to an inactive state (Handoff hold, below).

**Queued and started fixes.**

- Scheduling a fix counts a try and sets the kind's watch aside, outside `pending_reactions`.
- When the fix starts, its fingerprint is marked dispatched, and both the set-aside watch and any pending entry of the kind are deleted.
- Each reconcile pass, after it re-arms overdue retries (Section 7.5), puts back every set-aside watch whose fix has left the retry slot, once no run of the issue is in flight. The put-back clears the recorded head time, so a dropped rebase's unchanged head does not read as a person's push that resets the count, restarts the watch window, and returns the try of a fix that never started. An entry the kind already has stays as it is.
- A retry timer that finds no issue, or an issue without an ID, identifier, or title, discards the set-aside watch.

**Worker exit.** Every exit that makes no hop applies the following, whatever the exit kind.

- An exit that finds the issue terminal, by the run's own observation, the verification read, or a terminal handoff target, deletes the issue's tries, set-aside watches, and ended-fix records, and restores no watch.
- A fix whose kind has no pending entry gets one, built as a normal exit builds it (Section 9.5). When the retry slot holds a retry of that fix, the watch is set aside with it instead.
- A fix that stopped `blocked` gets its try back.
- When the issue is parked, the fix's mark is lifted and the fingerprint is kept.
- The pull request comes from `.sortie/scm.json`. A fix that reports no workspace path, or whose file names no pull request, uses the pull request it was dispatched to continue.
- A run's comments are recorded as handed off when it exits normally, except the comments of a review or bot review fix that stopped `blocked` or whose handoff was withheld.

**Marks.** When a fix ends while the kind's stored fingerprint is still marked dispatched, the orchestrator records in memory, for that issue and kind, the end time and the fingerprint. A fingerprint stored during the run is unmarked and is not recorded as the one the fix was given. When the fingerprint cannot be read at the exit, the record holds the end time alone. A later run of the issue moves that time forward, because any run may push.

- For a kind with no such record, the stored mark alone decides: a marked subject is skipped.
- For a kind with a record, the stored mark is ignored. The pass skips only the subject the recorded fix was given, or any subject when the record holds no fingerprint, while a run of the issue is in flight and until one minute has passed since the recorded time, so the forge can show a new head. A CI head that differs from the stored one is that new head and never waits.
- A triage answer of `handled` deletes the kind's record, so the mark that answer sets holds.
- For the review kinds the handed-off comment set also applies: a set with no new comment starts nothing (Section 11B.4).
- For the `ci` watch of a held issue, a head that still fails one minute after its fix ended gets the next fix within `max_retries`. A marked head with no record of an ended fix is older than the handoff hold, because a person had moved the issue to the handoff state, and it starts no fix: when a required check failed on it, the hold ends with `fixes_used_up` (Section 11A.10).
- When a person moves a held issue to the handoff state and the hold ends with `moved`, the commit of the hold (the head last read, or the last run's own commit until a head is read after that run) is stored as the `ci` head and marked, and the record of the ended `ci` fix is deleted. No CI fix starts until the watch reads another head, whether or not a fix was queued. The watch reads no earlier than one minute after the issue's last run ended, a time kept in memory, so a forge that shows a push late does not lift the mark. A queued review fix, bot review fix, or rebase that the move canceled can start again. A run commit that is unknown, never reached the forge, or appears there later than that minute lets a failing head pass for another one, which starts at most one more CI fix within `max_retries`; that fix moves the issue out of the handoff state.

**Holds.** A *hold* keeps a due watch from starting anything, and the state API serves it as the entry's `wait`. It is not the *handoff hold* of a held issue (below). A fix pass also waits, as `retry_slot`, while the retry slot is taken (Section 7.5).

| `wait` | Applies when | Where it is checked |
| --- | --- | --- |
| `parked` | The issue is parked, for any reason | In each fix pass, immediately before the retry-slot check |
| `budget` | The issue is not parked, and `agent.max_sessions`, `agent.max_tokens`, or `agent.max_cost_usd` holds it (Section 8.4) | In each fix pass, immediately before the retry-slot check |
| `issue_state` | The issue reads outside `tracker.handoff_state` (every state does when none is configured) and has no running, retry, or claim entry, no park, and no handoff hold | After the tracker state refresh, for each due entry with no standing escalation, with no forge call. A failed refresh keeps the entries that already wait this way |

An entry on hold appends no run-history row, spends no try, runs no triage, escalates nothing, and restarts its watch window. The CI, review comment, and bot review passes apply the mark rules before the `parked` and `budget` checks, so for the first minute after a fix ends in a park an entry with an unchanged subject shows its ordinary wait. The merge conflict pass checks the holds first. A hold that has lasted longer than `workspace.retention_days`, when that is set, ends the watch: the entry is dropped as an elapsed watch window drops it, with a warning naming the wait.

**Held issues.** Sortie drives an issue that has a handoff hold, as it drives one with a running, retry, or claim entry: its watches act although it reads outside the handoff state, and no state reading ends its review or merge conflict escalation. The watch windows of `review`, `bot-review`, and `merge-conflict` do not run out while the issue is held, and are measured from the handoff afterwards.

The `ci` watch of a held issue is read by the check of Section 11A, and its watch window does not apply. It never waits as `issue_state`. A failing head waits as `parked` while the issue is parked, and one that a budget ceiling holds ends the handoff hold instead of waiting.

- **The scan.** On a tick, a held issue with no active run, no queued run, and no `ci` watch, pending or set aside, gets one, due at once. This covers a restart, a park longer than `workspace.retention_days`, and an issue the tracker did not find for a moment. The watch is built as startup recovery builds it, from the issue's latest successful run and the pull request of the handoff hold. The scan sets the count of fixes to the stored one, and when the stored `ci` head is marked and triage has not handled it, records that its fix ended now.
- **The stored count.** `reaction_attempts` alone counts the CI fixes. The handoff hold keeps a copy, written when the hold starts and when a CI fix starts, and read by the scan. While the issue is held, a new head, someone else's push included, does not reset the count. It resets when a person takes the issue back, by a move to any state but the handoff state or a terminal one, or by a release of its park.

**A closed pull request.** A merged, closed, or missing pull request ends a `ci` watch and its escalation, with one exception. An escalation with the trigger `pull_request_closed`, which a handoff hold leaves when its pull request was closed without a merge, stays on the watch after the close. The pass stops at the closed pull request, so it starts no run and announces nothing again, and the watch looks again after its usual backoff with the wait `poll_interval`, also after `hold_handoff` was switched off. No time limit ends the escalation; Section 11A.7 lists what does.

**What each ending leaves.** A try comes back only when the fix never started or stopped `blocked`, and a blocked stop needs a release before another fix starts. An unchanged subject therefore takes the next try, which is another fix while tries remain and the configured escalation after that. No ending escalates at once. In both tables the holds above apply first.

| A started fix ends with | Watch | Mark | Try | What a person sees |
| --- | --- | --- | --- | --- |
| A normal exit, `needs-human-review`, or `no-change-needed`, and a new subject | Back | None on the new subject | Spent | The next try if the new subject fails, conflicts, or draws a comment |
| The same, with the comments unchanged (review, bot review) | Back | Stands | Spent | The answer on the pull request, because a run was given every comment (Section 11B.4) |
| The same with the head unchanged (CI, merge conflict), an error with no retry, a cancellation, a run stopped at a ceiling, or a retried error while another kind holds the retry slot | Back | Ignored after one minute | Spent | The next try. A bot review with no inline comment never escalates (Section 11D.5), so it ends in silence |
| A retried error, a stall, a usage limit, or a withheld handoff | Back once the retry ends or is dropped | Stands until then | Spent once | The retry on the dashboard |
| `blocked` | Back, waits as `parked` | Lifted | Returned | The parking label, then the same fix after the release |
| A token limit, or the consecutive-absence ceiling (Section 14.2) | Back, waits as `parked` | Lifted | Spent | The parking label, then the next try after the release, which for a rebase at `max_retries: 1` is the escalation |
| The process stopping | Rebuilt at startup for an issue in the handoff state (Section 7.4) | Stands | Count lost | Nothing on that subject |

A terminal issue, a terminal `tracker.no_change_state`, and a stage hop leave neither a watch nor a count.

| A queued fix is dropped because | Watch | Then |
| --- | --- | --- |
| The issue reads no state twice, or its state or an open blocker has paused the retry for 30 minutes | Back, waits as `issue_state` | It acts once the issue is back in the handoff state. An active issue gets an ordinary run, whose exit seeds every watch |
| `agent.max_sessions`, `agent.max_tokens`, or `agent.max_cost_usd` is reached | Back, waits as `budget` | One `budget.held` notice, and an attention item until the ceiling rises, the issue leaves the active and handoff states, or, in the handoff state, no fix watch of the issue is left. It acts when the ceiling rises, with the exception below for failing checks. An active issue waits as `issue_state` and gets an ordinary run then |
| The issue is parked | Back, waits as `parked` | It acts after the release |
| A fresh run of the issue takes its place, or another run ends on a soft stop and its handoff is neither made nor withheld | Back once no run of the issue is in flight | It decides again from the live subject |
| The issue is not found, or is returned without an ID, identifier, or title | None | Nothing, because no issue is left to work on or to tell |

The exception for failing checks: the CI pass stores a `ci_failed` run-history row (Section 11A.6) before the retry timer reads the session count, and `agent.max_sessions` counts that row. A waiting CI fix therefore starts only when `max_sessions` is at least the issue's used sessions plus two. Each refused try stores one more row, so raising the ceiling by one each time never starts the fix, and raising it by two is enough only when the used count equals the old ceiling.

A dropped retry of a started fix keeps its try spent and follows the row of that fix's last ending.

Set-aside watches and the record of ended fixes are not persisted. No run outlives its process, so when startup recovery rebuilds a watch of one of these four kinds whose stored fingerprint is marked dispatched, the orchestrator records that fingerprint as the subject of a fix that ended at that moment, and the rules above apply: the subject is skipped for one minute and then acted on again, unless its comments are recorded as handed off, triage answered it `handled`, or a park, a per-issue budget, or a standing escalation holds it. A `ci` watch gets no record when its fingerprint is the commit that a person handed off before its checks passed (`moved`), nor when the issue's outcome cannot be read. A fingerprint that cannot be read gives a record with the end time alone. The `ci` watch of a held issue gets its record from the hold pass instead. The try counters start at zero in a new process, so a process that restarts again and again can start one fix for the same subject after each restart that it survives by more than the minute.

#### Handoff hold

With `reactions.ci_failure.hold_handoff` on (Section 5.3.8), a run that would take the handoff write can end without it, so that the move to `tracker.handoff_state` waits for the checks of its pull request until the hold ends. The *handoff hold* is the durable record of the write that waits, and a *held issue* has one. The held issue keeps its tracker state, occupies no agent slot, and gets no new run from a poll tick (Section 8.2), although reaction fixes still start.

**Start.** A normal exit that takes disposition 3 with a permitting verdict, and makes no stage hop, holds the handoff when all of the following are true:

- `hold_handoff` is on, a CI status provider and an SCM adapter exist, and the process does not run with `--once`.
- The transition target is the handoff state, or the issue already has a handoff hold.
- `.sortie/scm.json` names a pull request with its number, owner, repository, and branch, or the issue already has a handoff hold.

Otherwise the exit does what it does without the setting and removes a handoff hold the issue still has, and while the setting is on, one `Info` record says why there is no hold.

A holding exit reads the issue with `fetch_issue_by_id` before it writes the run's history row, in place of the read before the handoff write:

| The read shows | Result |
| --- | --- |
| An active state; for a held issue, the state it was held in, or any active state when the handoff hold records none | The handoff hold starts or goes on |
| The handoff state | Nothing is written, the outcome carries the reason `moved`, and reactions start as after a handoff |
| A terminal state | The terminal disposition (2) |
| Any other state, or no such issue | Nothing is written, the claim is released, and no reaction starts |
| Nothing, because the read failed | The handoff hold starts or goes on |

Every result that neither starts nor continues the handoff hold removes the one a held issue has. For a held issue, the handoff state and any other state are a person's move (below). A run that already recorded its issue outside the active states takes the path it takes without the setting. When that state is the handoff state, an issue without a handoff hold gets the reason `moved` only when its run was dispatched in another state and left a pull request, so a reaction fix that is dispatched and ends in the handoff state is nobody's move.

**While it lasts.**

- The handoff hold is stored in the transaction that writes the run's history row. A rule with `next` decides its hop after that row, so the hold is then saved right after a hop that was not made, and a crash between the two costs one more run.
- The exit writes no tracker state, records no `handed_off` outcome, and counts no handoff. A queued fix or label command keeps the retry slot and the claim; otherwise any queued retry is canceled and the claim released. The stall retry of the ending run is canceled whatever reaction kind it carries. The stage hop count stays until the write.
- Reactions are seeded as after a handoff, except `merge-completion`, which acts only in the handoff state (Section 11G). A standing `ci` escalation of the issue ends.
- Only a new handoff hold publishes `handoff.held` (Section 5.3.10).
- No run of a held issue makes the dispatch-time in-progress write.
- A run of a held issue that ends `blocked` (a label command's run excepted), or in a park for any reason other than the token limit, ends the handoff hold, and nothing is written. A run of a held issue that makes a stage hop ends it too: the exit removes the handoff hold with the rest of the issue's runtime state and writes no handoff, so the next stage can be dispatched. Every other ending keeps it. A person's release of the park of a held issue ends the hold, and the issue is dispatched as after any release. A terminal issue loses its handoff hold with the rest of its runtime state.

Section 11A.10 defines what the handoff hold records, its limit, the check of a held head, the reasons a hold ends with, the delayed handoff write, and what a person's move does. A later run of the held issue keeps the time the hold began and the held state, takes the pull request from `.sortie/scm.json` when the file names one, and clears a stored end reason.

**Each tick.** The hold pass runs inside the tracker state refresh (Section 8.5), also after a failed read. For each held issue with no active run:

- When `hold_handoff` is off, no CI provider or SCM adapter exists, or the process runs with `--once`, the handoff hold ends with `switched_off`, or is removed when no handoff state is configured (Section 11A.10). A failed write backs off before the pass tries again.
- When the refresh succeeded and the issue is missing from it or does not read the held state, a direct read decides. No such issue removes the handoff hold and releases the issue as a terminal one; a terminal state records the terminal outcome and releases it; a failed read waits for the next tick; an active state is recorded as the held state when none is recorded; any other difference is a person's move. An empty state counts only at the second consecutive reading.
- When the limit has run out, the queued run of a fix kind is canceled. The next reconcile pass puts its watch back and returns its try.
- When no run is queued and no `ci` watch exists, the scan creates the watch (Reaction watch, above).

At an exit, a person's move is applied after the run's own watch and ended fix are restored.

### 7.4 Idempotency and Recovery Rules

- The orchestrator serializes state mutations through one authority to avoid duplicate dispatch.
- `claimed` and `running` checks are required before launching any worker.
- Reconciliation runs before dispatch on every tick.
- Restart recovery uses persisted state from SQLite for retry queues, session metadata, parked issues (including a park a person released that the issue's next primary dispatch has not yet consumed), budget-hold notice records (the durable record that a `budget.held` notice reached at least one destination; a hold with no destination records nothing and is routed again on a later pass), attention acknowledgements (the durable record that a person has seen an attention item), and handoff holds, supplemented by tracker polling for current issue states and filesystem inspection for workspace existence.
- Startup pending reaction recovery uses `run_history`, tracker state, and `.sortie/scm.json` to reconstruct runtime `pending_reactions` for recent handoff-stage runs and for held issues before the first poll tick. For a held issue it accepts any non-terminal state and leaves the `ci` entry to the hold pass and the `merge-completion` entry to the end of the hold. The scan is bounded by `PendingReactionRecoveryLookback` and a fixed candidate cap. A startup pass that fails (its run-history load or its tracker read) changes no state and is run again at the start of a poll tick, before the reconcile pass, until one succeeds, backing off after five failures up to five minutes (Section 14.3); a retry skips every kind already watched and every issue running, retry-queued, or claimed by then.
- Startup terminal cleanup maps existing workspace directories to issue identifiers, queries the tracker for the states of those specific issues, and removes the ones in terminal states. An issue that reaches a terminal state through the merge-completion transition (§11G) becomes eligible for this same cleanup without a human relabeling it first.

#### Startup Recovery Sequence (SQLite)

1. Open or create the SQLite database and run schema migrations.
2. Load persisted retry entries from SQLite.
3. Reconstruct retry timers from persisted `due_at` timestamps.
4. Load persisted park records from SQLite and reconstruct the runtime park set before the event loop starts, so a parked issue stays out of dispatch across the restart. A record a person already released loads as a pending release instead, so the issue stays dispatchable and its next primary dispatch carries the hand-over (Section 14.2).
   Then load persisted stage hop records and reconstruct each issue's hop count, latest hop, and hold flag, so the count and the hold survive the restart. A record with an empty issue ID is skipped with a warning, and a failed load starts with none.
   Handoff holds load before the first tick as well, and a failed load starts with none.
5. Load persisted budget-hold notice records from SQLite and reconstruct the runtime notice memory before the event loop starts, so a hold already announced to its destinations before the restart is not announced again after it. A record exists only for a notice that had at least one destination.
6. Load persisted attention acknowledgements from SQLite before the event loop starts, so an attention item whose `id` survives the restart keeps its acknowledgement (§13.7.2). A record that does not parse is skipped with a warning, and a failed load starts with none.
7. Load persisted usage-limit holds from SQLite before the first tick, so a hold a provider usage limit began before the restart still stops new sessions of its agent kind, or of that kind on one model, until its reset. A hold whose reset has passed loads and has no effect, and a failed load starts with none. The restored retry entries keep the reset as their due time and their `usage_limit` origin trigger, so a refused issue's retry is still the first dispatch the hold admits.
8. Map existing workspace directories to issue identifiers, query the tracker for the states of those specific issues, and clean the ones in terminal states.
9. Construct reaction providers and call `RecoverPendingReactions` to restore eligible CI and review pending entries for handoff-stage issues and held issues.
10. Query tracker for active issues and reconcile with persisted state.
11. Begin normal polling loop.

### 7.5 Retry-Slot Arbitration

Retry staleness is measured from a monotonic timestamp captured before arming the timer. A pause while scheduling must not make the timer's own due event look premature and leave the retry waiting for overdue recovery.

`retry_attempts` holds at most one entry per issue: the retry slot. The entry's reaction kind records the owner, with the empty string meaning the orchestrator's own continuation lane. Every code path that wants to schedule a retry for an issue (a challenger) checks whether the slot is occupied before writing. A non-nil occupant (the incumbent) means another unit of work already owns the issue's next dispatch; the challenger defers instead of overwriting it, leaving the incumbent untouched and making no other state mutation. The rule keys on occupancy alone: it does not compare owners, rank reaction kinds, or preempt.

A CI, review comment, bot review, or merge conflict fix that leaves the slot without starting does not take its watch with it: a reconcile pass puts the watch back once no run of the issue is in flight, and returns the unused try. The exceptions are an issue that is terminal or handed to its next stage, one that the retry timer cannot find, and one that is returned without an ID, identifier, or title (Section 7.3, Reaction watch).

Only two writers are exempt from checking first, because each frees the slot itself immediately before writing back into it: the retry-timer handler's inner reschedule and its re-arm under a spend hold (Section 8.4), which pop and delete the entry they are replacing before rescheduling it, and the overdue-retry re-arm pass (below), which cancels the same entry before re-arming it with a zero delay. Every other writer is admitted only into a free slot.

**The wait for an active run.** While a run of the issue is active and `tracker.handoff_state` is set, a CI, review comment, bot review, or merge conflict pass that reaches its retry-slot check takes the slot as occupied, with `hold_handoff` on or off. The pass queues no run, starts no triage, takes no try, and begins no escalation. The watch stays pending with the wait `retry_slot`, and keeps the next check and the watch window of a taken slot. The test sits where each pass consults the slot, after the reads that can end an escalation, and the check of a held issue's `ci` watch makes it first. After the run ends, the next check decides from what the forge shows then. A fix queued during the run would instead start once the run ended, on a failure, a comment, or a conflict that the run may already have dealt with, and would move the issue out of the handoff state. Without a handoff state no pass waits, because every normal exit queues a continuation and a waiting watch would never get the slot. A label command is not a fix kind, and waits for a run of another kind (Section 8.5).

Two liveness bounds keep an arbitrated slot from being held for the process lifetime:

- A reaction retry that the issue's own current state does not permit to dispatch is rescheduled with backoff, but only for as long as it has been pausing consecutively for that reason. Once that dwell reaches 30 minutes, the entry is dropped instead of rescheduled, its persisted row deleted, the claim released, and a warning logged naming the kind and how long it had paused. A dropped fix's watch comes back and waits as `issue_state` (Section 7.3, Reaction watch). The dwell resets whenever the entry is held for any other reason, so an otherwise healthy retry is never penalized for an unrelated pause.
- A retry entry whose timer event was dropped (Section 8.4) never fires again on its own. A reconcile pass detects any entry whose due time is more than 60 seconds in the past and still carries an active timer handle, and re-arms it with a zero delay, changing nothing about the entry but its timer. A retry reconstructed at startup and still awaiting its first activation is excluded from this pass, so a restart alone never produces the re-arm warning.
