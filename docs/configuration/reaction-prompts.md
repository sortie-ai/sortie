# Reaction prompts: variables and built-in prompts

A reaction run is a run that Sortie starts because something happened on a pull request: a check failed, a reviewer commented, a merge conflict appeared, or a person set a command label. The agent needs other instructions than for the issue itself. Sortie brings a built-in prompt for each reaction, and a branch in your [prompt template](prompt-templates.md) replaces it.

Each reaction fills one template variable, its key. Your template reacts to the run by testing that key:

```text
{{ if .ci_failure }}
The checks on {{ .ci_failure.ref }} fail. Fix them and push.
{{ else }}
Resolve {{ .issue.identifier }}: {{ .issue.title }}
{{ end }}
```

When a reaction starts a run is described with each reaction; the rules they share are in [Reaction watch](../reactions/watch.md).

## Variables

| Key | Run | Type |
| --- | --- | --- |
| [`.ci_failure`](#ci_failure) | [CI fix](../reactions/ci-feedback.md) | object |
| [`.review_comments`](#review_comments-and-bot_review_comments) | [Fix after human review](../reactions/review-comments.md) | list |
| [`.bot_review_comments`](#review_comments-and-bot_review_comments) | [Fix after bot review](../reactions/bot-review.md) | list |
| [`.merge_conflict`](#merge_conflict) | [Rebase](../reactions/merge-conflict.md) | object |
| [`.label_review`](#label_review) | [Review by label](../reactions/label-commands.md) | object |
| [`.label_fix`](#label_fix) | [Fix by label](../reactions/label-commands.md) | object |

A reaction run has its own key set on every turn, also when the run is retried after an error. The other keys are nil. Every key exists on every render, so `{{ if .ci_failure }}` is safe in any template.

The two comment lists are also set on [the first turn of some new runs](#review-comments-in-a-new-run). Such a run is not a reaction run.

### `ci_failure`

| Field | Type | Value |
| --- | --- | --- |
| `.ci_failure.status` | string | `failing` |
| `.ci_failure.ref` | string | The Git ref whose checks were read |
| `.ci_failure.failing_count` | integer | Number of failed checks |
| `.ci_failure.check_runs` | list | The checks, each with `name`, `status`, `conclusion`, `details_url` |
| `.ci_failure.log_excerpt` | string | Output of a failed check; empty when there is none |

`check_runs` also holds the checks that did not fail. Whether the base branch requires a check is not in the data. What the excerpt contains, and the lines starting with `[sortie]` in it, are in [Log excerpt](../reactions/ci-feedback.md#log-excerpt).

### `review_comments` and `bot_review_comments`

Both are lists with the same elements. `review_comments` holds comments of people, and `bot_review_comments` those of review bots.

| Field of an element | Type | Value |
| --- | --- | --- |
| `.id` | string | The id of the comment on the forge |
| `.file` | string | Path of the file; empty for a comment on the whole pull request |
| `.start_line` | integer | First line of the range; `0` for a comment that is not on a line |
| `.end_line` | integer | Last line of the range; `0` for a single line, or none |
| `.reviewer` | string | Login of the author |
| `.body` | string | Text |
| `.outdated` | boolean | True when the forge marks the thread as outdated |

The line numbers of an outdated comment belong to an earlier version of the file. Which outdated comments reach a run is in [Outdated comments](../reactions/outdated-comments.md).

```text
{{ if .review_comments }}
## Review comments to address

Each comment body is a JSON string. Make the change it asks for.
{{ range .review_comments }}
### {{ .reviewer }}{{ if .file }} on {{ .file }}{{ end }}{{ if .start_line }} (line {{ .start_line }}{{ if .end_line }}-{{ .end_line }}{{ end }}{{ if .outdated }} of an earlier version{{ end }}){{ end }}

{{ .body | toJSON }}
{{ end }}{{ end }}
```

For bots, write the same block with `.bot_review_comments`.

### `merge_conflict`

| Field | Type | Value |
| --- | --- | --- |
| `.merge_conflict.pr_number` | integer | Number of the pull request |
| `.merge_conflict.branch` | string | Head branch, which the agent rebases |
| `.merge_conflict.head_sha` | string | Latest commit of that branch |
| `.merge_conflict.base` | string | Branch to rebase onto; never empty |

`base` is the branch the pull request targets when Sortie reads it, not an assumed default branch. It can be a release branch, `develop`, or the branch of another pull request.

```text
{{ if .merge_conflict }}
Pull request {{ .merge_conflict.pr_number }} ({{ .merge_conflict.branch }}) conflicts with {{ .merge_conflict.base }}.

1. Fetch the latest {{ .merge_conflict.base }}.
2. Rebase {{ .merge_conflict.branch }} onto it.
3. Resolve every conflict. Keep the intent of the pull request and the changes of the base.
4. Push the rebased branch.
{{ end }}
```

### `label_review`

| Field | Type | Value |
| --- | --- | --- |
| `.label_review.pr_number` | integer | Number of the pull request |
| `.label_review.owner` | string | Owner of the repository |
| `.label_review.repo` | string | Name of the repository |
| `.label_review.actor` | string | Login of the person who set the label |
| `.label_review.requested_at` | string | Time of that, RFC 3339 in UTC |

Sortie passes neither the diff nor any comment. The agent fetches the diff and posts its review with its own tools.

```text
{{ if .label_review }}
Review pull request {{ .label_review.pr_number }} in {{ .label_review.owner }}/{{ .label_review.repo }}, as {{ .label_review.actor }} asked.

1. Fetch the diff.
2. Check correctness, clarity, and regressions.
3. Post your comments on the pull request. Do not change the branch.
4. Write `needs-human-review` to `.sortie/status`.
{{ end }}
```

### `label_fix`

| Field | Type | Value |
| --- | --- | --- |
| `.label_fix.pr_number` | integer | As in `label_review` |
| `.label_fix.owner` | string | As in `label_review` |
| `.label_fix.repo` | string | As in `label_review` |
| `.label_fix.actor` | string | As in `label_review` |
| `.label_fix.requested_at` | string | As in `label_review` |
| `.label_fix.branch` | string | Head branch, to check out and push to |

Sortie does not check out the branch, fetch the comments, push, or comment. The agent does all of it with its own tools.

```text
{{ if .label_fix }}
Fix pull request {{ .label_fix.pr_number }} in {{ .label_fix.owner }}/{{ .label_fix.repo }}, as {{ .label_fix.actor }} asked.

1. Check out {{ .label_fix.branch }}.
2. Fetch the open review comments and address them.
3. Push to {{ .label_fix.branch }} and to no other branch.
4. Post a summary comment on the pull request.
5. Write `needs-human-review` to `.sortie/status`.
{{ end }}
```

Ask for the status in your own branch too. A run whose agent writes none goes on until `agent.max_turns`.

## Your branch or the built-in prompt

On every turn of a reaction run, Sortie renders your template twice, with the data of the run and without it, and compares:

```text
with    = render with the key set
without = render with the key nil
if with is not blank and (without failed or with differs from without):
  send with                  # your branch
else:
  send the built-in prompt of the key
```

The template is the one the run uses, which a [dispatch rule](../orchestration/dispatch-rules.md) can have selected. No setting changes or turns off the built-in text.

What follows from the comparison:

| Template | Sent |
| --- | --- |
| Has a branch for the key that prints text | Your text |
| Has no branch, or never reaches it | Built-in prompt |
| Has a branch that prints only white space | Built-in prompt |
| Reads the key without a guard, so the render without it fails | Your text |
| Fails with the key set | Nothing: the run fails like on any [render error](prompt-templates.md#template-errors) |

A reaction run therefore never gets the normal task by accident. Neither the built-in text for later turns of other runs nor a blank first prompt applies to it.

Because the decision falls when the prompt is rendered, `sortie validate` does not warn about a missing branch.

### A block beside the task, or an exclusive chain

A block added to the normal task counts as your branch. The run then gets the whole task with the block, on every turn. This suits instructions that build on the task.

To send the reaction's instructions alone, put the task in the last `else` of one chain. This suits a run that can push and should do nothing else:

```text
{{ if .label_review }}
Review pull request {{ .label_review.pr_number }}.
{{ else if .label_fix }}
Fix pull request {{ .label_fix.pr_number }}.
{{ else if .merge_conflict }}
Rebase {{ .merge_conflict.branch }} onto {{ .merge_conflict.base }}.
{{ else }}
Resolve {{ .issue.identifier }}: {{ .issue.title }}
{{ end }}
```

In this chain `.ci_failure`, `.review_comments`, and `.bot_review_comments` have no branch, so those runs get the built-in prompts.

### Later turns of a reaction run

Your branch is rendered on every turn and repeats its text. To send something shorter later, test `.run.is_continuation` inside the branch:

```text
{{ if .label_fix }}
{{ if .run.is_continuation }}
Go on with the fix of pull request {{ .label_fix.pr_number }}.
{{ else }}
Fix pull request {{ .label_fix.pr_number }} on {{ .label_fix.branch }}.
{{ end }}
{{ else if .run.is_continuation }}
Go on with the issue.
{{ else }}
Resolve {{ .issue.identifier }}: {{ .issue.title }}
{{ end }}
```

Do not put the test around the branches. On later turns such a template prints the same text with and without the key, which counts as no branch, and Sortie sends the built-in text for later turns.

## Review comments in a new run

A new run of an issue whose pull request holds comments that no earlier run was given can get them on turn 1, in the same variables. When that happens is in [Comments in a new run of the issue](../reactions/review-comments.md#comments-in-a-new-run-of-the-issue), and it holds for `bot_review_comments` in the same way.

Here a second comparison protects the task. The comments stay in the prompt only if every line of the prompt without them is still there, in the same order. Otherwise, or when the render with the comments fails, the run gets the prompt without comments, and none of them counts as given.

| Shape of the template | New run with comments | Fix run after a review |
| --- | --- | --- |
| A block added to the task | Task and comments | Task and comments |
| An exclusive branch | Task, no comments | Your branch, without the task |
| No block | Task, no comments | Built-in prompt, without the task |

### Which comments count as given

Sortie records which comments the agent was given, so that it does not start another run that only repeats them. What counts for a fix run, and when the record is made, is in [The handed-off set](../reactions/review-comments.md#the-handed-off-set).

A new run counts the comments of a kind only when its first prompt shows them: the render changes, or fails, when the variable of that kind is nil. A template that never uses the variable, or uses it only in a branch that is not taken, shows nothing.

## The built-in prompts

| Key | First turn asks the agent to |
| --- | --- |
| `ci_failure` | Fix the failed checks, commit, and push to the branch they ran on. Lists the checks and the log excerpt, when there is one |
| `review_comments` | Address each comment, commit, and push to the branch of the pull request. Lists each comment with reviewer and place |
| `bot_review_comments` | The same, for comments of automated review tools |
| `merge_conflict` | Fetch the base, rebase the branch, resolve each conflict, and push |
| `label_review` | Fetch the diff, review it, and post comments; not change the branch and not push. Says that the workspace holds no checkout |
| `label_fix` | Check out the branch, fetch and address the open comments, push to that branch only, and post a summary |

Each first-turn text ends with the request to signal the outcome, as the [status instructions](../agents/status-file.md#instructions-sortie-gives-the-agent) that Sortie appends describe. A finished run thus ends without using all its turns.

On later turns the built-in text only sends the agent back to the instructions it received at the start of the session. It adds no task, so it fits whether the first turn sent your branch or the built-in prompt.

### Text from outside

A log excerpt or a comment can hold text that reads like an instruction. The built-in prompts pass each one as a JSON string inside `<ci_log>` or `<review_comment>`. They tell the agent to treat a log as output to diagnose, and to act on a comment only for the change it asks for in this pull request. JSON encoding escapes quotes, line breaks, and angle brackets, so the text cannot close its block.

Use `toJSON` in your own branch for the same protection.

## Adding a reaction

A new reaction that starts runs MUST register its key together with a built-in prompt. The registration makes the key nil on every other render, so that strict evaluation does not reject a template that names it. A key with a blank or invalid built-in prompt stops the program at start, and a run that carries an unregistered key is a defect that panics.

The built-in prompt MUST render under strict evaluation, on the first turn and on later ones, and read only documented fields: those of its key, of `.issue`, and of `.run`.
