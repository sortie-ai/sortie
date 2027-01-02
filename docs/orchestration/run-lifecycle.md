# Run lifecycle: claim, run attempt, and worker exit

A run attempt is one pass of a worker over one issue: it prepares the workspace, starts an agent session, and sends turns until the work ends. This page describes the claim that keeps two runs off one issue, the steps of a run attempt, and what Sortie does after each kind of exit. The rule behind an exit, such as the handoff or a park, stands in the document that the exit links to.

The orchestrator changes scheduling state on one event loop. A worker runs beside the loop and changes nothing itself: it reports its events and its result, and the loop turns them into state changes. That is what prevents a duplicate dispatch.

## Claim states of an issue

The claim is Sortie's own state and is not the state of the issue in the tracker, such as `To Do`.

| Claim state | Meaning |
| --- | --- |
| Unclaimed | No run is active and no retry is scheduled. |
| Claimed | Sortie has reserved the issue. A claimed issue is running or has a retry scheduled. |
| Running | A worker exists for the issue. |
| Retry queued | No worker runs, and a [retry](retry-and-backoff.md) waits for its time. |
| Released | The claim is gone: the work ended, the issue is terminal, inactive, or missing, or its retry ended without a run. |

- A poll dispatches an issue only when it is neither running nor claimed.
- While a stalled worker is stopping, the issue is running and has a retry scheduled at the same time.
- A released issue that is still an eligible candidate can be dispatched again by the next poll, as a first attempt. A successful run is therefore not the end of an issue that stays active.
- An issue whose handoff waits for the checks of its pull request holds no claim. The [handoff hold](handoff-hold.md) keeps it out of dispatch.

## Steps of a run attempt

The worker reads the configuration once at the start and uses that copy for the whole attempt, `agent.turn_timeout_ms` included. The exception is the `self_review` block, which it reads again when it reaches that phase.

