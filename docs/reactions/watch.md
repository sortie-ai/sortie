# Reaction watch: rules every pull request reaction shares

A reaction keeps looking at a pull request after the run that opened it has ended. It starts a fix run when a check fails or a comment arrives, merges the pull request, or moves the tracker issue after the merge. The blocks under `reactions` in `WORKFLOW.md` turn the reactions on.

This page says when a pull request is watched, when the same problem gets another fix, and when the watch stops. Why a watch does nothing, and when its next check comes, is in [waits.md](waits.md). Each rule names the kinds it does not hold for. The hand-over to a person is in [escalation.md](escalation.md), and the script that can answer before an agent runs is in [triage-command.md](triage-command.md).

## Reaction kinds and their configuration keys

The key in `WORKFLOW.md` and the kind in logs, the JSON API, and the store are different names. `label_commands` configures two kinds.

| Kind | Key under `reactions` | What it starts | Document |
| --- | --- | --- | --- |
| `ci` | `ci_failure` | A fix run | [ci-feedback.md](ci-feedback.md) |
| `review` | `review_comments` | A fix run | [review-comments.md](review-comments.md) |
| `bot-review` | `bot_review` | A fix run | [bot-review.md](bot-review.md) |
| `merge-conflict` | `merge_conflicts` | A rebase run | [merge-conflict.md](merge-conflict.md) |
| `merge` | `auto_merge` | A merge call | [auto-merge.md](auto-merge.md) |
| `label-review`, `label-fix` | `label_commands` | A run that a person asked for with a label | [label-commands.md](label-commands.md) |
| `merge-completion` | `merge_completion` | A move of the tracker issue | [merge-completion.md](merge-completion.md) |

These words have a fixed meaning:

- **Watch**: the pending entry of one kind for one issue. An issue has at most one watch of each kind.
- **Fix**: a run that `ci`, `review`, `bot-review`, or `merge-conflict` starts. These are the **fix kinds**. A label command is not a fix kind.
- **Subject**: what the watch acts on, for example the head commit or the set of comments. Its stored form is the **fingerprint**.
- **Mark**: the stored flag that the kind has acted on this fingerprint.
- **Try**: one unit of the kind's count against its limit.
- **Driven**: Sortie runs, retries, claims, or parks the issue, or holds its handoff.

## Common settings of a reaction block

`label_commands` has only `provider` of these settings. No setting has an environment variable of its own.

