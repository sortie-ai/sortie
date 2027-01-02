# Human review comments: the `review_comments` reaction

The `reactions.review_comments` block makes Sortie watch a pull request that its agent opened and start a fix run when a person asks for changes. The run gets the review comments in its prompt. Without the block, a changes request waits until a person starts the agent again.

Sortie only reads: it creates no pull request here, and it never approves a review, answers a comment, or resolves a thread. In `pending_reactions`, logs, and the database the kind is called `review`.

What holds for every reaction (when a watch starts and ends, marks, and tries) is in [watch.md](watch.md), and waits and polling are in [waits.md](waits.md). Comments of review bots belong to [`bot_review`](bot-review.md), and comments whose code changed since they were written have [a rule of their own](outdated-comments.md).

```yaml
reactions:
  review_comments:
    provider: github
    escalation: label
    escalation_label: needs-human
    poll_interval_ms: 120000
    debounce_ms: 60000
    max_continuation_turns: 3
```

## Settings of `review_comments`

The block is active when `provider` is set and not empty. The settings that several reactions share (`provider`, `escalation`, `escalation_label`, `triage`) are in [watch.md](watch.md), [escalation.md](escalation.md), and [triage-command.md](triage-command.md). No key has an environment override, and a change to any key of the block applies after a restart.

| Key | Type | Default | Range | Effect |
| --- | --- | --- | --- | --- |
| `poll_interval_ms` | integer | `120000` | `30000` or more | Time between two checks of the pull request. |
| `debounce_ms` | integer | `60000` | `0` or more | Quiet time after the newest comment before a fix run starts. |
| `max_continuation_turns` | integer | `3` | `1` or more | Fix runs for one issue before Sortie escalates. |
| `watch_window_ms` | integer | `1800000` | `0` to `9223372036854` | How long the watch lasts; `0` removes the limit. |

`max_retries` has no effect on this reaction, although a negative value is still refused. The budget is `max_continuation_turns`.

Write the numbers without quotes: this reaction refuses a quoted one such as `"60000"`.

Where people review and merge, a `watch_window_ms` of about a day fits better than the default, because a late review otherwise finds no watch. It costs further checks at the same interval. With `0`, the checks can go on after a person merged the pull request, until the tracker issue reaches a terminal state.

`sortie validate` and the start of Sortie refuse a value outside its range. `sortie validate` prints, for example, `error: reactions.review_comments: poll_interval_ms must be >= 30000, got 1000` and exits with `1`.

## Which pull request is watched

The pull request comes from `.sortie/scm.json`, which the agent or a hook writes in the workspace. The file MUST hold a positive `pr_number` and non-empty `owner`, `repo`, and `branch`. When one is missing, no watch starts. The one exception is the exit of a review fix run, which can fall back to the pull request the fix was started for (see [watch.md](watch.md)).

The repository is never taken from the tracker settings, so issues can live in another project than the code.

