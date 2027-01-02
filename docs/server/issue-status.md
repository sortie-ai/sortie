# Status of an issue in the JSON API

This page answers which status the JSON API gives an issue that several lists name at once, and from which row the facts beside that status come. It applies to `active` in `GET /api/v1/state`, to the issue detail `GET /api/v1/{identifier}`, and to the groups of `GET /api/v1/runs/issues`. One rule decides for all of them, so that a client merges, chooses, and orders nothing itself.

The meaning of each status and member is in [openapi.json](../openapi.json), in the schemas `ActiveIssueResponse`, `IssueDetailResponse`, and `IssueGroupResponse`. Rules for requests, errors, and paging are in [api-rules.md](api-rules.md).

## Status and its precedence

The state answer, the issue detail, and the issue groups give an issue one status. An issue can be in several lists at once, and the first row of this table that applies decides:

| `status` | List in the state answer | Member in the issue detail |
| --- | --- | --- |
| `running` | `running` | `running` |
| `retrying` | `retrying` | `retry` |
| `budget_exhausted` | `budget_exhausted` | `budget_exhausted` |
| `parked` | `parked` | `parked` |
| `handoff_held` | `handoff_holds` | `handoff_hold` |
| `pending_reactions` | `pending_reactions` | `pending_reactions` |
| `between_stages` | `between_stages` | `between_stages` |
| `history` | none | `history` |

`active` never holds the status `history`. The list `held` takes no part: an issue that only `held` names has no entry in `active`, and the issue detail answers it from run history, or with `404` when it has no run. For a held issue between stages, the row in `between_stages` carries `hold`.

### The deciding row

The deciding row is the issue's row in the list that `status` names. It gives the entry in `active` its values, except `pr_loop`, which has [a rule of its own](#which-pass-it-describes). It also gives `status_text` and `status_text_full` to that entry, to the issue detail, and to the issue group. From one snapshot, all of them therefore carry the same pair of sentences, apart from relative times.

Only `pending_reactions` can hold several rows of one issue. There the deciding row is the first of these that exists:

1. The first row with an escalation (`escalated_at` is set).
2. The `review` row that waits for an approval (`last_check.awaiting_approval` is true), if every other row of the issue reports nothing outstanding.
3. The first row in served order.

The second case exists because `bot-review` sorts before `review`. Without it, the sentence would never name the missing approval while a quiet watch of another kind is there. A row reports nothing outstanding as follows:

| `kind` | Nothing outstanding when |
| --- | --- |
| `ci` | `last_check.status` is `passing` |
| `bot-review` | `last_check` has `actionable_comments` of `0`, or `handled` is true |
| `merge-conflict` | `last_check.mergeable` is true |
| `merge`, `merge-completion`, `label-review`, `label-fix` | always, because they record no check |
| any other kind | never |

A client finds the deciding row by `issue_id` in the list that `status` names. In `pending_reactions` it also compares `kind` with `reaction_kind` of the `active` entry.

For `handoff_held`, a hold has no rule, stage, or agent of its own. Schema `ActiveIssueResponse` says where the entry takes them from.

### Tracker facts in the issue detail

`issue` in the issue detail is built from the same entry, with these differences:

- `parked`: `state` is the `parked_state` of the record.
- `handoff_held`: title and link come from the hold, and type, labels, and state from the `ci` row while there is one.
- `pending_reactions`: all members come from the first row in served order, also when another row decides the sentences.
- `history`: only the title and link of the newest run.

`last_error` is the `error` of the scheduled retry. After the timer fired and the retry was scheduled again, it is the reason for that. A retry that a spend ceiling or a usage limit holds keeps its earlier text.

### How the issue detail finds an issue

`GET /api/v1/{identifier}` looks in this order:

1. The live entries that carry this identifier.
2. The run history. The newest run recorded under the identifier gives the issue ID.
3. The live entries with that issue ID.

An issue that was moved in the tracker keeps its ID, so its old identifier leads to the live detail under the identifier it has today. `history` is selected by the issue ID, so runs recorded under an older identifier stay with the issue.

### Order of `active`

The entries stand by the place Sortie keeps for each issue, then by `issue_identifier`, then by `issue_id`, both in byte order. The place is a time that is not served, so a client that filters the list keeps the served order.

- An issue takes its place when it joins the lists: the earliest `dispatched_at` among its rows. An issue without a dated row comes before all dated ones. A row of `handoff_holds` has no date of its own and sets no place.
- The place stays while the issue moves between lists, when a new pass begins while it is listed, and when a `dispatched_at` that was `null` gets a value.
- An issue that leaves every list and returns takes a new place.
- Places are kept in memory. After a restart each issue takes its place from its restored rows.

### Order of the rows of one list

The lists `running` and `retrying` are served in no fixed order. A client that orders the rows of one list sorts by `dispatched_at`, with `null` before every time, then by `issue_identifier`, then by `issue_id`, because runs dispatched in one tick can share a time.

## Reaction history of a pass (`pr_loop`)

A pass is the runs of an issue that share a `chain_id`. `pr_loop` says what each configured pull request reaction did in one pass, so that a client can draw a reaction that is no longer pending. The values of `result` and `continuations` are described in schema `PrLoopStationResponse`.

### Which pass it describes

- **Entry of `active`, and the detail of a live issue**: the pass of the row in the list that `status` names. For `pending_reactions` it is the pass of the first escalated row, else of the first row. The approval case of the deciding row does not count here, so `pr_loop` can describe the pass of another row than the one in `reaction_kind`.
- **Issue with the status `handoff_held`**: the pass of its `ci` row. While there is none, it is the pass of its first escalated row in `pending_reactions`, else of the first row there, else of its stage hop, else `null` in `active` and the newest run's pass in the detail.
- **Detail with the status `history`**: the pass of the newest run.
- **Run of `GET /api/v1/runs`**: the run's own pass.
- **Runs in an issue group and in `history.runs`**: always `null`, and no reaction activity is read for them.

### What it holds

The object has one member for each key of `config.reactions` in the same request, and is `{}` when none is configured. The kinds `label-review` and `label-fix` are counted together under `label_commands`.

`acted` stands for these acts:

- a run was scheduled for the reaction (CI, review comments, bot review comments, merge conflict, and label commands);
- a triage command handled the matter in place of a run;
- `auto_merge` called the merge;
- `merge_completion` asked the tracker for the transition.

A merge or a transition counts once the call was made, also when it failed.

Every member is `unrecorded` when the pass has no `chain_id` or no dispatch time, or when it began before this database started to record reaction activity. A reaction whose watch first begins with the recovery at a start of Sortie also reads `unrecorded` until it acts, because that recovery records no watch. The `ci` watch of a held handoff is the exception: Sortie records it when it creates it.

When the read of reaction activity fails, `GET /api/v1/state` still answers `200`, with a `null` `pr_loop` on every entry and the log record `failed to read reaction activity`. The issue detail and `GET /api/v1/runs` answer `503` with `history_unavailable`.
