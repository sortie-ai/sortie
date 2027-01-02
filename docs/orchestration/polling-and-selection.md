# Polling and candidate selection

Sortie finds work by polling the tracker. Each poll tick reconciles the running sessions with the tracker, lists the issues in an active state, and starts a run for each one that is eligible and has a free slot. This page gives the order of a tick, the rules that make a candidate eligible, the slot limits, and the reasons for which a candidate is held back.

A candidate is an issue that the tracker returned for the configured active states. These parts of its way to a run have pages of their own: the [order of candidates](candidate-order.md), the reads of [blockers](blockers.md), and the choice of a [dispatch rule](dispatch-rules.md).

## The `polling` setting

| Key | Type | Default | Values | Environment variable | When a change applies | Effect |
| --- | --- | --- | --- | --- | --- | --- |
| `polling.interval_ms` | integer or string integer | `30000`; `0` and null select it | any integer | `SORTIE_POLLING_INTERVAL_MS` | From the next tick on, without a restart | Milliseconds from the end of one tick to the start of the next. |

The first tick runs as soon as Sortie has started. The wait that is already running when the value changes keeps its old length. An [operator's refresh](../server/api-rules.md#refresh) runs an extra tick at once and leaves that wait as it is.

A negative value loads without an error, and each tick then follows the one before it without a pause.

## The poll tick in order

1. **Preflight.** Sortie validates the configuration for dispatch. This forces a reload of `WORKFLOW.md`, so every later step of the tick reads the same fresh configuration. See [Validation](../configuration/validation.md).
2. **Configuration.** The reloaded configuration is applied to the runtime state, and new advisories are logged. Sortie then pings the database for the [health checks](../observability/health-checks.md).
3. **Reaction recovery.** If the recovery of pending reactions failed at startup, it is tried again when its wait is over. See [Startup and recovery](startup-and-recovery.md).
4. **Reconciliation.** Running sessions, handoff holds, and pending reactions are compared with the tracker and the forge. See [Reconciliation](reconciliation.md).
5. **Workspace sweep**, on the ticks when it is due. See [Workspaces](workspaces.md).
6. **Spend windows.** Sortie reads what was spent in each configured daily, weekly, and monthly window and decides whether the window holds dispatch. See [Spend ceilings](spend-ceilings.md).
7. **Candidates.** Sortie lists the issues in the active states and [sorts](candidate-order.md) them.
8. **Issue budgets.** The set of issues that used up a session, token, or money ceiling is rebuilt. See [Spend ceilings](spend-ceilings.md).
9. **Parks.** Parked issues are checked for a release, and then a candidate that has just reached the ceiling of handoffs without observed work is parked. See [Parks](parks.md).
10. **Waiting retries.** Retries that wait for a slot and can have one are made due. See [Retry and backoff](retry-and-backoff.md).
11. **Dispatch pass.** Each candidate is evaluated in order, and a run starts for each one that passes. See [The dispatch pass](#the-dispatch-pass).
12. **Acknowledgements.** The acknowledgement of each attention item that no longer exists is deleted. See [Attention list](../observability/attention.md#how-long-an-acknowledgement-lasts).
13. **Publication.** The new state is published to the API and the dashboard.

These failures end a tick early. They leave the candidates of the last dispatch pass on the held list, delete no acknowledgement, and still publish the state:

- If the preflight failed, the tick ends after step 6 with the error record `dispatch preflight failed`. The steps before it still run on the last good configuration, because running sessions, spend figures, and workspaces need care while the file is broken. Only the work from step 7 on depends on a valid file.
- If the candidate list cannot be read, the tick ends in step 7 with the error record `failed to fetch candidate issues`.

A tick that reaches the dispatch pass logs `tick completed` with its counts, at `info` when a count differs from the last such record and at `debug` otherwise.

`sortie --once` lists candidates differently and stops when its work is done. See [Once mode](once-mode.md).

## Which candidates are eligible

A candidate can start only if all of these hold:

- It has an ID, an identifier, a title, and a state.
- Its state is in `tracker.active_states` and not in `tracker.terminal_states`, ignoring case.
- No run of it is in progress, and nothing holds its claim. A queued retry holds the claim. See [Run lifecycle](run-lifecycle.md).
- It is not [parked](parks.md).
- It has not used up a [budget of its own](spend-ceilings.md).
- Its handoff is not [held for pull request checks](handoff-hold.md).
- None of its [blockers](blockers.md) is open or unknown, and no candidate before it waits unread.
- No [spend window](spend-ceilings.md) holds dispatch.

A candidate that fails another condition keeps the reason of that condition. So while slots are free, the reason of a spend window marks exactly the candidates that only the window stops.

### After a handoff hold ended

When a handoff hold ends with the issue outside the active states, a candidate list can trail that write and still show the issue as active. Sortie therefore reads such an issue directly before it starts it again. Until the read shows an active state, the issue is not started. The check is dropped when a candidate list no longer contains the issue, and a restart forgets it. A failed read logs `tracker read after a handoff hold failed, not dispatching`.

## Slots and concurrency limits

A running session occupies one slot until its worker exits. The settings are in [Agent settings](../configuration/agent-settings.md), and hosts are in [SSH workers](../agents/ssh-workers.md).

- **Global limit.** The free slots are `agent.max_concurrent_agents` minus the number of running sessions, and never fewer than zero.
- **Limit of a state.** `agent.max_concurrent_agents_by_state` can limit the sessions whose issue is in one tracker state. State names compare without regard to case. Sessions count under the state last recorded for their issue, which is the tracker's reading or the state Sortie wrote itself. A state without an entry has only the global limit.
- **Limit of an SSH host.** With `worker.max_concurrent_agents_per_host`, a host at its limit takes no new session until one ends.

### Slots kept for retries

A retry that is about to fire keeps one slot, so that a waiting issue cannot take the slot an issue needs to continue. A kept slot counts under the global limit, among the places on SSH hosts, and under the limit of the issue's state if that state is known.

These retries keep a slot:

- the continuation that a worker exit schedules;
- a pull request fix or a label command that a reaction check schedules;
- a retry made due at once, because a slot became free or because an operator asked for it;
- a retry that was already due when Sortie started.

A retry in backoff, one that a spend window or a usage limit holds, a paused one, and one that waits for a free slot keep nothing.

The dispatch pass and the step that makes waiting retries due start nothing in a kept slot. A retry that fires ignores the slots that other retries keep. The published number of free slots counts running sessions alone, so it can be above zero while the pass starts nothing.

A kept slot ends when Sortie handles the retry. A retry that is put back keeps none. If the timer's event was lost, the slot stays kept until reconciliation [re-arms the overdue retry](retry-and-backoff.md). Kept slots are not stored, and a restart decides them again.

## The dispatch pass

The pass takes the candidates in order and makes the checks below for each one. The first check that stops a candidate decides its hold reason.

| Check | The candidate is stopped when | Hold reason |
| --- | --- | --- |
| Global slots | No slot is free beyond the kept ones | `agent_slots_full` |
| SSH capacity | Hosts have a limit, and no place is free beyond the kept slots | `ssh_hosts_full` |
| Ended handoff hold | No read has shown the issue active [since the hold ended](#after-a-handoff-hold-ended) | none |
| Slots of the state | The state has no free slot beyond the kept ones | `agent_slots_full` |
| Eligibility | It is running, claimed, parked, over its budget, held for checks, incomplete, or not active | none |
| Blocker read | This pass does not read its blockers | `blockers_not_read` |
| Blocker read | The read failed, or an earlier failure stopped the reads | `blockers_unresolved` |
| Blocker list | The tracker returned an incomplete list | `blockers_incomplete` |
| Blockers | A blocker is not terminal, or its state is unknown | `blocked_by` |
| Earlier issue | A candidate before it was left unread | `earlier_issue_unread` |
| Spend window | A window holds dispatch | `daily_spend_ceiling`, `weekly_spend_ceiling`, `monthly_spend_ceiling` |
| Stage hop | No read has confirmed the [label of its last hop](stages.md#waiting-for-the-target-label) | `stage_hop_unconfirmed` |
| Usage limit | A [usage-limit hold](usage-limit-hold.md) covers its agent kind, or that kind on its configured model | `usage_limit` |
| Agent kind, prompt template | Either is unavailable | none |
| SSH host | No host accepts the issue | `ssh_hosts_full` |
| Agent settings | The settings of the run [fail a check](dispatch-rules.md#when-the-settings-of-a-run-are-refused) | none |
| Park release | The comments for a [released park](parks.md) could not be read | `park_comments_unread` |

When global slots, SSH capacity, or SSH hosts run out, the pass stops. Each later candidate that passes the eligibility check gets the same reason, except under the holds described below, and none of their blockers is read. A full state stops only the candidates in that state.

A capacity check reads no blockers. A candidate that it stops can therefore have an open blocker as well, and shows the capacity reason until a pass reaches it with capacity free.

Under a hold that a free slot would not lift, a candidate that lacks a slot or a place on a host, or that was left over when the pass stopped, shows that hold instead. It is the spend window if one holds, and otherwise the usage limit that covers its agent kind, or that kind on its configured model. The one candidate for which Sortie found no SSH host keeps `ssh_hosts_full`, because it has passed both checks.

### From the last check to the run

A candidate that passes every check starts in this order:

1. Review comments on its pull request that no run has received yet are collected for the prompt. See [Review comments](../reactions/review-comments.md).
2. If one of its reactions has a standing escalation, Sortie reads the issue once more to see whether a person's move ended the escalation. A park can be released and the issue started in one tick, before reconciliation sees the move. The result never stops the run. See [Escalation](../reactions/escalation.md).
3. Sortie claims the issue, and the worker starts.
4. The record of how the issue's [earlier work ended](issue-outcome.md) is deleted. Retries and runs of reactions do not delete it.

The start is logged as `issue dispatched`.

## Held issues

The held list answers why a waiting issue has not started, with the exceptions below. The [API](../openapi.json) serves it as `held`, and the dashboard shows it.

- A candidate with the hold reason "none" is not on the list. A parked issue and one over its budget are on lists of their own.
- A candidate refused for its agent kind, prompt template, or agent settings is on no list. The log shows why: `agent kind unavailable`, `template id unavailable`, or `agent settings refused`.
- A held candidate that another list shows is not on this one. An issue between two [stages](stages.md#between-two-stages) shows its hold on its row there. For an issue with a pending reaction, the API does not show the hold.
- Each entry holds the issue as the pass read it, the reason with its details, and its place in the order. It also holds the time since which every pass has held the issue. A change of the reason keeps that time.
- Each dispatch pass replaces the list. A tick that ends before the pass leaves it as it was.
- The list is not stored, so it is empty after a restart until the first pass.

The counter `sortie_candidate_holds_total` counts the holds for blockers and spend windows only. See [Metrics](../observability/metrics.md).
