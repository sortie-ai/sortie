# Escalation of a reaction: when a person has to take over

A reaction escalates when it cannot finish by itself: its tries are used up, a script asked for a person, or the forge or the tracker refused a write. An escalation sends one event, can put a label on the tracker issue, and then stands. While it stands, the reaction starts nothing and keeps watching until a fact shows that the matter is settled.

Every kind except `label-review` and `label-fix` escalates. The words watch, subject, try, and fix, and the names of the kinds, are defined in [watch.md](watch.md).

## Settings: `escalation` and `escalation_label`

Both keys stand in the block of each reaction except `label_commands`. Their types, defaults, and reload are in the table of [common settings](watch.md#common-settings-of-a-reaction-block).

| `escalation` | Label on the issue | Comment on the issue |
| --- | --- | --- |
| `label` | `escalation_label` is added | Only when a `tracker_comment` entry lists the event |
| `none` | No | Only when a `tracker_comment` entry lists the event |
| `comment` (deprecated) | No | Yes, without an entry |

The end of a [handoff hold](../orchestration/handoff-hold.md) that needs a person is an exception to the last column. Without any `tracker_comment` entry it posts a comment under every value.

To get a comment and no label, set `escalation: none` and list the event in a `tracker_comment` entry. `comment` keeps working and draws a deprecation warning, see [deprecated comment settings](../observability/notifications.md#deprecated-comment-settings). A new comment is posted each time an escalation acts, while adding a label that is already there changes nothing. So `label` suits a reaction that escalates often.

Any other value is an error: `must be "label", "comment", or "none", got "<value>"`.

## Why a reaction escalates: triggers

| Trigger | Meaning | Kinds |
| --- | --- | --- |
| `budget_exhausted` | The [tries](watch.md#tries-and-their-limit) are used up | Every kind that escalates |
| `triage` | The [triage command](triage-command.md) answered `escalate` | `ci`, `review`, `bot-review`, `merge-conflict` |
| `refused` | The forge refused the merge, or the tracker refused the move, with an authentication or payload error. This escalates at once | `merge`, `merge-completion` |
| `missing_merge_commit` | The forge reports the pull request as merged but names no merge commit within 30 minutes | `merge-completion` |
| `pull_request_closed` | The pull request of an issue under a handoff hold was closed without a merge | `ci` |
| `handoff_hold` | A handoff hold ended for another reason that needs a person | `ci` |

Used-up tries alone do not make `review` or `bot-review` escalate. They also need a comment that no run was given, and for `bot-review` it must be a comment on the code. The last fix usually settles the comments it was given, so a set without a new comment is settled by the check.

A handoff hold that ends with `triage` has the trigger `triage`. One that ends because its fixes are used up has `budget_exhausted` if the count has reached `max_retries`, and `handoff_hold` otherwise.

## What an escalation does

The trigger `missing_merge_commit` does not follow this section in every point. Sortie stores whether its message arrived and repeats a failed one after a restart, and a failed label keeps the event back, see [When a person counts as told](merge-completion.md#when-a-person-counts-as-told).

**The event.** Each kind has its own event, sent under every value of `escalation`:

| Kind | Event |
| --- | --- |
| `ci` | `escalation.ci_failure` |
| `review` | `escalation.review_comments` |
| `bot-review` | `escalation.bot_review` |
| `merge-conflict` | `escalation.merge_conflicts` |
| `merge` | `escalation.auto_merge` |
| `merge-completion` | `escalation.merge_completion` |

Who receives it is in [notifications.md](../observability/notifications.md#who-receives-an-event), and what it says in [the built-in text](../observability/notifications.md#the-built-in-text). After a triage answer, the event and the log record say that the command asked for a person, and do not claim that tries were used up.

**Sending.** The label and the event are sent in the background, each with a limit of 30 seconds, so a slow tracker does not delay the reaction. A failure does not undo or repeat the escalation. It is logged as a warning, such as `CI escalation label failed` or `review escalation comment failed`.

**The counters.** `ci`, `review`, `bot-review`, and `merge-conflict` each have an escalation counter, whose label `action` tells [how the escalation reached a person](../observability/metrics.md#actions-of-an-escalation). `merge` counts an escalation as a result of its own metric, and `merge-completion` counts none.

### One action per subject

The label and the event belong to the subject, not to the moment. When an escalation ends and one for the same subject begins again, Sortie records a new time and trigger and sends nothing. Without this rule, a head whose checks turn red and green would call a person each time.

| Kind | Subject |
| --- | --- |
| `ci`, `merge-conflict` | The head commit |
| `review`, `bot-review` | The set of comments |
| `merge`, trigger `refused` | The head commit together with the review decision |
| `merge`, trigger `budget_exhausted` | None, so each new escalation acts again |
| `merge-completion` | The merge commit |

The end of a handoff hold acts once per hold, also for a head that was escalated before. `missing_merge_commit` belongs to the pull request and not to a commit.

If the stored record cannot be read, Sortie takes it as absent and acts. The record of a subject stays after the escalation ends. It is deleted when the issue is terminal, when a run moves the issue to its next [stage](../orchestration/stages.md), and when Sortie finds that the tracker no longer has an issue that is under a handoff hold or has an escalation with the trigger `pull_request_closed`.

### What an escalation does to the watch

The watch stays, with the time, trigger, and subject of the escalation. The next check comes at the usual time, and the wait is `poll_interval`.

| | `ci` | `review` | `bot-review`, `merge-conflict`, `merge` | `merge-completion` |
| --- | --- | --- | --- | --- |
| Queued retry of the issue | Canceled | Canceled | Kept | Kept |
| Claim of the issue | Released, unless a run is active | Released, unless a run is active | Kept | Kept |
| Stored fingerprint | Kept | Deleted | Deleted | Kept |

The end of a handoff hold begins an escalation without these steps. Apart from the retry and the claim, an escalation MUST NOT change anything of another kind.

## While an escalation stands

The watch starts no run, merges nothing, moves no issue, runs no triage command, writes no run history, and sends nothing again. Neither its [window](watch.md#watch-window-watch_window_ms) nor the scope check of `merge` drops it. The time of the escalation does not change, however many checks follow. The count of tries stays as it was.

Each check reads only what can end the escalation. For `review` and `bot-review` that includes the state of the pull request. A new comment that arrives while a `budget_exhausted` escalation stands joins it. A failed read is tried again with the backoff of the kind.

After a restart, `merge-completion` [tries the move once more](../orchestration/startup-and-recovery.md#standing-escalations).

## What ends an escalation

The list holds for every kind, and the table adds the facts of one kind. A trigger of a handoff hold has [more](#a-pull-request-closed-during-a-handoff-hold), and a start ends an escalation that [nothing can watch](#after-a-restart).

- **The issue is terminal, or a run moves it to its next [stage](../orchestration/stages.md).** The watch, the count, and the stored record go.
- **A person answers.** They move the issue out of `tracker.handoff_state`, or release its park so that Sortie runs it again. The watch and its count go, so the next run starts the reaction with all its tries. See [A person's answer](#a-persons-answer).
- **The pull request is merged, closed, or missing.** The watch ends. The count goes with it, except for `bot-review`, which keeps it. For `merge-completion` only a missing pull request counts, because it has already been merged. For the trigger `pull_request_closed` a closed one does not count.

| Kind | The escalation also ends when | The count then |
| --- | --- | --- |
| `ci` | A check passes. With `hold_handoff`, the required checks are enough. An escalation because the commit of a handoff hold never reached the pull request stays | Returns to zero |
| `ci` | The pull request gets a new head | Returns to zero if Sortie did not make the head |
| `ci` | A new handoff hold of the issue starts | Stays |
| `ci` | `budget_exhausted`: `max_retries` rises above the count | Stays |
| `review` | `budget_exhausted`: every comment was given to a run, or `max_continuation_turns` rises above the count | Returns to zero |
| `review` | `triage`: the set of comments changes | Returns to zero |
| `bot-review` | The same facts as `review`, but only comments on the code count for `budget_exhausted` | Stays |
| `merge-conflict` | A check finds no conflict | Returns to zero |
| `merge-conflict` | A conflict exists on another head | Returns to zero if Sortie did not make the head |
| `merge-conflict` | `budget_exhausted`: `max_retries` rises above the count | Stays |
| `merge` | `budget_exhausted`: `max_retries` rises above the count, or is `0` | Stays |
| `merge-completion` | `budget_exhausted`: `max_retries` is no longer below the count | Stays |
| `merge-completion` | `missing_merge_commit`: the forge reports the commit | Stays |
| `merge-completion` | The move after a restart succeeds, or the tracker answers that the issue does not exist | Returns to zero |

For `review` and `bot-review`, a comment that the active run carries counts as given here, so a `budget_exhausted` escalation can end before that run does. An empty set of comments ends every escalation of both. A raised limit takes effect after a restart, for `ci` after a reload.

When the escalation ends and the watch stays, the same check goes on as if there had been none, so it can start a fix at once. `bot-review` keeps its count, so after used-up tries its next new comment on the code escalates again without a fix, see [The count of tries after an escalation](bot-review.md#the-count-of-tries-after-an-escalation).

### A person's answer

The move counts only when it cannot be Sortie's own doing, because a run also moves the issue out of the handoff state:

- `tracker.handoff_state` MUST be set. Without it, no state marks an answer.
- The issue has no run, retry, or claim, is not parked, and is not under a handoff hold.
- A list read only raises the question, because a search can trail a write. A direct read of the issue MUST show a non-terminal state other than the handoff state. A failed read ends nothing and logs `tracker read for an escalated issue failed, keeping escalations`.
- An issue without a state ends the escalation only at the second reading in a row, because a person who edits labels can pass through no state for a moment.

The answer ends the standing escalations of every kind on the issue and logs `escalation ended: issue left the handoff state`. Watches without an escalation stay.

### A pull request closed during a handoff hold

The escalation with the trigger `pull_request_closed` outlives the close, because the close is its subject. Besides the facts of every kind, these end it:

- the pull request is merged or missing;
- it is reopened, and then a check passes or a new commit arrives. A failing check on the reopened pull request starts nothing;
- a new handoff hold of the issue starts;
- the tracker no longer has the issue. A tracker that answers "not found" because the token lost access counts as well. Sortie logs `released reaction state for deleted issue`.

A deleted issue does not end an escalation with another trigger. Its watch then ends with the pull request. For `merge-completion`, whose pull request is already merged, the escalation stands and each check logs the failed tracker read.

## After a restart

Sortie stores each escalation with its time, trigger, subject, count, and pull request, and a start restores it, see [Standing escalations](../orchestration/startup-and-recovery.md#standing-escalations). One whose kind is no longer configured, or whose issue has no successful run on record, ends then.

For `ci` and `merge-conflict`, the restored watch judges a later head as if Sortie had not restarted: [Who moved the head](ci-feedback.md#who-moved-the-head) counts the runs since the escalation began. So a person's push still resets the count. A run that was cut off without a record is the exception. Its push reads as a person's and costs at most one fresh set of tries.

If the record cannot be saved, Sortie logs `failed to save reaction escalation record, retrying on the next pass`. A restart before that loses the escalation.
