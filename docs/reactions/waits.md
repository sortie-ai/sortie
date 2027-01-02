# Reaction waits: why does nothing happen on a pull request?

A reaction can watch a pull request with a failed check or an open comment and still start nothing. The value `wait` of the watch names the reason, and `next_poll_at` the time of the next check. Both are on each pending reaction in the JSON API. This page explains every reason, what ends it, and when the next check comes.

The words watch, fix, fix kind, subject, try, and driven, and the names of the kinds, are defined in [watch.md](watch.md#reaction-kinds-and-their-configuration-keys). A watch that is away because its fix is queued or running has no `wait`, see [While a fix is queued or running](watch.md#while-a-fix-is-queued-or-running). A standing [escalation](escalation.md#while-an-escalation-stands) starts nothing either.

## Why a watch waits: the values of `wait`

`wait` names the reason for which the last check put the watch back. It is absent until the first check.

| `wait` | Meaning | Kinds |
| --- | --- | --- |
| `poll_interval` | The check worked. It found nothing to act on, or it acted and keeps watching | All |
| `debounce` | New comments are younger than `debounce_ms` | `review` |
| `backoff` | A call to the forge, the tracker, or the store failed, or the answer lacks a value the check needs | All |
| `retry_slot` | Another run or retry of the issue comes first | All |
| `triage` | The triage command runs, was just started, or waits for a free slot | Fix kinds |
| `parked` | There is work, but the issue is parked | Fix kinds |
| `budget` | There is work, but a ceiling of the issue is reached | Fix kinds, `label-review`, `label-fix` |
| `issue_state` | The issue is outside the handoff state and Sortie does not drive it | Fix kinds |

`retry_slot` differs by kind:

- **Fix kinds**: another retry of the issue is queued, or a run of it is active and `tracker.handoff_state` is set. `review`, `bot-review`, and `merge-conflict` look again on the next tick, and `ci` after its backoff. The `ci` watch of an issue under a handoff hold also waits for a queued fix, without having found work, and looks again on the next tick.
- **`merge`**: a run that can push is active and `tracker.handoff_state` is set. That is any run except a `label-review` run. It looks again on the next tick.
- **`merge-completion`**: Sortie claims the issue for a run or a retry. It looks again after its interval.
- **`label-review`, `label-fix`**: a command was given while a run of another kind is queued or active. They look again on the next tick.

For `merge` and `merge-completion`, the wait does not say that there is something to do, because the pull request was not read.

A `debounce` wait ends when the newest comment is old enough. A requested check applies the debounce again. If a newer comment extended it, the check at the earlier end applies it once more.

## Holds: `parked`, `budget`, and `issue_state`

A hold keeps a fix from starting while the issue is not Sortie's to work on. It is not the [handoff hold](../orchestration/handoff-hold.md), which delays the handoff itself. An issue under a handoff hold counts as driven, so its watches act.

| Hold | Applies when | Decided |
| --- | --- | --- |
| `parked` | The issue is [parked](../orchestration/parks.md), for any reason | In the check, once it has found work and before it looks at the retry slot |
| `budget` | The issue is not parked, and a session, token, or cost [ceiling of the issue](../orchestration/spend-ceilings.md) is reached | At the same point |
| `issue_state` | The tracker shows a non-terminal state other than `tracker.handoff_state`, and Sortie does not drive the issue. Without `tracker.handoff_state`, every non-terminal state counts | After the tracker read of the tick, before the check, without a call to the forge |

While a hold lasts, the watch starts no run, writes no run history, spends no try, starts no triage command, and does not escalate. A standing escalation is judged as without a hold, and never gets a hold as its wait.

**The next check** comes after the interval of the kind, for `ci` after its backoff, and for `issue_state` after `polling.interval_ms`. A released watch starts at that check, not on the next tick.

**The window restarts** with every held check and is measured from the next one, so that a long interval cannot end the watch during a hold. A parked issue whose check finds no work is not on hold, and its window runs on.

**A failed tracker read** keeps the watches that already wait as `issue_state` on that wait and puts no other watch on it.

**Retention ends a hold.** When `workspace.retention_days` is above `0` and a hold lasts longer, the watch is dropped as at the end of its window, because the sweep may have removed the checkout with the branch. The log record is the warning `reaction hold outlasted the workspace retention, dropping`, with the wait. For the `ci` watch of an issue under a handoff hold, the next tick creates the watch again. `watch_ends_at` in the JSON API does not show this end: it comes from the watch window alone, and is `null` with `watch_window_ms: 0`.

Holds do not stop the other kinds:

- `merge` and `merge-completion` start no agent, so neither a park nor a budget stops them.
- A label command is a person's request, so a park does not stop it. A reached ceiling does, parked or not. The label stays on the pull request, and neither a window nor the retention ends that wait.
- A failing required check of an issue under a handoff hold does not wait as `budget`. It ends the handoff hold.

The notice of a budget hold is described in [spend-ceilings.md](../orchestration/spend-ceilings.md#telling-people-about-a-hold), and its attention item in [attention.md](../observability/attention.md#how-long-a-budget-hold-lasts).

### A CI fix and `agent.max_sessions`

This applies to issues without a handoff hold. A `ci` check that schedules a fix first writes a run history row with the status `ci_failed`, and `agent.max_sessions` counts that row. A waiting CI fix therefore starts only when `agent.max_sessions` is at least two above the sessions the issue has used.

Each try that the ceiling refuses adds one more row. Raising the ceiling by one each time never starts the fix, and raising it by two is enough only when the issue had used exactly the old limit.

## When the next check comes

Checks run on poll ticks, so a check that is due starts with the next tick or refresh. The order of the kinds within a tick is in [Reconciliation](../orchestration/reconciliation.md). A new or rebuilt watch is due at once. The time of the next check is `next_poll_at` in the JSON API.

| Kind | After a check that worked | After a failed call |
| --- | --- | --- |
| `ci` | `polling.interval_ms` × 2^n, at most 5 minutes | The same |
| Every other kind | `poll_interval_ms` of its block | 10 seconds × 2^n, at most 5 minutes, and never less than `poll_interval_ms` |

For `ci`, n counts the checks since the last new head, whatever they found, and starts at 1. For the other kinds, n counts the failed checks of this watch and never returns to zero. A failed read of stored comments, and an answer of the forge without a head or base branch, are tried again after the plain interval.

While a [triage command](triage-command.md) runs, its watch reads nothing from the forge.

### A check on request

An operator can ask for a check through [`POST /api/v1/reactions/{identifier}/{kind}/check`](../server/api-rules.md). The request moves the time of the next check (`next_poll_at`) to now, if it is later than now, and logs `reaction check made due on request`. It changes nothing else: the wait, the backoff count, the tries, a standing escalation, and the last check stay. It makes no call to the tracker or the forge and starts no run.

The check runs on the next poll tick, or on a refresh before it. It follows the same rules as any other check, the debounce, the retry slot, triage, the limit, the window, and the budgets included. So it can start a fix, merge, escalate, remove a label, or move the issue.

The requested check is an extra one, so it MUST NOT delay the normal schedule:

- If it starts before the replaced time and keeps the watch, the next check goes back to the replaced time.
- The backoff count becomes the lower of the count after the check and the count before the request. When a `ci` check finds a new head, it is zero.
- The wait and the result of the check stay.
- A check that starts at or after the replaced time is one the watch had anyway, and its own schedule stands.

The log record of such a check states the delay that the check computed, while `next_poll_at` shows the time that was put back. A request that arrives during a tick takes effect after it, so the watch gets one more check on the next tick. Further requests before that tick change nothing.

The request stores only an audit event, before it moves the check. A crash between the two leaves an event for a change that the restart lost, which does no harm, because a rebuilt watch is due at once.

## What a watch knows about its issue and pull request

- **Link of the pull request.** It comes from the forge's answer and MUST NOT be built from the configured address, because a forge can serve its pages from another host. A kind whose check does not read the pull request itself (`review`, `bot-review`, `label-review`, `label-fix`) reads it once more while the link is missing. If that read fails, only a `Debug` record says so.
- **Branch and head.** `label-review` and `merge-completion` keep no branch. They and `label-fix` keep no head.
- **Start time.** A deferral, a hold, and the return of a watch do not change `created_at`.
- **After a restart** the watch has the title and link of the issue, and a standing escalation has its time, trigger, and tries. Type, labels, and state of the issue are missing. The link of the pull request, the wait, and the last check come back with the checks.
