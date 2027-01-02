# Prometheus metrics: `GET /metrics`

Sortie counts its work in metrics that Prometheus scrapes from `GET /metrics`: sessions, tokens, retries, holds, tracker calls, and reactions. This page lists every `sortie_*` metric with its type and labels, and says which model a sample counts under and when a series first appears.

The endpoint is on the port of the JSON API and the dashboard. It exists while the [HTTP server](../server/http-server.md) runs; without the server, Sortie records no metrics. Who may scrape it, and under which host name, is in [Authentication](../server/authentication.md).

Every counter starts at zero when Sortie starts. Totals that survive a restart are in [run statistics](run-statistics.md).

## Scrape `/metrics`

The answer is in the Prometheus exposition format, `text/plain` unless the scraper asks for another. This excerpt of a Prometheus configuration sends an API token, which a scrape needs while authentication is on and `server.metrics_anonymous` is not set:

```yaml
scrape_configs:
  - job_name: sortie
    authorization:
      credentials_file: /etc/prometheus/sortie-token
    static_configs:
      - targets: ["127.0.0.1:7678"]
```

The endpoint also serves `go_*` and `process_*` metrics of the process, and `promhttp_metric_handler_*` metrics about the scrapes. They come from a registry of Sortie's own, so no library can add a metric to it unnoticed.

## Sessions, dispatch, and retries

