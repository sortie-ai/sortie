# Handoff hold: waiting for pull request checks before the handoff

With `reactions.ci_failure.hold_handoff` on, Sortie moves an issue to `tracker.handoff_state` only after the checks of its pull request have finished, so a person is not asked to review work whose checks still run or fail. A *handoff hold* is the stored record of a handoff that waits, and a *held issue* has one.

The run ends and frees its agent slot. The issue keeps its tracker state, needs no extra status in the tracker, and gets no new run from a poll tick, although fixes of its pull request still start. A hold ends when the checks finish, when its time limit runs out, or for another [reason](handoff-hold-end.md#reasons-a-hold-ends-with). It can outlast the limit while the issue is parked, while a run of it is active, or while the tracker cannot be read or refuses the handoff. The checks are a quality signal and not a security boundary, because an agent that can push can also change what they test.

Whether a run has earned a handoff at all is decided before, in [Handoff](handoff.md). CI fixes after the handoff are in [CI feedback](../reactions/ci-feedback.md). The rest is in these documents:

- [Checks of a handoff hold](handoff-hold-checks.md): which checks count, how a held head is judged, and which token rights that needs.
- [End of a handoff hold](handoff-hold-end.md): the reasons, the delayed handoff, and what is left for a person.

An excerpt of `WORKFLOW.md`:

```yaml
tracker:
  handoff_state: Human Review
reactions:
  ci_failure:
    provider: github
    hold_handoff: true
    hold_timeout_ms: 7200000
```

## Settings: `hold_handoff` and `hold_timeout_ms`

Both keys belong to `reactions.ci_failure`. The other keys of the block, including `ignore_checks`, are in [CI feedback](../reactions/ci-feedback.md#settings). Neither key has an environment variable.

| Key | Type | Default | Values | A change applies | Effect |
| --- | --- | --- | --- | --- | --- |
| `hold_handoff` | boolean | `false` | `true`, `false` | At the next tick or run exit | Turns the handoff hold on. |
| `hold_timeout_ms` | integer | `7200000` (two hours) | `1` to `9223372036854` | At the next tick, also to existing holds | The longest a handoff is held. |

In a block that names a `provider`, a wrong value stops startup and fails `sortie validate`. A reload with it is rejected, and the previous configuration stays:

| Message | Cause |
| --- | --- |
| `tracker.handoff_state is required when reactions.ci_failure.hold_handoff is true` | The hold is on and there is no handoff state. |
| `reactions.ci_failure.hold_handoff: expected bool, got <type>` | The value is not a boolean. |
| `reactions.ci_failure.hold_timeout_ms: must be between 1 and 9223372036854, got <value>` | The value is `0`, negative, or too large. `0` is refused, because a hold must have a limit. |
| `reactions.ci_failure.hold_timeout_ms: invalid integer value: <value>` | The value is not an integer. |

A setting that does nothing gives the warning `ineffective_setting`, also at startup and on a reload: `hold_handoff: true` without a `provider`, and `hold_timeout_ms` while the hold is off.

With `hold_handoff` off, Sortie never asks the forge which checks the base branch requires.

## When a handoff is held

A run that ends normally and would write the handoff state starts a hold when all of these are true:

- `hold_handoff` is on, a CI status provider and an SCM adapter exist, and Sortie does not run with `--once`.
- The run's target is the handoff state. A run that declares `no-change-needed` and goes to another `tracker.no_change_state` starts no hold.
- `.sortie/scm.json` names the pull request with its number, owner, repository, and branch.
- The run makes no stage hop. A rule with `next` decides its hop first, and only a hop that was not made leads to a hold.

Otherwise the exit does what it does without the setting. While the setting is on, the `INFO` record `handoff not held` then gives the `reason`. A stage hop that was made and a finished issue have log records of their own instead.

For an issue that is already held, a later run on the same path keeps the hold whatever it declares, also when its file names no pull request. The hold keeps its start and the state it was held in, takes the pull request from the file when it names one, and drops the reason of an earlier end whose write failed.

### The read before the hold

Before it holds, the exit reads the issue from the tracker. This read takes the place of the read before a handoff write:

| The read shows | Result |
| --- | --- |
| An active state, or for a held issue the state it was held in | The hold starts or goes on. |
| The handoff state | Nothing is written, the outcome has the reason `moved`, and reactions start as after a handoff. |
| A terminal state | The issue is treated as [finished](handoff.md#what-a-terminal-state-leads-to). |
| Another state, or no such issue | Nothing is written, the claim is released unless a fix or a label command is queued, and no reaction starts. |
| Nothing, because the read failed | The hold starts or goes on. |

For an issue that is already held, a state other than the one it was held in is a [person's move](#a-persons-move). When the hold has not recorded a state, because an earlier read failed, any active state continues it.

A run that already recorded its issue outside the active states takes the path it takes without the setting. When that state is the handoff state and the issue is not held, the outcome gets the reason `moved` only if the run was dispatched in another state and left a pull request. So a fix that is dispatched in the handoff state and ends there is nobody's move.

### The commit a hold expects

The hold remembers the commit the run pushed and the head from before the run, so that a forge that shows a push late does not get the old head accepted.

- The pushed commit is `sha` from `.sortie/scm.json`. The workspace's `HEAD` takes its place when `sha` is absent, or when `HEAD` moved and `sha` still names the previous head, as after a failed push.
- The head from before the run is the head that CI feedback recorded last, or else the commit the run started on. Without either, the hold has none.
- A run that left `HEAD` on its starting commit or on the recorded head pushed nothing. An existing hold then keeps the commit it expects, and a new hold expects none.

The hold also records the pull request, the state the issue was held in, when it started, when its limit started, and the CI fixes used. It stores neither the name of the handoff state nor log text. The handoff goes to the state that is configured when the hold ends.

## While a handoff is held

- **Tracker.** No handoff transition is made and no run of the issue makes the in-progress transition. No `handed_off` outcome is recorded and no handoff is counted.
- **Claim and retry.** The exit releases the claim and cancels a queued retry. A queued fix or label command keeps both. The exception is the stall retry of the run that ended, which is canceled whatever reaction it belongs to.
- **Notification.** A new hold sends `handoff.held`. A hold that goes on sends nothing.
- **CI.** A failed check starts a CI fix within `reactions.ci_failure.max_retries`, without moving the issue. A standing CI escalation of the issue ends when the hold starts or goes on.
- **Other reactions.** `review_comments`, `bot_review`, `merge_conflicts`, `auto_merge`, and `label_commands` act although the issue is outside the handoff state. Their [watch windows](../reactions/watch.md#watch-window-watch_window_ms) do not run out. `merge_completion` starts after the handoff.
- **Escalations.** A standing escalation of another reaction is not ended by the issue being outside the handoff state, because Sortie drives the issue.
- **Budgets.** The issue counts as held by a per-issue budget only once a budget refuses a queued fix, and that gives no budget notice, because the end of the hold tells the operator.
- **No change declared.** A run that declares `no-change-needed` does not move the issue to `tracker.no_change_state`, because the checks have not passed yet.
- **Stages.** The stage hop count stays until the handoff.

### Runs that end the hold without a handoff

These endings remove the hold, and no handoff is written. Every other ending keeps it, unless the exit finds the hold switched off, the issue finished or deleted, or a [person's move](#a-persons-move).

- The run stops `blocked`. A label command's run is excepted.
- The run's handoff is withheld for missing evidence, and that parks the issue. A run that is parked at the token limit of a turn keeps the hold.
- The run makes a stage hop, so the next stage can be dispatched.

A person who releases the [park](parks.md) of a held issue also ends the hold, and the issue is dispatched as after any release. An issue that turns terminal loses its hold with the rest of its runtime state.

A candidate list can trail the end of a hold, so Sortie [reads the issue itself](polling-and-selection.md#after-a-handoff-hold-ended) before it starts it again.

## What each tick does

The hold pass runs inside the tracker state refresh, also when that read failed. For each held issue without an active run:

1. When the hold is switched off, lacks a CI provider or an SCM adapter, or Sortie runs with `--once`, the hold ends with `switched_off`. Without a `tracker.handoff_state` it is removed and nothing is written. After a failed write the pass backs off before it tries again.
2. When the refresh succeeded and the issue is missing from it or reads another state than the held one, Sortie reads the issue directly. A failed read waits for the next tick. A deleted or terminal issue is released. An active state is recorded when none was. Any other difference is a [person's move](#a-persons-move), and an empty state counts only at the second reading in a row.
3. When the limit has run out, a queued CI, review comment, bot review, or merge conflict fix is canceled. Its watch comes back and its try is returned.
4. When no run is queued and the issue has no `ci` watch, one is created, due at once. This covers a restart, a park longer than `workspace.retention_days`, and an issue the tracker did not find for a moment.

The new watch takes its run details from the issue's latest successful run, and its pull request and count of CI fixes from the hold. If the recorded head was already given to a fix, and triage has not handled it, that fix counts as ended at this moment, so a head that stays red gets its next fix.

## Time limit

`hold_timeout_ms` counts wall-clock time, so downtime counts. It starts when the hold starts, and starts again only when a CI fix ends normally with a new pushed commit. It does not run out while the issue is parked.

A forge token that expired shows as `limit_reached`, not as `checks_unreadable`, because only a refusal that names a missing right counts as unreadable.

## How many CI fixes a held issue gets

The ceiling is `reactions.ci_failure.max_retries`. The hold keeps a copy of the count, written when the hold starts and when a CI fix starts, so a restart renews nothing. While the issue is held, a new head does not reset the count, also when someone else pushed it. Otherwise pushes could keep the hold fixing.

The count starts again at zero when a person takes the issue back: by a move to a state that is neither the handoff state nor terminal, or by a release of its park.

## A person's move

A direct read that shows a held issue outside the state it was held in ends the hold: during a tick, at a run's exit, or before the handoff write. Sortie never undoes the move. It cancels a queued CI, review comment, bot review, or merge conflict fix.

- **To the handoff state.** The hold finishes with the reason that an earlier end stored, or with `moved`. After `moved` the `ci` watch stays.
- **To another active state.** Only the hold is removed. The watches wait until the next run starts.
- **To a state that is neither active nor the handoff state.** The hold, the `ci` watch, and the watch of the canceled fix are removed, so no CI fix pulls the issue back. A fix that never started returns its try. The exit of the next run starts the watches again, and so does a restart while the issue is in the handoff state.
- **To a terminal state.** The issue is released as finished.

After `moved`, no CI fix starts for the commit of the hold. When a red head can still start one is in [The head of an issue that a person handed off](../reactions/watch.md#the-head-of-an-issue-that-a-person-handed-off).

At a run's exit, the move is applied after the run's own watch is back, so that the move removes it again.

## After the handoff

While `hold_handoff` is on, only a failed required check starts a CI fix or an escalation after the handoff. A red optional check starts none.

A fix that starts after the handoff moves the issue as without the setting. Its exit starts a new hold when the run moved the issue back to an active state through `tracker.in_progress_state`. Without that key the issue stays in the handoff state and no new hold starts.

## Failures and restart

- A failed read of the pull request or its checks is repeated with backoff until the limit ends the hold.
- A failed read of the issue writes nothing and is repeated at the next check.
- A hold that cannot be saved stays in memory, and the next change saves it. The log says `failed to persist handoff hold`.
- A restart keeps the hold with its commits, start, limit, fixes used, and stored reason. What the process had read about the pull request is read again.
- When the holds cannot be loaded at startup, Sortie logs `failed to load handoff holds, starting with none`. The held issues are then ordinary active issues.
- For a rule without `next`, the hold is saved in one transaction with the run's record. For a rule with `next`, it is saved only after the hop was not made. A crash between the two loses the hold and costs one more run.
- While the issue is held, its `ci` watch [pins the workspace](workspaces.md#which-reactions-pin-a-workspace).

A hold that ends with a handoff logs `handoff hold ended, handed off` with the `reason`. A person's move, and a terminal or deleted issue that a direct read finds on a tick or before the handoff write, log `handoff hold ended:` and what happened. The API lists held issues in `handoff_holds`.

## One Sortie per project

The hold lives in the database of one Sortie. Another Sortie with its own database on the same project sees a held issue in an active state and starts it. A lost database costs one more run per held issue.
