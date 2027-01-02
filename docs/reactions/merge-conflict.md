# Merge conflicts: the `merge_conflicts` reaction

The `merge_conflicts` reaction watches the open pull request of an issue for conflicts with its base branch. When the forge reports one, it starts a run that rebases the branch and resolves the conflict. When the conflict is still there after `max_retries` rebases, it asks a person. [Auto-merge](auto-merge.md) only waits while a pull request conflicts, so without this reaction the conflict stays until someone notices it.

The reaction only reads the forge. The agent pushes the rebased branch, and Sortie itself merges and changes nothing here. Its kind is `merge-conflict` in the store, the API, and the logs, and `merge_conflicts` in `WORKFLOW.md`.

What every reaction shares is in [Reaction watch](watch.md): when a watch starts, marks, and tries. Waits are in [Reaction waits](waits.md). What an escalation does, and what ends it, is in [Escalation](escalation.md).

## Settings

The block is active when it names a `provider`, and needs no other `reactions` block. To turn the reaction off, omit the block. The keys `provider`, `max_retries`, `escalation`, and `escalation_label` are [common settings](watch.md#common-settings-of-a-reaction-block), and `triage` is in [Triage command](triage-command.md). No key has an environment variable, and every change of the block needs a restart.

| Key | Type | Default | Values | Effect |
| --- | --- | --- | --- | --- |
| `poll_interval_ms` | integer | `60000` | `30000` or more | Time between two reads of the pull request. |
| `watch_window_ms` | integer | `1800000` (30 minutes) | `0` to `9223372036854` | How long the watch lasts. `0` removes the bound. |

`max_retries` limits the rebases of one [conflict episode](#tries-and-the-conflict-episode). Its default is lower here than for the other reactions, because an agent that failed to resolve a conflict once is less likely to succeed the second time. `0` does not turn the reaction off: it escalates at the first conflict.

An excerpt of `WORKFLOW.md`:

```yaml
reactions:
  merge_conflicts:
    provider: github
    max_retries: 1
    poll_interval_ms: 60000
    watch_window_ms: 1800000
    escalation: label
    escalation_label: needs-human
```

A wrong value stops startup and fails `sortie validate`, for example with `reactions.merge_conflicts: poll_interval_ms must be >= 30000, got 1000`. A number in quotes is refused for both keys of the table.

## When a conflict is known

Only the merge state `dirty` of the forge is a conflict. `unknown` means that the forge is still computing, and MUST NOT be read as a conflict or as its absence: the reaction looks again after `poll_interval_ms` and changes neither the episode nor the count of tries. Every other state means that there is no conflict.

| Forge | Reports `dirty` |
| --- | --- |
| GitHub | When `mergeable_state` is `dirty` |
| GitLab | When the merge status is `conflict`, or `has_conflicts` is set together with [certain other statuses](../gitlab-adapter-notes.md#mergeability-names-one-reason-at-a-time) |
| Gitea, Forgejo | Never |

Gitea and Forgejo [cannot tell a conflict from a recheck](../gitea-adapter-notes.md#mergeability-is-one-boolean), so their adapter reports both as `unknown`. On these forges the reaction starts no rebase and no escalation, and the watch ends when its window elapses, with nothing in the tracker. With `watch_window_ms: 0` it polls until one of the facts under [What ends the watch](#what-ends-the-watch). `sortie validate` and startup accept the setting all the same.

## What one pass does

The pass runs on each tick, after the bot review pass and before auto-merge, so that a conflict is acted on before auto-merge looks at the same pull request. For each watch:

1. End the watch if its [window](#what-ends-the-watch) has elapsed. If the watch is not due yet, leave it.
2. If a triage run of the watch has not finished, look again on the next tick, without a call to the forge.
3. Read the merge state, the head, and the base branch of the pull request.
4. Act on the merge state: `unknown` waits, `dirty` goes through the [steps for a conflict](#what-happens-on-a-conflict), and any other state [closes the episode](#tries-and-the-conflict-episode).

The read in step 3 happens on every due pass, also when all tries are used. A pass that checked the tries first would never see that a conflict is gone.

A failed read is repeated after the [backoff for failed calls](waits.md#when-the-next-check-comes). The log says `merge conflict mergeability fetch failed, retrying with backoff`.

## What happens on a conflict

These steps run in order, and the first that applies ends the pass. None before the last uses a try.

1. **An escalation stands** for this head. Look again after `poll_interval_ms`.
2. **The issue is parked or at a per-issue budget.** Wait as `parked` or `budget` for one `poll_interval_ms`, and restart the watch window.
3. **The retry slot is taken, or a run of the issue is active** while `tracker.handoff_state` is set. Wait as `retry_slot`, restart the watch window, and look again on the next tick.
4. **The head or the base branch is unknown.** Look again after `poll_interval_ms`, because the agent would have nothing to rebase, or nothing to rebase onto.
5. **The head was already given to a rebase,** or a rebase of it has just ended. Look again after `poll_interval_ms`. [Reaction watch](watch.md) says when such a head is acted on again.
6. **Triage.** The [triage command](triage-command.md) decides first, when one is configured.
7. **Count one try.** Start a rebase, or escalate when the count is above `max_retries`.

The subject that is marked and stored is the SHA-256 of the head commit. It is separate from the subject that auto-merge stores for the same pull request.

When the stored subject cannot be read from the database, step 5 is skipped, and the pass goes on as for a head that no rebase was given.

## Tries and the conflict episode

Tries are counted per *conflict episode*. An episode begins with the first conflict and closes when a pass reads that the pull request does not conflict. Closing it sets the count to zero, removes the stored subject, cancels a triage run in flight, and ends a standing escalation. A later conflict then gets all tries again.

- **The same head still conflicts** after a rebase has ended: the next try follows, as long as one is left. The conflict need not disappear in between.
- **A new head that conflicts** uses a try too. When the push was certainly not Sortie's own, the count starts again first, so this rebase counts as the first. The rule is under [Who moved the head](ci-feedback.md#who-moved-the-head).
- **A rebase that was cut off** because a person or an automation moved the issue counts as a try. With `max_retries: 1`, an issue that returns to `tracker.handoff_state` with the conflict still there is escalated.

A rebase can work and the pull request can conflict again before any pass reads it without a conflict, as in a busy merge queue. That is still the same episode, so by default the second conflict escalates. Raise `max_retries` in such a repository.

## The rebase run

The run is scheduled one second after the conflict was found and uses the existing workspace. Every turn gets the pull request and the branch to rebase onto in the variable [`merge_conflict`](../configuration/reaction-prompts.md#merge_conflict) of its prompt. That branch is read on the same pass, so a pull request whose target was changed is rebased onto its new target.

## Escalation once per conflict

When another rebase is due and `max_retries` rebases were used, or when triage answers `escalate`, Sortie applies the configured [escalation](escalation.md). The watch stays, and the count stays at the rebases that were started. The stored subject is deleted, because the escalation records the head itself.

While the escalation stands, the merge state is still read after each `poll_interval_ms`. The same conflicting head, and the state `unknown`, lead to no rebase, no triage run, and no second label or event. An answer without a conflict closes the episode and with it the escalation. A conflict on another head ends the escalation too, and the same pass treats it as a new head. The other facts that end it are in [What ends an escalation](escalation.md#what-ends-an-escalation).

## What ends the watch

What `watch_window_ms` is measured from, and what restarts it, is in [Watch window](watch.md#watch-window-watch_window_ms). A recorded head does not restart it, unlike for `ci`. At its end the log says `merge conflict watch window elapsed, dropping`.

A merge or a close of the pull request ends this watch only while an escalation stands. Otherwise the watch polls on until its window elapses. With `watch_window_ms: 0` it polls until the issue turns terminal, a stage hop releases it, or a wait as `parked`, `budget`, or `issue_state` outlasts `workspace.retention_days`.

In a workflow without `auto_merge`, where a person reviews and merges, 30 minutes are usually too short. A window of about 24 hours costs one more read per `poll_interval_ms` for as long as the watch lives.

## Together with auto-merge and a handoff hold

**Auto-merge.** Both reactions can watch the same pull request. Each has its own watch, stored subject, and count. Auto-merge waits while the pull request conflicts and goes on once it is clean and its other conditions hold.

**Handoff hold.** A conflict can keep the checks of a pull request from starting. A handoff hold goes on while a rebase can still resolve the conflict, and [ends with the reason `merge_conflict`](../orchestration/handoff-hold-checks.md#check-of-a-held-head) when nothing will.