The gauges are recomputed after each poll tick, each worker exit, and each retry timer, not at the scrape.

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `sortie_sessions_running` | gauge | none | Agent sessions that run. |
| `sortie_sessions_retrying` | gauge | none | Issues with a waiting retry. |
| `sortie_slots_available` | gauge | none | Free slots under the global concurrency limit. Limits per state do not show. |
| `sortie_active_sessions_elapsed_seconds` | gauge | none | Sum of the elapsed time of the running sessions. |
| `sortie_ssh_host_usage` | gauge | `host` | Sessions on an SSH host. A host removed from the configuration counts down to `0`. |
| `sortie_dispatches_total` | counter | `outcome` | Dispatches; see [below](#dispatches-and-rule-matches). |
| `sortie_dispatch_rule_match_total` | counter | `layer`, `rule` | Rule that a dispatch matched; see [below](#dispatches-and-rule-matches). |
| `sortie_dispatch_transitions_total` | counter | `result` | Moves to `tracker.in_progress_state` at the start of a run: `success`, `error`, or `skipped` when the issue is already there. |
| `sortie_worker_exits_total` | counter | `exit_type`, `model` | Ended runs: `normal`, `error`, `cancelled`, `soft_stop`. |
| `sortie_worker_duration_seconds` | histogram | `exit_type` | Duration of a run, in buckets from 10 s, doubling, to 5.7 h. |
| `sortie_agent_runtime_seconds_total` | counter | `model` | Duration of ended runs. |
| `sortie_retries_total` | counter | `trigger` | Scheduled retries; see [below](#triggers-of-a-retry). |
| `sortie_tool_calls_total` | counter | `tool`, `result` | Ended tool calls of agents: `success`, `error`; see [below](#names-of-tools). |

`soft_stop` replaces the exit type that a run would otherwise have when the agent ended it through its [status file](../agents/status-file.md).

### Dispatches and rule matches

`sortie_dispatches_total` counts `success` for each started run, of a retry too. It counts `error` when the poll tick selected an issue and found its agent kind unavailable, its prompt template missing, or its settings refused. A retry that fails for such a reason is not counted.

`sortie_dispatch_rule_match_total` counts the dispatches of the poll tick, failed ones included, and no retry. `layer` is `rule`, `default`, or `fallback`. `rule` is the name of the rule, or `<none>` when no named rule matched.

### Triggers of a retry

| `trigger` | Counted when |
| --- | --- |
| `error` | A run failed and is tried again. |
| `usage_limit` | A provider's usage limit refused the run, which waits for the reset. |
| `continuation` | A run ended normally and the issue gets another one. |
| `timer` | A due retry could not start and was put back, for example because no slot was free. A retry that a spend ceiling or a usage limit holds is not counted. |
| `stall` | A run was stopped because its agent went silent. |
| `ci_fix` | A failing check starts a fix. |

A continuation for a review comment, a bot comment, a merge conflict, or a label command counts under no trigger.

### Names of tools

`tool` is the name the runtime gives the tool, `{server}.{tool}` for an MCP or dynamic tool. Without a name it is the kind of the call, such as `shell`, and without a kind `other`. It is also `other` when the name holds a character outside ASCII letters, digits, `_`, `-`, `.`, and `:`. So a command line never becomes a label.

## Tokens

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `sortie_tokens_total` | counter | `type`, `model` | Tokens by `type`: `input`, `output`, `cache_read`, `cache_write`. |

`cache_read` and `cache_write` are parts of `input`, so a sum over every `type` counts them twice. A run without token figures adds nothing. What each counter holds is in [Usage accounting](../agents/usage-accounting.md).

## Polling and reconciliation

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `sortie_poll_cycles_total` | counter | `result` | Ended poll ticks: `success`, or `error` when the dispatch preflight or the read of candidates failed. |
| `sortie_poll_duration_seconds` | histogram | none | Duration of a poll tick, in buckets from 0.1 s, doubling, to 51.2 s. |
| `sortie_reconciliation_actions_total` | counter | `action` | What reconciliation did with an issue or a workspace. |
| `sortie_tracker_requests_total` | counter | `operation`, `result` | Operations on the tracker: `success`, `error`. |
| `sortie_candidate_holds_total` | counter | `reason` | Waiting issues that a tick held; see [below](#held-candidates). |

Values of `action`:

- `stop`: a running issue left the active states.
- `cleanup`: a running issue became terminal.
- `keep`: a running issue goes on.
- `sweep_cleanup`: the sweep removed the workspace of a terminal issue.
- `sweep_expired`: the sweep removed a workspace by age.

One operation of `sortie_tracker_requests_total` can take several HTTP requests. The values of `operation` are `fetch_candidates`, `fetch_issue`, `fetch_by_states`, `fetch_states_by_ids`, `fetch_states_by_identifiers`, `fetch_comments`, `fetch_blockers`, `transition`, `comment`, `add_label`, `remove_label`, `fetch_write_access`, and `fetch_author_kind`. Each tracker uses those it needs.

### Held candidates

`sortie_candidate_holds_total` counts a held issue once on every tick of the hold, so its rate shows how long issues wait, not how many wait.

- **Blockers**: `blocked_by`, `blockers_unresolved`, `blockers_not_read`, `blockers_incomplete`, and `earlier_issue_unread`. Their meaning is in [Blockers](../orchestration/blockers.md).
- **Spend of the instance**: `daily_spend_ceiling`, `weekly_spend_ceiling`, and `monthly_spend_ceiling`. An issue counts here only when a slot is free for it and neither eligibility nor a blocker holds it.

Issues that wait for a slot, for an SSH host, for the end of a usage limit, or for a stage label are not counted, and neither are parked issues. A tick that runs out of slots counts nothing for the issues it no longer looks at.

## Handoff, parks, and comments

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `sortie_handoff_transitions_total` | counter | `result` | Decisions about the handoff; see [below](#results-of-a-handoff). |
| `sortie_issue_parks_total` | counter | `reason` | [Parks](../orchestration/parks.md): `agent_blocked`, `handoff_absence`, `turn_token_limit`, `agent_refused`, `input_required`, `outcome_unknown`. |
| `sortie_tracker_comments_total` | counter | `lifecycle`, `result` | Comments on the issue: `success`, `error`. |

`lifecycle` is `dispatch`, `completion`, `failure`, or `budget_hold`. `completion` covers `session.completed` and `session.stopped`. The metric counts an event only when a `tracker_comment` destination received it. Comments for escalations, stages, merges, and held handoffs are not counted here.

### Results of a handoff

The metric counts only while `tracker.handoff_state` is set.

| `result` | Counted when |
| --- | --- |
| `success` | The issue was moved to the handoff state, or to `tracker.no_change_state` when the agent declared that nothing needed changing. |
| `error` | The tracker refused or failed the move. |
| `skipped` | The run ended and the issue was terminal or no longer active, so nothing was written. |
| `withheld` | The [evidence policy](../orchestration/handoff.md) kept the run from handing off. |

A withheld handoff whose own check then finds the issue terminal counts as `skipped`, not as `withheld`.

A run whose handoff waits for the checks counts nothing when it ends. `success` is counted when the [hold](../orchestration/handoff-hold.md) ends with the move, and `error` at each failed move, after which the hold goes on. A hold that ends because the issue was moved counts nothing. A stage hop counts nothing, because it moves no issue to the handoff state.

## Budgets

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `sortie_budget_exhaustions_total` | counter | `reason` | Issues that reached a ceiling: `money_budget`, `token_budget`, `session_budget`. |
| `sortie_budget_exhausted_issues` | gauge | `reason` | Issues that a ceiling holds. Each reason is served, at `0` when it holds none. |
| `sortie_runs_stopped_by_budget_total` | counter | `reason` | Runs that a ceiling stopped: `token_budget`, `money_budget`. |

An exhaustion counts once per hold, whether the poll tick or a retry found it, and again when the reason changes. `session_budget` stops no run, because a session cannot pass that ceiling halfway. The ceilings are described in [Spend ceilings](../orchestration/spend-ceilings.md).

## Reactions

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `sortie_ci_status_checks_total` | counter | `result` | Reads of the checks of a pull request: `passing`, `pending`, `failing`, `error`. |
| `sortie_ci_escalations_total` | counter | `action` | Escalations of CI failures, and of a held handoff that needs a person. |
| `sortie_review_checks_total` | counter | `result` | Human review comments: `dispatched` or `error`. |
| `sortie_review_escalations_total` | counter | `action` | Escalations of human review comments. |
| `sortie_bot_review_checks_total` | counter | `result` | Bot review comments: `dispatched` or `error`. |
| `sortie_bot_review_escalations_total` | counter | `action` | Escalations of bot review comments. |
| `sortie_merge_conflict_checks_total` | counter | `result` | Checks for a conflict: `dispatched`, `clear`, `unknown`, `error`. |
| `sortie_merge_conflict_escalations_total` | counter | `action` | Escalations of merge conflicts. |
| `sortie_reactions_auto_merge_total` | counter | `result` | Auto-merge: `merged`, `error`, `escalated`. |

- `dispatched` counts a started fix, and `error` a failed read. `sortie_ci_status_checks_total` also counts `error` for a status that Sortie does not know. A check of review comments that starts nothing and fails nothing is not counted.
- A conflict check that starts no run counts nothing either, for example because the head commit was already handled, the head or the base branch is unknown, or it escalates.
- For `sortie_reactions_auto_merge_total`, `error` counts a failed read and a merge call that failed or that the forge refused. A refusal that escalates at once counts as `escalated` instead.
- `merged` also counts a pull request that the merge call found merged already. One that a check finds merged before the call counts under no result.
- Label commands and the move of an issue after its merge have no metric.

### Actions of an escalation

`action` tells how the escalation reached a person. With `escalation: label` it is `label`, or `error` when the label could not be set. With `comment` or `none` it follows the `tracker_comment` destination: `comment` when it accepted the event, `error` when it failed, and `none` when it did not receive the event.

A held handoff counts under `sortie_ci_escalations_total` when it announces that it needs a person or that the tracker refused the move. If the issue already carries the escalation label, `action` follows the `tracker_comment` destination there as well.

## Self-review

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `sortie_self_review_iterations_total` | counter | `verdict` | Iterations: `pass`, `iterate`, or `none` when the verdict is missing or unreadable. |
| `sortie_self_review_sessions_total` | counter | `final_verdict` | Ended self-reviews, by the verdict of the last iteration: `pass`, `iterate`, or `none`. |
| `sortie_self_review_cap_reached_total` | counter | none | Self-reviews that used every iteration without `pass`. |
| `sortie_self_review_verification_duration_seconds` | histogram | `command` | Duration of a verification command, in buckets from 10 s, doubling, to 5.7 h. |

`command` is the first 64 bytes of the command. A command that could not start is not counted. When byte 64 falls inside a character outside ASCII, recording the duration fails, and with it the run: the log says `worker run failed, scheduling retry` with `worker panic: label value`, and each retry fails the same way. Keep such characters out of the first 64 bytes of a command while the HTTP server runs.

An iteration whose review turn failed, or that the agent ended with the status `blocked`, is not counted as an iteration.

## Build

`sortie_build_info` is a gauge that is always `1`. Its labels `version` and `go_version` name the build.

## The `model` label

`model` on `sortie_tokens_total`, `sortie_agent_runtime_seconds_total`, and `sortie_worker_exits_total` names the model of the run. It is the first of these that is known:

1. The model that the usage event itself names. This applies to tokens only.
2. The model the agent reported last.
3. The model configured for the run.
4. `<none>`, the same placeholder that `sortie stats` prints.

Tokens count when the agent reports them. Usage from before the first model report counts under the configured model or `<none>`, and it stays there when the model becomes known. A run that changes its model splits its tokens between the models.

When the agent reports how many tokens each model spent, each model's share counts under that model, never more than the sample holds, and only the rest follows the list above.

Duration and exit are recorded when the run ends, so they carry its last model.

No metric has a label for the reasoning level (`effort`).

Names are used exactly as the configuration and the agent write them, so the number of series grows with the models in use, not with issues or runs.

`sortie_worker_duration_seconds` has no `model` label, because each model would multiply its buckets. The mean duration per model is the runtime divided by the exits:

```promql
sum by (model) (rate(sortie_agent_runtime_seconds_total[1d])) / sum by (model) (rate(sortie_worker_exits_total[1d]))
```

## The first sample of a series

A metric with labels has no series until something is counted, except `sortie_build_info`, `sortie_budget_exhausted_issues`, `sortie_ssh_host_usage` for configured hosts, and the metrics with a `model` label. An alert on a series that may not exist yet uses `or vector(0)`.

The metrics with a `model` label start at `0` for each model that a settings block configures, `<none>` when a block names none, and for each model that an earlier run reported or spent tokens on. A model added by a reload starts at the next poll tick. Another model gets its series when a run first reports it.

On a default Prometheus, `rate()` and `increase()` miss the first sample of such an unknown model. The Prometheus feature flag `--enable-feature=created-timestamp-zero-ingestion`, which Prometheus calls experimental, closes that gap without a setting in Sortie: `/metrics` sends the creation time of each series in the protobuf format that the flag makes Prometheus request. A scrape job that sets `scrape_protocols` has to keep `PrometheusProto` in the list.

When the agent reports a configured model under another name, the configured name keeps its series, usually at `0`, beside the reported one. A model that only earlier runs used has such a flat series too.
