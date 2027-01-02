# Outdated review comments

A review comment is **outdated** when a push changed the code its thread is attached to. This page says which outdated comments still reach an agent run. The rule is the same for [`review_comments`](review-comments.md) and [`bot_review`](bot-review.md), and for the comments that a new run of an issue is given.

Most outdated comments are settled: the agent pushed a fix, and the comment is about code that is gone. But GitHub and GitLab mark the whole thread, replies included. A reviewer who answers "this is still wrong" after the push writes a comment that is outdated from its first second. The mark alone therefore cannot decide, and Sortie also looks at who was working when the code changed.

## Which outdated comments reach a run

Each reaction first selects comments by author and review as usual. Then an outdated comment reaches no run when one of these holds, and Sortie asks the forge nothing more about it:

- It was published before the [cutover](#the-cutover-after-an-upgrade), or the cutover is unknown.
- A run was already given it, which means its ID is in the [handed-off set](review-comments.md#the-handed-off-set) of the issue and kind. The comments that an active run carries, and those a bot review escalation reported, do not count as given here.
- The forge adapter cannot tell the facts below.

For the others, Sortie asks the forge whether the comment is a reply or the first comment of its thread, and when the code of the thread changed. The **change time** is when the forge recorded that change, normally a push.

A run is **live at the change** when it started at or before the change time and had not ended more than one minute before it.

| Comment was published | Run live at the change | Reply | First comment |
| --- | --- | --- | --- |
| change time unknown | any | reaches a run | dropped |
| at or after the change | any | reaches a run | dropped |
| before the change | yes | reaches a run | reaches a run |
| up to one minute before the change | no | reaches a run | dropped |
| more than one minute before the change | no | dropped | dropped |

A reply is dropped only on evidence, because it may be about the new code. A first comment is about the code that changed. It reaches a run only if a run was live at the change, because that run may have pushed without seeing it.

A comment that the forge no longer returns is dropped. So is an outdated comment without a usable publication time, because it counts as older than the cutover.

### The one-minute allowance

A forge can record a push late, as GitLab does under load. A reply written in that gap looks older than the change, and the run that pushed can already be over. The allowance covers this case, and it is the same for every forge, to keep one rule.

It has a price. A reply written at most a minute before the change reaches a run although none was live. A push by another person within a minute after a run ended brings older comments to a run. And a push recorded more than a minute late, with no run live, can still lose a reply written after it.

### Which runs count as live

Sortie looks at the active run of the issue and at the start and end times in run history. A `ci_failed` row in run history stands for no agent run and does not count.

A run that started after the change does not count, or every later run would bring settled comments back. The active run does count. Without it, a check during a run of another kind would drop the comment for a while and could end its escalation.

A run that left no row in run history counts as no run, for example after a crash, a kill, or a failed write. A first comment that only such a run could have missed is dropped, and so is a reply published more than a minute before the change.

### The cutover after an upgrade

The cutover is the time at which this database was created or upgraded to the version that gives outdated comments to runs. It is stored in the table `outdated_comment_cutover`.

Restart recovery watches recent pull requests again. Without the cutover, the upgrade would start a run for each of them that holds an old outdated comment. The start time of the process cannot serve instead, because a comment that waited through a restart would be lost.

## When a read fails

- **The facts cannot be read from the forge.** The check counts as a failed fetch of comments and is repeated with backoff.
- **The handed-off set, the cutover, or run history cannot be read.** Sortie logs the warning `failed to read stored comment state, deferring` and waits one poll interval. It starts no run, escalates nothing, and marks nothing.
- **Either happens before a new run of the issue.** Sortie logs the warning `fresh run not given review comments`, and the run starts without the comments of that kind.

A check that drops comments on their facts logs one debug record, `outdated comments reach no run`, with their number in `dropped_count`.

## What this costs, and its limits

- A comment that is dropped because of its facts is not recorded as given, so every check asks the forge about it again while the watch lasts.
- A delivered comment usually costs one more run, which may find the request already met.
- A push by another person during a run settles no older comment, because the run was live.
- Only a normal end records comments as given. A run that pushed and then failed or was cancelled gets them again, first comments included.
- A comment that no run was given can keep an [escalation](escalation.md) standing. A person's push ends it only if the rule then drops the comment. It does not end on a thread that was already outdated, where the forge reports no second change. A comment on unchanged code keeps an escalation standing in the same way.

### An agent that wakes itself

An agent can start its own next run by writing in a thread that its push makes outdated. What it writes before the push reaches a run because its own run was live, and a reply after the push because it follows the change.

This needs an account that a reaction listens to:

- for `bot_review`, a bot account or one in `bot_usernames`
- for `review_comments`, an account whose comments are selected, as on GitLab when the agent posts with the account of a reviewer who requests changes

With any other account, the agent's replies start no run. So the way out is a separate account for the agent that is neither a bot, nor listed in `bot_usernames`, nor a reviewer who requests changes. Sortie does not filter its own credential, because operators run Sortie under their own account.

The loop ends when `max_continuation_turns` is spent, in one escalation. The count is held in memory, so a restart in the middle of the loop allows the whole budget again. An escalation that stands is stored and survives the restart.

### A review bot that comments between two pushes

A bot that comments between two pushes of one run, on lines that the second push changes, causes one more run, because the run was live at the change. If this happens in every further run, the loop also ends in one escalation when `max_continuation_turns` is spent. A separate account for the agent does not prevent it.

A bot's answer in an outdated thread, such as a confirmation that the finding is fixed, is a new reply and starts a run under the same limit.

A bot's new thread on code that has already been replaced is a first comment published after the change, so it starts no run. If the bot posts it between a push and the late record of that push, it looks older than the change, and with a run live at the change it reaches a run once.

## What each forge reports

The forge adapter reports facts and decides nothing. What the mark `outdated` does and does not say is in [forge-contract.md](../trackers/forge-contract.md#review-comments-and-who-is-a-bot).

| Forge | A comment is outdated when | Source of the change time |
| --- | --- | --- |
| GitHub | A comment on a line has no current line any more. | The activity log of the head branch. |
| GitLab | Its position names another head commit than the current one. | The versions of the merge request diff. |
| Gitea | Never; the API gives no sign of it. | None. |

A comment without a position in the diff, such as the text of a review, is never outdated. On GitHub, neither is a comment on a whole file.

An adapter that sets `outdated` MUST also offer the read of the facts, and a wrapper around an adapter MUST pass that read on. Otherwise Sortie drops every outdated comment without an error. The operation itself is in [Optional operations](../trackers/forge-contract.md#optional-operations).

A later push does not move the change time of a thread. If the branch returns to the commit a thread belongs to and leaves it again, the latest departure counts.

### GitHub: reading the change time

- A comment is a reply when the route for review comments sets `in_reply_to_id`.
- A thread belongs to the commit in `commit_id`. The change time is the `timestamp` of the newest entry whose `before` is that commit, in `GET /repos/{head repository}/activity?ref=refs/heads/{head branch}`. A fork logs its pushes itself, so the head repository can differ from the base repository.
- The log needs read access to the contents of the head repository (`contents=read` for a fine-grained token or a GitHub App).
- The change time is unknown, and the read still succeeds, when the head repository is gone, when the log answers with an authentication or not-found error, or when no entry leaves the commit, as after a change of the base branch without a push.

With an unknown change time, a reply reaches a run even if a person's push settled it. A first comment does not, even if a run was live.

A comment inside a review counts as published at the review's `submitted_at`. Its own `created_at` is when the draft was saved, which can be long before.

### GitLab: reading the change time

- The route for discussions tells a reply from a first note: a reply is not the first note of its discussion. The notes route carries no thread, so it cannot tell.
- Every note of a thread carries the position of the first one, so the mark covers the whole thread.
- A thread belongs to the version with its `base_sha`, `start_sha`, and `head_sha` together, because a change of the target branch can outdate a thread while the head stays. The change time is the `created_at` of the latest version that replaced one with all three.
- The change time is unknown when no version matches, such as for a thread on a commit that was never a head, or when `created_at` cannot be parsed.

`created_at` is when GitLab recorded the push. On an idle instance that is less than a second after the push, under load many seconds, and without limit while background jobs are paused. This delay is the reason for the [one-minute allowance](#the-one-minute-allowance).
