# The table of runs: `run_history`

`run_history` records what each agent run was, how it ended, and what it cost. Budgets, statistics, the run routes of the JSON API, and recovery after a restart read it. The tokens per model, turns, and events of a run stand in the [tables of usage, turns, and events](tables-usage.md). Types, defaults, and constraints stand in the migrations under `internal/storage`.

## The write at the end of a run

The orchestrator writes a run once, when its worker exits. A running run has no row in `run_history`, so a crash loses the record of every run in flight.

One transaction stores, in this order, the `run_history` row, its `run_model_usage`, `run_reported_amounts`, `run_turns`, and `run_turn_models` rows, the [handoff hold](tables-issues.md#handoff_holds) that the exit stores with the run, and the `run_events` rows. A failure in any part but the events stores nothing and logs `failed to persist run history`. When only the events fail, the rest is kept.

[`session_metadata`](tables-usage.md#session_metadata) is written before this transaction and [`aggregate_metrics`](tables-usage.md#aggregate_metrics) after it, each on its own.

## `run_history`

One row stands for one finished agent run. A row with the status `ci_failed` is the exception: it records failing CI that a fix or an escalation answered, and no agent ran for it. No operation deletes a row.

After the insert, a row changes only in these cases. The exit that decided on a [stage hop](#stage-hop-of-the-run) writes the decision onto it, and a start [prices rows](#rows-priced-at-a-start) that have no recorded cost.

Every writer stores `started_at` and `completed_at` as RFC 3339 in UTC at whole seconds. The read of a spend window relies on that form, because it compares `completed_at` as text through an index.

### The `ci_failed` row

It has the CI verdict in `error`, as `CI checks failed on ref <ref>`, and equal start and completion times. It keeps the issue, the attempt, and the [chain identifier](#pass-and-chain-identifier) of the run whose pull request failed. Everything about an agent is empty: `agent_adapter`, `workspace`, rule, template, models, session, stage columns, and declaration.

It counts as measured with zero tokens, its cost is recorded as zero, and its usage is `complete`. `trigger`, `reaction_kind`, `session_id`, `ssh_host`, and `dispatch_id` are empty text, which means "nothing started it", not "not recorded".

### Issue and run

| Column | Meaning |
| --- | --- |
| `issue_id` | ID of the issue inside the tracker |
| `identifier` | The key a person reads, such as `ABC-12` |
| `display_identifier` | Qualified form, such as `owner/repo#9`. `NULL` when `identifier` is enough |
| `attempt` | Number of the try, from 1 |
| `agent_adapter` | Agent kind. Empty only on a `ci_failed` row, so a non-empty value marks an agent run |
| `workflow_file` | File name without a directory. `NULL` when none is recorded |
| `issue_title`, `issue_url` | As read when the run was dispatched. Empty in older rows |
| `rule_name` | Dispatch rule. Empty when none matched |
| `template_id` | Prompt template. Empty for the body of the workflow file |
| `configured_model`, `configured_effort` | What the settings of the run asked for. Empty when unset, which leaves the default of the runtime, and in older rows |
| `reported_model` | The model that the last usage event named. Empty when the runtime named none |
| `turns_completed` | Agent turns that completed |
| `last_prompt_at` | When the run began its last turn, self-review turns included, before the prompt was sent. Empty when no turn began, and in older rows |
| `review_metadata` | Result of the self-review as JSON. `NULL` when no self-review ran, or when the result could not be encoded |
| `workspace` | Path of the workspace |
| `skills` | Skill calls in the order they completed. See [below](#skill-calls) |

The configured and the reported model can differ, because a runtime may resolve an alias or fall back. Neither overwrites the other, and nothing compares them.

A `ci_failed` row whose reaction was recovered from a row without title, link, or chain identifier has none either.

### Skill calls

`skills` is a JSON array such as `[{"skill":"ce-plan"},{"skill":"ce-work","tool_error":true}]`. `tool_error` stands only on a failed call. Repeated calls stay, and the number of entries has no limit.

`[]` means that the run called no skill, or that its agent reports none. `NULL` means "not recorded": the row is older than the column, or the list could not be encoded at the exit.

### Status and error

`status` is `succeeded`, `failed`, `cancelled`, `needs_person`, `budget_stopped`, `usage_limited`, or `ci_failed`. What each says, and what `error` holds for a cancelled or budget-stopped run, stands under [run status](../domain-model.md#run-status). `error` is `NULL` when the run had no error.

- **Withheld handoff.** The `error` begins with `handoff withheld: `. No column stores the verdict, so the [count of absences](tables-issues.md#handoff_absence_resets) matches this prefix, and a change of the text would break the count. What withholds a handoff stands under [handoff](../orchestration/handoff.md#withheld-handoff).
- **Older rows.** Releases before the evidence policy recorded `succeeded` for every normal exit. A changed success rate across that upgrade is therefore no proof that agents changed.
- **`usage_limited`.** The session count of an issue leaves these rows out, and its run count includes them. The conditions stand under [when a refused run does not count](../orchestration/usage-limit-hold.md#when-a-refused-run-does-not-count).

### Agent declaration

| Column | Meaning |
| --- | --- |
| `declared_outcome` | The token from [`.sortie/status`](../agents/status-file.md) that ended the run: `blocked`, `needs-human-review`, or `no-change-needed` |
| `agent_text` | The statement written after the token, normalized and masked as in the `session.stopped` event |
| `agent_blocked` | `1` when the agent ended the run with `blocked` |

`declared_outcome` is empty when the run ended on no recognized token. `agent_text` is empty then too, and when the agent wrote no statement or nothing was left of it. In rows older than these columns the texts are empty and `agent_blocked` is `0`, which says nothing about the run.

A blocked run has the status `succeeded`, no error, and no hop result, so these columns alone tell it from a handoff.

### Tokens

| Column | Meaning |
| --- | --- |
| `input_tokens` | Input tokens, cache reads and cache writes included |
| `cache_read_tokens`, `cache_write_tokens` | The cached parts of `input_tokens` |
| `tokens_measured` | `1` when the token columns carry a figure. `0` when the usage is unknown, and then every token column is zero |
| `unaccounted_turns` | Turns that made a model request no figure covers. Above `0`, the totals are a lower bound |
| `usage_completeness` | `complete`, `lower_bound` when such turns exist, or `unmeasured` |
| `usage_provenance` | The sources that settled the figure, as `source:strategy` pairs |

When a run counts as measured is defined under [token usage](../agents/usage-accounting.md#measured-and-unmeasured-runs). A measured run can have zero tokens, so zero alone does not mean "unknown".

The SQL default of `tokens_measured` is `1`. It answers only for rows older than the column, which cannot be judged and count as measured. A writer MUST set the column itself: the zero value of the Go field records an unmeasured run.

`usage_provenance` lists each pair once, sorted and comma-joined, such as `journal:records,output:live`. The sources are `protocol`, `output`, and `journal`, and the strategies `live` and `records`. Empty text means that no source settled a figure. A read orders the pairs with `live` first, then by source.

Older rows:

- Every token column a row is too old for holds `0`. Before `cache_write_tokens` existed, cache writes were counted in the input without being told apart.
- `usage_provenance` and `usage_completeness` are `NULL`, which means "not recorded". A read then derives the completeness from `tokens_measured` and `unaccounted_turns`.

The token budget of an issue sums `total_tokens` less `cache_read_tokens` per row, with each row floored at zero.

### Recorded cost

| Column | Meaning |
| --- | --- |
| `estimated_cost_usd` | Estimated cost of the run in USD. `NULL` when `cost_status` is `unpriced` or `unmeasured` |
| `cost_status` | `estimated`, `partial`, `unpriced`, or `unmeasured`. `NULL` until a start has priced an older row |

The cost is recorded in the write of the row and [never changes afterwards](../observability/pricing.md#the-cost-is-recorded-with-the-run). How it is estimated stands under [pricing](../observability/pricing.md#how-a-share-is-priced).

The cost of a run can differ from the sum of its `run_model_usage` rows. Rows that one `token_rates` entry of an agent kind prices are priced together, on their summed tokens.

#### Rows priced at a start

Each start prices the rows whose `cost_status` is `NULL`, which are those from before the column existed, under the rates in force at that start. All are priced in one transaction:

- A measured row with tokens in some class and no `run_model_usage` row gets one, under its `reported_model`, else its `configured_model`.
- A row that has `run_model_usage` rows is priced from them.
- An unmeasured row records `unmeasured`. A measured row without any token records a cost of zero. One with only a total records `unpriced`. None of them gets a `run_model_usage` row.

If this fails, the rows keep `NULL`, and [a later start prices them](../observability/pricing.md#the-cost-is-recorded-with-the-run).

### What started the run

| Column | Meaning |
| --- | --- |
| `trigger` | What started the retry that dispatched the run: `error`, `usage_limit`, `continuation`, `stall`, or `ci_fix` |
| `reaction_kind` | The reaction whose retry dispatched the run |
| `session_id` | The agent session. Empty when none started |
| `ssh_host` | The SSH host. Empty for a local run |
| `dispatch_id` | The dispatch ID, which is the key of the run's `run_events` |
| `first_after_hop` | `1` on the first run dispatched after the hop that `stage_previous` names, otherwise `0` |

In all of these but `first_after_hop`, `NULL` means "not recorded" and empty text means "recorded, none". So an upgrade never turns an older run into a local run from a poll tick. A `NULL` in `session_id` tells that the row is older than the origin columns.

An empty `trigger` stands on a run from a poll tick and on one that a reaction other than the CI fix started. `trigger` is the only one of these columns that a writer leaves `NULL`, for a run whose retry never stored what started it. `dispatch_id` is `NULL` only in older rows, and these have no events.

`first_after_hop` is `0` on a later dispatch into the same stage while the hop is still stored. In older rows its migration set it to `1` only for runs that a hop led to and that have a chain identifier: on the lowest `id` among the rows with the same issue, chain identifier, rule, and previous stage.

How the statistics name these groups stands under [`by_trigger` and `by_origin`](../observability/run-statistics.md#by_trigger-and-by_origin).

### Stage hop of the run

| Column | Meaning |
| --- | --- |
| `stage_previous` | Rule whose stage hop led to this run. Empty when none did |
| `stage_previous_outcome` | Outcome of that stage: `succeeded` or `no_change` |
| `stage_target` | Rule that the run's own hop decision aimed at |
| `stage_result` | Result of that decision, in the table below |

| `stage_result` | Meaning |
| --- | --- |
| `advanced` | The hop was made |
| `partial` | The hop was made, and old stage labels stayed on the issue |
| `failed` | The next stage label could not be added, so there was no hop |
| `ceiling` | The limit of consecutive hops was reached, so there was no hop |

`stage_target` and `stage_result` are empty when the run reached no decision. They are written onto the row after it was stored, in a write of their own. In rows older than the stage columns all of them are empty.

### Pass and chain identifier

A pass is the runs of one issue that share a `chain_id`: one way of the issue through its [stages](../orchestration/stages.md). These columns also stand in other tables, always with this meaning.

| Column | Meaning |
| --- | --- |
| `chain_id` | Random identifier of the pass. It is never a dispatch or session ID, so a public comment can show it |
| `dispatched_at` | Start of the first run of the pass, in RFC 3339 with nanoseconds |

Every dispatch fixes both values together with its rule. How a hop, a retry, or a reaction run passes them on stands under [passes](../orchestration/stages.md#passes-and-the-chain-identifier).

`chain_id` is empty only in rows older than the column, and in a `ci_failed` row recovered from one. `dispatched_at` is empty when `chain_id` is, or when no agent run shares the identifier. Its migration filled older rows from the earliest `started_at` among the agent runs of the pass.

### Indexes

- `issue_id`, `identifier`, and `display_identifier` serve the reads by issue.
- `completed_at` serves the spend of a time window.
