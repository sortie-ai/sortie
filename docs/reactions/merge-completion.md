# Merge completion: the `merge_completion` reaction

With `reactions.merge_completion`, Sortie moves the tracker issue to a final state once its pull request is merged. It does not matter who merged: a person, a rule of the forge, or [auto-merge](auto-merge.md).

Without it, a handed-off issue stays in the handoff state until a person, the forge, or a rule of the tracker closes it. The reaction is off by default, because it lets Sortie close issues. It never merges, changes nothing on the forge, and starts no agent run.

In logs, in the API, and in the database the kind is named `merge-completion`. What holds for reactions in general is in [watch.md](watch.md), and how a failure reaches a person is in [escalation.md](escalation.md).

## Settings

This excerpt moves the issue to `done`. The `tracker` keys are part of it, because the reaction does not start without them:

```yaml
tracker:
  handoff_state: review
  terminal_states: [done, wontfix]
reactions:
  merge_completion:
    provider: github
    target_state: done
    poll_interval_ms: 60000
    max_retries: 2
    escalation: label
```

| Key | Type | Default | Values | Effect |
| --- | --- | --- | --- | --- |
| `target_state` | string | required | One of `tracker.terminal_states` | The state the issue gets after the merge. |
| `poll_interval_ms` | integer | `60000` | `30000` or more | Time between two checks. |
| `max_retries` | integer | `2` | `0` or more | How many failed moves Sortie [repeats](#when-the-move-fails) before it escalates. |

There is no `watch_window_ms`. A value is ignored. Write `poll_interval_ms` without quotes: a number in quotes is refused.

A change to the block takes effect after a restart. But the reaction reads `tracker.handoff_state` and `tracker.terminal_states` afresh at each poll, so after a reload the list can [disagree with the target](#when-terminal_states-changes-while-sortie-runs).

### Rules for `target_state`

`sortie validate` and the start check these rules without network access, and both use the same code. Upper and lower case make no difference. An error is reported under `reactions.merge_completion`, unless another check of the `tracker` block finds it first.

- `target_state` MUST be set.
- It MUST be in `tracker.terminal_states`.
- It MUST NOT be `tracker.handoff_state` or one of `tracker.active_states`.
- `tracker.handoff_state` and `tracker.terminal_states` MUST be set, in `WORKFLOW.md` or through their [environment variables](../configuration/tracker-settings.md).

Sortie never picks the state itself. The list of terminal states usually mixes "finished" with "abandoned", and neither the order nor a name says which is which. Sortie also cannot notice a wrong choice: with `target_state: wontfix`, finished work is closed as abandoned.

### When `terminal_states` changes while Sortie runs

If a reload removes the target from `tracker.terminal_states`, Sortie keeps moving issues to the old target. It logs the warning `merge_completion target state is not in the configured terminal states` once, and again only if the lists agreed in between. Until then, the workspaces of issues closed this way are not cleaned up as finished. A restart with such a file fails.

### Required pull request record

The agent's run MUST leave `pr_number`, `owner`, and `repo` in [`.sortie/scm.json`](../agents/workspace-files.md). `branch` is not needed, because nothing is checked out.

A run that ends in a [handoff hold](../orchestration/handoff-hold.md) starts no watch of this kind. It starts when the hold ends with the handoff.

## From the merge to the finished issue

At each check, Sortie does the following:

1. It reads the states of all issues that are due, with one call to the tracker.
2. It [decides from the state](#state-of-the-issue) whether to go on.
3. It reads the pull request. If it is not merged, Sortie looks again after `poll_interval_ms`.
4. If it is merged, Sortie records the [issue outcome](../orchestration/issue-outcome.md) as merged.
5. It moves the issue to `target_state`, once per merge commit, and ends the watch.

The move is logged as `merge_completion transitioned issue to terminal state`.

The reaction runs last in a poll, after auto-merge. A merge that Sortie has just made can therefore close the issue in the same poll.

### State of the issue

The reaction acts only while the issue is in `tracker.handoff_state`:

| Issue | What Sortie does |
| --- | --- |
| In the handoff state | Goes on to read the pull request. |
| Claimed by Sortie for a run or a retry, and not terminal | Waits for `poll_interval_ms`, with the wait `retry_slot`. |
| In a terminal state | Ends the watch. It reads the pull request once more, and records the outcome as merged or as terminal. |
| In another state, or not in the answer | Reads the issue directly, and ends the watch only if that read confirms it. |

The third row exists because some forges close the issue together with the merge. Without the last read, the merge would be missing from the record.

The direct read in the last row is needed because the first call can be a search that lags behind Sortie's own handoff. If the direct read fails or shows the handoff state, the watch goes on. An issue without any state ends the watch only when two reads in a row show that. While an escalation stands, a deleted issue does not end the watch, see [escalation.md](escalation.md).

### How long Sortie watches

The watch has no time limit, because a review can take any time. It ends with one of these:

- Sortie moved the issue;
- the issue is terminal, left the handoff state, or is gone;
- the pull request does not exist any more.

A pull request that is closed without a merge does not end the watch. Sortie keeps reading it while the issue stays in the handoff state.

The watch does not keep the workspace directory. Nothing is read from it, so the directory may be deleted by age.

### Cost in requests

Each waiting issue costs up to one read of its state and one read of its pull request per `poll_interval_ms`. If the tracker is the forge itself, both count against the same token. With many waiting issues, raise `poll_interval_ms`.

## One move per merge commit

Sortie stores the merge commit as the mark of this kind before it moves the issue, and sets it as done after the move. A merge commit that is done causes no second move, also after a restart. If the issue gets another pull request and that one is merged, its commit is different, and Sortie moves the issue again.

These rules keep this correct:

- **The mark stays after the move.** Other reactions delete theirs when the work is done. Here that would make the next check take the same merge for a new one.
- **A failed move leaves the mark open**, also when Sortie escalates. This is what allows one more try after a restart.
- **If the mark cannot be set as done after a successful move**, Sortie logs `merge_completion dispatched mark failed` and ends the watch. No second move follows, because the issue is already in a terminal state.

If the mark cannot be stored or read before the move, Sortie does not move the issue and tries again with backoff.

## When the move fails

| Error of the tracker | What Sortie does |
| --- | --- |
| Authentication error, or the tracker rejects the move (`tracker_payload_error`), for example because the state cannot be reached | Escalates at once, with the trigger `refused`. |
| The issue does not exist | Ends the watch and sets the mark as done. It logs `merge_completion issue not found, stopping` and does not escalate. |
| Any other error | Tries again with [backoff](waits.md#when-the-next-check-comes), up to `max_retries` times. Then it escalates with the trigger `budget_exhausted`. |

`max_retries` counts repeats and not calls: `2` means up to three calls, and `0` means that the first failure escalates. A call that the tracker refuses with an authentication or payload error counts too, although it escalates at once. In [`auto_merge`](auto-merge.md#merge-calls-and-max_retries) the same key counts calls, and `0` means no limit.

Sortie escalates here because this is the last step in the life of an issue. No later run would repeat it, and a failure that is only logged would go unnoticed.

Failed reads are repeated, most of them with backoff. The direct read of an issue is repeated after `poll_interval_ms`. Failed reads do not count and do not escalate.

### After the escalation of a failed move

Sortie keeps watching, but makes no further call. A restart allows exactly one more. If it succeeds, the escalation ends. If it fails, the escalation stays, and nobody is told again.

The message names the repository, the pull request, the target state, and the number of calls. What ends an escalation is in [escalation.md](escalation.md).

## A merge without a merge commit

A forge can report a pull request as merged before it names the merge commit. Sortie does not move the issue then, because the merge commit is what prevents a second move. It uses no substitute for it.

1. **Sortie waits 30 minutes**, counted from the first time it sees the merge without a commit. Time before the merge does not count. It checks again with backoff and logs `merge_completion merged pull request reported no merge commit, waiting with backoff`. `max_retries` has no effect on this.
2. **If the commit appears**, Sortie moves the issue as usual.
3. **If it is still missing after that**, Sortie escalates at the next check, with the trigger `missing_merge_commit`, and logs an error. The issue is not moved.
4. **Sortie keeps watching.** If the commit appears later, the escalation ends and the issue is moved.

The message names the repository, the pull request, the time waited, and the target state. It asks the person to check the merge and move the issue by hand.

### The stored observation

The start of the 30 minutes is stored in `reaction_fingerprints` under its own kind, `merge-completion-missing-sha`, so a restart does not begin the wait again. It is not a reaction kind and never decides whether the issue is moved.

| Column | Content |
| --- | --- |
| `fingerprint` | The pull request as `owner/repo#number`, with the owner and repository in lower case |
| `updated_at` | The first time this pull request was seen merged without a commit |
| `dispatched` | Whether a person was told |

Seeing the same pull request again MUST NOT change `updated_at` or `dispatched`. Another pull request replaces the row and starts a new wait.

This reaction deletes the row in these cases:

- The move is done and its mark is set as done, or the mark was done before.
- The pull request does not exist any more, or the issue has another one.
- The issue is terminal, left the handoff state, or is gone.

A failed deletion is only logged and never holds up the move.

The row can stay behind when the issue becomes terminal by another path, because the general cleanup keeps all rows of `reaction_fingerprints`. This does no harm. A future cleanup by age MUST leave these rows out, because `updated_at` never moves, and deleting a row could tell a person again.

### When a person counts as told

Unlike the other escalations, this one stores whether its message arrived, so that a failed one can be repeated. Once it has arrived and that is stored, Sortie does not send it again for the same pull request. Which step confirms it depends on `escalation`:

| `escalation` | Confirmed by | If that step fails |
| --- | --- | --- |
| `label` | The label on the issue | The event is not sent either. |
| `comment` (deprecated) or `none`, with a comment on the issue | The comment | Other destinations still get the event. |
| `none`, without a comment on the issue | Nothing to wait for; counts as told at once | |

Slack, webhooks, and the other destinations never confirm the message and never block it. Otherwise a successful Slack message would hide that the issue has no comment.

If the step fails, Sortie logs an error such as `merge_completion missing-SHA escalation label failed; the escalation stands and a restart can retry delivery`. The escalation stands anyway. Sortie sends the message once more at the first check after a restart, or when a new watch meets the same pull request. The 30 minutes do not start again.

If the step works but Sortie cannot store that, it logs `merge_completion missing-SHA escalation delivered but marker write failed; a restart may repeat delivery`. The repeat then reaches the person a second time. A label that is set twice changes nothing, but a comment appears twice.
