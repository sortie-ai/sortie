# Run statistics: `sortie stats` and the stats routes

Run statistics answer what happened over a past range of time: how many runs there were, how they ended, how long they took, and what they spent. Sortie records each finished run in its database, and one aggregation turns those records into a report. The command `sortie stats` prints the report, and `GET /api/v1/stats` serves it. `GET /api/v1/stats/span` lists the sessions behind one stretch of its spend chart.

This document says how the figures are counted, grouped, and bounded. The meaning of each member of the report is in [`openapi.json`](../openapi.json), under `Report` and `SpanReport`.

The report reads the database, and the route adds the ended turns of running sessions from memory. It never contacts the tracker or a coding agent, changes nothing, and is not needed for Sortie to work correctly. It uses the [cost recorded with each finished run](pricing.md#the-cost-is-recorded-with-the-run), so a later change of rates moves no figure of a finished run.

## The command and the route

`sortie stats --format json` and `GET /api/v1/stats` return the same report. For the same database content, dispatch rules, and absolute bounds, only these differ:

- `generated_at`, and what depends on it: the last buckets of `spend` and the passes held now, when `until` is missing or in the future.
- The turns of running sessions in [`spend`](#spend-over-time). The route adds them from the memory of the running Sortie. The command reads only the database, so it counts a session's turns once the session has finished.

| Flag of `sortie stats` | Values | Default | Query parameter |
| --- | --- | --- | --- |
| `--format` | `text`, `json` | `text` | none |
| `--since` | A [range bound](#ranges) | no limit | `since` |
| `--until` | A range bound | no limit | `until` |
| none | `five_minutes`, `quarter_hour`, `hour`, `day`, `month` | [Chosen for the range](#which-period-a-bucket-has) | `period` |

The command takes the path of the workflow file as its argument, by default `./WORKFLOW.md`, and opens the database that file names, read-only. It is safe to run while Sortie works.

Both build the [funnels](#chain-funnels) from the dispatch rules. The command loads them from the workflow file. The route uses the rules in force at each request, so it follows a reload.

### Exit status and errors of `sortie stats`

The command exits with `0` when it printed a report, also when no run matched or the report carries warnings. It exits with `1` on any failure and explains it on standard error:

| Failure | What it prints |
| --- | --- |
| The workflow file or its dispatch rules do not load, for example because a prompt template is missing | The diagnostics that `sortie validate` prints |
| A wrong flag or range bound | `sortie stats:` and the flag with its rule |
| There is no database file | `there is no database at <path>` |
| The account cannot read the database or one of its journal files | `no permission to read <file>`, naming the `-wal` or `-shm` file if that is the one |
| The file is not a database | `file is not a database`, also when a `-shm` file beside it cannot be read |

Advisories about the configuration are not printed. `sortie validate` shows them.

## Ranges

A report covers the runs that completed at or after `since` and before `until`. A missing bound is unlimited, so a report without bounds covers every run on record. An empty value counts as missing. When both are given, `since` MUST be before `until`.

A range bound is one of:

- an RFC 3339 timestamp in any offset, with or without fractions of a second
- a date such as `2026-07-01`, read as 00:00:00 UTC
- a positive Go duration such as `24h`, counted back from `generated_at`

Everything else is refused, including a timestamp without an offset, a duration that is zero or negative, and `7d`, because Go durations have no unit for days.

## Which runs count, and how they ended

The unit is the run, not the issue. Each status belongs to exactly one outcome, so `succeeded`, `failed`, `stopped`, and `cancelled` add up to `runs`:

| Outcome | Run statuses |
| --- | --- |
| `succeeded` | `succeeded` |
| `failed` | `failed`, `ci_failed`, and any status the report does not know |
| `stopped` | `needs_person`, `budget_stopped`, `usage_limited` |
| `cancelled` | `cancelled` |

A run whose agent [declared `blocked`](../agents/status-file.md) has the status `succeeded` and counts as succeeded. The [funnel](#chain-funnels) counts it as stopped for a person.

### Recorded CI failures

Sortie records a `ci_failed` row when failing CI makes it schedule a fix, or escalate because the fixes are used up. No agent session ran for it, but it counts as a run in `summary` and in the breakdowns:

- It counts its issue. In a group it is a duration sample of zero seconds, and in `summary` it counts only in `zero_duration_runs`.
- It adds zero turns, which lowers `mean_turns` of its groups.
- It has no agent kind, rule, template, or model, so it is under `<none>` in those breakdowns.
- It is neither unpriced nor partial, and it adds no cost.
- It counts in no `spend` bucket.

### Durations, averages, and rounding

`summary.duration_seconds` covers succeeded runs only. In a group it covers all runs. A run whose timestamps cannot be read, or that ends before it starts, has no duration sample.

Percentiles use the nearest-rank method without interpolation, so the median of an even number of samples is the lower of the two middle values. This holds for `median_seconds` in a funnel too.

`cost_per_succeeded_run_usd` divides the cost of all priced runs, failed ones included, by the succeeded runs that have a token figure.

Costs are rounded to 9 decimals, so an amount under one cent does not read as zero. Success rates and the `share` of a group have 4 decimals, mean turns and mean iterations 2, and the mean duration 1. Percentiles and the shares of a span are not rounded.

## Missing figures and lower bounds

A count is `0` when nothing matches. A figure that needs a measurement is `null` when no run supplies one. So a `null` cost is not a cost of zero. It can also mean that no measured run spent tokens. The exception is a `spend` bucket or a span without any activity: its tokens and cost are `0`, or `null` on a database that does not record them.

### Unmeasured, unpriced, and partial runs

These runs make a sum incomplete:

- An **unmeasured** run has no token figure, because its agent reported no token usage. It adds nothing to tokens or cost.
- An **unpriced** run has a token figure and spent tokens, but has no recorded cost. A recorded CI failure is never unpriced.
- A **partial** run has a recorded cost that covers only part of its spend, and the sum includes that cost. The causes are a turn whose tokens were not accounted for, a model or token class without a rate beside spend that was priced, or an agent-reported amount that is itself a lower bound. A run that spent nothing but has an unaccounted turn is partial. An unmeasured run is not.

One status is recorded per run, so no run counts as both unpriced and partial.

Token sums are a lower bound when they exist and any run is unmeasured or has an unaccounted turn. A cost is a lower bound when it exists and any run is unpriced, partial, or unmeasured. The report computes both flags for the summary, each group, and each bucket, and a client reads them instead of deriving its own.

`agent_priced_usd` is a part of `cost_usd`, so it is never above it.

### Parts of a token sum

`uncached` and `fresh_input` are derived from the sums of the object they stand in, not run by run. `uncached` plus `cache_read` equals `total`, as long as `cache_read` does not exceed `total`. When it does, `uncached` is `0` and the two add up to more than `total`. `fresh_input`, `output`, and `cache_write` add up to `uncached`, as long as `cache_read` plus `cache_write` does not exceed `input`. When it does, `fresh_input` is `0` and the second equation does not hold.

## Databases of older versions

Sortie adds columns to its database when it starts. `sortie stats` changes nothing, so on a database that no newer Sortie has opened the report leaves out what it cannot know, and names it in `warnings`. Starting Sortie once with the workflow adds the columns. That start also prices the older runs, under the rates then in effect, and finds the first run after each hop. The other missing values of older runs are not filled in.

`schema_tier` is `base` when the database lacks turns, self-review results, dispatch rules, tokens, or the record of which runs were measured. The report then falls back to counts and durations as a whole. It leaves out tokens, costs, turn averages, self-review, skill calls, funnels, and every breakdown but `by_status` and `by_adapter`, including figures whose columns exist.

At `full`, later parts can still be missing. They depend on each other in this order, and the first missing one takes the later ones with it: `by_model`, `by_chain`, `by_trigger`, `by_origin`, `chain_funnels`, cost. `skill_calls` and `by_provenance` each need cost, but not each other.

`warnings` holds at most one entry, which names the missing columns and the parts left out. It names the funnels only when the workflow has stage chains. There is no entry when only the sources of token figures are missing: `by_provenance` is then empty without a warning, and every unmeasured run has the cause `unknown`.

### Why a token or cost figure is `null`

`schema_tier` alone does not tell a figure the database cannot hold from one that nobody measured. At `full`, `tokens` is also `null` when every run in the range is unmeasured.

- `tokens` is `null` and `tokens_unmeasured_runs` is above `0`: the agents reported no usage.
- `tokens` is `null` and `schema_tier` is `base`: the report reads no tokens from this database. `tokens_unmeasured_runs` is always `0` there.
- `cost_usd` is `null` at `full`: no run that spent tokens has a recorded cost, or the report cannot read costs from this database, which `warnings` names.

[ADR-0019](../decisions/0019-keep-usage-data-on-the-host.md) says that `schema_tier` lets a consumer tell whether token and cost figures were available at all. The rule here supersedes that clause.

## Breakdowns

Every breakdown is sorted by `runs`, largest first, and then by name in byte order. `<none>` names runs without a value, and `<unknown>` names runs whose value was not recorded.

`by_status`, `by_adapter`, `by_rule`, `by_template`, `by_trigger`, `by_origin`, and `by_provenance` put each run in exactly one group, so their `runs` add up to `summary.runs`. `by_model` can count a run several times, and `by_chain` leaves runs out.

### `by_model`

A run counts once under each model it spent tokens on. The group gets that model's share of the tokens and cost, and the run's outcome, turns, and duration. So success rate and averages of a group cover the runs that used the model, and the groups can add up to more than all runs.

A run that has no tokens recorded per model counts once, under the model its agent reported, or else the configured model. On a database without recorded costs every run counts this way.

Unpriced and partial are counted per share. When a run has unaccounted turns, each of its priced shares is partial, because the missing spend belongs to no known model. A share without a price is only unpriced.

For a run priced per model, the shares add up to the cost of the run. A `token_rates` entry for the agent kind prices the run once on its summed tokens, and each share on its own. The sums can then differ, and the report does not reconcile them.

### `by_trigger` and `by_origin`

`by_trigger` names the retry that started a run. `by_origin` names whatever started it. The first row that matches decides the name in `by_origin`:

| Name in `by_origin` | Runs |
| --- | --- |
| `<unknown>` | No trigger was recorded: the run is older than the record, or came from a retry that stored no trigger |
| `error` | Retry after a failed run |
| `usage_limit` | Retry after a provider usage limit refused the run |
| `continuation` | Next run after one that ended with its issue still active |
| `stall` | Retry after a stalled run |
| `ci_fix` | Fix of a CI failure |
| `review`, `bot-review`, `merge-conflict`, `label-review`, `label-fix` | Run that this pull request reaction started |
| `<none>` | Recorded CI failures, which nothing dispatched |
| `stage_hop` | First run dispatched after a hop, in the stage the hop led to |
| `poll_tick` | Every other run that a poll tick dispatched |

A later dispatch into the same stage is `poll_tick`, for example after a restart, a released hold, or a lost retry.

`by_trigger` has the same groups from `error` to `ci_fix`, with the same runs, and the same `<unknown>`. Its `<none>` holds all the others: runs from a poll tick, runs of reactions other than the CI fix, and recorded CI failures.

A retry of a reaction run that failed, stalled, or was refused by a usage limit is under `error`, `stall`, or `usage_limit`, not under the reaction.

### `by_provenance`

A group is named by the sources that settled a run's token figure, such as `output:live,journal:records`. Sources read live come first, then the order is by source and by strategy. A run that recorded no source, such as a recorded CI failure, is under `<none>`.

### `by_chain`

There is one entry per pass through a [stage chain](../orchestration/stages.md#passes-and-the-chain-identifier). A pass is the runs that share a chain identifier, and a hop is the move of the issue to the next stage. Only passes in which a hop was due or made are listed: some run of the pass in the range came from a hop or recorded a hop result. Runs outside a chain and passes without a hop are absent. The figures are those of every other breakdown, over the runs of the pass.

### Skill calls

`skill_calls` counts runs and calls per skill. `failed_calls` never exceeds `calls`, and `runs` exceeds neither `calls` nor `summary.runs`. A run that called several skills counts under each, so the `runs` of the entries can add up to more than all runs. Equal entries are ordered by name in byte order.

While `unrecorded_runs` is above `0`, every count is a lower bound. A run that called no skill stores an empty list, and so does a recorded CI failure, so neither counts as unrecorded.

## Chain funnels

A funnel shows where passes through a stage chain stop. A pass is the runs that share a chain identifier, and it counts once on a stage, however many runs it makes there. So a funnel has one row per stage and does not grow with the number of passes.

Chains that share a stage form one funnel. Its stages are those of the first such chain. The stages that only a later chain has are placed before the stage where that chain joins. Funnels follow the order of the chains in the workflow.

On every stage, `entered` equals the sum of `arrivals` and the sum of `outcomes`, and `outcomes.no_hop` equals the sum of its reasons. `runs` counts something else: all finished runs of the rule, as `by_rule` does, with retries, reaction runs, and runs outside a chain.

### Which run decides a pass

The latest deciding run of the pass on the stage decides its outcome. A stage run always decides. A run of a pull request reaction decides only if it recorded a hop result. Without one, it counts in `runs` alone.

How the pass arrived is decided in this order: `hop` if a hop from another stage led to it, `label` if a stage label selects the rule, and otherwise `match`. The report does not know who set the label.

`median_seconds` is taken over passes. Each sample is the summed time of the finished stage runs of one pass, so time spent in reaction runs is not in it.

### Passes held now

A pass that a running stage session, a queued retry of a stage run, or a budget holds now counts on its stage too. A run of a pull request reaction or a label command holds no pass, neither while it is queued nor while it runs.

The command and the route read these passes from the database. After a crash, sessions that were running still count until Sortie starts again.

Passes held now count only when the range has no end or ends after `generated_at`. For an earlier end, the runs in the range decide alone. A pass that is held now and has finished runs counts once.

### Outcome of a pass

The first row that matches decides:

| The pass | Outcome | Reason of `no_hop` |
| --- | --- | --- |
| Is held by a running stage session or a queued retry | `in_stage` | |
| Has the hop result `advanced` or `partial` | `advanced`, or `handed_off` on the last stage | |
| Has the hop result `ceiling` | `ceiling` | |
| Has the hop result `failed` | `hop_failed` | |
| Succeeded, and its agent declared `blocked` | `no_hop` | `needs_person` |
| Succeeded on the last stage | `handed_off` | |
| Is held by a budget | `no_hop` | `budget_held` |
| Succeeded on another stage | `no_hop` | `operator_stopped` |
| Failed because the evidence verdict withheld the handoff | `no_hop` | `verdict_withheld` |
| Ended as `needs_person` | `no_hop` | `needs_person` |
| Ended as `budget_stopped` | `no_hop` | `budget_held` |
| Ended as `usage_limited` | `no_hop` | `usage_limited` |
| Ended as `cancelled` | `no_hop` | `operator_stopped` |
| Ended in any other way | `no_hop` | `run_failed` |

A budget hold therefore changes nothing for a pass that already has a hop result, declared `blocked`, or succeeded on the last stage.

`handed_off` rests on the run alone. The report does not read the state of the issue, so it does not prove that the issue moved.

Reasons are listed by number of passes, largest first. Equal counts come in the order `run_failed`, `needs_person`, `budget_held`, `usage_limited`, `operator_stopped`, `verdict_withheld`.

Runs recorded before Sortie kept the declaration `blocked` are not marked. Such a pass counts as `handed_off` on the last stage and as `operator_stopped` elsewhere.

## Spend over time

`spend` sums tokens and cost per UTC period for a chart. It counts turns, each in the bucket that holds the instant the turn ended, so a long run spreads over several buckets.

| What | Counts in `spend` |
| --- | --- |
| Ended turn of a finished run | Yes, also when the run completed after the range |
| Ended turn of a running session | Only in the API, priced as if the run ended now |
| Turn that is still running | No |
| Run recorded before Sortie kept turns | As a whole, when it completed |
| Recorded CI failure | No |
| Run without a turn that spent nothing and called no tool | No |
| Spend or tool calls of a run that no ended turn holds | With the last turn, or as one turn when the run ended |

`summary` counts runs by the time they completed, so the sum of the buckets need not equal it.

A bucket that has ended can still grow: a turn can end before `generated_at` and be recorded after it.

### Which period a bucket has

Without `period`, the report takes the finest period that keeps the range to 168 buckets. The range runs from `since` to `until`, or to `generated_at` without `until`. An `until` in the future counts in full.

| Range | Period |
| --- | --- |
| Up to 14 hours | `five_minutes` |
| Up to 42 hours | `quarter_hour` |
| Up to 168 hours | `hour` |
| Up to 4032 hours | `day` |
| Longer, or without `since` | `month` |

A requested `period` needs `since`, and may list at most 336 buckets. The error for a larger number names the finest period that fits, if one does.

### Where the buckets start and end

A `since` given as a duration starts the series at the first bucket boundary at or after it. So without `until` and `period`, `24h` gives 96 buckets of 15 minutes at any time of day, and `168h` gives 168 hourly buckets.

A `since` given as a timestamp or a date keeps the bucket it falls into. That bucket counts only what came at or after `since`, and the series can have one bucket more than the range divided by the period. The cut shows when `since` is later than `buckets[0].start`.

No bucket starts after `generated_at`, so only the last one can be in progress.

### Figures of a bucket

- `total` is `input` plus `output` of each turn, because no total is stored per turn.
- The parts of `cost_by_kind` add up to `cost_usd` within $0.000001.
- The source of a price is not stored per turn. A turn's part of `agent_priced_usd` is therefore an estimate: its cost times the share of its run's cost that was priced from amounts the agent reported.

## Sessions behind a stretch of the chart

`GET /api/v1/stats/span` takes `since`, which is required, and `until`. It returns the totals of that window and each run that was active in it, counted by the rules of `spend`. Running sessions are included.

The window is exact. The route never moves a bound to a bucket boundary, also not for a duration. To list a stretch of the chart, pass the start of its first bucket, or the report's `since` if that cuts the bucket, and the end of its last bucket, or the report's `until` if that comes earlier.

For adjacent buckets, the turns, tool calls, errors, tokens, and `turns_unrecorded_runs` of `totals` equal the sums of those buckets, and the cost equals theirs within $0.000001. The other run counts can be lower, because a run that is in several buckets counts once.

The shares of one kind add up to 1 within 1e-9. Sessions with equal shares and turns are ordered by `dispatch_id`, then by the order in which their runs were recorded.

Read the figures of a session together:

| `tokens` | `cost_usd` | `cost_unpriced` | Meaning |
| --- | --- | --- | --- |
| `null` | `null` | false | Not measured |
| set | `null` | true | Spent tokens without a price |
| set | `null` | false | Nothing spent, or the database records no cost |

## Text output of `sortie stats`

The text form prints the summary, one table per breakdown that has content, a funnel per chain definition, and the self-review results. At `base` only the summary and the breakdowns by outcome and agent are printed. It leaves out `spend` and `skill_calls`, and a funnel row names only the most frequent reason of `no hop`. `--format json` has everything.

- **Stage chains.** The table shows the 20 chains with the most runs. If there are more, a note gives the total.
- **Lower bounds.** The summary labels read `tokens (lower bound)` and `cost (lower bound)`. Each breakdown table of a `full` report has a last column `LOWER BOUND` with `tokens, cost`, `tokens`, `cost`, or `-`. A cost that is a lower bound is cut, never rounded up.
- **Notes.** Notes after the tables say how many runs the duration, token, and cost figures leave out or count only in part, and how much of the cost the agents reported themselves. Amounts in other units than US dollars are not shown.
- **Warnings** go to standard error, each after `warning: `. In JSON they are in `warnings`.

When no run matches, the text form prints one sentence instead of tables, even if a session is running. The JSON form then has zero counts, empty breakdowns, the funnels with the passes held now, and `null` for figures no run supplies.

## Failures of the routes

Both routes follow the JSON API rules for [query parameters](../server/api-rules.md#query-parameters) and for [failed reads](../server/api-rules.md#codes-of-the-read-routes).

If the client disconnects, the read stops. Each request reads over its own read-only connection, so a long report does not delay Sortie's writes.

## What the report reveals

The report holds no issue titles or error texts, and of what agents report only model names, skill names, and units of amounts. It is served without masking. It does hold names from the workflow and paths on the host: `workflow_path`, `db_path`, and template names. Skill names were masked when they were recorded.

The span route serves issue titles, and masks them in the response.
