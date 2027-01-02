# Review bot comments: the `bot_review` reaction

The `reactions.bot_review` block makes Sortie watch a pull request for comments of automated review tools, such as linters, security scanners, and AI reviewers, and start a fix run for them. It is the counterpart of [`review_comments`](review-comments.md), which handles changes requested by people and leaves bots out.

It is a separate reaction because bots behave differently. They comment in bulk after each push, often without requesting changes, and their findings are mostly mechanical. So this reaction does not wait for a reviewer to finish, checks more often, and allows more fix runs.

Sortie only reads: it never answers, resolves, or dismisses a comment. The setting is `bot_review`, but in `pending_reactions`, logs, and the database the kind is called `bot-review`.

```yaml
reactions:
  bot_review:
    provider: github
    escalation: label
    escalation_label: needs-human
    poll_interval_ms: 60000
    max_continuation_turns: 5
    bot_usernames:
      - houndci-bot
```

## Settings of `bot_review`

The block is active when `provider` is set and not empty. It needs no `review_comments` block. The settings that several reactions share are in [watch.md](watch.md), [escalation.md](escalation.md), and [triage-command.md](triage-command.md). No key has an environment override, and a change to any key of the block applies after a restart.

| Key | Type | Default | Range | Effect |
| --- | --- | --- | --- | --- |
| `bot_usernames` | list of strings | empty | Login names | Accounts that count as bots although the forge does not mark them. |
| `poll_interval_ms` | integer | `60000` | `30000` or more | Time between two checks of the pull request. |
| `max_continuation_turns` | integer | `5` | `1` or more | Fix runs for one issue before Sortie can escalate. |
| `watch_window_ms` | integer | `1800000` | `0` to `9223372036854` | How long the watch lasts; `0` removes the limit. |