A hook that pushes commits or opens the pull request SHOULD also write `pushed_at` to that file. Without it, a long-lived pull request can count as too old for [recovery after a restart](../agents/workspace-files.md#what-sha-and-pushed_at-do) although it was pushed to lately.

## Which comments are actionable

A comment is **actionable** when it passes these filters:

1. The forge adapter selects it: it belongs to a review that requests changes. Approvals and reviews that only comment are left out.
2. Its author is not a bot account by the forge's own marking. The adapter applies this filter, where the forge has such a marking.
3. Its author is not listed in `reactions.bot_review.bot_usernames`, compared without regard to case. This filter works only while `bot_review` has a `provider`; otherwise Sortie reads no list.
4. If it is outdated, [the rule for outdated comments](outdated-comments.md#which-outdated-comments-reach-a-run) lets it through.

The text of a review counts as a comment without a file, next to the comments on lines. On GitHub and Gitea, a person's plain reply is therefore selected only inside a review that requests changes.

GitLab ties no comment to a verdict. There the set is every comment that a reviewer in the state "requested changes" wrote on the merge request, and not the comments of one review round.

## One check of the pull request

Sortie checks each watched pull request when its next check is due:

1. End the watch if its [window](watch.md#watch-window-watch_window_ms) has passed. A watch goes on past it while it [waits for an approval](#waiting-for-a-required-approval), while an escalation stands, or while a handoff hold keeps the issue.
2. If a triage command for this pull request is still running, wait for the next poll tick and ask the forge nothing.
3. Read the pull request if its link is not known yet.
4. Fetch the comments and keep the actionable ones.
5. If none is left, read the review decision, record the check, and wait one poll interval.
6. Wait one poll interval if the set of comment IDs is unchanged and [its mark](watch.md#marks-when-the-same-subject-gets-another-fix) says that it was dealt with.
7. Wait one poll interval if the set holds no [new comment](#new-comments-and-comments-already-given).
8. Wait until the [debounce](#debounce) time has passed.
9. Wait while the issue is parked or over a budget, while its retry slot is taken, or while a run of the issue is active and `tracker.handoff_state` is set. See [waits.md](waits.md).
10. If the [budget](#the-budget-max_continuation_turns) is spent, escalate.
11. Run the [triage command](triage-command.md), if one is configured. Only its answer `dispatch-agent` leads on.
12. Queue a fix run with every actionable comment and count one try.

The order matters. A set without a new comment ends at step 7, so it can neither start a run, nor spend a try, nor escalate, even when the budget is spent. The triage command runs before the try is counted, so an answer that starts no run costs nothing.

The fix run starts after a fixed short delay, not after the exponential backoff of a failed run. Each of its turns gets the comments under the variable `review_comments`, described in [reaction-prompts.md](../configuration/reaction-prompts.md).

Exceptions:

- While an escalation stands, the check makes only the reads and decides whether the escalation ends. It starts nothing. See [escalation.md](escalation.md).
- A merged or closed pull request ends the watch only during the wait for an approval or while an escalation stands. Otherwise the checks go on until the window ends or the issue reaches a terminal state.
- A failed read of the link in step 3 is logged at debug level and changes nothing else.
- When the stored mark cannot be read in step 6, Sortie logs a warning and goes on. Step 7 still stops a set without a new comment.

### When a read fails

| What failed | Log message (warning) | What follows |
| --- | --- | --- |
| Fetching the comments, or the facts about outdated ones | `review fetch failed, retrying with backoff` | The check is repeated with the reaction backoff, never sooner than `poll_interval_ms`. |
| The stored state about outdated comments | `failed to read stored comment state, deferring` | The check is repeated after one poll interval. |
| The stored list of given comments | `failed to load handed-off comments, deferring` | The same. |
| The review decision | `review decision fetch failed` | The last known answer about the approval stays. |

When the comments, their facts, or one of the stored records in this table cannot be read, Sortie starts no run, escalates nothing, and marks nothing. A failed fetch also counts in `sortie_review_checks_total{result="error"}`. A queued fix run counts there with `result="dispatched"`.

## Debounce

Sortie waits until the newest actionable comment is `debounce_ms` old, so that a reviewer can finish before the agent starts. The next check is due at that moment. An operator can [ask for a check](waits.md#a-check-on-request) earlier, but the check applies the debounce again, so the run does not start sooner.

Only actionable comments move this time. A comment of an excluded author does not delay the run.

The age counts from the time the forge gives for the comment. On GitHub and GitLab, this is when the reviewer published it. On Gitea, a comment on a line carries the time at which its draft was saved. A review that was started long before it was sent can therefore have no quiet time left.

When the forge gives no usable time, the comment cannot prolong the wait, and the run can start up to one debounce interval too early.

## New comments and comments already given

A fix run starts only when the set holds a **new** comment: one that no earlier run of the issue was given and that the issue's active run does not carry. The run then gets every actionable comment, including those an earlier run was given.

| What changed on the pull request | What happens |
| --- | --- |
| A comment arrives in a review that requests changes | A fix run with all actionable comments. |
| A comment disappears, for example because its review was dismissed | Nothing. |
| An earlier set comes back after a larger one | Nothing. |
| Nothing, and the agent left a comment unaddressed | Nothing. The comment goes along with the next new one, unless it is outdated. |

### The handed-off set

The **handed-off set** holds the IDs of the comments that runs of the issue were given. Sortie keeps it for each issue and reaction kind in the [database](../storage/tables-reactions.md), so a restart starts no run that only repeats old comments. Its entries are never deleted: not by the end of the watch, not by an escalation, and not when the issue reaches a terminal state.

Comments enter the set only when a run ends normally:

- **A review fix run** gives all the comments it was started with. If the prompt template does not show them, the run gets a built-in prompt that does.
- **A new run of the issue** gives the comments that its first prompt shows, as [Comments in a new run of the issue](#comments-in-a-new-run-of-the-issue) describes.

These give nothing:

- a run that failed or was cancelled, and a fix that was dropped before it started
- a review fix run that stopped with `blocked`, or whose handoff was withheld, so that its next try gets the comments again
- an escalation, and an answer of the triage command

When the only comments outside the set are ones that an active run carries, a check waits one poll interval but does not mark the comments as dealt with. If that run is cut off, the comments are therefore judged again after it ends.

### What the API shows

In `last_check` of the pending reaction, `actionable_comments` counts the actionable comments and `new_comments` the new ones. When `wait` is `poll_interval`, `new_comments` is `0`, because the check found nothing to do. The check that starts an escalation is the exception: it keeps its count until the next check.

## Comments in a new run of the issue

An ordinary run can also be given review comments, for example after an issue was reopened. When Sortie dispatches an issue from the poll, it fetches the comments first and adds the actionable ones under `review_comments`, if all of this holds:

- `review_comments` is active and has no `triage` block, because triage decides whether an agent gets the comments.
- The workspace already holds a `.sortie/scm.json` that names the pull request.
- At least one actionable comment is [new](#new-comments-and-comments-already-given).

The first prompt shows the comments only when the template adds them to its normal text, as [Review comments in a new run](../configuration/reaction-prompts.md#review-comments-in-a-new-run) describes. Otherwise, or when the template fails with the comments, the run gets its normal prompt and is given nothing.

When the fetch or the read of the stored records fails, Sortie logs the warning `fresh run not given review comments` and starts the run without them. The reaction handles them after the run.

## The budget: `max_continuation_turns`

Each queued fix run uses one try. [Tries and their limit](watch.md#tries-and-their-limit) says when a try is given back.

A spent budget does not escalate by itself, because the last run usually resolves what it was given. Sortie escalates when the next new comment arrives; the text of a review counts as one. What an escalation does and what ends it is in [escalation.md](escalation.md).

The count starts again at zero:

- when the escalation ends
- when Sortie drops the watch while tries were left, because its window passed, a hold lasted too long, or the pull request ended during the wait for an approval
- when the issue reaches a terminal state, or a run moves it to its next stage
- after a restart, unless an escalation stands, which is stored together with its count

When Sortie drops the watch with the budget spent and no escalation standing, the count stays. Otherwise the watch that the next run starts would get new tries for the same issue.

## Waiting for a required approval

A pull request with no comment to answer can still need an approval, and a person may take longer than the watch window. So when a check finds no actionable comment, Sortie reads the review decision of the forge. If the answer is that a required approval is missing (`REVIEW_REQUIRED`), the watch is held past `watch_window_ms`. The API then shows `last_check.awaiting_approval` as true and `watch_ends_at` as `null`.

No other answer holds the watch. A pull request without an approval rule, or with a requested reviewer but no rule, is watched until the window ends.

As long as the latest check found this wait, also inside the window, every due check reads the pull request before the comments, even when its link is already known. The watch then ends when:

- the pull request is merged, closed, or gone; this is read separately, because a merge that bypasses the rule leaves the decision unchanged
- the window has passed and the decision is a different one, such as an approval
- the window has passed and a check finds actionable comments; that check starts no run, no triage command, and no escalation
- the issue reaches a terminal state

Inside the window, actionable comments are handled as usual.

Before the first check that would report the wait, Sortie makes sure that the pull request is still open. If it is merged, closed, or gone, the watch ends without recording a check. If that read fails, the wait is not reported yet. A failed read of the decision keeps the last known answer, and other failed reads of the pull request during the wait are logged at debug level.

Each held pull request costs requests for as long as the approval takes. On GitHub at the default interval, this is 30 GraphQL points and at least 60 REST reads an hour, and Sortie also keeps reading the state of the issue. A longer `poll_interval_ms` lowers the cost. Only this reaction reads the decision for this purpose, so without `review_comments` nothing shows that a pull request waits for an approval.
