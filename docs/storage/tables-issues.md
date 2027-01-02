# Tables of issue state: retries, parks, holds, hops, outcomes, notices, and comments

These tables keep what Sortie knows about an issue between runs. They survive a restart, so a stored retry still fires, a parked issue stays out of dispatch, and an agent conversation does not get a comment again that is recorded as given in the same version. Types, defaults, and constraints stand in the migrations under `internal/storage`.

| Table | One row | Key | Deleted |
| --- | --- | --- | --- |
| [`retry_entries`](#retry_entries) | An issue that waits for a retry | `issue_id` | When the retry is dispatched or dropped |
| [`parked_issues`](#parked_issues) | An issue that waits for a person | `issue_id` | When the release is used up |
| [`handoff_absence_resets`](#handoff_absence_resets) | Where the count of absences of an issue starts | `issue_id` | Never |
| [`handoff_holds`](#handoff_holds) | A handoff that waits for the checks | `issue_id`, `condition` | When the hold ends |
| [`stage_hops`](#stage_hops) | The latest stage hop of an issue | `issue_id` | When the hop count is reset |
| [`issue_outcomes`](#issue_outcomes) | How the latest work on an issue ended | `issue_id` | When a poll tick dispatches the issue again |
| [`live_passes`](#live_passes) | A pass that runs or is held by a budget | `issue_id`, `kind` | When that ends, and at every start |
| [`usage_limit_holds`](#usage_limit_holds) | A provider usage limit that stops new sessions | `agent_kind`, `model_only`, `model` | When a later run exits normally |
| [`budget_hold_notices`](#budget_hold_notices) | An announced budget hold | `issue_id` | When the hold clears |
| [`attention_acknowledgements`](#attention_acknowledgements) | An attention item a person has seen | `item_id` | When the item is gone |
| [`posted_comments`](#posted_comments) | A tracker comment that Sortie posted | `issue_id`, `comment_id` | Never |
| [`given_comments`](#given_comments) | A comment an agent conversation was given | `issue_id`, `conversation_id`, `source`, `comment_id` | Never |

The orchestrator writes these tables on its event loop, except for `posted_comments`. Each write is a transaction of its own unless the table says otherwise. A failed write is logged, and the orchestrator goes on from its state in memory, except where a table says that it refuses or repeats the act. Such a change is then lost at the next restart.

## Columns that several tables share

**Facts of the issue.** They are copies of the last read, kept so that a person can recognize the issue without a tracker request.

| Column | Meaning |
| --- | --- |
| `identifier` | The key a person reads |
| `display_identifier`, `display_id` | Qualified form, such as `owner/repo#9`. Empty when `identifier` is enough |
| `issue_title`, `issue_url` | Title and web link. Empty without a read |
| `issue_type`, `issue_state` | Type and tracker state. Empty without a read |
| `issue_labels` | Labels as a JSON array. `[]` means that a read found none. Empty text means that there was no read |

A value in `issue_labels` that is not an array of strings reads as "no read". In rows older than one of these columns the column is empty, unless its table names a fill.

**Facts of the run.** `rule_name`, `template_id`, `configured_model`, `stage_previous`, and `stage_previous_outcome` mean what they mean in [`run_history`](tables-runs.md#run_history), and `agent_kind` is its `agent_adapter`. `chain_id` and `dispatched_at` name the [pass](tables-runs.md#pass-and-chain-identifier).

## `retry_entries`

One row holds the next scheduled try of an issue. A start arms a timer from each row, and a row whose time has passed is due at once. The rules are in [retry and backoff](../orchestration/retry-and-backoff.md).

Only retries of ordinary runs have a row. A fix or a label command that a [reaction](tables-reactions.md) scheduled, and every retry of such a run, lives in memory alone. A start therefore does not load it.

Saving replaces the whole row. These writes share a transaction with something else:

- When a person asks for the retry to run now, the row is saved together with its [audit event](tables-identity.md#audit_events). If that fails, the request fails.
- A stage hop deletes the row in the transaction that stores the [hop](#stage_hops), so a restart cannot bring back a retry of the stage that the hop left.

Otherwise the row is deleted when the retry is dispatched, when it is dropped (for example because the issue is terminal or at a budget), when the issue is parked, and when its handoff is made or held.

| Column | Meaning |
| --- | --- |
| `attempt` | Number of the try, from 1 |
| `due_at_ms` | When the timer fires, in Unix milliseconds |
| `error` | The last error. `NULL` when there was none |
| `session_id` | Agent session to resume. `NULL` when there is none. The retry after a stall is first stored without it |
| `agent_kind` | Empty only in older rows, which then run with the default agent kind |
| `trigger` | What wrote the schedule: `error`, `usage_limit`, `continuation`, `timer`, or `stall` |
| `origin_trigger` | What started the retry. It keeps its value when the timer puts the retry back, while `trigger` then becomes `timer` |
| `usage_limit_notified` | `1` when the run before ended in a usage-limit refusal |

With `usage_limit_notified`, the run that the retry starts publishes no `session.started` event, and no `session.failed` event when it is refused again.

Older rows: `trigger` can be empty. `origin_trigger` was filled from `trigger` where that was not `timer`, and is empty elsewhere, because those rows never stored what started them. The run of such a retry records [`NULL` as its trigger](tables-runs.md#what-started-the-run). `configured_model` was filled from the newest run with the same chain identifier, and `dispatched_at` from its earliest.

The issue facts are those at the time of scheduling. They are empty while the retry has no read of its issue.

## `parked_issues`

One row holds an issue out of dispatch until a person acts. When an issue is parked and what releases it is described under [parks](../orchestration/parks.md).

The row holds the present state, not a history:

1. While the park holds, `released_at` and `release_gesture` are empty.
2. When a person releases it, Sortie fills both and keeps the row. It is now a pending release.
3. The next dispatch of the issue from a poll tick hands the release to the run and deletes the row.

A worker exit that observed work, and a handoff that ends a hold, delete the row at once, because neither is the answer of a person. Another park of the issue replaces the whole row, a pending release included. A start loads both kinds of rows, so a restart loses neither.

| Column | Meaning |
| --- | --- |
| `reason` | `agent_blocked`, `handoff_absence`, `turn_token_limit`, `agent_refused`, `input_required`, or `outcome_unknown` |
| `parked_state` | Tracker state at the park. A different state later counts as a release |
| `label` | The parking label |
| `label_applied` | `1` once a read has shown the label on the issue |
| `parked_at` | Time of the park |
| `released_at` | Time of the release, at whole seconds |
| `release_gesture` | `label_removed` or `state_changed` |

`parked_state` is empty when no state was observed, until a read fills it. Which state it holds stands under [the recorded state](../orchestration/parks.md#the-recorded-state), and why a successful write of the label does not set `label_applied` under [confirmation](../orchestration/parks.md#confirmation-and-repeated-writes).

The issue facts come from the read for the park. A later read fills them when they are missing. `issue_labels` leaves out the parking label itself.

### The run a park follows

A park copies what it needs from the last agent run of the issue. It records a run exactly when `agent_kind` is not empty. A park made by a poll tick reads the run from `run_history`. If that read fails, these columns stay empty until the release.

| Column | Meaning |
| --- | --- |
| `statement` | The `agent_text` of the run |
| `last_prompt_at` | When the run began its last turn. The comments handed over at the release start here, or at `parked_at` when it is empty |
| `session_id`, `template_id` | What the first run after the release resumes |

`statement` and `last_prompt_at` are kept whatever the run was. `session_id` and `template_id` are kept only when the run had no reaction kind and either succeeded or failed with a withheld handoff. They are empty otherwise, because a session that ended in another way is not resumed. An empty `template_id` beside a `session_id` is the body of the workflow file.

Older rows were filled from the newest agent run that had started by `parked_at`. Where there was none, and in `last_prompt_at` and the issue type and labels, they are empty.

## `handoff_absence_resets`

One row marks the point after which withheld handoffs of an issue count. The count is the number of its `run_history` rows with an `id` above `reset_run_id` whose error marks a [withheld handoff](tables-runs.md#status-and-error). At the limit the issue is parked.

`reset_run_id` is the highest run `id` of the issue at the reset, or `0` when it had no run. It is read inside the write, so the reset also clears earlier absences when the row of the last run could not be stored.

These reset the count:

- a run whose evidence shows that work was done
- the release of a park, whatever its reason. Otherwise the issue would be parked again at once

A run without a verdict does not write here. That covers a blocked run, a reaction run, one whose evidence cannot be determined, and every run under `tracker.handoff_evidence: off`. Deleting a row by hand brings back the full count.

## `handoff_holds`

One row keeps back the handoff of an issue until the checks of its pull request finish. The rules are in [handoff hold](../orchestration/handoff-hold.md).

The worker exit that starts or keeps a hold writes the row in the transaction that stores the run. On a rule with `next` it writes the row on its own, after the stage hop was not made, and it does the same when the run could not be stored. Later changes are single writes. The end of the hold deletes the row. A lost row costs one more agent run.

| Column | Meaning |
| --- | --- |
| `condition` | What the handoff waits for. The value is `ci` |
| `target` | What is held. The value is `handoff`, never the name of a tracker state |
| `held_state` | Tracker state in which the issue is held. Empty until a direct read has shown it |
| `pr_number`, `pr_owner`, `pr_repo`, `pr_branch` | The pull request |
| `pushed_sha` | Commit that a run pushed last. Empty when unknown |
| `previous_head` | Head from before that push. While `pushed_sha` is known, this head does not count as the result of the run |
| `started_at` | Exit of the run that started the hold |
| `clock_started_at` | Start of the time limit. A CI fix that pushes another commit restarts it |
| `fixes_used` | CI fixes used so far. Stored when a hold starts and when a fix starts, so a restart does not renew them |
| `end_reason` | Reason of a handoff that is being written. Empty when none is due |
| `announced` | `1` once the operator was told about the hold |

`end_reason` is stored before the tracker is asked to move the issue. If the answer is lost but the move took effect, Sortie still knows why the hold ended.

## `stage_hops`

One row holds the latest automatic move of an issue from one stage to the next, and how many such moves came in a row. The count since the last reset is what the limit of consecutive hops reads.

The row also keeps a slow candidate listing from sending the issue back to the stage it left. It gives the next run its `stage.previous` and its pass, and it shows the issue as being between stages.

Storing a hop replaces the row and deletes the [retry](#retry_entries) of the issue in one transaction. A second write for the same `source_dispatch_id` keeps `hop_count`, so a run counts once. The flags are set by single updates, which do nothing without a row.

| Column | Meaning |
| --- | --- |
| `hop_count` | Hops in a row, this one included |
| `source_rule`, `target_rule` | The rule whose run made the hop, and the one it led to |
| `target_label` | The stage label that the hop added |
| `previous_outcome` | `succeeded`, or `no_change` when the source run declared that no change was needed |
| `source_dispatch_id` | Dispatch ID of the run that made the hop |
| `target_observed` | `1` once a read has shown `target_label`. Until then the issue is not dispatched |
| `run_dispatched` | `1` once a run of the issue was dispatched after the hop, which ends the time between stages |
| `issue_labels` | The labels as the hop leaves them, the added label included and the removed stage labels left out |

The row is deleted when [the count is reset](../orchestration/stages.md#the-hop-ceiling). For an issue in no configured state that takes two reads in a row. The first is remembered only in memory, so a restart starts the count of reads again.

Older rows: title, link, and display form were filled from the newest run that had them. `dispatched_at` was filled from the earliest run of the pass, and `run_dispatched` from whether an agent run started after the hop. `chain_id` and the other facts of the issue stay empty until another hop replaces the row.

## `issue_outcomes`

One row says how the latest work on an issue ended, as Sortie saw it. When one is recorded is described under [issue outcome](../orchestration/issue-outcome.md). It is not a column of `run_history`, because an end can be seen while a run is still in flight, and because it belongs to the issue.

| Column | `handed_off` | `terminal` | `merged` |
| --- | --- | --- | --- |
| `state` | The handoff state | The terminal state that was read, or that the handoff wrote | Empty |
| `merge_reaction_kind` | Empty | Empty | `merge` or `merge-completion` |
| `pr_number` | `0` | `0` | The pull request |
| `pr_repository` | Empty | Empty | `owner/repo` |

`observed_at` is the time at which Sortie made or saw the end, in the form of `run_history.completed_at`.

One statement stores an outcome and decides [which record wins](../orchestration/issue-outcome.md#which-record-wins), so there is no gap between a read and a write.

The dispatch of the issue by a poll tick deletes the row. An issue that ended before the table existed has none.

### End of a handoff hold

These columns are filled when the handoff ended a hold, and empty otherwise. An outcome that replaces the row without them clears them. The reasons are listed under [end of a handoff hold](../orchestration/handoff-hold-end.md#reasons-a-hold-ends-with).

| Column | Meaning |
| --- | --- |
| `checks_reason` | Why the hold ended |
| `checks_commit` | The commit that the text names |
| `checks_named` | Names of the checks behind the reason, as a JSON array. `[]` when none |
| `checks_text` | The finished text. It is stored because the limit and the counts in it stand nowhere else |
| `checks_need_person` | `1` when a person has to look |
| `answered_commit` | The commit that a person answered by moving the issue. No CI fix starts for it |

## `live_passes`

One row says that a [pass](tables-runs.md#pass-and-chain-identifier) is alive without waiting in `retry_entries`. Only the [statistics](../observability/run-statistics.md#passes-held-now) read the table. They have no access to the orchestrator, and they read it together with `retry_entries` in one statement.

| `kind` | Written | Deleted |
| --- | --- | --- |
| `running` | When a run with a rule, a chain identifier, and no reaction kind is dispatched | At every worker exit, after the run, its hop result, and its retry are stored |
| `budget` | When a budget refuses a retry, and when a poll tick finds that a hold began or changed its rule, chain identifier, or previous rule | When a poll tick finds the hold gone |

The retry timer writes the row before it deletes the row in `retry_entries`, so no read misses the pass.

Each start deletes all rows and restores none. After a crash the `running` rows therefore stay until the next start.

## `usage_limit_holds`

One row stops new sessions of an agent kind until a provider usage limit resets. The rules are in [usage-limit hold](../orchestration/usage-limit-hold.md#the-hold).

| Column | Meaning |
| --- | --- |
| `model_only` | `1` when the hold covers only `model`, `0` when it covers every model of the kind |
| `model` | The configured model. Empty when `model_only` is `0`, and for the default model of the runtime |
| `resets_at_ms` | When the limit resets, in Unix milliseconds. At most 7 days after the exit that recorded it |
| `held_since_ms` | When the hold began. A later reset that extends an active hold keeps it |

A refusal that begins or extends the hold writes the row, and a run that [ends the hold early](../orchestration/usage-limit-hold.md#the-hold) deletes it. A row whose reset has passed has no effect and can stay until then.

## `budget_hold_notices`

One row says that the [budget hold](../orchestration/spend-ceilings.md#telling-people-about-a-hold) of an issue was announced, so that the `budget.held` event is not sent again after a restart.

| Column | Meaning |
| --- | --- |
| `reason` | `session_budget`, `token_budget`, or `money_budget` |
| `noticed_at` | When Sortie found the hold, as the notice states it. No code reads it |

The rules for writing and deleting the row stand there. An issue that is never a candidate again, for example because it was closed, keeps its row while a budget ceiling is set.

## `attention_acknowledgements`

One row says that a person has seen an [attention item](../observability/attention.md#acknowledging-an-item). `item_id` is the [`id` of the item](../observability/attention.md#item-identity). It points to no other table, because some items, such as budget holds, have no row.

| Column | Meaning |
| --- | --- |
| `acknowledged_at` | Time of the first acknowledgement, with nanoseconds |
| `actor` | Principal that acknowledged it. Empty in rows older than the column |
| `on_behalf_of` | Party the actor acts for. `NULL` when it acts for itself. Reserved for a hub |

The row and its [audit event](tables-identity.md#audit_events) are stored in one transaction, before the state in memory changes. If that fails, the request fails. When rows are deleted stands under [how long an acknowledgement lasts](../observability/attention.md#how-long-an-acknowledgement-lasts). A start skips a row without an `item_id` or with a time it cannot read.

## `posted_comments`

One row holds the ID of a comment that Sortie posted on an issue. It is how Sortie tells its own comments from those of people. Only the [`tracker_comment` destination](../observability/notifications.md#the-record-of-posted-comments) writes it, and every comment of Sortie goes through that destination.

The row is written after the post and before the delivery ends. Writing a pair again changes nothing. Nothing deletes a row, because the comment stays on the issue.

A comment has no row when the response to the post was lost, when the write failed, or when it was posted before the table existed.

## `given_comments`

One row says that an agent conversation was given one comment on its issue, in one version. The [comment feed](../orchestration/comment-feed.md#conversations) uses it to give each conversation only what it has not seen. With the feed switched off, nothing is added.

| Column | Meaning |
| --- | --- |
| `conversation_id` | The session ID that the worker accepted from the agent runtime |
| `source` | Where the comment came from. `tracker` for a comment on the issue |
| `comment_id` | ID of the comment in that source |
| `body_sha256` | Hash of the text, in lowercase hexadecimal. Line endings are normalized to a line feed and surrounding white space is removed before |
| `channel` | The way it was delivered |
| `given_at` | Time of the delivery, in UTC with nanoseconds |

The table holds neither the text nor the author of a comment. The text is read from the source when it is needed.

The orchestrator stores the comments that a worker reports as delivered in a turn, all in one transaction or none. Giving an edited comment again replaces its hash, channel, and time. Rows with one `conversation_id` are one conversation, whichever session served it. Rows of other conversations on the issue are what a new conversation receives as the earlier comments.

Nothing deletes a row, so a reopened issue still knows what earlier conversations were given. Without a session ID the worker holds its report until it has one. A session that never gets one cannot be resumed, so its report is dropped. The report of a run that no longer holds the issue is dropped too. In both cases a later conversation receives those comments as new. Comments given before the table existed have no row.
