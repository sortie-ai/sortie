# Reconciliation of active runs

Reconciliation compares the runs that Sortie holds with what the agents and the tracker show. It exists because the world changes while an agent works: a session can go silent, and a person can close or move the issue. It stops such runs, and it keeps the recorded state and labels of the others up to date.

It runs at every poll tick before dispatch, also on a tick whose preflight fails and dispatches nothing. Its steps are:

1. Re-arm [retries whose timer was lost](retry-and-backoff.md#a-retry-whose-timer-was-lost).
2. Put back the watches of fixes that left the retry slot without starting ([reaction watch](../reactions/watch.md)).
3. [Stop stalled runs](#stall-detection).
4. [Read the issues](#state-refresh) from the tracker and act on their states, the [handoff holds](handoff-hold.md) included.
5. Run the reaction passes: CI, human review, bot review, merge conflicts, auto-merge, label commands, and merge completion, in this order. Under [`--once`](once-mode.md) this step is left out.

Reconciliation cancels a worker and does not wait for it. The running entry stays until the worker has ended, and the [exit](run-lifecycle.md#canceled-exit) does the rest.

## Stall detection

A run is stalled when more than [`agent.stall_timeout_ms`](../configuration/agent-settings.md) has passed since its last agent event. Before the first event, the time counts from the start of the run. An event that the worker has sent but the event loop has not handled yet counts too, so a busy Sortie does not take a working agent for a silent one. With a value of zero or less, nothing is ever stalled.

Sortie cancels a stalled run on the next tick and logs `stall detected, cancelling worker` at `Warn`. It then schedules a [retry](retry-and-backoff.md#what-starts-a-retry) with the trigger `stall` and the ordinary backoff. If a retry already waits for the issue, that one stays. While the worker is still stopping, each tick cancels it and logs the warning again.

## State refresh

One tracker call reads the state and labels of the following issues. If there are none, or no tracker is configured, the call is not made.

- Issues with an active run.
- Issues with a pending reaction.
- Issues under a handoff hold.
- Issues with a [stage hop](stages.md) record, whether they run or not.

An issue that the answer leaves out, a deleted one included, keeps its run and its records until a later read shows a state. Its count of [readings without a state](#an-issue-that-reads-no-state) does not change either. One case differs: if its `ci` watch escalated because the pull request was [closed during a handoff hold](../reactions/escalation.md#a-pull-request-closed-during-a-handoff-hold), and no run is active, Sortie reads the issue directly and releases everything when it is gone.

If the call fails, every worker keeps running and no state is acted on (`tracker state refresh failed, keeping workers running`, at `Warn`). The handoff holds and the reaction passes of this tick still run, and the next tick reads again. The handoff holds are checked only after the states of all issues in the answer have been handled.

### What a state does to a run

| State of the issue | Effect on the active run |
| --- | --- |
| Active | Keeps running. The running entry takes the state and labels of the read. |
| The handoff state | A run that a reaction or label command started keeps running and takes the read. Any other run is stopped. |
| Terminal | Stopped. The workspace is removed after the worker has ended. |
| Any other state | Stopped. The workspace stays. |
| No state | [Keeps running once, then stopped](#an-issue-that-reads-no-state). |

When a run stops because its issue is no longer active, a retry that waits in the slot stays, together with its row. If none waits, a leftover row is deleted. The retry that stays is limited: with a handoff state it can only be the retry of a stalled run, and without one it can also be a fix that was queued during the run.

The log records are `stopping worker for terminal issue` and `stopping worker for non-active issue`, at `Info`.

### An issue that reads no state

On a tracker that takes the state from labels, an issue reads no state when none of its labels names a configured one. A person who changes a state label can cause this for a moment, so one reading never stops a run: the first is logged as `deferred stop for issue without a state label` and changes nothing else. A running issue that loses its state label therefore stops at the second poll in a row, as an inactive issue does. A reading with a state in between starts the count again.

A run that ends before the second reading takes the exit of its last known state. If that was an active one, the finished work is handed off.

The same count decides for the stage hop record of an issue, separately from the run: the second reading in a row ends it.

### A terminal issue

A terminal state ends everything Sortie holds for the issue, whether or not a run is active:

1. Record [how the work ended](issue-outcome.md). If the issue has a pending merge-completion or auto-merge watch, Sortie reads that pull request once, and the outcome is `merged` when it was merged.
2. Cancel the run.
3. Release the handoff hold, the pending reactions, the watches of queued fixes, the try counters, the escalation records, the retry with its row, and the claim.

The record of which pull request subjects were already handled stays. The log record is `released reaction state for terminal issue`.

### Stage hops, escalations, and holds

The read also changes what Sortie holds for an issue beside its run:

- Whether or not a run is active, a terminal or inactive state ends the [stage hop](stages.md) count. A change of the stage label in an active state does not.
- A state outside the handoff state ends the standing [escalations](../reactions/escalation.md) of an issue that Sortie does not drive, after a direct read confirms it, and [holds back](../reactions/waits.md#holds-parked-budget-and-issue_state) the fixes of its watches.
- While no run of the issue is active, a handoff hold is checked against the state ([handoff hold](handoff-hold.md#what-each-tick-does)).

### Order of reads

A read replaces the recorded one only when it started later. This keeps a slow answer from undoing a newer one. A read for an issue without an active run is not recorded on any run.

## The state Sortie wrote itself

Some trackers answer a read from a search index that trails a write. Right after Sortie has moved an issue to `tracker.in_progress_state`, a read can therefore still show the state from before. Sortie then trusts its own write:

- After the move succeeds, the running entry holds the written state. The read that the worker makes right after the move supplies only the labels. If it fails or omits the issue, the labels stay as they were.
- Until a read on the running entry shows the written state, a read that returns the state from before the move updates the labels only. Any other state is accepted.
- Once a read has shown the written state, every later read is accepted. The worker's own report of the move does not count as such a read.
- The report of the move can arrive after a later read. It then still sets the written state if that read shows the state from before. The labels and the time of that read stay.
- A report that waits when the run exits is applied before the exit is handled, also during a shutdown, so the exit sees the written state. Sortie drops a report from an earlier run of the issue, and one for a run whose workspace waits for removal.

The worker's reads after a turn do not end this wait, because only the last of them reaches the running entry, at the exit. The exit judges it by the same rule, and a [park](parks.md) at the exit records the state that results.

The rule decides which state is recorded. It does not change which state stops a run.

A release of a park is confirmed in another way: a state from a list or a batched read takes effect only after a direct read of the issue also differs from the parked state. A person who moves the issue back to its earlier state is therefore heard, even while Sortie still trusts its own write.