There is no `debounce_ms`; Sortie ignores the key here. `max_retries` has no effect, although a negative value is still refused. Numbers must be written without quotes. For the choice of `watch_window_ms`, see [the settings of `review_comments`](review-comments.md#settings-of-review_comments).

`sortie validate` and the start of Sortie refuse a value outside its range and a `bot_usernames` that is not a list of strings. `sortie validate` prints, for example, `error: reactions.bot_review: invalid bot_usernames: expected list, got string` and exits with `1`.

## Who counts as a bot

An author is a bot when the forge marks the account as one, or when the login is listed in `bot_usernames`, compared without regard to case. Either is enough. Sortie never judges by the text of a comment.

Use `bot_usernames` for tools that comment from a normal user account, such as Hound (`houndci-bot`). While `bot_review` is active, the same entry also keeps that author out of `review_comments`, so one finding does not start runs of both kinds.

| Forge | Mark of a bot account |
| --- | --- |
| GitHub | The user type `Bot`. |
| GitLab | The `bot` flag of the user, which Sortie looks up for each author and remembers. |
| Gitea | None for an author of a review. |

On Gitea, only `bot_usernames` tells bots from people. With an empty list, this reaction finds nothing there, and a bot that requests changes counts as a person under `review_comments`.

If the lookup on GitLab fails for an author who is not in `bot_usernames`, this reaction treats the whole fetch as failed, so that no finding is lost silently. A deleted account is no failure: it counts as not a bot. `review_comments` instead treats the author as a person and goes on.

## Which comments are selected

No changes request is needed, because review bots often post reviews that only comment.

- **GitHub and Gitea:** the text of a review that a bot wrote, and the comments in that review whose own author is a bot too. On Gitea, a dismissed review is left out.
- **GitLab:** every comment that a bot wrote on the merge request.

An outdated comment must also pass [the rule for outdated comments](outdated-comments.md#which-outdated-comments-reach-a-run).

The two reactions do not cover everything between them. On GitHub and Gitea, a comment can fall outside both when its author and the author of its review are of different kinds. A bot's comment inside a person's review, for example, is left out by `review_comments` because of its author, and by `bot_review` because of the review.

## One check of the pull request

A check follows the steps of [a `review_comments` check](review-comments.md#one-check-of-the-pull-request), with the comments above and with the settings of this block. The fix run gets the comments under the variable `bot_review_comments`. These points differ:

- **No debounce.** A new comment starts a run on the check that finds it, if nothing else holds the run back.
- **No wait for an approval.** When no actionable comment is left, Sortie does not read the review decision, and the window is never prolonged for an approval. A merged or closed pull request ends the watch only while an escalation stands.
- **New comments** are also compared with the [reported set](#the-reported-set).
- **A spent budget** escalates only for a new comment [on the code](#escalation-only-for-a-comment-on-the-code).

A failed fetch logs the warning `bot review fetch failed, retrying with backoff` and counts in `sortie_bot_review_checks_total{result="error"}`. A queued fix run counts there with `result="dispatched"`.

Which pull request is watched, which comments count as [already given](review-comments.md#the-handed-off-set), and when [a new run of the issue](review-comments.md#comments-in-a-new-run-of-the-issue) gets comments follows the rules of `review_comments`, applied to this block, this variable, and a handed-off set of its own.

A bot that reviews every push again posts comments with new IDs each time. They are new, so each such review can start a run while tries are left. This includes the text of a review without any finding. A [triage command](triage-command.md) that answers `handled` keeps such reviews from using a try.

An agent that posts from a bot account can start its own next run. See [an agent that wakes itself](outdated-comments.md#an-agent-that-wakes-itself).

## Escalation only for a comment on the code

When `max_continuation_turns` is spent, Sortie escalates only if a new comment is attached to a file. The text of a review never escalates alone, because a bot that reviews the last push adds one every time, and Sortie does not read it for findings.

The cost is that after the last fix run, findings that a bot writes only in its review text start no escalation. Examples are the nitpick sections of CodeRabbit and the "suppressed" comments of Copilot. They stay visible on the pull request.

A triage command that answers `escalate` is not bound to this rule: it escalates for any set of comments. It is asked only while tries are left.

### The reported set

The **reported set** keeps Sortie from deciding about the same comments twice. It receives the ID of every actionable comment, review texts included, when:

- a check finds the budget spent and a new comment, whether it then escalates or not
- a triage command answers `escalate`

A comment in this set is not new, so the next check does not act on it, also after a later run of the issue starts the watch again. A new run of the issue gets no bot comments when all of them are in this set or already given.

The set is held in memory and lost on a restart. It is cleared together with the count of tries, as described below. An escalation writes nothing to the handed-off set, because no run was given the comments.

### What the escalation leaves in place

The action of an escalation and the facts that end it are in [escalation.md](escalation.md). An escalation of `bot_review` touches only its own reaction: it deletes the stored mark of the comment set and keeps the watch. Unlike an escalation of `review_comments`, it MUST NOT cancel a queued retry, release the claim on the issue, or change another reaction, because those can belong to other work on the same issue.

### The count of tries after an escalation

The count does not change when the escalation ends because its comments are settled or changed. After used-up tries it is still at the limit, so the next new comment on the code escalates at once, without a fix run. After an escalation by triage, the tries that were left can still be used. `review_comments` starts again at zero in both cases.

The count and the reported set are cleared:

- when a person ends the escalation by moving the issue out of `tracker.handoff_state` or by releasing its park
- when the issue reaches a terminal state, or a run moves it to its next stage
- when Sortie drops the watch while tries were left, because its window passed or a hold lasted too long; with the budget spent, both stay
- after a restart, except that an escalation that stands comes back with its count

When the pull request of a standing escalation is merged, closed, or gone, the watch ends, but the count and the reported set stay until one of these.

## Together with `review_comments`

Both reactions can watch the same pull request. Each has its own watch, mark of the comment set, count of tries, and handed-off set, so neither uses up the tries of the other. They share the retry slot of the issue: while a fix of one is queued, the other [waits](waits.md). In each poll tick, `review_comments` is checked first.
