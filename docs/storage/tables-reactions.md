# Tables of reactions: fingerprints, escalations, activity, triage answers, and given review comments

A reaction watches the pull request of an issue and acts on what it finds there. These tables keep what a reaction has already done, so that after a restart a reaction knows what it has handled and which escalation waits for a person. Types, defaults, and constraints stand in the migrations under `internal/storage`.

| Table | One row | Key | Deleted |
| --- | --- | --- | --- |
| [`reaction_fingerprints`](#reaction_fingerprints) | What a reaction kind last acted on for an issue | `issue_id`, `kind` | By some kinds |
| [`reaction_escalations`](#reaction_escalations) | The latest escalation of a reaction kind on an issue | `issue_id`, `kind` | When the issue is released |
| [`reaction_activity`](#reaction_activity) | One act of a reaction in a pass | `id` | Never |
| [`reaction_triage_outcomes`](#reaction_triage_outcomes) | One answer of a triage command | `id` | Never |
| [`reaction_handoffs`](#reaction_handoffs) | A review comment that a run was given | `issue_id`, `kind`, `comment_id` | Never |
| [`outdated_comment_cutover`](#outdated_comment_cutover) | The time from which outdated review comments count | One row | Never |

The values of `kind` are `ci`, `review`, `bot-review`, `merge`, `merge-conflict`, `merge-completion`, `label-review`, and `label-fix`. An issue can have a row per kind, and the kinds do not affect each other's rows. The orchestrator writes these tables, apart from `outdated_comment_cutover`. `chain_id` identifies the [pass](tables-runs.md#pass-and-chain-identifier).

## `reaction_fingerprints`

One row says which observation a reaction kind last dealt with for an issue, and whether it has acted on it. It keeps a reaction from acting twice on the same thing, across restarts too.

`fingerprint` is opaque text. The store only compares it for equality, and each kind decides what it holds:

| `kind` | `fingerprint` |
| --- | --- |
| `ci` | The pull request head that was evaluated last |
| `review`, `bot-review` | A digest of the set of comments |
| `merge-conflict` | A digest of the pull request head |
| `merge` | A digest of the pull request head and the review decision |
| `merge-completion` | The merge commit |
| `label-review`, `label-fix` | The position in the label journal up to which commands were read |
| `merge-completion-missing-sha` | The pull request, see [below](#the-missing-merge-commit) |

`dispatched` is `1` when the kind has performed its action for this fingerprint. Storing a different fingerprint sets it back to `0`, which allows one further action. Storing the same one keeps it.

No operation clears `dispatched` alone. A reaction that has to act again on an unchanged subject deletes the row and writes it back. A crash between the two leaves no row, and the next pass then treats the subject as new.

### When `dispatched` is set

For the kinds that start a fix run (`ci`, `review`, `bot-review`, and `merge-conflict`), the mark is set when the run starts, not when it is scheduled. It is also set without a run:

- when a triage answer handles or escalates the subject
- for `ci`, when a person moves a held issue to the handoff state before its checks passed. The row then holds the commit of the hold
- for `review` and `bot-review`, when a pass finds that every comment of the set was already given to a run or reported
- for `merge-completion`, when the tracker no longer has the issue

For `label-review` and `label-fix` the mark is written when the run starts, and never read.

The mark stays after the run has ended. Whether a later pass acts on a marked subject is part of the [reaction watch](../reactions/watch.md#marks-when-the-same-subject-gets-another-fix).

### `updated_at`

`updated_at` is the time of the last write of the row, such as a changed fingerprint or a set mark. A `ci` pass that finds the head unchanged writes nothing, so the column does not say when the head was last evaluated. The kind for a [missing merge commit](#the-missing-merge-commit) uses the column differently.

### When a row is deleted

- `review`, `bot-review`, and `merge-conflict` delete their row when they escalate. `merge-conflict` also deletes it when the conflict is gone.
- `merge` deletes its row when it escalates and when the pull request is merged.
- `ci` keeps its row through passing checks and escalations, because a stored head that differs is how it [detects a changed head](../reactions/ci-feedback.md#the-head-is-read-on-every-pass).
- `merge-completion` keeps its row after the action, because the next poll would otherwise take the same merge for a new one.

The release of an issue deletes no row of this table.

### The missing merge commit

The kind `merge-completion-missing-sha` is internal. Its row records that the forge reported a pull request as merged without naming the merge commit. What its columns hold, when it is deleted, and why a cleanup by age MUST leave it out, stands under [the stored observation](../reactions/merge-completion.md#the-stored-observation).

## `reaction_escalations`

One row holds the latest escalation of a reaction kind on an issue. While the escalation stands, a start turns the row back into a watched reaction. After it has ended, the row remembers what was escalated.

| Column | Meaning |
| --- | --- |
| `subject` | What was escalated: the head, a fingerprint, the merge commit, or the pull request. Empty when there is none |
| `escalated_at` | Start of the escalation, in RFC 3339 with nanoseconds. `NULL` when none stands |
| `escalation_trigger` | `budget_exhausted`, `triage`, `refused`, `missing_merge_commit`, `handoff_hold`, or `pull_request_closed` |
| `attempts` | Counter of the kind's tries at the escalation |
| `pr_number`, `pr_owner`, `pr_repo`, `pr_branch` | The pull request. `pr_branch` is empty for a kind that keeps none |
| `hold_label` | Label that the end of a handoff hold put on the issue. Empty when none |

The row is written when an escalation begins. If that fails, Sortie logs `failed to save reaction escalation record, retrying on the next pass`.

Ending an escalation sets `escalated_at` to `NULL` and keeps the row, so that one subject gets one action: an escalation with the stored `subject` is recorded, but applies its label or comment only when the subject differs or is empty. The end of a handoff hold is [the exception](../reactions/escalation.md#one-action-per-subject).

`hold_label` is written on its own, and beginning or ending an escalation keeps it. So a `ci` row can exist for the label alone. It then has an empty trigger, no pull request, and `NULL` in `escalated_at`.

The release of an issue deletes all its rows. That happens when the issue is terminal, when it makes a [stage hop](tables-issues.md#stage_hops), and when Sortie finds that an issue with a held handoff, or with an escalated closed pull request, no longer exists in the tracker.

### Escalations after a restart

A start restores every row with a time in `escalated_at`. It takes the pull request from the row and the rest from the newest successful run of the issue. It ends the row when its kind is not configured or the issue has no such run. The nanoseconds matter: the [attention item](../observability/attention.md#what-a-restart-does) built from the row keeps its identifier and time.

## `reaction_activity`

One row records one act of a reaction in one pass of an issue. The [reaction history of a pass](../server/issue-status.md#reaction-history-of-a-pass-pr_loop) in the API is read from it. Rows are only added.

| `activity` | Written when |
| --- | --- |
| `watch` | The reaction begins to watch the pull request: at a worker exit, or through a handoff hold. At most one row per issue, pass, and kind, and a second write is ignored |
| `continuation` | A reaction schedules a run: a fix, or the run of a label command. A retry of a failed reaction run adds none |
| `action` | A triage answer handles the subject, `merge` makes a merge call, or `merge-completion` makes a tracker transition, whatever the answer of the service |
| `escalation` | An escalation begins, also when its subject was escalated before. One that goes on adds nothing |

`recorded_at` is the time of the pass that acted, in UTC with nanoseconds.

The row is written in the pass that acts. A failed write logs `failed to record reaction activity` and does not stop the act. A pass without a chain identifier or a dispatch time records nothing. Recovery at a start records nothing either, so a kind that is first watched after a restart has no `watch` row until something else begins its watch.

A pass counts as recorded only when it was dispatched at or after the time of the table's migration in `schema_migrations`. For an older pass the API says "not recorded", whatever rows exist.

An index on `issue_id` and `chain_id` serves the read of a pass.

## `reaction_triage_outcomes`

One row records one answer that the [triage command](../reactions/triage-command.md) of a reaction gave for one subject, when the reaction first applied it. Applying a kept answer again adds no row. Rows are only added, and the highest `id` of a subject is its newest answer.

| Column | Meaning |
| --- | --- |
| `fingerprint` | The subject, as in `reaction_fingerprints` |
| `disposition` | `handled`, `dispatch-agent`, or `escalate` |
| `fallback` | Why `dispatch-agent` was applied by default, such as `timeout` or `exit_status`. Empty when the command gave the answer |
| `elapsed_ms` | How long the command ran. `0` when it did not start |
| `chain_id` | The pass. Empty when the reaction has none |

A failed write logs `failed to record reaction triage outcome` and does not stop the reaction.

The bot review check reads the newest row for a set of comments to learn whether triage handled it. Nothing else decides from this table. A subject whose `dispatched` mark was never stored is triaged again. Answers from before the table existed have no row.

An index on `issue_id`, `kind`, and `fingerprint` serves that read.

## `reaction_handoffs`

One row says that a run of the issue was given one review comment, so the comment is not handed out as new again. `kind` is `review` or `bot-review`, and `comment_id` is the ID on the forge.

The worker exit writes the rows, in one transaction per kind, for the comments that the run [was given](../reactions/review-comments.md#the-handed-off-set). It writes only when the run exited normally. A reaction run that ended `blocked`, or whose handoff was withheld, adds none for its own kind, because its comments are still unanswered.

No operation deletes a row: not an escalation, the end of a watch, the release of the issue, or a restart. An outdated comment in the set [reaches no further run](../reactions/outdated-comments.md#which-outdated-comments-reach-a-run).

A failed write logs `failed to persist handed-off comments`. If the rows cannot be read, the review pass waits instead of starting a run without comments. Comments given before the table existed have no row, so each counts as new once.

## `outdated_comment_cutover`

The one row holds the time from which outdated review comments can reach a run. An outdated comment submitted before `at` reaches none, because an upgrade would otherwise open every old thread at once.

The migration that creates the table writes the row with its own time, in UTC at whole seconds. In a database that was created with the table, that is the creation of the database. Nothing changes the row.

A [copy to PostgreSQL](stores-and-migrations.md#moving-from-sqlite-to-postgresql) carries the row. Otherwise comments that wait at the time of the copy are lost.
