# Spend ceilings: session, token, and money budgets

Spend ceilings limit what agents cost without a person watching. A budget per issue holds one issue once it has used up its sessions, tokens, or money. A spend ceiling per day, week, or month holds all new work of the Sortie instance.

All of them are off by default. Type, range, environment variable, and reload of each key are in [agent settings](../configuration/agent-settings.md). How Sortie prices a run is in [pricing](../observability/pricing.md): every dollar figure here is Sortie's estimate, not the provider's bill.

| Key under `agent` | Limits | Holds | Reason |
| --- | --- | --- | --- |
| `max_sessions` | Runs of one issue | The issue | `session_budget` |
| `max_tokens` | Tokens of one issue, without cache reads | The issue | `token_budget` |
| `max_cost_usd` | Estimated cost of one issue | The issue | `money_budget` |
| `max_daily_cost_usd` | Estimated cost of the UTC day | Every new session | `daily_spend_ceiling` |
| `max_weekly_cost_usd` | Estimated cost of the UTC week | Every new session | `weekly_spend_ceiling` |
| `max_monthly_cost_usd` | Estimated cost of the UTC month | Every new session | `monthly_spend_ceiling` |

`token_warning_percent` [warns](#warning-before-the-token-ceiling) before `max_tokens` stops a run. The ceilings are independent, and each works without the others. The limit on runs without a result, `max_consecutive_absences`, parks an issue and belongs to the [handoff decision](handoff.md).

This excerpt limits one issue to 20 dollars and the instance to 100 dollars a day:

```yaml
agent:
  max_sessions: 10
  max_cost_usd: 20
  max_daily_cost_usd: 100
```

## What counts for an issue

### Sessions

`max_sessions` counts the entries of the issue in the run history. This includes failed and stopped runs, and the `ci_failed` entry that the CI reaction writes for failed checks.

An entry with the status `usage_limited` does not count. Which refused runs get this status is in [When a refused run does not count](usage-limit-hold.md#when-a-refused-run-does-not-count).

### Tokens

`max_tokens` counts total tokens less cache reads, with zero as the lowest value for each run. Cache writes count. The sum covers the finished runs of the issue and, during a run, the running session.

### Money

`max_cost_usd` counts the recorded cost of the issue's finished runs that are priced in full or in part. During a run, it adds the running session's estimate under the rates in force. A recorded cost never changes, so new rates move only the estimate of a running session and the runs recorded later.

Every comparison with a money ceiling rounds both sides to whole micro-dollars. A sum that equals the ceiling reaches it, whatever its floating-point error.

The hold, the in-flight stop, the JSON API, the dashboard, and the `cost_budget` tool use the same calculation. The tool adds the last stored estimate of the running session, so its figure can trail. See [`cost_budget`](../agents/tools.md).

## Lower bounds: spend Sortie cannot see

A figure is a lower bound when it misses spend. Every ceiling counts only what is known.

| What happened | Token figure | Money figure |
| --- | --- | --- |
| A run is [unmeasured](../agents/usage-accounting.md#measured-and-unmeasured-runs) | lower bound | lower bound |
| A turn's spend was never fully reported | lower bound | lower bound |
| A run is `unpriced` | complete | lower bound, adds nothing |
| A run is `partial` | complete | lower bound, adds the priced part |

A running session that has used no tokens yet leaves nothing out. A missing rate for its model does not make the money figure of the issue a lower bound.

- **Below the ceiling, a lower bound allows dispatch** and logs a warning with the figure, the ceiling, and the counts of missing runs. For an issue it is `token budget cannot be fully evaluated, allowing dispatch` or `money budget cannot be fully evaluated, allowing dispatch`.
- **At the ceiling, a lower bound holds**, because the real spend can only be higher.
- **Spend that stays unmeasured or unpriced never reaches a ceiling.** An unpriced run does not count as free: each surface that shows the figure marks it, such as with "at least" in the hold comment.

The poll tick logs the warning once while the issue stays incomplete. The retry timer logs it each time it checks.

An agent kind that reports no usage cannot reach a token or money ceiling. `sortie validate` [warns about it](#checks-and-warnings). For `max_tokens` the running service logs `token ceiling cannot bound this run` at each dispatch. If the kind can report usage but a run did not, the run's end logs `run reported no token usage, token ceiling could not bound it`.

## When a budget of an issue is checked

Sortie checks the budgets of an issue on the poll tick and on the retry timer, and the token and money budgets also during a run.

| Place | Checks | At the ceiling |
| --- | --- | --- |
| Poll tick | All candidates at once, before dispatch | Records the hold. The issue is not dispatched. |
| Retry timer | The one issue, before its retry starts | Drops the retry, releases the claim, and records the hold. |
| Usage report of a running session | Money, then tokens | [Stops the run](#stopping-a-run-in-flight). |

If several budgets are used up, the reason is the first of `money_budget`, `token_budget`, `session_budget`. The effect is the same for all.

A pull request label command reads the budgets before it accepts the command. At a ceiling it waits with the label in place. See [label commands](../reactions/label-commands.md).

### Who is held

The poll tick builds the set of held issues anew. An issue is in it while it is at a ceiling and is one of these:

- a candidate of this tick;
- an issue that was already held and has a pending CI, review comment, bot review, or merge conflict reaction that does not wait as `issue_state`.

The second case covers an issue in the handoff state whose next fix waits for a higher ceiling. An issue that leaves the candidates without such a reaction leaves the set.

An issue that [waits for its checks before the handoff](handoff-hold.md) has no run to hold. The tick does not add it, but keeps it after the retry timer refused its fix. No `budget.held` is sent for it, and the next failing head ends the wait with `fix_refused`.

A budget hold that stood before the handoff hold began also stays while the issue is at a ceiling. It ends together with the handoff hold when the issue is handed off, reaches a terminal state, or no longer exists.

### Ending a hold

A hold ends at the next tick that finds the issue below every ceiling, for example after a reload raised one. Setting the session, token, and money ceilings all to `0` ends every hold. Recorded spend does not fall, so waiting does not end a hold.

A waiting CI fix under `max_sessions` needs more room than one session. See [a CI fix and `agent.max_sessions`](../reactions/waits.md#a-ci-fix-and-agentmax_sessions).

### What a hold states

A hold carries the issue, the reason, the configured ceilings, and the usage of each budget that was read. It also names the rule, stage, agent kind, and model of the dispatch it blocks. They come from the first of these that exists:

1. the retry that was refused, or the earlier record of the same hold;
2. the target of a [stage hop](stages.md) whose run has not started;
3. the latest agent run of the issue. A `ci_failed` entry is no agent run.

The title, link, type, labels, and state of the issue come from the candidate that the tick read. An issue kept for a waiting fix keeps those of its earlier hold. A hold made by the retry timer takes those stored with the retry.

If the latest runs cannot be read, Sortie logs `budget hold dispatch context read failed`, and the next tick fills the gap. An issue without an agent run has none of these values. A hold of a known rule and chain is also stored, so that [chain statistics](../observability/run-statistics.md#passes-held-now) can count it, and the record is deleted when the hold ends.

## Telling people about a hold

When a hold begins or its reason changes, Sortie logs it once and counts it once. On the poll tick the record is `candidate held by budget ceiling`. On the retry timer it is `effort budget exhausted, blocking re-dispatch`, or the same with `token budget` or `money budget`. The issue also appears in the [attention list](../observability/attention.md).

It then sends one [`budget.held`](../observability/notifications.md#event-catalog) event. The text names the ceiling and the setting that raises it, and the number of sessions stopped in flight when usage was read.

- **Once per hold, also across restarts.** Sortie stores a record before it sends the event. A failed delivery keeps the record and is not repeated, and the hold is unaffected. A failed tracker comment logs `budget hold notice failed` and is counted in [`sortie_tracker_comments_total`](../observability/metrics.md).
- **A new reason is a new message.** When a different ceiling becomes the reason, the event is sent again and the stored record is replaced.
- **No destination, no record.** If nothing receives `budget.held`, Sortie stores nothing. After a reload adds a destination, the next tick sends the event for each issue still held.
- **At most 10 per window of 30 seconds**, counted over the poll tick and the retry timer together. A window begins with the first message after the last one ended. This does not depend on `polling.interval_ms`. The rest follow at later ticks.
- **If the record cannot be stored**, the event is not sent. Sortie logs `failed to persist budget hold notice` and tries again at the next tick.

The record is deleted when a tick finds the issue among the candidates and below every ceiling, or when the session, token, and money ceilings are all `0`. An issue that left the candidates and came back under the same reason therefore gets no second message. While a budget cannot be read, no record is deleted.

## Stopping a run in flight

`max_tokens` and `max_cost_usd` also stop a running session. Each usage report is added to the figure of the finished runs. When the sum reaches the ceiling, Sortie reads the finished runs again to confirm it, and then cancels the run.

**The stop comes with a delay.** Sortie learns of spend only from a usage report. That is about one report for an agent kind that reports usage as it goes, and a whole turn for a kind that reports at the end of a turn. A run can pass the ceiling by that amount, so leave headroom.

**What the run records.** The status is `budget_stopped`, with the error `money ceiling reached: used <amount> of <ceiling>` or `token ceiling reached: used <n> of <limit> tokens`. The log record is `run stopped by money ceiling` or `run stopped by token ceiling`. This holds only if the ceiling ended the run. A run that ended by itself or was cancelled for another reason first keeps its own status.

**What the worker still does.** It starts no further turn and no self-review, and a self-review cut short ends as a ceiling stop. The read of the issue after a turn is not interrupted.

**A lower ceiling** reaches a running session at its first usage report after the next poll tick.

### Warning before the token ceiling

`token_warning_percent` sets a threshold as a share of `max_tokens`, rounded up to a whole token. When the issue's tokens reach it, Sortie logs `token warning threshold reached` once per run. It also stores the figure at once, so that the agent's `cost_budget` tool reports the warning and the agent can finish or hand off.

The threshold is checked at dispatch and on each usage report, before the ceiling. It stops and holds nothing. It is not checked once the ceiling has decided to stop the run or the run is ending. Without `max_tokens` it has no effect, and there is no such warning for money.

## Daily, weekly, and monthly ceilings

These ceilings cover the whole instance. Each has a window in UTC, which starts at 00:00 and ends at the next start:

| Ceiling | The window starts on |
| --- | --- |
| `max_daily_cost_usd` | each day |
| `max_weekly_cost_usd` | Monday |
| `max_monthly_cost_usd` | the 1st of the month |

The spend of a window is the recorded cost of the runs that ended in it, plus the estimates of all sessions running at that moment. A run counts in full in the window in which it ended, wherever it started.

The recorded part does not change with a restart, a reload, new rates, or a new price table. Only the estimates of running sessions follow the rates in force. The `ci_failed` entry has no cost. The dashboard's "today" starts at midnight in the browser's time zone, so it can differ from the daily window.

A window is a lower bound for the same reasons as an issue, and also while a session runs whose agent cannot report usage. A session that has not reported yet adds nothing and leaves the figure complete.

### What a spend hold stops

Sortie evaluates each configured window on every poll tick and every time a retry timer fires. While the spend has reached a ceiling, it starts no new agent session for any issue:

- **Candidates wait.** A candidate that passes its own checks gets the reason of the window. One that fails a check of its own keeps that reason.
- **Retries wait, fixes of pull request reactions included.** See [retries](#retries-during-a-spend-hold).
- **Running sessions finish**, with their later turns. The final spend can pass the ceiling by what they spend.

Polling, reconciliation, reaction checks, and the budgets per issue go on. A reaction's triage command runs too, since it starts no agent. If it answers `dispatch-agent`, the fix is scheduled and then waits.

If several windows hold, the reason is that of the window that resets last, because dispatch resumes only when all are clear. If two reset together, the longer window gives the reason.

### When a spend hold ends

It ends without an operator when the window resets, or when a reload raises the ceiling above the spend or sets it to `0`. New rates can also end it by lowering the estimate of a running session. The change takes effect at the next tick or retry timer.

If the new window has already reached its ceiling, a new hold begins. A ceiling edited while the window still holds continues the same hold.

Sortie logs `spend ceiling reached, holding dispatch` when a hold begins and `spend ceiling hold ended` when it ends. It sends no `budget.held` event and posts no comment. The hold appears in the [attention list](../observability/attention.md) and, with the spend of every configured window, in `spend_ceiling` of `GET /api/v1/state`. These figures come from the latest evaluation, so they can be one `polling.interval_ms` old.

Below the ceiling, a lower bound logs `spend ceiling cannot be fully evaluated, allowing dispatch`. It is logged once per window, and again if the spend was complete or the window held in between.

### Retries during a spend hold

The retry timer checks the windows after the gates for a worker still running, a parked issue, and missing handoffs, and before the budgets of the issue. While a window holds, it sets the retry one `polling.interval_ms` ahead and stops there. It asks the tracker nothing.

After the hold, the retry fires within one `polling.interval_ms`. After a restart, its first timer evaluates the windows again. What a held retry keeps is in [Retries held by a ceiling or a usage limit](retry-and-backoff.md#retries-held-by-a-ceiling-or-a-usage-limit).

Under `sortie --once`, a held candidate or retry does not wait for the end of the hold. See [Once mode](once-mode.md#what-the-run-waits-for).

## When the store cannot be read

A failed read never stops a tick or a retry timer. In most cases Sortie prefers to go on spending rather than stop all work.

| Where | What Sortie does | Log record |
| --- | --- | --- |
| Retry timer, a budget of the issue | Skips that budget and goes on with the retry | `effort budget check failed, proceeding with dispatch`, or `token` or `money` in place of `effort` |
| Poll tick, budgets of issues | Keeps the earlier holds of that budget and adds none | `budget exhaustion query failed, retaining previous set`, with `token` or `money` in front for those budgets |
| Label command | Waits and tries again with backoff | `label command budget read failed, backing off without dispatch` |
| Dispatch, earlier spend | Starts the run. Until a later read succeeds, only the session's own spend counts | `prior token spend unknown, token ceiling bounds this session only`, or `prior spend unknown, money ceiling bounds this session only` |
| Usage report during a run | Stops the run if the session alone reached the ceiling, otherwise lets it run and checks again at the next report | `in-flight token ceiling check failed, run continues`, or `money`, once per run |
| Spend window | Keeps the last result of the same window. Without one, the window does not hold | `spend ceiling check failed, keeping the last result` |

Tokens and money of an issue come from one read, so they fail together. The last result of a window includes its ceiling: while reads fail, a raised ceiling does not end the hold, but `0` does.

## Checks and warnings

A wrong value is an error, which stops the start and rejects a reload. `sortie validate` prints it after `error: config.`:

| Message | Keys |
| --- | --- |
| `agent.<key>: must be non-negative` | All ceilings |
| `agent.<key>: invalid number value: <value>` | The money ceilings |
| `agent.<key>: must be a finite number` | The money ceilings |
| `agent.<key>: invalid integer value: <value>` | `max_sessions`, `max_tokens`, `token_warning_percent` |
| `agent.token_warning_percent: must be between 0 and 99` | `token_warning_percent` |

The checks below are warnings. Only `sortie validate` prints them, and they do not change its exit status. The running service does not log them, and dispatch goes on. They appear only while the setting they name is above `0`. `<money key>` is any of the money ceilings, and each gives its own warning.

| Check | Condition |
| --- | --- |
| `agent.kind.no_usage_reporting` | `max_tokens` is set, and an agent kind in use reports no token usage. |
| `agent.<money key>.no_usage_reporting` | The same for a money ceiling. |
| `agent.<money key>.no_rate_source` | No price source is configured, so no run can be priced. |
| `ineffective_setting` | `token_warning_percent` is set and `max_tokens` is `0`. |

The two usage checks look at the settings of each agent kind and at the settings block of each dispatch rule. They judge the agent kind, not the runtime behind it: a protocol kind whose runtime reports nothing gives no such warning. A model without a price gives no warning here either. Its runs are recorded as `unpriced`, and the figure becomes a lower bound.