1. **Find the prompt template.** A missing template fails the run before anything is written to the tracker.
2. **Move the issue to `tracker.in_progress_state`**, when that is set. A run of an issue with a handoff hold makes no move. If the issue is already in that state, the move is skipped. A failed move is logged as `dispatch in-progress transition failed`, and the run goes on. After a successful move the worker reads the issue for its labels ([written state](reconciliation.md#the-state-sortie-wrote-itself)).
3. **Publish `session.started`.** The retry after a usage-limit refusal [publishes none](usage-limit-hold.md#one-notification-per-refusal-episode).
4. **Prepare the [workspace](workspaces.md).** Create or reuse the directory, run `after_create` in a directory that was just created, remove a leftover `.sortie/status`, and run `before_run` ([hooks](../configuration/hooks.md)). A failure ends the run without `after_run`.
5. **Write the configuration of [Sortie's tools](../agents/tools.md)** for the session.
6. **Record the commit the workspace starts from**, when [`tracker.handoff_evidence`](handoff.md) or `hold_handoff` needs it.
7. **[Verify the agent credential](../agents/credential-verification.md)**, unless a recent proof for the same setup exists.
8. **Start the agent session**, or resume the one that the dispatch names.
9. **Run [turns](#the-turn-loop)** until one of them ends the loop.
10. **Run [self-review](self-review.md)**, when it is on and the run is admitted.
11. **Stop the session, run `after_run`, and report the exit.** From step 5 on, every ending of the run executes `after_run`. Its variable `SORTIE_RUN_OUTCOME` is decided before the handoff evidence is judged, so it can read `succeeded` for a run that is then recorded as failed.

Label-command runs do less, because they do not drive the state of the issue. They skip steps 2 and 3, and the turn loop does not read the issue state. They take no part in self-review. A read-only review run also executes no hook and gets a directory without a clone ([label commands](../reactions/label-commands.md)).

### The turn loop

Before each turn the worker stops if the run was canceled. With the [comment feed](comment-feed.md) on, it then selects the issue comments that the conversation has not been given. It renders the prompt and runs the turn under `agent.turn_timeout_ms`.

All turns go to the same session, and each renders the prompt template again. The template decides what a later turn says; it SHOULD send only what to do next, because the task is already in the history of the session. What Sortie sends for a blank result, and on a reaction run, is in [Turns of a run](../configuration/prompt-templates.md#turns-of-a-run).

After a turn the worker makes these checks, and the first that applies ends the loop:

1. The turn failed or ended in any way but success: the run fails.
2. `.sortie/status` holds a [recognized value](../agents/status-file.md): the loop ends with that value, without a tracker read.
3. The read of the issue state failed: the run fails.
4. The issue is no longer in an active state: the loop ends normally.
5. `agent.max_turns` is reached: the loop ends normally.

A state read that returns no state, or omits the issue, keeps the last state. Only [reconciliation](reconciliation.md#an-issue-that-reads-no-state) stops a run whose issue lost its state.

### Cancellation and the turn timeout

- A turn that the adapter reports as canceled after its deadline passed, while the run itself was not canceled, fails the run with `turn_timeout`. Any other report stands, so a turn that completed after the deadline counts as completed.
- A run that was canceled keeps its cancellation, whatever the turn deadline does.
- A stop at a [spend ceiling](spend-ceilings.md) does not interrupt the read of the issue state after a turn. The other causes of a cancellation do.
- A stop that arrives after the turns and self-review have ended normally does not change the exit: it stays normal.
- A failed run becomes a canceled one when a stop arrives during its teardown, unless that stop comes from a spend ceiling.
- A ceiling stop during self-review, or just before it, ends the run as canceled. Any other cancellation there leaves a normal exit.

## What every exit does

The event loop handles an exit in this order:

1. Remove the running entry, take over the last token figures, and release the SSH host.
2. Remove the workspace, if reconciliation found the issue terminal during the run.
3. Judge the exit. For a normal exit this includes the [handoff evidence](handoff.md), because a withheld handoff changes the recorded status.
4. Store one row of run history with the run's agent events. A failed write is logged as `failed to persist run history`, and the exit goes on.
5. Take one disposition from the tables below. A retry is stored after the run's row.
6. Start or put back the [reaction watches](../reactions/watch.md) of the issue.
7. Publish the [session event](../observability/notifications.md#event-catalog). A canceled run publishes none, and neither does a [repeated usage-limit refusal](usage-limit-hold.md#one-notification-per-refusal-episode).
8. Make due the retries that [wait for a free slot](retry-and-backoff.md#waiting-for-a-free-slot).

Step 8 does not run while Sortie shuts down.

The status that each ending records is in [Run status](../domain-model.md#run-status).

## Normal exit

The first row that applies decides, and it overrides the rows below it.

| Condition | What follows |
| --- | --- |
| The agent reported `blocked` | The issue is [parked](parks.md). A label-command run only releases the claim. |
| The issue is in a terminal state | No handoff and no retry. Any scheduled retry is canceled, the outcome is recorded, and the claim is released. |
| A handoff is due, and the evidence policy withholds it | A failure: a retry with backoff, or a park at the [absence ceiling](handoff.md#consecutive-absences-and-their-ceiling). |
| A handoff is due | The issue moves to its [next stage](stages.md), is held until its checks finish ([handoff hold](handoff-hold.md)), or is [handed off](handoff.md). |
| The agent reported any other status value | The claim is released and any scheduled retry canceled. |
| The issue is active | A [continuation retry](retry-and-backoff.md#delay-before-a-retry). |
| Otherwise | The claim is released. A retry that already waits for the issue stays, and so does the claim that protects it. |

A handoff is due when `tracker.handoff_state` is set, the issue is still active, and the run is not a label-command run. With a handoff state, an active issue therefore reaches the continuation retry only through a failed handoff write. A label-command run on an active issue takes the last row.

**Which state the exit reads**, and when it reads the issue once more before a decision, is in [A terminal state stops the handoff](handoff.md#a-terminal-state-stops-the-handoff).

**An unknown status value** is logged as `unrecognized soft-stop reason` before the claim is released.

**When the retry slot is taken.** An exit that would schedule a retry does not replace one that already waits for the issue. It leaves that one in place and schedules none of its own ([retry slot](retry-and-backoff.md#one-retry-per-issue)).

## Failed exit

The error decides whether Sortie tries again.

| Error | What follows |
| --- | --- |
| `turn_token_limit` | The issue is parked with the reason `turn_token_limit`. |
| `turn_refused`, `turn_input_required`, `turn_outcome_unknown` | The issue is parked with the reason `agent_refused`, `input_required`, or `outcome_unknown`. |
| `turn_cancelled` | The claim is released. |
| `agent_not_found`, `invalid_workspace_cwd` | A retry with backoff, so the issue recovers once the host is repaired. |
| `usage_limit` | A retry at the reset of the limit, if the refusal names one ([usage-limit hold](usage-limit-hold.md)), else with backoff. |
| Any other agent error, for example `turn_timeout` or `turn_failed` | A retry with backoff. |
| A tracker read that failed on credentials, an issue not found, an unreadable payload, or tracker configuration | The claim is released. |
| Any other tracker error | A retry with backoff. |
| An error of Sortie's own steps, such as a hook, the workspace, or the prompt | A retry with backoff. |

- Which runs a parking error does not park is in [Endings that park nothing](parks.md#endings-that-park-nothing). They release the claim. The watch of a fix run [returns](../reactions/watch.md#what-the-end-of-a-fix-leaves).
- Under [`--once`](once-mode.md), a failed launch and a usage-limit refusal with a reset schedule no retry and release the claim, because a retry could keep the single pass from ending.
- Each retry starts a run, and the per-issue [ceilings](spend-ceilings.md) bound how many follow one another. The backoff alone does not end the sequence.

The log records are `worker run failed, scheduling retry` at `Warn` and `worker run failed, non-retryable, releasing claim` at `Error`. The second one also precedes a park.

## Canceled exit

A canceled run schedules no retry at its exit. It releases the claim, unless a retry waits for the issue. Run history keeps the cause as the error of the run; the texts are in [Run status](../domain-model.md#run-status).

| Cause | What follows |
| --- | --- |
| Stall | The retry that [stall detection](reconciliation.md#stall-detection) scheduled when it stopped the run |
| Terminal issue | The workspace is removed after the worker has ended |
| Inactive issue | The workspace stays |
| Spend ceiling of the issue | The [budget hold](spend-ceilings.md) |
| Shutdown | [Recovery](startup-and-recovery.md#runs-that-were-active-at-the-stop) at the next start |

The dashboard and the API show these errors as [sentences](../observability/status-sentences.md#stops-and-results-the-orchestrator-records).
