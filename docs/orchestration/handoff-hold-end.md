# End of a handoff hold: reasons, handoff, and what is left for a person

A [handoff hold](handoff-hold.md) usually ends with a handoff. A handoff at the end of a hold always carries a reason, because a person who finds the issue in the handoff state must be able to see whether its checks passed. This document has the reasons and their texts, the write, and the label and escalation that stay when a person is needed. What leads to each reason is in [Check of a held head](handoff-hold-checks.md#check-of-a-held-head).

## Reasons a hold ends with

A hold that ends with one of these reasons writes the handoff state, except for `moved`, where a person has written it. Ends without a reason are under [Runs that end the hold without a handoff](handoff-hold.md#runs-that-end-the-hold-without-a-handoff), [A person's move](handoff-hold.md#a-persons-move), and [What each tick does](handoff-hold.md#what-each-tick-does). The reason is stored with the [issue outcome](issue-outcome.md) and served as `handoff_checks.reason`.

| Reason | Needs a person | When |
| --- | --- | --- |
| `passed` | No | Every check finished and none failed. |
| `no_checks` | No | No check reported, and two minutes had passed or the limit ran out. |
| `optional_not_passed` | No | The required checks passed. An optional check failed with no fix left, or was unfinished at the limit. |
| `other_app_failed` | Unless the required checks passed | The aggregate failed and no visible check did. |
| `other_apps_unreadable` | No | No visible check failed, and the token cannot read the checks of other apps, or a required check is not among the visible ones. |
| `merged` | No | The pull request was merged. |
| `switched_off` | No | The hold was turned off, or Sortie runs without what a hold needs. |
| `moved` | No | A person moved the issue to the handoff state first. |
| `limit_reached` | Yes | The checks did not pass, or could not be read, within the limit. |
| `fixes_used_up` | Yes | A required check fails after the allowed CI fixes, or on a commit that a fix had already answered before the hold began. |
| `fix_refused` | Yes | A required check fails, and a session, token, or cost limit allows no further CI fix. |
| `triage` | Yes | The [triage command](../reactions/triage-command.md) answered `escalate` for a failed check. |
| `merge_conflict` | Yes | A conflict keeps the checks from starting, and nothing will resolve it or it still stood at the limit. |
| `checks_unreadable` | Yes | The forge refused to show the checks, twice in a row, and named the missing right. |
| `commit_missing` | Yes | The pushed commit did not appear on the pull request within two minutes. |
| `pull_request_closed` | Yes | The pull request was closed without a merge. |

`other_app_failed` and `other_apps_unreadable` occur on GitHub, with a token that cannot read check runs.

### Text of each reason

The text is made when the hold ends and stored with the outcome. Notifications and status sentences quote it. A later change of the limit does not change a stored text, also over a restart. A later CI escalation of the issue has a text of its own: after a restart, the stored text goes to the restored escalation only when the outcome and the escalation have the same time to the second. Commits, check names, and the permission stand between backticks.

| Reason | Text |
| --- | --- |
| `passed` | Every required check passed on commit {commit}. |
| `no_checks` | No checks reported on commit {commit}. |
| `optional_not_passed` | The required checks passed on commit {commit}. {checks} did not pass. |
| `other_app_failed` | A check of another app failed or was canceled on commit {commit}. This token cannot show which one. |
| `other_apps_unreadable` | The visible checks passed on commit {commit}. This token cannot read the checks of other apps. |
| `merged` | The pull request was merged. |
| `switched_off` | The hold was switched off before the checks finished. |
| `moved` | Someone moved the issue before its checks passed. |
| `limit_reached` | {checks} did not pass within {limit} on commit {commit}. |
| `fixes_used_up` | {checks} did not pass on commit {commit} after {count} CI fixes. |
| `fix_refused` | {checks} did not pass on commit {commit}, and a session, token, or cost limit allows no further CI fix. |
| `triage` | {checks} did not pass on commit {commit}, and the triage command asked for a person. |
| `merge_conflict` | A merge conflict keeps the checks from starting on commit {commit}. |
| `checks_unreadable` | Sortie cannot read the checks of this repository. The token needs {permission}. |
| `commit_missing` | Commit {commit} did not appear on the pull request. |
| `pull_request_closed` | The pull request was closed without a merge. |

- `{commit}` is the first seven characters of the commit that was read, or of the pushed commit for `commit_missing`. Without a known commit, "on commit {commit}" is left out.
- `{checks}` names the checks behind the reason, or reads "The checks" when no name is known. `{limit}` reads like `2h`.
- With one fix, `fixes_used_up` ends "after 1 CI fix". With none, it ends after the commit.
- When the last read before the limit failed, `limit_reached` reads "The checks could not be read within {limit}."
- When the required list could not be read, a reason that needs a person adds "The list of required checks could not be read, so every check counts as required."

## The delayed handoff write

```text
end(reason):
  read the issue
    no such issue: remove the hold, release the issue's runtime state, stop
    failed: look again later, stop
  if the issue is terminal: remove the hold as for a terminal issue, stop
  if the issue left the held state, or no held state is known and it is not active:
    a person's move, stop
  store the reason in the hold
  move the issue to tracker.handoff_state
    no such issue: as above, stop
    refused: announce, look again later, stop
    failed: look again later, stop
  finish(reason)

finish(reason):
  create the ci watch if the issue has none
  record the outcome handed_off with the reason, its text, the commit, and the named checks
  reset the stage hop count
  unless the reason is moved: count a successful handoff and release the issue's park
  if the reason needs a person: announce
  if the reason is passed or optional_not_passed: remove the label a hold set
  if the reason is merged: drop the ci watch
  else if the reason needs a person: leave an escalation standing on the ci watch
  start merge completion when it is configured
  remove the hold, and the issue from the issues held at a budget
```

The reason is stored before the write, so a write that timed out but took effect still delivers its reason and label on a later tick.

The write goes to the `tracker.handoff_state` that is configured when the hold ends, not to the one from its start.

**A failed write** logs `handoff transition failed, keeping the handoff held` and is repeated by the next check of the head, at most five minutes later. It starts no agent run. The checks are read again first, so the newest verdict gives the reason. The write repeats until it succeeds or a person moves the issue, also past the limit.

**A refused write** is one the tracker rejected for its credentials or its content (`tracker_auth_error`, `tracker_payload_error`). It is repeated in the same way, and announced.

### How a person is told

Sortie announces at most once per hold, also when the same head was escalated before. It sends `escalation.ci_failure` under every `escalation` value. The event becomes a comment on the issue [under these conditions](../observability/notifications.md#default-comments-without-an-entry).

Under `escalation: label` it also adds `escalation_label` and remembers it as the label of the hold, unless the read before the write already showed that label on the issue. A label or comment that fails is logged and not repeated. The dashboard shows the reason all the same.

The escalation that stays on the `ci` watch has one of these triggers:

| Trigger | After the reason |
| --- | --- |
| `budget_exhausted` | `fixes_used_up`, when no try is left |
| `triage` | `triage` |
| `pull_request_closed` | `pull_request_closed` |
| `handoff_hold` | Every other reason that needs a person |

What ends it is in [What ends an escalation](../reactions/escalation.md#what-ends-an-escalation).

### The label of a hold

Sortie removes the remembered label at the next `passing` status of the CI reaction, also after later escalations began or ended. While `hold_handoff` is on, the required checks are enough for that. After it was turned off, every check must pass. The memory is cleared only when the tracker accepts the removal, so a failed removal is tried again at the next passing check.

- When a park of the issue, or a standing escalation of another reaction, uses the same label, the label stays and only the memory is cleared.
- After an end with `commit_missing`, a passing status of the commit that the pull request still showed removes nothing and ends no escalation, because that commit lacks the work.

### A pull request closed without a merge

The escalation with the trigger `pull_request_closed` stays on the `ci` watch, so the issue keeps its label and its attention item. Each pass stops at the closed pull request before it reads the head or a check. So it starts no fix, no triage run, and no second announcement, also after `hold_handoff` was turned off.

Neither the watch window nor `workspace.retention_days` ends this escalation. The facts that do are under [A pull request closed during a handoff hold](../reactions/escalation.md#a-pull-request-closed-during-a-handoff-hold).
