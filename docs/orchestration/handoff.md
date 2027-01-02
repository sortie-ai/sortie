# Handoff: moving a finished issue to a person

The handoff is the tracker transition that ends Sortie's work on an issue: after a run that ended normally, Sortie moves the issue to `tracker.handoff_state`, where a person takes over. Before it writes, Sortie checks that the issue is still its own to move and that the run left some evidence of work. Without that check, a run that did nothing would look finished.

This document covers the decision and the write. Waiting for pull request checks before the write is in [handoff hold](handoff-hold.md), and the order of all exits of a run is in [run lifecycle](run-lifecycle.md).

| Setting | Role in the handoff |
| --- | --- |
| `tracker.handoff_state` | The target state. Without it there is no handoff and no evidence check |
| `tracker.no_change_state` | The target for a run that declared `no-change-needed` |
| `tracker.handoff_evidence` | How strict the evidence check is |
| `agent.max_consecutive_absences` | How many withheld handoffs in a row park the issue |

Types, defaults, and ranges are in [tracker settings](../configuration/tracker-settings.md) and [agent settings](../configuration/agent-settings.md).

## Conditions of a handoff

A run reaches the handoff only if all of these hold:

1. The run ended normally. A failed or cancelled run never hands off. A cancellation during self-review, other than a budget stop, still leaves a [normal end](self-review.md#how-the-phase-ends).
2. `tracker.handoff_state` is configured.
3. The issue is in an active state. The state the run holds decides this alone.
4. The agent did not end the run with `blocked`. Blocked work is not finished, so the issue is [parked](parks.md) instead.
5. The run drives the issue state. Label command runs do not.
6. The issue is not observed in a terminal state.

Then the [evidence of work](#evidence-of-work) decides whether the write is permitted. The evidence can suppress a handoff and never cause one.

A permitted handoff becomes one of these:

- a [stage hop](stages.md#when-a-hop-is-due), when the run's rule carries `next` and the hop is made. The issue then gets the next stage label and stays active;
- a [handoff hold](handoff-hold.md#when-a-handoff-is-held), when `reactions.ci_failure.hold_handoff` is on and the hold applies;
- otherwise the transition.

A run that ends with `needs-human-review` or `no-change-needed`, or without a status, goes through the same conditions. The [status file](../agents/status-file.md) decides only the target and whether a retry follows a failed write.

## A terminal state stops the handoff

A terminal state is a decision someone already made about the issue, such as a cancellation during the run. Writing the handoff state would undo it. Sortie therefore takes the freshest observation it has at the exit:

1. the terminal state that [reconciliation](reconciliation.md) observed;
2. the worker's own refresh between turns;
3. the state the run holds.

Sortie ignores the worker's refresh while it shows the state from before the run's own in-progress transition, until a read has shown the [state Sortie wrote](reconciliation.md#the-state-sortie-wrote-itself).

### Verification read

If that observation is not terminal, Sortie reads the state once more immediately before the transition or the hop. It skips this read when `tracker.terminal_states` is empty, because no state could then be terminal. An exit that holds the handoff, or that belongs to an issue already held, reads the whole issue instead, also without terminal states. So does the later write of the hold.

If the verification read fails, Sortie logs `handoff verification read failed, proceeding with handoff` and continues.

### What a terminal state leads to

A terminal result suppresses the handoff, the retry, and every reaction the exit would start. Sortie cancels a queued retry, releases the claim, records a `terminal` [issue outcome](issue-outcome.md), and logs `handoff suppressed for terminal issue`.

## Evidence of work

The verdict belongs to the orchestrator and is computed from the workspace after the `after_run` hook. What an agent adapter reports (a successful turn, a number of turns, tokens, tool calls) is never evidence for or against work. If an adapter ever supplies a positive signal, it may only turn another verdict into work observed and never declare absence.

### Baseline

Sortie records the Git commit and the working tree after the workspace is prepared and its hooks have run, before the agent session starts. The evidence is a difference from this baseline, so changes that were there before the run do not count.

There is one exception. The [diff step of self-review](self-review.md#diff) adds untracked files to the index. So a file that was already untracked before the run, is not ignored, and lies outside `.sortie/` counts as a change the first time.

The working tree covers staged, unstaged, and untracked changes inside the workspace. Ignored files and `.sortie/` do not count.

Sortie inspects the workspace directory on its own host, also when the agent works on an [SSH host](../agents/ssh-workers.md#workspaces-and-hooks). Without a shared directory, work on the remote host is not visible there. If Sortie's own copy is an unchanged Git workspace, the verdict is absence of work, unless `.sortie/scm.json` there names a commit or a pull request, for example because `after_run` copied it back.

Under `off` no baseline is taken, unless `reactions.ci_failure.hold_handoff` is on. The hold uses the baseline commit as the head from before the run when no CI head is recorded.

### Verdict

The first case that applies decides:

| Case | Verdict |
| --- | --- |
| The run declared `no-change-needed` and the [declaration stands](#a-run-that-declared-no-change-needed) | work observed |
| `.sortie/scm.json` names a commit or a pull request | work observed |
| There is no baseline or recorded workspace, or the comparison fails | evidence not determinable |
| The commit moved or the working tree differs | work observed |
| Nothing differs | absence of work observed |

The metadata in `.sortie/scm.json` counts even when an earlier run wrote it. Workspaces are reused, and a later run without changes must not strand work that is already pushed.

A commit that `after_run` makes counts, also when it leaves the tree clean. The exit status of the hook does not. A workspace without Git gives no baseline. A comparison at the end of the run that takes longer than 30 seconds fails.

### Policy

`tracker.handoff_evidence` turns the verdict into a decision. It is fixed when the run starts, so a reload applies to later runs.

| Verdict | `observed` | `strict` | `off` |
| --- | --- | --- | --- |
| work observed | permits | permits | not computed |
| evidence not determinable | permits | withholds | not computed |
| absence of work observed | withholds | withholds | not computed |

Under `off` the other conditions alone decide. An undeterminable verdict logs `handoff evidence not determinable` with its reason, under `observed` and `strict`.

## Withheld handoff

Before a withheld verdict has any effect, Sortie reads the issue's state once more, unless `tracker.terminal_states` is empty. This is the read of the state alone, also for an issue that is already held. If the issue is terminal, the run takes the terminal path above: it is recorded as `succeeded`, with no retry and no absence. If the read fails (`withheld handoff verification read failed, recording withheld handoff`), omits the issue, or shows another state, or if no read was made, the handoff is withheld:

- The issue stays in its active state.
- The run is recorded as `failed`, although the agent ended normally. Its stored error starts with `handoff withheld: ` and names the verdict and the policy. So a run can have the status `failed` and the declared outcome `needs-human-review`.
- The absence count rises by one.
- Unless the count reached its ceiling, Sortie keeps the claim and schedules a retry with the growing delay of a failed run, not the short continuation delay. A retry already queued for the issue is kept instead ([one retry per issue](retry-and-backoff.md#one-retry-per-issue)).

Sortie logs `handoff withheld by evidence policy` at `warn` with the policy, verdict, reason, and count.

## Consecutive absences and their ceiling

A withheld handoff is an absence. It is an absence of work, or under `strict` also an undeterminable verdict. When the count of an issue reaches `agent.max_consecutive_absences`, Sortie [parks](parks.md) it with the reason `handoff_absence`. With the default of 3, that is the first run and two retries: absence 1, retry; absence 2, retry; absence 3, park.

- **Reset.** The verdict work observed sets the count to zero at once, and a later failed handoff write does not bring it back. Every release of a park resets it too. Nothing else does: a failed run, a `blocked` run, and under `observed` a run with an undeterminable verdict leave the count as it is, although the last one can be recorded as `succeeded`.
- **Storage.** The count comes from run history since the last reset, so it survives a restart.
- **Where it is compared.** At the end of a run, when a retry other than a queued reaction run or label command comes due, and on each poll tick for the candidates. Shutdown uses the same ceiling. A changed value applies to the next comparison.
- **Only this setting.** `agent.max_sessions` is a separate limit on all runs of an issue. Whichever is reached first stops the issue.
- **Under `off`** no absence is recorded, and no issue is parked for absences at any of these places. An existing park stays.

Limits within one session, such as the number of turns, are not comparable to this ceiling.

If the count cannot be read at the end of a run or when a retry comes due, Sortie uses the retry attempt number instead and logs `handoff absence count query failed, using retry attempt fallback`. That number can differ from the count, so the issue may be parked sooner or later than the ceiling says. A poll tick that cannot read the counts parks nothing.

## A run that declared no change needed

An agent can write `no-change-needed` to `.sortie/status` to say that the requested outcome already held. If [self-review](self-review.md) runs, only it can falsify the declaration. Without self-review, the declaration is taken on the agent's word.

A declaration that stands changes the handoff as follows:

- Under `observed` and `strict` it always gives the verdict work observed. The run is recorded as `succeeded`, the absence count is reset, and a [park of any reason](parks.md#release-without-a-person) is released.
- Under `off` no verdict is computed, so there is neither a reset nor a release.
- It selects the target state below, under every policy.

If `tracker.handoff_state` is not configured, or another condition of the handoff fails, the declaration moves the issue nowhere.

## Target state

| Run | Target |
| --- | --- |
| Declared `no-change-needed`, and `tracker.no_change_state` is set | `tracker.no_change_state` |
| Any other run | `tracker.handoff_state` |

- A run whose stage hop is made writes neither.
- An issue that is already under a handoff hold stays under it, also after a declaration, because its checks have not passed yet.

`tracker.no_change_state` may name a terminal state. Such a handoff ends the issue, and no reaction runs for a pull request the run left behind: no CI, review, bot review, or merge conflict handling, no auto-merge, and no merge completion.

Both states are read from the configuration in force at the exit.

## After the write

**Success.** Sortie records the [issue outcome](issue-outcome.md), resets the count of consecutive stage hops, and releases the claim. If a retry is already queued for the issue, it and the claim stay, because work queued during the run is still valid.

**Failure.** The issue stays in its active state:

- After a run that ended with `needs-human-review` or `no-change-needed`, Sortie logs `handoff transition failed, releasing claim` and schedules no retry. The issue is then an ordinary candidate again.
- After any other run, it logs `handoff transition failed, scheduling continuation retry` and schedules a continuation, unless a retry is already queued.

A failed write at the end of a handoff hold is repeated without an agent run.

`sortie_handoff_transitions_total` counts the results, and [metrics](../observability/metrics.md#results-of-a-handoff) explains its labels. A made hop is not counted there.
