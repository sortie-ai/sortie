# Issue outcome: how the latest work on an issue ended

The issue outcome is Sortie's record of how the latest work on an issue ended: handed off, merged, or in a terminal state. It exists because the tracker alone does not say this. An issue in a terminal state, for example, no longer shows which pull request was merged.

There is at most one record per issue. It holds the current state and no history. Sortie stores it, replaces or keeps it as new observations arrive, and deletes it when a poll tick picks the issue up again. An issue without a record has no observed ending, and every reader treats it that way.

## What a record holds

| Field | Set for | Value |
| --- | --- | --- |
| `kind` | every record | `handed_off`, `merged`, or `terminal` |
| `observed_at` | every record | When Sortie made or saw the ending, in UTC to the second |
| `state` | `handed_off`, `terminal` | The state the handoff wrote, or the terminal state that was read |
| `merge_reaction_kind` | `merged` | `merge` for auto-merge, `merge-completion` for merge completion |
| `pr_number`, `pr_repository` | `merged` | The pull request the reaction watched |
| `checks_*` fields | a handoff that ended a hold | Reason, commit, named checks, finished text, and whether a person is needed |
| `answered_commit` | reason `moved` | The commit for which no CI fix starts, because a person moved the issue |

`observed_at` is never a time that the tracker or the forge reports. The finished text of a [handoff hold](handoff-hold-end.md#text-of-each-reason) is stored because the limit, the number of fixes, and the missing permission it can name are stored nowhere else.

## When an outcome is recorded

The orchestrator records the outcome in the same step in which it makes the observation.

### `handed_off`

- A successful [handoff](handoff.md) at the end of a run.
- The end of a handoff hold that writes the handoff state.
- A person's move of a held issue to the handoff state, for which Sortie writes nothing. The reason is `moved`.
- With `hold_handoff` on, the normal end of a run with a pull request that finds its issue already in the handoff state. The reason is `moved` here too. It is recorded only for a run that drives the issue state, did not end `blocked`, and was not dispatched in the handoff state. A run that Sortie cancelled because of the move records nothing.

If the state is also a configured terminal state, as `tracker.no_change_state` can be, the record is `terminal`, because no person takes that issue over.

### `merged`

- Auto-merge: its merge call succeeds, the call reports the pull request as already merged, or its check finds it merged before any call.
- Merge completion: it reads the pull request as merged, with or without a merge commit.
- A terminal state that releases a watched issue whose pull request turns out to be merged ([below](#the-pull-request-is-read-before-a-release)).

### `terminal`

- The tracker state refresh finds an issue terminal that has a run, a watched pull request, a stage hop record, or a handoff hold.
- A run ends normally, without `blocked`, and its issue is found terminal.
- The retry timer finds the issue terminal.
- A park is released by a move to a terminal state.
- The direct read of a [stage hop hold](stages.md#waiting-for-the-target-label) shows a terminal state.
- Merge completion drops its entry because the issue is already terminal.

### Nothing is recorded at startup or by a sweep

The recovery of pending reactions, the startup cleanup of workspaces, and the periodic sweep record nothing. Sortie does not hold those issues any more, and a record would date an old ending at the restart.

## The pull request is read before a release

A forge can close the issue on merge, and a tracker automation can move it. The tracker then reports a terminal state before Sortie has seen the merge. Without a further read the outcome would be `terminal`, and the pull request would be lost.

So when the tracker state refresh, a handoff hold, or merge completion releases a terminal issue with a pending merge-completion or auto-merge entry, Sortie reads the pull request of that entry once:

- It is merged: the outcome is `merged`, with the kind and the pull request of the entry. Merge completion comes first when the issue has both, because it sees a merge whoever performs it.
- It is open or closed without a merge: the outcome is `terminal`.
- The read fails: the outcome is `terminal`, and Sortie logs `failed to read merge state at terminal release` at `warn`.

Without such an entry or without a configured forge, nothing is read and the outcome is `terminal`. The read changes only the outcome, never the release.

## Which record wins

One database statement decides between the stored and the new record, so there is no gap between a read and a write. "Write" replaces every field, and "keep" changes nothing.

| Stored | New `handed_off` | New `merged` | New `terminal` |
| --- | --- | --- | --- |
| none | write | write | write |
| `handed_off` | write | write | write |
| `merged` | write; keep if it ended a handoff hold | keep | keep |
| `terminal` | write | write | keep |

- A handoff normally ends work that is newer than the stored record, so it writes.
- The exception is a handoff with a `checks_reason`. Auto-merge can merge while the handoff is held, so the end of that hold concerns work that is already merged.
- A stored `merged` keeps against a second merge, so the first observer sets the kind and the time. When auto-merge and merge completion act on one tick, auto-merge runs first, and the kind is `merge`. It keeps against a terminal state, so a merged issue that then moves to its final state still names its pull request.
- A stored `terminal` keeps against another terminal read, so the time of the first read stays.

## When a record is deleted

The dispatch of a poll tick deletes the record once the run exists. Retries and reaction runs come through the retry timer and never delete it, so a CI or review fix on a handed-off issue keeps the handoff.

A running issue therefore has no outcome until something in the lists above is observed, unless it runs for a reaction or a label command after its ending.

## Failed writes

A failed write logs `failed to persist issue outcome` at `error` and changes nothing else. A later observation that the table admits writes the record.

A failed delete logs `failed to clear issue outcome` at `error`, and the earlier record stays. The next handoff replaces it, except that one which ends a handoff hold does not replace `merged`.

## Who reads it

- **The JSON API** serves it as `issue_outcome` with each run, each issue group, and the issue detail, as recorded and whatever the live state of the issue is. Its members are in [openapi.json](../openapi.json), schema `IssueOutcomeResponse`.
- **The status sentence of an ended issue** comes from the outcome and the newest run's hop decision, and says so when Sortie recorded no ending. The sentences inside `issue_outcome` come from the outcome alone and never mention a stage move that was not made. See [status sentences](../observability/status-sentences.md).
- **The start of Sortie** reads it to restore an escalation that a handoff hold left behind, and to start no CI fix for a commit that a person's move answered. See [startup and recovery](startup-and-recovery.md#recovery-of-pending-reactions).

The table is described in [tables of issue state](../storage/tables-issues.md#issue_outcomes).
