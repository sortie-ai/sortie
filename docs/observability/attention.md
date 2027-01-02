# Attention list: what needs a person, and acknowledgements

The attention list names the problems that need a person: a parked issue, a reached budget, a pull request reaction that gave up, or a fault that stops dispatch. `GET /api/v1/state` serves it as `attention`, and the dashboard shows it. A person can acknowledge an item to say that they have seen it.

Sortie derives the list on each request from its state, its health checks, and its TLS certificate. So an item exists exactly while its cause holds, and is gone on the first request after the cause clears. The list itself is stored nowhere. Only acknowledgements are stored.

The meaning of each member is in [`openapi.json`](../openapi.json), under `AttentionItemResponse`. This document says what raises an item, how it is identified, and what ends it.

## Causes, severity, and action

Each cause gives one item. An issue that has reached several budgets has one item, which names the money budget first, then the token budget, then the session budget.

| `kind` | Cause | `since` | `severity` | Action offered |
| --- | --- | --- | --- | --- |
| `parked` | An issue is parked | When it was parked, cut to whole seconds | `warning` | Open the issue |
| `budget_held` | `agent.max_sessions`, `agent.max_tokens`, or `agent.max_cost_usd` holds an issue | When the hold began | `warning` | Acknowledge |
| `reaction_escalated` | A pull request reaction of an issue has a standing escalation | When the escalation began | `warning` | Open the pull request |
| `workflow_reload_failed` | The latest load of the workflow file failed | When loads began to fail | `critical` | Acknowledge |
| `preflight_failed` | The latest dispatch preflight failed | When it began to fail | `critical` | Acknowledge |
| `spend_ceiling_reached` | A daily, weekly, or monthly spend ceiling holds dispatch | The evaluation that began the hold | `critical` | Acknowledge |
| `tls_certificate` | The served certificate ends soon or has ended, or its files do not load | See [TLS certificate](#tls-certificate) | `warning` | Acknowledge |

`critical` marks a cause under which poll ticks dispatch nothing for any issue. `warning` marks a cause about one issue, and the certificate, which does not stop dispatch. Severity belongs to the kind and does not grow with age.

`since` is `null` only for a park whose stored time cannot be read.

The offered action falls back when the row has no link. An escalation without a pull request link offers the issue, and anything without an issue link offers to acknowledge. An escalated `merge-completion` offers the issue first, because its pull request has already merged. Every item can be acknowledged, whatever action it offers.

Each spend window that holds dispatch gives its own item. The waiting issues in the [held list](../orchestration/polling-and-selection.md#held-issues) give none and add nothing to `counts.attention`.

### Failed load and failed preflight

Every preflight loads the workflow file, so one broken file would fail both checks. A preflight that failed because the file did not load gives no `preflight_failed` item, because `workflow_reload_failed` already names the cause.

The `since` of a `preflight_failed` item can therefore be earlier than its first appearance: the preflight began to fail on the load, and fails for another reason now.

### TLS certificate

The item exists only when Sortie serves [TLS itself](../server/http-server.md#https-from-sortie), and there is at most one. The warning time of a certificate is its end minus 30 days or a fifth of its lifetime, whichever is shorter.

| State | `reason` | `since` |
| --- | --- | --- |
| The warning time has come, whether or not the files load | `expiring` | The warning time |
| The files do not load, and the warning time has not come or no certificate is served | `load_failed` | When loading began to fail |

The state is taken at the `generated_at` of the response. The item sends no change signal of its own, because every poll tick sends one.

## Reasons

`evidence.reason` says which case of a kind applies:

| `kind` | Values |
| --- | --- |
| `parked` | `agent_blocked`, `handoff_absence`, `turn_token_limit`, `agent_refused`, `input_required`, `outcome_unknown` |
| `budget_held` | `money_budget`, `token_budget`, `session_budget` |
| `spend_ceiling_reached` | `daily_spend_ceiling`, `weekly_spend_ceiling`, `monthly_spend_ceiling` |
| `tls_certificate` | `expiring`, `load_failed` |
| `reaction_escalated` | Only when the [end of a handoff hold](#escalation-at-the-end-of-a-handoff-hold) began the escalation: why the hold ended |

## Headings and phrases

`group_text` is the heading of an item, and `reason_text` the phrase that names it. They are equal except for an escalation, where the phrase adds `on #<number>` to the heading.

| Item | Heading |
| --- | --- |
| `parked`, `agent_blocked` | `Parked: the agent needs a person` |
| `parked`, `handoff_absence` | `Parked: no evidence of work` |
| `parked`, `turn_token_limit` | `Parked: model token limit reached` |
| `parked`, `agent_refused` | `Parked: the agent declined` |
| `parked`, `input_required` | `Parked: the agent asked for input` |
| `parked`, `outcome_unknown` | `Parked: unreadable run outcome` |
| `budget_held` | `Money budget reached`, `Token budget reached`, or `Session budget reached` |
| `spend_ceiling_reached` | `Daily spend ceiling reached`, `Weekly spend ceiling reached`, or `Monthly spend ceiling reached` |
| `reaction_escalated` | `CI escalated`, `Review comments escalated`, `Bot review escalated`, `Merge conflict escalated`, `Auto-merge escalated`, or `Merge completion escalated` |
| `workflow_reload_failed` | `<file> failed to load` |
| `preflight_failed` | `Dispatch preflight failed` |
| `tls_certificate`, `expiring` | `TLS certificate expires soon`, or `TLS certificate has expired` after its end |
| `tls_certificate`, `load_failed` | `TLS certificate cannot be loaded` |

The `why_text` of a certificate item says how long is left or how long ago the certificate ended, whether Sortie still has a certificate to serve, and the load error while the files do not load. The error never names a path, and names the setting when a file cannot be read. Its `clears_text` warns that a container that mounts the two files one by one can keep the old ones until it restarts.

### Escalation at the end of a handoff hold

A [handoff hold](../orchestration/handoff-hold.md) that ends without passed checks can leave a `ci` escalation. Its item differs from other `ci` escalations:

- Heading and phrase are both `Handed off without passed checks`.
- `why_text` is the text of the issue's handoff outcome, `handoff_checks.text`. It can be more than one sentence.
- If the pull request was closed (`escalation_trigger` is `pull_request_closed`), `clears_text` names only the issue: it reaches a terminal state or leaves the handoff state. No check of a closed pull request is read.

The action, and `clears_text` for every other trigger, are those of any `ci` escalation.

## Order

Items come by severity with `critical` first, then by `since` with `null` first and the oldest next, then by `id`. An acknowledgement does not move an item. A client that groups items by `group_text` keeps this order inside a group, and orders the groups by their first items.

## What clears an item

| `kind` | Clears when |
| --- | --- |
| `parked` | A person removes the park label after Sortie has seen it on the issue, or moves the issue to another tracker state. It also clears when a run shows evidence of work, or a handoff hold ends with the handoff |
| `budget_held` | See [Budget holds](#how-long-a-budget-hold-lasts) |
| `reaction_escalated` | The facts that end an escalation of that kind are observed: see [What ends an escalation](../reactions/escalation.md#what-ends-an-escalation) |
| `workflow_reload_failed` | A load succeeds |
| `preflight_failed` | A preflight passes |
| `spend_ceiling_reached` | The hold of the window [ends](../orchestration/spend-ceilings.md#when-a-spend-hold-ends) |
| `tls_certificate` | Both files load a certificate whose warning time has not come |

### How long a budget hold lasts

An item lasts as long as its hold. Which issues a tick holds, and what ends a hold, is in [Who is held](../orchestration/spend-ceilings.md#who-is-held).

An issue in the handoff state keeps its item while its next fix waits for a higher ceiling. The item goes at the next rebuild after the watch of the pull request has ended, or after a check found that a person moved the issue out of the handoff state.

A budget hold that exists during a [handoff hold](../orchestration/handoff-hold.md) ends together with it when the issue was handed off, reached a terminal state, or no longer exists.

## Item identity

`id` names one occurrence of a cause. It stays the same between requests while the facts of the cause do, and a new occurrence gets a new one, so an old acknowledgement does not hide a new cause. The exception is a [budget or spend hold that returns unchanged](#when-a-cause-returns).

`id` is the first 16 bytes of a SHA-256 hash, in lowercase hexadecimal. The input is a JSON array of strings without spaces: the kind, then the parts below. Times are in UTC. No masked text is a part, so a secret registered later changes no `id`.

| `kind` | Parts after the kind |
| --- | --- |
| `parked` | Issue ID; park time in RFC 3339 with whole seconds, or `""` when it cannot be read |
| `budget_held` | Issue ID; reason; the ceiling that the reason names |
| `reaction_escalated` | Issue ID; `kind` of the reaction; `escalated_at` |
| `workflow_reload_failed` | Time when loads began to fail |
| `preflight_failed` | Time when the preflight began to fail |
| `spend_ceiling_reached` | `daily`, `weekly`, or `monthly`; start of the window in RFC 3339; the ceiling |
| `tls_certificate` | Reason; `since`; and for `expiring` while the files do not load, also the time when loading began to fail |

Where the table names no format, a time is in RFC 3339 with nanoseconds. A ceiling is a plain decimal number without exponent or trailing zeros, so `5`, `5.0`, and `5.00` all give `5`.

For example, `["budget_held","ghi789","session_budget","3"]` gives `464f9ff8ea54c4c6cfb43af394234d57`.

This encoding MUST NOT change: stored acknowledgements are keyed by it, and a client may key its own state by it.

### When a cause returns

| Event | New `id` |
| --- | --- |
| The issue is parked again | Yes, the park has a new time |
| A different budget holds the issue | Yes |
| The ceiling behind a budget or spend hold is edited, also when the hold continues under the new value | Yes, and `since` stays when the hold never ended |
| A spend ceiling holds in a new day, week, or month | Yes |
| An escalation ended and a new one began | Yes |
| Loads or preflights pass and then fail again | Yes |
| A budget hold ends and returns under the same reason and ceiling | No |
| A spend hold ends and returns in the same window under the same ceiling | No, but `since` is new |
| The certificate is renewed and later nears its end | Yes, it has its own warning time |
| Loading begins to fail after the warning time, or the warning time comes during a load failure | Yes |
| That failure ends under the same certificate | The `id` from before the failure, if there was one |

A budget hold returns unchanged when its issue left the active states and came back, or when its ceiling was raised and restored. A spend hold does so when its ceiling was raised and restored within the window.

A budget hold whose issue came back also keeps its earlier `since`: Sortie remembers when a hold began until a tick with at least one ceiling above `0` finds the issue among the candidates and below every ceiling.

## Acknowledging an item

`POST /api/v1/attention/{id}/acknowledge` records that a person has seen the item. The item leaves `counts.attention`, and stays in the list with `acknowledged_at` set until its cause clears.

Apart from its audit event, an acknowledgement changes nothing else. It releases no park, lifts no hold, ends no escalation, and moves no retry. It writes nothing to the tracker or the pull request, and does not affect how a certificate is loaded, served, or logged.

Sortie compares `{id}` with the items it derives when it handles the request, so an item that has just cleared is not found. It saves the acknowledgement together with its audit event before it answers, so an acknowledgement that was answered with `200` survives a restart. A repeated request keeps the first time and writes nothing. The `outcome_text` of the answer names the item by its `reason_text`, with the issue if it has one, and says that it comes back only if a new cause appears. During a shutdown it says that nothing was acknowledged. If saving fails, the item stays unacknowledged and Sortie logs `failed to persist attention acknowledgement`.

### How long an acknowledgement lasts

An acknowledgement ends with the occurrence it belongs to. The first poll tick that reads the candidate issues and no longer derives the item deletes it. If the delete fails, Sortie logs `failed to delete attention acknowledgements`, and the next such tick tries again. So a hold that was gone at such a tick and came back with its old `id` is unacknowledged.

A tick whose preflight or candidate fetch failed deletes no acknowledgement. Budget holds are rebuilt only from the candidates, so after a restart a tracker outage would otherwise drop the acknowledgement of every hold.

Until such a tick runs, the acknowledgement is still stored. An item that gets its earlier `id` back before then, such as a certificate item, is still acknowledged.

An acknowledged `expiring` item stays acknowledged past the end of the certificate. It becomes unacknowledged when loading begins to fail, because its `id` changes.

## What a restart does

Sortie loads the stored acknowledgements before it handles any event. An item that returns with the same `id` is still acknowledged, unless a tick has deleted the acknowledgement in between. If the load fails, Sortie starts with none and logs `failed to load attention acknowledgements, starting with none`. It skips a stored acknowledgement that it cannot read, and logs `skipping malformed attention acknowledgement record`.

| `kind` | `id` after a restart | `since` after a restart |
| --- | --- | --- |
| `parked` | Same, because the park time is stored at whole seconds | Same |
| `reaction_escalated` | Same, because the escalation is restored with its stored time; no item if the reaction is no longer configured, or if the restore fails with the log record `reaction escalation restore failed` | Same |
| `budget_held` | Same under the same reason and ceiling | When Sortie found the hold again |
| `spend_ceiling_reached` | Same within the same window and ceiling | The first evaluation after the restart |
| `tls_certificate`, `expiring`, files load | Same, because the certificate gives the time | Same |
| `tls_certificate`, files do not load | New `load_failed` item, because no certificate is served | The first failed load |
| `workflow_reload_failed`, `preflight_failed` | No item: Sortie does not start while the load or the preflight fails | |

The time a budget or spend hold began is kept only in memory, which is why `since` changes.

A budget hold is found again by the first tick that reads the candidates, or earlier when a restored retry of the issue runs into the budget. The first such tick does not find the hold of an issue that is not a candidate, such as one in the handoff state, or of an issue under a handoff hold, unless a restored retry has found it before. It then deletes the acknowledgement. The item returns unacknowledged when the budget refuses the next fix.
