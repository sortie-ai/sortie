# Label commands: the `label_commands` reaction

With `reactions.label_commands`, a person starts an agent run on a pull request by setting a label. The review label starts a read-only code review. The fix label starts a run that addresses the review comments and pushes to the branch.

The command is a label and not a comment because a forge restricts who may set a label. On GitHub, anyone who can read a public repository can comment. Other reactions watch a condition of the pull request. This one waits for a gesture, and each gesture is meant to start [one run at most](#at-most-one-run-per-command).

What holds for reactions in general is in [watch.md](watch.md). Label commands have no `max_retries`, no `escalation`, no `escalation_label`, no `triage`, and no watch window, because a person is already involved and can set the label again.

## Names

| Where | Review | Fix |
| --- | --- | --- |
| Key in `WORKFLOW.md` | `reactions.label_commands.review_label` | `reactions.label_commands.fix_label` |
| Kind in logs, in the API, and in the database | `label-review` | `label-fix` |
| Variable in a prompt template | `label_review` | `label_fix` |

The two kinds are independent. Each has its own watch and its own position in the label events of the pull request.

## Settings

This excerpt shows the block with its defaults:

```yaml
reactions:
  label_commands:
    provider: github
    review_label: sortie:review
    fix_label: sortie:fix
    poll_interval_ms: 60000
```

| Key | Type | Default | Effect |
| --- | --- | --- | --- |
| `provider` | string | none | The forge. Without it, the block does nothing and its other keys are not checked. |
| `review_label` | string | `sortie:review` | The label that starts a review. `""` turns the command off. |
| `fix_label` | string | `sortie:fix` | The label that starts a fix. `""` turns the command off. |
| `poll_interval_ms` | integer | `60000` | Time between two reads of the label events. The minimum is `30000`. |

A change to the block takes effect after a restart.

- **Setting `provider` turns on both commands.** For reviews only, set `fix_label: ""`.
- **Both labels empty** is an error: `an active provider requires at least one non-empty command label`.
- **A `poll_interval_ms` below the minimum** is raised to `30000` with the warning `reactions.label_commands.poll_interval_ms.clamped`. In the other reactions with this key, a low value is an error.
- **A `triage` block** is an error, also without `provider`.

`sortie validate` reports all of these without network access.

### Labels on the forge

Sortie does not create the labels. Create them on the forge, or name labels that exist. Upper and lower case make no difference.

Who may set a label is the only access rule: on GitHub, the triage role is enough. A person who cannot push can therefore start an agent that pushes to the branch. See [security.md](../security.md).

Sortie does not filter label events by their author, so a label that an agent or Sortie's own account sets is a command too. Sortie itself MUST NOT set a command label on a pull request, because nothing would tell that event from a person's command.

### Required pull request record

A command works on a pull request that an agent's run has left in [`.sortie/scm.json`](../agents/workspace-files.md), with `pr_number`, `owner`, and `repo`. The fix command also needs `branch`, because its run checks out that branch. Without `branch`, only the review command works.

## From a label to a run

Sortie reads the list of label events of the pull request, and not its present labels. The events show a label that was removed and set again between two reads, and they name the person who set it. How each forge serves them is in the [forge contract](../trackers/forge-contract.md).

Each read does the following:

1. It takes the events after the stored position.
2. It looks for events that set the command label. Several of them in one read count as one command.
3. It checks whether the newest event of that label set it or removed it. If the label was removed, the command is withdrawn.
4. It checks whether the command [has to wait](#when-a-command-waits).
5. It stores the position of the newest event, starts the run, and removes the label from the pull request.

The run is logged as `label-review dispatched` or `label-fix dispatched`, with the pull request and the person in `actor`.

### What the label shows

- **The label is present**: the command waits, Sortie has not read it yet, it was counted as part of a run of the same kind, or Sortie could not remove the label.
- **The label is gone**: Sortie accepted the command, or someone removed the label.

Setting the label again after that is a new command. To withdraw a command, remove the label before Sortie accepts it.

If Sortie cannot remove the label, it logs the warning `label-review label removal failed` or `label-fix label removal failed`. The run still starts, and the old label does not start another one. Remove it by hand before you set it again.

### The stored position

The position is the time and ID of the newest event Sortie has processed. Without a stored position, all events count, so a label that was set before the watch began still starts a run.

The position is stored per issue and kind, in the column `fingerprint` of `reaction_fingerprints`. In the other reactions this column holds what was handled, such as a commit or a hash. Here it is a place in a list, so the two MUST NOT be treated alike:

- The position moves forward past every event that was read, including other labels, removals, and withdrawn commands. It stays only while a command waits.
- The flag `dispatched` has no meaning for these kinds. Each change of the position clears it, so a test on it would never work.
- Positions are compared as text. The time is therefore written in UTC with exactly nine decimal places, and adapters deliver IDs that sort as text. Shorter times would sort wrongly.

### At most one run per command

Sortie stores the position before it starts the run. If it stops between the two, or while the run is still queued, the command is lost and not repeated. Set the label again.

Failures of the database are handled differently:

- **The position cannot be read**: Sortie starts nothing and tries again with backoff, because it could otherwise run an old command twice.
- **The position cannot be written**: Sortie logs a warning and starts the run anyway. If it then also fails to remove the label, the same command can run a second time.

### When a command waits

While a command waits, its label and the stored position stay as they are, without a time limit. The same label then starts the run later. Removing the label withdraws the command.

| Situation | What happens |
| --- | --- |
| A run of another kind is active or queued for the issue | The command waits, with the wait `retry_slot`. Sortie looks again at each poll of the tracker. |
| `agent.max_sessions`, `agent.max_tokens`, or `agent.max_cost_usd` is used up for the issue | The command waits, with the wait `budget`, until the limit is raised or removed. |
| What the issue has used cannot be read | The command waits with backoff. |
| A run of the same kind is active or queued | The command does not wait. It counts as part of that run, and the position moves on. The label stays. |

A parked issue and a [handoff hold](../orchestration/handoff-hold.md) do not stop a command.

In the last row, the label on the pull request has no further effect. To ask for another run, remove the label and set it again.

## How a command's run differs

Both commands start a fresh agent session and not a continuation of an earlier one. The run does not work on the issue itself, so it does none of the following:

- move the issue to the in-progress state, or hand it off at the end;
- send `session.started`, and with it the comment that a run has started;
- read the issue's state between turns;
- run [self-review](../orchestration/self-review.md);
- start a continuation run after a normal end.

Without an error, the run ends when the agent writes a status to [`.sortie/status`](../agents/status-file.md), or at `agent.max_turns`. A fix takes several turns, so a prompt that does not ask for the status lets a finished fix run on to `agent.max_turns`. A status left by an earlier run is removed first.

### State of the issue

The issue must be in the handoff state, or in an active state without an open [blocker](../orchestration/blockers.md).

- **Before the start**, Sortie keeps the run queued while this does not hold, and drops it after [30 minutes](../orchestration/retry-and-backoff.md#paused-reaction-retries). It drops the run sooner when the issue is terminal or gone, or when two reads in a row show no state. The label is already removed then, so the command is lost.
- **During the run**, Sortie stops it when the issue leaves the active and handoff states. See [reconciliation.md](../orchestration/reconciliation.md).

### Review run

The review run is read-only and gets no checkout:

- It uses the workspace directory of the issue as it is, or an empty one if the directory is gone. The [rules for its path](../orchestration/workspaces.md) are the same as for a normal run.
- The hooks `after_create`, `before_run`, and `after_run` do not run. If the run creates the directory, `after_create` does not run for it later either: see [A review run executes no hook](../configuration/hooks.md#a-review-run-executes-no-hook).

"Read-only" describes what Sortie prepares and what the built-in prompt demands. Sortie does not take write permissions away from the agent.

Because no hook runs, credentials that a hook writes into the workspace are missing. Put the access to the forge into the environment of the Sortie process too, or the review cannot read the pull request.

### Fix run

The fix run prepares the workspace like a normal run: `after_create` runs when the directory is missing, `before_run` before the agent, and `after_run` after it. An existing checkout is used again. Sortie checks out no branch itself. The agent does that, with the branch name from `label_fix.branch`.

After a fix run, the reactions that follow the head commit start to watch again, because the run may have pushed. The rule and its exceptions are in [watch.md](watch.md).

### What the agent does itself

Sortie gives the agent only the coordinates of the pull request, the person, and the time of the command, and for a fix the branch. The agent reads the diff and the comments, posts its review, and pushes, with its own tools and credentials.

Both commands have a built-in prompt. A block `{{ if .label_review }}` or `{{ if .label_fix }}` in the template replaces it. Such a block should limit the fix to `label_fix.branch` and ask for the status, as the built-in prompt does. The variables and the built-in text are in [reaction prompts](../configuration/reaction-prompts.md).

## How long Sortie listens

A watch has no time limit, because a command stays valid at any age. It continues after a command's run, so the next label works without a restart. It also continues when the workspace directory has been deleted, and a later run creates the directory again.

The watch ends when the issue reaches a terminal state. From then on, labels on the pull request do nothing.

[watch.md](watch.md) says which watches a restart brings back. Such a watch goes on from the stored position, so it also finds a label that was set while Sortie was stopped.

## Failures

No failure here escalates.

| Failure | Where it shows | What happens |
| --- | --- | --- |
| The label events cannot be read | Warning `label-review journal fetch failed, retrying with backoff`, or the same with `label-fix` | Sortie tries again with backoff. |
| The stored position cannot be read | Warning `label-review fingerprint read failed, backing off without dispatch`, or the same with `label-fix` | Sortie tries again with backoff. |
| The agent cannot check out, post, or push | The run's own events and log | The run ends like any other run. A failed run is retried by the [usual rules](../orchestration/retry-and-backoff.md). |

One broken event is enough to block a pull request: an event whose time cannot be parsed fails the whole read. Sortie does not guess a time, because a wrong one could hide the command. No command on that pull request runs until the forge serves a valid time or stops serving the event.

### Token scope check for the fix command

When the fix command is on, Sortie checks at startup whether the token may write to the repository. It uses the [check of auto-merge](auto-merge.md#token-scope-check-at-startup), always including the right to write contents.

Here the result is only a warning, `label-fix scope preflight found insufficient token scope`. It is no error, because the fix command is on by default, also for an operator who wants only reviews. Commands still run. A missing permission shows later, when the agent cannot push or Sortie cannot remove the label.
