# Tables of usage, turns, events, and totals

These tables hold what a run used: tokens and cost per model, amounts in other units, turns, and agent events. They also hold the last session of each issue and the totals of the deployment. The run itself stands in [`run_history`](tables-runs.md). Types, defaults, and constraints stand in the migrations under `internal/storage`.

| Table | One row | Key |
| --- | --- | --- |
| [`run_model_usage`](#run_model_usage) | One model of a run | `run_id`, `model` |
| [`run_reported_amounts`](#run_reported_amounts) | An amount the agent runtime reported for a run | `run_id`, `unit`, `model` |
| [`run_turns`](#run_turns-and-run_turn_models) | A turn of a run | `run_id`, `seq` |
| [`run_turn_models`](#run_turns-and-run_turn_models) | One model of a turn | `run_id`, `seq`, `model` |
| [`run_events`](#run_events-and-run_events_total) | A retained agent event of a finished run | `dispatch_id`, `seq` |
| [`run_events_total`](#run_events-and-run_events_total) | The size of all retained events | One row |
| [`session_metadata`](#session_metadata) | The last agent session of an issue | `issue_id` |
| [`aggregate_metrics`](#aggregate_metrics) | Totals since the database was created | `key` |

`run_id` is the `id` of the `run_history` row. The rows of a run are written in [one transaction with it](tables-runs.md#the-write-at-the-end-of-a-run). Only `run_events` is ever pruned. All other rows stay.

## `run_model_usage`

One row holds the tokens and the cost of one model in a run. A measured run has a row per model that used tokens in some class, and the rows sum to the token columns of the run, class by class. An unmeasured run has none. The rows are written with the run, or when a start prices an older row.

| Column | Meaning |
| --- | --- |
| `model` | The model as the runtime named it. Empty when neither an event nor the configuration names one |
| `input_tokens` | Cache reads and writes included, as in `run_history` |
| `estimated_cost_usd` | The share of this model. `NULL` when no rate prices a class it used |
| `cost_status` | `estimated`, `partial`, or `unpriced` |
| `price_source` | What priced the share: `operator`, `fetched`, `embedded`, or `agent` |
| `price_table_version` | Version of the rates that priced the share |
| `unrated_classes` | Token classes without a rate |

Tokens that arrive with a model count for that model. Others count for the model that the event names, else the one that events named last, else the `configured_model`. The tokens of a resumed session from before this run are not counted again.

`partial` means that a class the model used has no rate, or that the amount the agent reported is a lower bound. `price_source` is `agent` when no rate prices the model and the amount in USD that the agent reported did. It is empty when the share is `unpriced`.

What `price_table_version` holds for each source stands under [pricing](../observability/pricing.md#the-cost-is-recorded-with-the-run). It is empty when `price_source` is empty or `agent`.

`unrated_classes` reads as follows:

| Value | Meaning |
| --- | --- |
| `NULL` | Not recorded: the share has no cost status, or it was priced before the column existed |
| Empty | Recorded, none named: every class had a rate, the amount of the agent priced the share, or only a total was reported |
| Names, such as `cache_read,cache_write` | The classes without a rate, in the order `input`, `output`, `cache_read`, `cache_write` |

## `run_reported_amounts`

One row holds one amount that the agent runtime reported for a run, in the unit of the runtime. It is written with the run, also when the tokens of the run are not measured. A run whose runtime reported no amount has no row.

| Column | Meaning |
| --- | --- |
| `unit` | `USD`, another ISO 4217 code, or the plural name of a vendor unit, such as `premium requests`. Never converted |
| `model` | The model the runtime attributes the amount to. Empty when it names none |
| `amount` | Total for the run, finite and not negative |
| `lower_bound` | `1` when the run may have used more than `amount` |

Only an amount in USD can price a model, and only where no rate does. Amounts in other units are shown per run and summed per unit for an issue. No ceiling and no total reads them.

A run with `NULL` in `usage_provenance` has no row here because amounts were not recorded yet, not because there were none.

## `run_turns` and `run_turn_models`

One `run_turns` row holds one turn of a run. One `run_turn_models` row holds the tokens of one model in that turn. Both are written with the run and priced with it, and nothing changes them afterwards. How turns are counted and priced stands under [turn records](../agents/turn-records.md).

| Column of `run_turns` | Meaning |
| --- | --- |
| `seq` | Position in the run, from 1 |
| `ended_at` | End of the turn in UTC, or the completion of the run for a record made at the exit. It has always nine fractional digits, so text order is time order |
| `tokens_measured` | `0` when the usage of the turn was not measured |
| `tool_calls` | Tool results that arrived in the turn |
| `errors` | Tool calls that returned an error, plus one when the turn itself failed or ended with an error |
| `estimated_cost_usd` | The turn's share of the cost of the run |
| `input_cost_usd` | The part for fresh input: input less cache reads and cache writes |
| `output_cost_usd`, `cache_read_cost_usd`, `cache_write_cost_usd` | The parts of the other classes |

An unmeasured turn has no `run_turn_models` row and `NULL` in every cost column. A turn of a run without a recorded cost has `NULL` there too. The cost columns are `NULL` together or set together, and the parts sum to `estimated_cost_usd`.

A turn has a `run_turn_models` row per model that used tokens in some class. Over a run, these rows sum to the `run_model_usage` rows. They carry no cost, and a turn carries no completeness: read both from the run.

A `ci_failed` row has no turns. A run from before these tables has none either, and the time of their migration in `schema_migrations` tells the two apart from a run that began no turn. The [spend over time](../observability/run-statistics.md#spend-over-time) report uses it.

An index on `ended_at` serves reads by time range.

## `run_events` and `run_events_total`

One `run_events` row holds one agent event of a finished run. A running run keeps its events in memory. Which events are kept, for how long, and what a reader sees when they are gone is described under [event retention](../observability/event-retention.md).

| Column | Meaning |
| --- | --- |
| `dispatch_id` | The `dispatch_id` of the run |
| `seq` | Number of the event in the run. The first stored one can be above 1, because a long run drops its oldest events |
| `payload` | The other members of the event as a JSON object, with the message masked and cut. The member `text` is never stored |
| `completed_at` | Copy of the run's `completed_at`, so that pruning reads no other table |
| `size` | Bytes of `at`, `event`, and `payload` together |

The events are written with the run. When that part fails, Sortie logs `failed to persist run events`, keeps the row of the run, and retries the events from memory, each time in a transaction of its own.

Each write also prunes the events of other runs, in the same transaction and for whole runs only, by the [limits of event retention](../observability/event-retention.md#pruning). Nothing else prunes. An index on `completed_at`, `dispatch_id`, and `size` serves the walk, which never reads `payload`.

A finished run without rows here retained no event, lost its events in a failed write, was pruned, or is older than `dispatch_id`. A `ci_failed` row never has any.

`run_events_total` holds the sum of `size` in `bytes`. Every write of `run_events` updates it in its own transaction, so no write has to add up the whole table.

## `session_metadata`

One row holds the last known session of an issue. It lets the `cost_budget` tool, which can run in another process, read what the running session has used. Sortie deletes no row.

The coordinator writes it while the session runs, [with the usage figures that arrive](../agents/usage-accounting.md#while-the-run-is-active), and once more at the end of every session, before the run's `run_history` row.

| Column | While the session runs | After the session |
| --- | --- | --- |
| `dispatch_id` | The dispatch ID of the session | Empty |
| `unaccounted_turns` | Turns with spend that no figure covers | `0` |
| `estimated_cost_usd` | Live estimate under the rates in force. `NULL` when unpriced | `NULL` |
| `cost_status` | `estimated`, `partial`, or `unpriced` | Empty |

The write at the end clears these columns so that the spend of the session is not counted twice, once here and once in `run_history`. If that write fails and the run is stored, the double count stands until the next session of the issue writes the row.

A row whose `dispatch_id` is the one of the running session is the sign that the session has reported a figure, a zero included. So the table needs no column like `tokens_measured`. Without such a row, or with unaccounted turns in it, `cost_budget` answers that its token figure is not complete.

| Column | Meaning |
| --- | --- |
| `agent_pid` | Process ID of the agent. `NULL` when unknown |
| `model_name` | The model reported last |
| `api_request_count` | Requests to the model API |
| `api_requests_measured` | `1` when `api_request_count` was measured. A row can exist without that, because some agents report usage only when a turn ends |

Without a measured count, `api_request_count` is `0`. A row last written before `api_requests_measured` existed is the exception: it has `0` there beside an old count, until the next session of the issue. In rows older than the other columns, these are empty, `0`, or `NULL`, as after a session.

## `aggregate_metrics`

One row with the key `agent_totals` holds the totals of all finished sessions since the database was created. Sortie writes it at every worker exit and loads it at the start, so the totals survive a restart. Nothing deletes it. Without the row, or when it cannot be read, the totals start at zero.

`unmeasured_sessions` counts the sessions that sent a request to the agent and never got a usage figure. A session that failed before that is not among them, because it counts as [measured](../agents/usage-accounting.md#measured-and-unmeasured-runs) with zero tokens. Above `0`, the token totals are a lower bound. It is written together with them. Its migration set it to the number of `run_history` rows with `tokens_measured = 0`, so sessions from before that column are not in it.

`cache_write_tokens` counts only since the column exists. Earlier cache writes are in `input_tokens`.
