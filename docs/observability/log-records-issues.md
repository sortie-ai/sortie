# Log records of an issue: dispatch, runs, handoff, and reactions

These log records tell why an issue runs, waits, or stops: what the poll tick decided, how a run ended, and what a reaction did. Records about a token, money, or session ceiling are in [Log records of budgets](log-records-budgets.md).

"Level" is D, I, W, or E for `debug`, `info`, `warn`, or `error`. Which records are listed, and which fields the tables leave out, is in [Logging](logging.md#which-records-are-documented).

## Poll tick and candidates

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `failed to fetch candidate issues` | E | The read failed. The tick starts nothing. | `error` |
| `tick completed` | I, D | The end of a tick that read its candidates. | see the text after the table |
| `several stage labels found` | W | An issue has the stage labels of more than one rule. | `stage_labels`, `rule_name` |
| `candidate held by blocker` | D | A blocker of the issue is not finished. | `blocker_identifier`, `blocker_state` |
| `candidate blockers unresolved, holding issue` | W | The read of this issue's blockers failed. | `error` |
| `candidate blockers not read this tick, pass halted` | D | The failure of another issue ended the reads of the tick. | `error_kind` |
| `candidate blockers not read this tick, holding issue` | D | The tick has used its read budget, or the round skips the issue. | `reads_spent` |
| `candidate blocker list incomplete, holding issue` | D | The tracker said that its list is not complete. | none |
| `blocker reads halted for this tick` | E | Reads ended early, once per tick. | `error_kind`, `http_status`, `operation`, `held_unread` |
| `tick dispatched nothing: every attempted candidate blocker read failed` | W | Each read failed without ending the reads. | `reads_failed` |

**`tick completed`** is `info` at the first tick and whenever an attribute differs from the previous such record, and otherwise `debug`. An idle Sortie therefore logs it at `info` once. A tick that ends at a failed preflight or a failed read writes none and does not count for the comparison. The attributes are counts:

- `candidates`, `dispatched`, `dispatched_by_rule`, `dispatched_by_default`, `dispatched_by_fallback`, `running`, and `retrying`;
- `held_by_blockers`, `blockers_unresolved`, `blockers_not_read`, `blockers_incomplete`, and `earlier_issue_unread`: the issues held for that reason;
- `budget_exhausted`: the issues that a budget of their own holds.

**Blockers.** An issue held by its blockers writes one of these records per tick. One held with `earlier_issue_unread` writes none. `http_status` is `0` when the failure had no status.

**Stage labels.** `several stage labels found` is written each time the rules are evaluated, on a tick or for a retry that is routed afresh. `stage_labels` has the order of the rules, and `rule_name` is the rule that was chosen.

An issue that waits for a slot, or for a spend ceiling of the instance, writes no record of its own. The ceiling does: see [Spend ceilings of the instance](log-records-budgets.md#spend-ceilings-of-the-instance).

## Dispatch and retry

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `issue dispatched` | I | The poll tick started a run. | `agent_kind`, `rule_name`, `model`, `effort`, `order_entry`, `priority_name` |
| `retried issue dispatched` | I | A retry or a continuation started a run. | `attempt`, `agent_kind`, `rule_name`, `model`, `effort` |
| `agent kind unavailable` | E | The agent kind of the rule cannot be used, so no run starts. | `rule_name`, `agent_kind`, `error` |
| `template id unavailable` | E | The prompt template of the rule does not exist, so no run starts. | `rule_name`, `template_id` |
| `agent settings refused` | E | The settings of the run fail a check, so no session starts. | `error`, `rule_name`, `agent_kind`, `check`, `diagnostic` |
| `retry agent kind unavailable` | E | As above for a retry, which is put back. | `rule_name`, `agent_kind`, `attempt`, `delay_ms`, `error` |
| `retry agent settings refused` | E | As above for a retry, which is put back. | as `agent settings refused`, `attempt`, `delay_ms` |
| `retry dispatching on the selection the configuration in force gives it` | I | A reload changed the rule, the kind, or the template of a waiting retry. | see the text after the table |
| `rule settings no longer present, attempt runs on the kind's top-level settings` | I | The rule lost its settings block since the last run. Written once. | `rule_name`, `agent_kind` |
| `worker run failed, scheduling retry` | W | A run failed and is tried again. | `error`, `next_attempt`, `delay_ms` |
| `worker run failed, non-retryable, releasing claim` | E | A run failed and is not tried again. | `error` |
| `failed to record retry request` | E | A caller's request to run a retry now could not be saved. The retry stays as it was. | `error` |

- `agent kind unavailable`, `template id unavailable`, and `agent settings refused` do not name the issue: they carry no `issue_id` and no `issue_identifier`. The records of a retry do.
- `model` and `effort` are the configured values, empty when none is set. `error` of a refusal names every failed check, and `check` and `diagnostic` the first one.
- `order_entry` is present when `dispatch.candidate_order` is set. It is the index of the entry that the issue met, in brackets, and its conditions, or `rest`. `priority_name` is present when the issue has one. Retries carry neither, because that list does not order them.
- A retry on a new selection carries `agent_kind`, `template_id`, and `rule_name` of the old one, and `dispatch_agent_kind`, `dispatch_template_id`, and `dispatch_rule_name` of the one it uses.

## Agent runs

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `turn timeout exceeded` | W | A turn ran longer than allowed. | `turn_timeout_ms` |
| `stall detected, cancelling worker` | W | The agent went silent. | `elapsed_ms`, `stall_timeout_ms` |
| `stopping worker for terminal issue`, `stopping worker for non-active issue` | I | The issue was moved while the agent ran. | `state` |
| `tracker state refresh failed, keeping workers running` | W | The states of running issues could not be read. | `error` |
| `session resume not continued, starting new session` | W | The agent could not continue its earlier session. | `resume_id`, `resume_verdict`, `error` |
| `model not applied by the agent` | W | The configured model is not the one in use. | `agent_kind`, `model`, `reason` |
| `reasoning level not applied by the agent` | W | The same for `effort`. | `agent_kind`, `effort`, `reason` |
| `session option not applied by the agent` | W | The same for another option. | `agent_kind`, `option`, `value`, `reason` |
| `agent runtime differs from its configured command` | W | The agent names itself as another runtime than `agent.command` does. Once per session. | `configured_runtime`, `handshake_runtime`, `usage_declaration` |
| `declared tool server gap for session` | W | Sortie's tools do not reach the session. | `reason` |
| `token usage discarded: agent kind attaches no source that counts tokens` | W | A kind declared without token figures reported one. Once per run. | `agent_kind` |
| `after_create hook failed, rolling back workspace`, `before_run hook failed`, `after_run hook failed`, `before_remove hook failed` | W | A hook failed. The first two prevent the run. | `hook`, `workspace`, `error`, `hook_output` |
| `self-review cap reached` | W | The last allowed iteration did not pass. | `iterations`, `final_verdict` |
| `unrecognized .sortie/status value` | W | The agent wrote an unknown status. | `workspace`, `value` |
| `worker run refused by usage limit, retrying at reset` | W | The provider refused the run, which waits. | `resets_at`, `next_attempt`, `model_only` |
| `agent kind held by usage limit` | I | The kind, or one model of it, is held. | `agent_kind`, `model_only`, `model`, `resets_at` |
| `usage limit hold cleared` | I | The hold ended. | `agent_kind`, `model_only`, `model` |

## Handoff

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `handoff transition succeeded, releasing claim` | I | The issue was moved to `target_state`. | `handoff_state`, `target_state` |
| `handoff transition failed, scheduling continuation retry`, `handoff transition failed, releasing claim` | W | The tracker refused the move. | `handoff_state`, `error` |
| `handoff suppressed for terminal issue` | I | The issue was finished already. | `state`, `state_source`, `handoff_state` |
| `handoff withheld by evidence policy` | W | The run showed no work, so it did not hand off. | `policy`, `verdict`, `reason`, `turns_completed`, `consecutive_absences` |
| `withheld handoff suppressed for terminal issue` | I | The same, but a fresh read found the issue finished. | `state`, `state_source`, `handoff_state`, `policy`, `verdict`, `reason`, `turns_completed` |
| `handoff evidence not determinable` | I | Sortie could not tell whether the run did work. | `policy`, `verdict`, `reason`, `turns_completed` |
| `handoff held until the checks finish` | I | The handoff waits for the checks of the pull request. | `pr_number`, `handoff_state` |
| `handoff not held` | I | `hold_handoff` is on, and the run hands off without waiting. | `reason` |
| `handoff hold ended, handed off` | I | The wait ended with the move. | `reason`, `handoff_state` |
| `handoff transition failed, keeping the handoff held` | W | The wait ended, but the tracker refused the move. | `handoff_state`, `error` |
| `handoff hold ended: issue was moved`, `handoff hold ended: issue is terminal` | I | The issue was moved during the wait. | `state` |

- `withheld handoff suppressed for terminal issue` replaces `handoff withheld by evidence policy`. A second record, `handoff suppressed for terminal issue`, follows it. In both, `state_source` is `verified`.
- `handoff evidence not determinable` is written under the policies `observed` and `strict`. Under `strict` the withheld record follows, unless the fresh read finds the issue finished.
- A run under `tracker.handoff_evidence: off` writes no record about evidence.
- A record of a move that was tried or suppressed also carries `target_state` and `no_change_declared`, which tells whether the agent declared that nothing needed changing.
- `handoff not held` is not written for a finished issue, a withheld handoff, or a stage hop, which have records of their own. The reasons are in [Handoff hold](../orchestration/handoff-hold.md).

A handoff hold or its label that cannot be saved, and holds that cannot be loaded at a start, are `error` records.

## Parks

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `issue parked` | W | Once per park, whatever caused it. | `reason`, `parked_state`, `label` |
| `park label write failed` | W | The parking label could not be set. The park stands. | `error` |
| `park label still not observed, writing it again with backoff` | W | The label was written several times and never seen. Once per park. | `label`, `label_writes`, `max_delay` |
| `issue unparked` | I | The park ended. | `trigger`, `reason` |

- `reason` is `agent_blocked`, `handoff_absence`, `turn_token_limit`, `agent_refused`, `input_required`, or `outcome_unknown`. `parked_state` is empty when the state was not seen.
- A park for `handoff_absence` also carries `consecutive_absences`, `absence_ceiling`, and `ceiling_setting`.
- `trigger` is `state_changed`, `label_removed`, `evidence_observed`, or `handed_off`.

## Stages

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `stage hop made` | I | The issue went to the next stage. | the common attributes |
| `stage hop made, stage labels left on the issue` | W | The hop stands, but an old stage label could not be removed. | the common attributes, `stage_labels_left`, `error` |
| `stage hop not made` | W | The issue takes the handoff instead. | the common attributes, `reason` |
| `stage hop count reset` | I | The count of hops starts again. | `trigger`, `hop_count` |
| `stage hop target read failed, holding issue` | W | The new label could not be checked. The issue waits for this tick. | `target_label`, `error` |
| `stage hop target label absent, hold released` | I | The new label is not on the issue, which is routed by the labels it has. | `target_rule`, `target_label` |
| `failed to load stage hop records, starting with none` | W | At a start. The hop count of each issue begins at zero, so an issue can pass its hop ceiling. | `error` |
| `stage event comment failed` | W | The comment about a hop was not written. | `event_type`, `error` |

The common attributes are `source_rule`, `target_rule`, `target_label`, `hop_count`, `hop_ceiling`, and `chain_path`. `chain_path` joins the rules up to the source rule with ` -> `. `hop_count` is the count after the hop, and for a hop that was not made the count before it.

`reason` is `ceiling` or `add_failed`. `add_failed` adds `error` and either `missing_stage_labels`, the configured labels that the issue had at the dispatch and no longer has, or `stage_label_read_error` when that read failed. `trigger` is `handoff`, `terminal`, `not_active`, `parked`, or `unparked`.

A failed write about a hop is an `error` record, and the hop goes on with the value in memory. When `failed to persist stage hop result` is written, the run in the history has no stage result.

## Reactions to a pull request

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `CI failure detected, scheduling CI fix dispatch` | I | Failing checks start a fix. | `ref`, `failing_count`, tries and limit |
| `review comments detected, scheduling review-fix dispatch`, `bot review comments detected, scheduling bot-review-fix dispatch` | I | Comments start a fix. | `comment_count`, tries and limit |
| `merge conflict detected, scheduling rebase dispatch` | I | A conflict starts a rebase. | `pr_number`, `base`, tries and limit |
| `label-review dispatched`, `label-fix dispatched` | I | A label command starts a run. | `pr_number`, `actor` |
| `auto_merge merged PR` | I | Sortie merged the pull request. | `pr_number`, `strategy`, `merge_sha` |
| `auto_merge preflight failed: insufficient token scope` | E | The forge token may not merge, so auto-merge stays off. | `missing_scope`, `required_scopes`, `docs_url` |
| `auto_merge runtime auth failure: token revoked or scope removed` | E | The forge refused the token at a merge. Sortie escalates at once. | `error`, `pr_number`, `docs_url` |
| `auto_merge payload error, escalating` | E | The forge refused the merge call as invalid. Sortie escalates at once. | `error`, `pr_number` |
| `merge_completion transitioned issue to terminal state` | I | The issue of a merged pull request was closed. | `target_state`, `pr_number`, `merge_commit_sha` |
| `merge_completion transition failed, escalating` | E | The tracker refused the token or the move. Sortie escalates at once. | `error` |

These `warn` records exist for several reactions, so an alert matches on the end of the message:

- `exhausted, escalating`: the tries are used up. It carries the tries and their limit. An escalation without a used-up try has an `error` record in the table instead.
- `triage requested escalation`: a [triage command](../reactions/triage-command.md) asked for a person.
- `escalation label failed`, `escalation comment failed`: the escalation did not reach the issue. It carries `error`.
- `watch window elapsed, dropping`: the time of a watch is up. It carries `window_ms` and `age_ms`.

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `reaction triage completed` | I, W | A triage command ended. | `reaction_kind`, `fingerprint`, `disposition`, `elapsed_ms`, `fallback`, `hook_output` |
| `failed to record reaction check request` | E | A caller's request to check a reaction now could not be saved. The schedule stays. | `error` |
| `failed to record reaction activity` | E | An act on a pull request went on, but its record is missing. | `activity`, `error` |
| `failed to read reaction activity` | W | The state answer has a `null` `pr_loop` on each active issue. | `method`, `path`, `error` |

`reaction triage completed` is a warning, with the cause in `fallback`, when the command gave no usable answer.
