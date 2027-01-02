# Retry and backoff

A retry is a scheduled next run of an issue that Sortie already holds. It exists so that a failed run is tried again with a growing delay, an issue that is still active gets its next session, and a pull request gets its fix. This page describes what a retry keeps, how long it waits, which checks it passes when its time comes, and how it is put back when it cannot start.

Which exits schedule a retry is in [Run lifecycle](run-lifecycle.md). The wait for the reset of a provider's allowance is in [Usage-limit hold](usage-limit-hold.md).

## One retry per issue

An issue has one retry slot. Whatever already waits there owns the next run of the issue. A worker exit, stall detection, or a reaction that finds the slot taken leaves it alone and schedules nothing (log record `retry slot occupied, deferring`, at `Debug`).

The rule asks only whether the slot is taken. It does not compare who owns it, rank reaction kinds, or preempt.

Only these writers do not ask, because each frees the slot itself just before it writes: the retry timer that puts a retry back, and the pass that [re-arms an overdue retry](#a-retry-whose-timer-was-lost).

**Reactions wait for an active run.** While a run of the issue is active and `tracker.handoff_state` is set, a CI, review comment, bot review, or merge conflict reaction treats the slot as taken. It queues no fix, starts no triage, uses no try, and does not escalate. A fix queued during the run would start after it, on a failure or comment that the run may already have dealt with, and would move the issue out of the handoff state. Without a handoff state these reactions do not wait for the run, because every normal exit then queues a continuation and a waiting reaction would never get the slot. How the watch waits is in [Reaction waits](../reactions/waits.md).

## What starts a retry

| `trigger` | Scheduled by | Session of the next run |
| --- | --- | --- |
| `continuation` | A normal exit with the issue still active, and a failed handoff write | Resumes the session that just ended |
| `error` | A failed exit, and a handoff withheld for lack of evidence | New, with the exception below |
| `usage_limit` | A refusal by a provider usage limit that names its reset | As for `error` |
| `stall` | Stall detection | Resumes the stalled session, unless a restart [loses it](#what-a-retry-keeps) |
| `ci_fix` | The CI reaction | New |
| empty | Every other reaction and label command | New |
| `timer` | The retry timer, when it puts a retry back | As before the put-back |

After a failed run whose own session never started, the next run resumes the session that the failed run was asked to resume. A retry after a withheld handoff always starts a new session.

`trigger` is the label of `sortie_retries_total`. The metric counts a schedule that has a label, but neither a held retry nor an overdue one that is armed again. `origin_trigger` is what started the retry. It survives every put-back, and the run records it as its own trigger.

## What a retry keeps

A retry carries the attempt number, the error, the two triggers, the due time, and the agent kind, prompt template, rule, and configured model of the run before it. It also carries the stage data of its pass and the issue as it was read for the schedule: title, link, type, labels, and state.

- A retry after an error, a stall, or a withheld handoff of a reaction run keeps the reaction kind and the data of that reaction. A continuation drops both.
- A retry that a reaction schedules takes the issue from the reaction's watch. Its state is then the handoff target after that reaction's handoff.
- A retry without a read takes the next one: the candidate of a poll that lists the issue, or the read of its next fire. One that holds a title or link and no labels takes the type, labels, and state, and keeps the title and link. An existing title or link is never replaced.

**What is stored.** Retries are stored and survive a restart, with one exception: a retry with a reaction kind has no row. After a restart its [watch](startup-and-recovery.md#recovery-of-pending-reactions) finds the work again. The SSH host of the last run is kept only in memory. So is the session of a stalled run, until the retry is put back or requested for the first time, because both write its row again.

## Delay before a retry

| Retry | Delay |
| --- | --- |
| Continuation, and a run that a reaction or label command schedules | 1 second |
| After an error, a stall, or a withheld handoff | `min(10 s × 2^(attempt - 1), agent.max_retry_backoff_ms)` |
| After a usage-limit refusal that names its reset | The later of the reset and the delay above |

The delay after an error is thus 10 seconds, then 20, then 40, up to [`agent.max_retry_backoff_ms`](../configuration/agent-settings.md). A cap of zero or less counts as 5 minutes. The cap does not bound the wait for a reset.

`attempt` is the number of the retry, not of the failure. Each exit that schedules a retry counts one up from the run that ended, and a continuation counts too. The first error after three continuations therefore waits 80 seconds, not 10. A run dispatched by a poll starts the count again.

## When a retry comes due

The retry leaves the slot and passes these checks in order. The first that stops it decides.

| Check | When it stops the retry |
| --- | --- |
| The previous run of the issue has not ended | Put back: `worker still running` |
| The issue is [parked](parks.md) | Dropped |
| The issue reached the [absence ceiling](handoff.md#consecutive-absences-and-their-ceiling), for a retry without a reaction kind, unless `tracker.handoff_evidence` is `off` | The issue is parked |
| A daily, weekly, or monthly [spend ceiling](spend-ceilings.md) holds | [Held](#retries-held-by-a-ceiling-or-a-usage-limit) |
| A session, token, or money ceiling of the issue is reached | Dropped, and the issue is held by its budget |
| The read of the issue failed | Put back: `retry issue fetch failed` |
| The issue does not exist, or came back without an ID, identifier, or title | Dropped |
| The issue reads no state | [Put back once, then dropped](#an-issue-without-a-state) |
| The issue is terminal | Dropped, and the outcome is recorded |
| The issue is active, and an issue that is not done blocks it | Dropped. A reaction retry is [paused](#paused-reaction-retries) |
| The issue is not active | Dropped. A reaction retry goes on in the handoff state, and is paused in any other |
| No agent slot is free, in total or for the state of the issue | Put back: `no available orchestrator slots` |
| No SSH host accepts the issue | Put back: `no available SSH hosts` |
| A [usage limit](usage-limit-hold.md) holds the selected agent kind or model | Held until the limit resets |
| The adapter of the agent kind failed to start | Put back: `retry agent kind unavailable` |
| The agent settings in force fail a check of severity error | Put back: `retry agent settings refused` |

- **The timer reads one issue** by its ID, not the list of candidates. `query_filter` and the order of candidates play no part.
- **Dropped** means that the retry and its row are gone and the claim is released. If the issue is still an eligible candidate, a poll dispatches it afresh. What becomes of the watch of a dropped fix is in [Reaction watch](../reactions/watch.md#what-a-dropped-queued-fix-leaves).
- **Ceiling reads fail open.** When run history cannot be read, the retry goes on past the per-issue ceilings, with a warning. The absence check falls back to the attempt number.
- **The stage hop count ends** when the issue is terminal or not active. An issue without a state leaves it alone.
- **A started reaction run** marks the subject of its fix as dispatched and removes the watch of that fix. Scheduling the fix does neither. A CI fix of a held issue is also counted in the [handoff hold](handoff-hold.md) when it starts.

### Reasons of a put-back

A put-back gets the trigger `timer` and its own reason as the error. It keeps the session, the agent selection, the reaction kind with its data, and the `origin_trigger` of the retry it replaces. The error of the run before it stays in the logs and in run history. The API and the dashboard show each reason as a plain [sentence](../observability/status-sentences.md).

| Stored error | Attempt number | Delay |
| --- | --- | --- |
| `worker still running` | Kept | Backoff |
| `retry issue fetch failed` | One higher | Backoff |
| `issue without a state label` | Kept | Backoff |
| `reaction retry paused by an open blocking issue` | One higher | Backoff |
| `reaction retry paused by issue state` | One higher | Backoff |
| `no available orchestrator slots` | Kept | One `polling.interval_ms` |
| `no available SSH hosts` | Kept | One `polling.interval_ms` |
| `retry agent kind unavailable` | One higher | Backoff |
| `retry agent settings refused` | One higher | Backoff |

An unavailable adapter keeps the claim instead of releasing it. The adapter returns only with a restart. A released claim would lose a reaction, and no poll dispatches an issue in the handoff state.

### An issue without a state

An issue can show no configured state for a moment while a person changes its state label. The first such reading puts the retry back with its session and its reaction data, because a dropped retry would lose them. The second in a row drops it. A reading with a state in between starts the count again, and so does a failed read.

### Paused reaction retries

A reaction retry, a label command included, that the issue's state or an open blocker does not permit to start is put back with backoff. After 30 minutes of such pauses in a row it is dropped, with the warning `paused reaction retry exceeded max dwell, dropping`, which names the kind and the time. A put-back for any other reason starts the 30 minutes again.

### Waiting for a free slot

A full slot is not a failed attempt, so the retry does not back off and keeps its attempt number. It looks again after one polling interval, and earlier when capacity returns: each worker exit, and each poll that reaches dispatch, makes the waiting retries due at once, the earliest due first. They get no more than the slots that are free beyond the running sessions and the kept slots, in total and for their state.

A retry that is about to fire [keeps one slot](polling-and-selection.md#slots-kept-for-retries), so that no waiting issue takes it. A retry in backoff keeps none.

### Retries held by a ceiling or a usage limit

A held retry keeps its claim, attempt number, error, session, and rule, and its stored row if it has one. No retry is counted and no backoff grows. Only its due time moves: by one polling interval under a spend ceiling, and to the end of the hold under a usage limit. If no slot or SSH host is free when it fires after the hold, it waits another interval, still with its old error.

Under `--once` the run first waits until the retry is due, and a retry that is then held leaves the run. See [Once mode](once-mode.md#what-the-run-waits-for).

## Agent kind, template, and session of a retry

A retry keeps the agent kind, prompt template, and rule of the run before it, also when the rule no longer matches the issue. When it fires, Sortie checks that choice against the configuration in force:

```text
retry_selection(config, kept, issue, hop):
  kind = replacement of kept.kind if that kind is retired, else kept.kind
  if config still reaches kind and holds kept.template:
    return kind, kept.template, kept.rule
  return the rule selection of a poll for issue and hop
```

- Sortie reaches a kind through `agent.kind`, `dispatch.default.agent`, or any rule. `hop` is the target rule and label of the issue's latest [stage hop](stages.md), if it has one.
- The settings of the kind, its command included, come from the configuration in force, not from the run before.
- If the kind or the template changes, the run starts a new session, because session identifiers belong to one runtime. The attempt number, the reaction data, and the preferred SSH host stay. A change of settings alone keeps the session.
- A retry that keeps its rule renders the `stage.previous` and `stage.previous_outcome` it was scheduled with, also after a restart. One that is routed to another rule renders them as a poll does. `stage.current` is computed at each dispatch.
- A changed selection is logged at `Info` as `retry dispatching on the selection the configuration in force gives it`.

The first run after a person releases a park follows a similar rule: it resumes the parked session only when its kind and template are the parked run's ([parks](parks.md)).

## Retry on request

An operator can [make a retry due now](../server/api-rules.md#operator-actions). The retry then fires at once and passes the same checks, with one exception: a usage-limit hold does not stop it. A usage-limit hold is Sortie's reading of the provider's allowance, and the operator can know that it reopened sooner. A spend ceiling is the operator's own limit, so it still holds the retry. A retry that the issue's state pauses stays paused.

- **When it cannot start**, it is put back under the usual reason, with the attempt number and the due time it had before the request. If that time has passed, it is due at once. For want of a slot or host it looks again after one polling interval or at that due time, whichever is sooner. A spend ceiling holds it for one interval, like any retry, and the request is then used up.
- **What is saved.** The row gets the new due time in one transaction with the audit event, so a restart before the fire does not undo the request. A reaction retry has no row, so only the audit event is saved. Either is saved before the schedule changes.
- **A repeat** before the retry has fired saves nothing. It only starts the timer again, so a lost fire does no harm.

## A retry whose timer was lost

When the event loop is so busy that its queue of fired timers is full, a fire is dropped with the warning `retry timer channel full, dropping event`. Each poll tick therefore looks for retries more than 60 seconds past due and re-arms them with no delay (`overdue retry re-armed`, at `Warn`). The retry keeps its attempt, error, triggers, session, pause time, and the due time from before a request.

The pass skips a retry that was loaded at startup and has had no timer set yet, because its first fire is already on the way. A restart alone therefore never logs this warning.

Sortie ignores a fire that belongs to a schedule it has replaced. It measures this on the monotonic clock, from a moment before the timer was set, so neither a pause during scheduling nor a change of the system clock makes the timer's own fire look premature.
