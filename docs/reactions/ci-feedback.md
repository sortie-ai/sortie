# CI feedback: the `ci_failure` reaction

The `ci_failure` reaction watches the CI checks of a pull request that Sortie's agent opened. When they fail, it starts a run that gets the failed checks and a log excerpt and fixes them, and after `max_retries` fixes it asks a person. Without it, a red build after the handoff waits until a reviewer notices it.

The reaction only reads CI. It starts no build, manages no pipeline, and writes no CI configuration. Its kind is `ci` in the store, the API, and most logs, and `ci_failure` in `WORKFLOW.md`.

What every reaction shares is in [Reaction watch](watch.md): when a watch starts, marks, and tries. Waits are in [Reaction waits](waits.md). What an escalation does, and what ends it, is in [Escalation](escalation.md). Waiting for the checks before the handoff is in [Handoff hold](../orchestration/handoff-hold.md).

## Settings

The block is active when it names a `provider`. Its `provider`, `max_retries`, `escalation`, and `escalation_label` keys are [common settings](watch.md#common-settings-of-a-reaction-block), and `triage` is in [Triage command](triage-command.md). The keys `hold_handoff` and `hold_timeout_ms` are in [Handoff hold](../orchestration/handoff-hold.md#settings-hold_handoff-and-hold_timeout_ms). No key has an environment variable.

| Key | Type | Default | Values | A change applies | Effect |
| --- | --- | --- | --- | --- | --- |
| `max_log_lines` | integer | `50` | `0` or more | After a restart | Most log lines in the [log excerpt](#log-excerpt). `0` turns the excerpt off. |
| `watch_window_ms` | integer | `86400000` (24 hours) | `0` to `9223372036854` | At the next tick | How long a head is watched. `0` removes the bound. |
| `ignore_checks` | list of strings | empty | Names that are not blank | At the next tick or run exit | Checks that are left out. |

`ignore_checks` is compared exactly with a check's name or status context. A named check counts in no verdict, failing count, or log excerpt, with `hold_handoff` on or off. The key does not change what `auto_merge` waits for.

Unlike in the other reactions, `watch_window_ms` may also be a number in quotes here.

```yaml
reactions:
  ci_failure:
    provider: github
    max_retries: 2
    max_log_lines: 50
    watch_window_ms: 86400000
    ignore_checks: ["deploy-preview"]
    escalation: label
    escalation_label: needs-human
```

This is an excerpt of `WORKFLOW.md`. In a block that names a `provider`, a wrong value stops startup and fails `sortie validate`:

| Message after `reactions.ci_failure.` | Cause |
| --- | --- |
| `max_log_lines: must be non-negative` | A negative number. |
| `watch_window_ms: must be non-negative, got <value>` | A negative number. |
| `watch_window_ms: must not exceed 9223372036854 (about 292 years); use 0 for no time limit, got <value>` | The number is too large. |
| `ignore_checks: expected list of strings, got <type>` | The value is not a list. |
| `ignore_checks[N]: must be a non-blank string` | Element `N` is blank or not a string. |

### When a change of the block applies

Unlike the other reactions, this one reads its block again on every tick, apart from the keys named in [Common settings](watch.md#common-settings-of-a-reaction-block).

Removing the block takes full effect at the next restart. Until then the provider made at startup keeps reading checks, with a `max_retries` of `0`, no watch window, and no label. A failing head then escalates with the event alone. The API shows `escalation` as `none`. `ignore_checks` is empty too, so a check that it left out can escalate, and existing handoff holds end as `switched_off`. To stop the reaction, remove the block and restart.

## What one pass does

The pass runs on each tick after the tracker state refresh. It is skipped without a CI status provider or an SCM adapter. For each `ci` watch:

1. End the watch if its [window](watch.md#watch-window-watch_window_ms) has elapsed. If the watch is not due yet, leave it.
2. If a triage run of the watch has not finished, look again on the next tick, without a call to the forge.
3. Read the pull request and its head. If it is [gone, merged, or closed](#what-ends-the-watch), end the watch. If the read fails or shows no head, look again later.
4. Compare the head with the recorded one. A different head [starts over](#a-new-head).
5. If a [mark](watch.md#marks-when-the-same-subject-gets-another-fix) still holds the head, look again later and do not read its checks. After a fix, a mark holds the head until one minute after the latest run of the issue ended. After triage answered `handled`, it holds the same head for good.
6. Read the checks of the head, without the names in `ignore_checks`, and act on the [status](#what-each-status-does).

*Later* means after the [backoff of this kind](waits.md#when-the-next-check-comes), which grows also while the checks pass, and starts again with a new head.

Step 5 has exceptions. The checks of such a head are still read when an escalation stands, because only a passing status ends an escalation that triage asked for. They are also read while `hold_handoff` is on or the [label of a handoff hold](../orchestration/handoff-hold-end.md#the-label-of-a-hold) is remembered, so that a passing status can remove the label. Neither starts a fix.

A `ci` watch of an issue under a handoff hold runs steps 1 and 2 without the window, and then the [check of a held head](../orchestration/handoff-hold-checks.md#check-of-a-held-head).

## The head is read on every pass

The subject of the reaction is the head commit of the pull request at the moment of the pass, never a commit kept from the run that opened it. A verdict on a commit that is no longer the head would start a fix for work that has been replaced.

The head that was evaluated last is stored as the plain commit ID, not as a hash. The pass reads it before it writes the new one, because otherwise it would always find the value it just wrote. This record is never deleted for `ci`, neither by a passing status nor by an escalation. Without it the next pass would see a change that did not happen.

### A new head

When the head differs from the stored one, Sortie stores it, which lifts the mark of the old head. Then it clears what it concluded about the old head: the backoff, the last check result, and a standing escalation. The watch window starts again. The log says `CI reaction head changed`.

A new head starts no run by itself. A fix follows only if the checks of the new head fail.

Database errors are handled by direction:

- **The stored head cannot be read.** The pass goes on and detects no change, because a database error must not renew the tries.
- **The new head cannot be written.** The pass stops and looks again later. If it went on, every later pass would see the same change again, and the window would never elapse.

### Who moved the head

A new head renews the tries only when it is certainly not Sortie's own work. Otherwise a fix that pushes a red commit would earn itself the next one without end.

Sortie answers `not_orchestrator` when no agent run of the issue can have made the change: the issue has no running session, no queued retry, and no claim, and no agent run of it ended since the last head was recorded. Rows with the status `ci_failed` are not agent runs. In all other cases the answer is `unknown`, and there is no third answer. The log field is `attribution`.

The answer is also `unknown` when:

- no head has been recorded by this process, as at the first pass, after a restart, or when a watch returns after its queued fix was dropped
- run history cannot be read

An escalation restored at startup is the exception after a restart: its time stands in for the time of the recorded head.

With `not_orchestrator` the count of CI fixes starts again at zero, except while a handoff hold exists. The [merge conflict reaction](merge-conflict.md#tries-and-the-conflict-episode) uses the same answer.

## What each status does

| Status | With `hold_handoff` off | With `hold_handoff` on |
| --- | --- | --- |
| `failing` | A check failed or timed out | A required check failed or timed out |
| `passing` | Every check finished, and none failed or was canceled | The required checks passed |
| `pending` | Otherwise, also when nothing was reported | Otherwise |

The left column is the verdict of the [CI status provider](../trackers/forge-contract.md), the right one the [verdict on the checks](../orchestration/handoff-hold-checks.md#verdict-on-the-checks) of the pull request.

- **Passing.** The count of CI fixes starts again at zero, a standing escalation ends, and the label of a handoff hold is removed. If triage had asked for the escalation, the mark of the head is lifted too, so the next failure on it reaches triage again. The watch goes on, so a later commit is still observed.
- **Pending.** Look again later.
- **Failing.** The steps below.

After a handoff hold that ended with `commit_missing`, a passing status of the same head ends and removes nothing.

## A failing status

These steps run in order, and the first that applies ends the pass:

1. **An escalation stands.** Record the check and look again later. Nothing starts, no row is added to run history, and no label is set again. The exception is a [raised `max_retries`](#escalation-of-a-ci-failure).
2. **The issue is parked or at a per-issue budget.** Wait as `parked` or `budget`, and restart the watch window.
3. **The retry slot is taken, or a run of the issue is active** while `tracker.handoff_state` is set. Wait as `retry_slot`. No row is added and no try is used, so a fix that is already queued cannot cost a second try.
4. **Triage.** The [triage command](triage-command.md) decides first, when one is configured.
5. **Add a run history row** with the status `ci_failed`. Then escalate if `max_retries` CI fixes have been used. Otherwise count one more and start a fix.

`max_retries` counts the fixes that were started, so `0` starts none and escalates at the first failure.

The row counts against `agent.max_sessions`, so a fix held at that limit needs [more room than one session](waits.md#a-ci-fix-and-agentmax_sessions).

### The CI fix run

The fix uses the retry machinery with a fixed delay of one second in place of the retry backoff. When the head is marked, and when a try comes back, is in [Reaction watch](watch.md#while-a-fix-is-queued-or-running).

Every turn of the run gets the checks and the log excerpt in the variable [`ci_failure`](../configuration/reaction-prompts.md#ci_failure) of its prompt.

## Log excerpt

The excerpt gives the agent the part of the log that shows the failure, without the whole log. It is the output of the failing step of the first failing check that has a log. With `hold_handoff` on, a required check comes first. When the step cannot be located, it is the end of that check's job log.

An excerpt from a log opens with one line that says what follows:

| Line begins with | Meaning |
| --- | --- |
| `[sortie] Output of the failing step "<name>"; output from` | Only the failing step. |
| `[sortie] Output of the failing step "<name>", mixed with output` | Other steps ran at the same time. |
| `[sortie] The failing step could not be located, so` | The last lines of the job log. |
| `[sortie] The failing step could not be located and the job log was not read to its end` | The last lines that were read. |

Gitea and Forgejo give the text of a commit status and not a log, so their excerpt has no such line.

**Size.** At most `max_log_lines` log lines, plus up to three lines that start with `[sortie]`. A failing step that is longer keeps its opening lines that show the command, at most a fifth of the limit, and its last lines. A line such as `[sortie] 120 lines omitted.` stands for each part that was cut. The step ends at the line where it reaches the runner's error, so later steps that ran in the same second are left out.

**Reading.** At most 16 MiB of a log are read. A line is cut at 4,096 bytes. Escape sequences and control characters are removed from each line, and a line that is then empty is dropped.

**Secrets.** A build script can print a secret into its log, so an excerpt is neither stored nor served, see [Result of the checks](../trackers/forge-contract.md#result-of-the-checks). An adapter MUST keep an excerpt within `max_log_lines` and SHOULD remove ANSI escape sequences.

## What ends the watch

The [window](watch.md#watch-window-watch_window_ms), a hold that outlasts the workspace retention, a terminal issue, and a stage hop end a watch of any fix kind. A `ci` watch also ends, with its count of fixes, when:

- the pull request is merged. Sortie tests this before it tests for a close, because a forge can report a merged pull request as closed too.
- the pull request is closed without a merge. The exception is an [escalation with the trigger `pull_request_closed`](../orchestration/handoff-hold-end.md#a-pull-request-closed-without-a-merge).
- the forge does not find the pull request.

The log says `ci watch ended: pull request merged`, `ci watch ended: pull request closed without merging`, or `ci watch pull request not found, dropping`. The stored head stays whatever ends the watch.

Another failed read of the pull request or its checks ends nothing. It logs `ci mergeability fetch failed, retrying with backoff` or `ci status fetch failed, retrying with backoff`.

## Escalation of a CI failure

An escalation begins when `max_retries` fixes were used and the checks fail again, when triage answers `escalate`, or at the [end of a handoff hold](../orchestration/handoff-hold-end.md#how-a-person-is-told). The watch goes on, so that a check that turns green or a new head settles the matter without a person. Every fact that ends a CI escalation is in [What ends an escalation](escalation.md#what-ends-an-escalation).

When a reload raises `max_retries` above the fixes used, the next failing status ends an escalation whose trigger is `budget_exhausted`, and the same pass goes on with the failure.

The count of fixes is kept while the escalation stands, because it guards against Sortie's own next fix. It goes when a person answers. Kept longer, it would escalate the first failure of the next run without a fix.