| Key | Type | Default | Values | Applies | Effect |
| --- | --- | --- | --- | --- | --- |
| `provider` | string | none | A forge: `github`, `gitea`, or `gitlab` | Restart | Turns the reaction on. Without it the reaction is off. |
| `max_retries` | integer, also as a quoted string | `2`; `1` for `merge_conflicts` | `0` or more | Restart; `ci_failure`: next tick | Limits the tries, see [Tries](#tries-and-their-limit). `review_comments` and `bot_review` ignore it. |
| `escalation` | string | `label` | `label`, `none`, `comment` (deprecated) | Restart; `ci_failure`: next tick | What happens on the issue when a person is needed, see [escalation.md](escalation.md). |
| `escalation_label` | string | `needs-human` | Any label | Restart; `ci_failure`: next tick | The label that `escalation: label` adds. |

The keys `poll_interval_ms`, `watch_window_ms`, and `triage` exist only in some blocks. Their defaults and ranges are in the document of the block.

**When a change applies.** Sortie reads a reaction block once, at the start, so a change needs a restart. This includes turning one on or off. `ci_failure` is the exception: a reload applies to all its settings except `provider`, `max_log_lines`, and `triage`. When a reload removes the `ci_failure` block or its `provider`, the CI check goes on until the restart, with the escalation `none` and `max_retries` `0`.

**One forge for all.** Every reaction that is on MUST name the same `provider`, `ci_failure` included, because they share one connection. `sortie validate` reports a difference as `reactions.scm_provider_conflict`, and an unknown name as `scm_adapter` or `ci_provider`. With either, Sortie does not start.

**Errors.** `sortie validate` and the start reject a negative `max_retries`, an unknown `escalation`, a value of the wrong type, and a block name that does not match `[a-z][a-z0-9_-]*`. These checks, and the check of a `triage` block, also apply to a block without `provider`. The settings of one kind are checked only when the block has a `provider`.

Some mistakes draw neither an error nor a warning. A misspelled block or setting does nothing, so the reaction stays off or keeps its default. And `label_commands` ignores `max_retries` and `escalation`.

The parking label of an issue comes from `reactions.review_comments.escalation_label`, also when that reaction is off, see [parks](../orchestration/parks.md).

## When a watch starts

A watch starts when a run of the issue ends and the workspace names the pull request. The agent or a hook writes that into [`.sortie/scm.json`](../agents/workspace-files.md). Every kind needs `pr_number`, `owner`, and `repo`. Every kind except `label-review` and `merge-completion` also needs `branch`. For a missing one, see [Which fields a reaction needs](../agents/workspace-files.md#which-fields-a-reaction-needs).

| The run | Starts a watch of |
| --- | --- |
| Ends normally, and either hands the issue off or leaves it claimed | Every configured kind. `merge-completion` is left out while a [handoff hold](../orchestration/handoff-hold.md) keeps the issue, and starts when the handoff is made |
| Is a fix or a `label-fix` run that ends normally and not as `blocked` | `ci`, `review`, `bot-review`, `merge-conflict`, and `merge`, because its push can give the pull request a new head |
| Is a fix, however it ends | Its own kind |
| Is a `label-review` run | None, because it pushes nothing |

No watch starts when the run finds the issue in a terminal state, moves it to its next [stage](../orchestration/stages.md), or finds that a person moved a held issue to an inactive state.

A claim that the exit keeps only to protect another queued retry does not count as "leaves it claimed".

**An existing watch stays as it is**, so that its debounce and its window are not lost. It also stays on its pull request when the later run opened another one. `ci` is the exception. A new `ci` watch replaces the old one, is due at once, and has a full window. It takes over a standing escalation and cancels a triage command that still runs.

**A fix whose workspace names no pull request** gets the watch of its own kind back for the pull request it was started for. This covers a run canceled before it had a workspace.

## While a fix is queued or running

The watch of a fix kind is away only while its own fix is queued or running. For that time the kind has no pending row and does not read the forge.

1. Scheduling the fix counts a try and sets the watch aside.
2. The fix waits in the [retry slot](../orchestration/retry-and-backoff.md) of the issue.
3. When the run starts, the fingerprint is marked and the watch that was set aside is deleted. A watch that another run added in the meantime is deleted too.
4. When the run ends, the watch starts again, see [When a watch starts](#when-a-watch-starts). If a retry of the same fix is queued at that moment, the watch is set aside with it.

Each poll tick returns a watch whose fix, or the retry of it, was dropped from the retry slot, once no run of the issue is active. The log record is `watch restored after queued fix was dropped`. The watch gets a full window, and its try back if the fix never started. The dropped retry of a fix that had started keeps the try spent.

Whether a fix can be queued during an active run depends on `tracker.handoff_state`, see [One retry per issue](../orchestration/retry-and-backoff.md#one-retry-per-issue).

Label commands keep their watch while their run is queued or running. `merge` and `merge-completion` start no run.

### What the end of a fix leaves

An ended fix does not show that the problem is gone. In each row, the [holds](waits.md#holds-parked-budget-and-issue_state) apply first. The ending itself never escalates.

| A started fix ends with | Mark | Try | What follows |
| --- | --- | --- | --- |
| A normal exit, and the subject is new | None on the new subject | Spent | The next try, if the new subject fails, conflicts, or brings a comment |
| A normal exit, and the comments are the same (`review`, `bot-review`) | Stands | Spent | Nothing, because a run was given every comment |
| A normal exit with the same head (`ci`, `merge-conflict`) | Ignored after one minute | Spent | The next try, or the escalation |
| An error without a retry, a cancellation, or a spend ceiling | Ignored after one minute | Spent | The next try, or the escalation |
| An error whose retry finds the slot taken by another kind | Ignored after one minute | Spent | The next try, or the escalation |
| An error with a retry, a stall, a usage limit, or a withheld handoff | Stands until the retry ends or is dropped | Spent once | The retry. If it is dropped, the rows above for its last ending |
| `blocked` | Lifted | Returned | The issue is parked. The same fix after the release |
| A token limit or too many absences in a row, which park the issue | Lifted | Spent | The next try after the release, which for a rebase with `max_retries: 1` is the escalation |

"Normal exit" includes the agent's answers `needs-human-review` and `no-change-needed`. Which comments count as given is in [review-comments.md](review-comments.md). Used-up tries do not escalate a `bot-review` set without a comment on the code, see [bot-review.md](bot-review.md).

### What a dropped queued fix leaves

| The queued fix is dropped because | The watch | Then |
| --- | --- | --- |
| The issue has no state twice in a row, or its state or an open blocker paused the retry too long | Waits as `issue_state` | It acts when the issue is back in the handoff state. An active issue gets an ordinary run, whose end starts the watches |
| A session, token, or cost ceiling of the issue is reached | Waits as `budget` | It acts when the ceiling rises, except for [a CI fix at `agent.max_sessions`](waits.md#a-ci-fix-and-agentmax_sessions) |
| The issue is parked | Waits as `parked` | It acts after the release |
| A fresh run takes its place, or another run stops through `.sortie/status` and its handoff is neither made nor withheld | Returns after the active run | It decides again from what the forge shows |
| The tracker has no such issue, or returns it without an ID, identifier, or title | Is deleted | Nothing |

## Marks: when the same subject gets another fix

Without a mark, one failing head would start a fix on every check. With a mark that never ends, a fix that did not help would be the last one. So the mark decides only until a fix of the kind has ended.

- **No fix of this kind has ended in this process.** A marked subject is skipped.
- **A fix has ended.** Only the subject that it was given is skipped, while a run of the issue is active and for one minute after the latest run of the issue ended. The minute gives the forge time to show a push. After it, the subject is acted on again. A different subject does not wait.
- **The fingerprint could not be read when the fix ended.** Any subject is skipped for that time. For `ci`, a head that differs from the stored one is still a new head and does not wait.

A triage answer of `handled` restores the first rule, so the mark that it sets stays. The comment kinds also skip a set in which every comment was given to a run.

`merge` and `merge-completion` start no fix, and no later run lifts their mark. `merge` skips a marked subject, and `merge-completion` ends the watch, because the issue was moved for this merge. Label commands have no mark and compare the position in the forge's label journal, see [label-commands.md](label-commands.md).

### The head of an issue that a person handed off

When a person moves a held issue to the handoff state before its checks passed, Sortie marks the commit of the hold as the `ci` head. No CI fix starts until the watch reads another head, because a fix would move the issue out of the state the person chose. A queued CI fix is not started either. A queued `review`, `bot-review`, or `merge-conflict` fix that the move canceled can start again.

The `ci` watch then reads the forge no earlier than one minute after the last run of the issue ended, a time kept in memory. If the commit of the run is unknown, never reached the forge, or appears there later than that minute, a failing head can pass for another one and start at most one more CI fix within `max_retries`. That fix moves the issue out of the handoff state.

How a failing head is treated while the hold lasts is in [Check of a held head](../orchestration/handoff-hold-checks.md#check-of-a-held-head).

## Tries and their limit

Each kind counts in its own unit, so the same `max_retries` allows a different number of acts.

| Kind | One try is | Limit | With limit N | With limit 0 |
| --- | --- | --- | --- | --- |
| `ci` | A scheduled CI fix | `max_retries` | N fixes, then the next failing check escalates | The first failing check escalates |
| `merge-conflict` | A scheduled rebase | `max_retries` | N rebases, then the next conflicting head escalates | The first conflict escalates |
| `review` | A scheduled fix | `max_continuation_turns` | N fixes, then the next new comment escalates | Rejected |
| `bot-review` | A scheduled fix | `max_continuation_turns` | N fixes, then the next new comment on the code escalates | Rejected |
| `merge` | A merge call | `max_retries` | N calls, then the next check escalates | No limit |
| `merge-completion` | A failed move of the issue | `max_retries` | N + 1 moves, the last of which escalates | One move |
| `label-review`, `label-fix` | Nothing is counted | None | | |

**A try comes back** when a queued fix never starts and when a fix stops as `blocked`. Nothing else returns one.

**The count returns to zero** in these cases:

- `ci`: a check passes, the pull request gets a head that Sortie did not make, or it is merged, closed, or missing. During a handoff hold a new head does not reset the count, see [Who moved the head](ci-feedback.md#who-moved-the-head). A person who [takes a held issue back](../orchestration/handoff-hold.md#a-persons-move), or releases its park, resets it too.
- `merge-conflict`: a check finds no conflict, or a conflicting head appears that Sortie did not make.
- `review`: an escalation ends. With tries left, also when the pull request ends while it waits for an approval.
- `merge`: the check finds that someone else merged the pull request.
- `merge-completion`: the move succeeds, or the tracker answers that the issue does not exist.
- Every kind with a window: the window runs out, or a hold outlasts the retention. The comment kinds [keep a used-up count](#watch-window-watch_window_ms).
- Every kind: a person answers its [escalation](escalation.md#what-ends-an-escalation), the issue is terminal, the run moves the issue to its next stage, or Sortie restarts.

Some watches end and leave the count. `merge` keeps it after its own merge and after a failed [scope check](auto-merge.md#token-scope-check-at-startup). `merge-completion` keeps it when its watch ends without an escalation in a way that the list does not name. A later watch of the same issue goes on from that count.

A check that turns red, green, and red again can therefore start new fixes each time. Only `agent.max_sessions`, `agent.max_tokens`, and `agent.max_cost_usd` bound the total over such rounds.

The count of a standing escalation survives a restart, and a handoff hold stores a copy of the `ci` count. The `ci` count exceeds its limit only after someone lowered `max_retries`.

## Watch window: `watch_window_ms`

The window bounds how long a watch without result stays. `ci`, `review`, `bot-review`, `merge-conflict`, and `merge` have one. `0` removes the bound. The label commands and `merge-completion` have none and watch until the issue is terminal or their own rules end them.

| Kind | The window is measured from |
| --- | --- |
| `ci` | The latest new head that a check recorded, or the start of the watch before the first one. A later restart counts instead |
| `review`, `bot-review`, `merge-conflict`, `merge` | The start of the watch, or its latest restart |

A window restarts in these cases:

- with each check that a hold puts back (fix kinds);
- with each check that waits as `retry_slot` (`review`, `bot-review`, `merge-conflict`, `merge`);
- when a queued fix is dropped and its watch returns (fix kinds);
- while a handoff hold keeps the issue, so that it is measured from the handoff afterwards (every kind with a window).

**A watch outlives its window** while an escalation stands, and, for `review`, while the latest check found that the pull request waits for a required approval.

**When the window ends**, the next tick drops the watch, its count, and a running triage command, and logs a warning that ends in `watch window elapsed, dropping`. `review` and `bot-review` keep a count that has reached its limit, so that a later watch of the issue gets no new tries for comments that runs were already given.

## Other ends of a watch

**Terminal issue.** Each tick reads the tracker state of every issue with a run or a watch. When the state is terminal, Sortie drops the watches, counts, queued retry, handoff hold, claim, and stored escalations of the issue, and logs `released reaction state for terminal issue`. The stored fingerprints and the record of comments given to runs stay. A failed read drops nothing.

**Next stage.** A run that moves the issue to its next [stage](../orchestration/stages.md) ends everything that a terminal state ends.

**A person's move.** Moving an issue out of `tracker.handoff_state` ends the watches with a standing escalation, see [A person's answer](escalation.md#a-persons-answer). Moving an issue under a handoff hold to an inactive state ends the `ci` watch and the watch of the fix that the move canceled.

**The pull request.** A merged, closed, or missing pull request ends some watches and not others. The document of each kind says which. For a standing escalation, see [What ends an escalation](escalation.md#what-ends-an-escalation).

**The reaction itself.** `merge` ends after the merge or a failed scope check, and `merge-completion` after the move. A [hold](waits.md#holds-parked-budget-and-issue_state) that outlasts `workspace.retention_days` ends the watch of a fix kind.

## Kinds do not touch each other

Each kind MUST change only its own watch, count, and fingerprint. A failed merge, for example, says nothing about a CI fix on the same issue. Only an event of the whole issue, such as a terminal state or a move to the next stage, clears every kind at once. The one exception is the escalation of `ci` and `review`, which [cancels a queued retry](escalation.md#what-an-escalation-does-to-the-watch).

A new reaction kind MUST define which values of `.sortie/scm.json` it needs and how a restart rebuilds its watch. Otherwise a restart loses the watch.

## What a restart rebuilds

Watches, counts, and the record of ended fixes are kept in memory. A start rebuilds the watches of issues that wait in the handoff state or under a handoff hold, for every kind that is configured and whose values `.sortie/scm.json` holds. Which issues are taken, and what happens when that fails, is in [Recovery of pending reactions](../orchestration/startup-and-recovery.md#recovery-of-pending-reactions).

**Counts start at zero**, with the exceptions in [Tries](#tries-and-their-limit). A Sortie that restarts again and again can therefore start one fix for the same subject after each restart that it survives by more than a minute.

**A marked subject of a fix kind** is taken for the subject of a fix that ended at this moment, because no run outlives its process. It is skipped for one minute and then acted on again. It stays skipped in these cases:

- every comment of it was given to a run;
- triage answered it `handled`;
- it is the `ci` head that a person handed off before its checks passed, or the record of that handoff cannot be read.

**A restart during a park** keeps the park but can lose the watch, because the issue is usually not in the handoff state then. The run after the release starts the watches again.

Standing escalations are [restored separately](../orchestration/startup-and-recovery.md#standing-escalations).
