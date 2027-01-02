# Issue state from labels on GitHub, Gitea, and GitLab

An issue on GitHub, Gitea, or GitLab is open or closed and has no workflow state that Sortie could read. Sortie therefore reads the state from labels: the names in `active_states`, `terminal_states`, `handoff_state`, and `in_progress_state` are label names. One shared rule serves all three forges, and an adapter MUST NOT have its own version of it.

An operator hands an issue to Sortie by putting a label from `active_states` on it. An issue without such a label is never dispatched. Jira, Linear, and the file tracker have real states and do not use this rule.

## How the state is read

A label names a state when the two are equal ignoring letter case. Labels that name no configured state are ignored.

An open issue takes the first state whose label it carries, in this order:

1. the terminal states, in the order of `terminal_states`;
2. the handoff state;
3. the active states, in the order of `active_states`.

All reads use the rule, including those of blockers. Each operation takes one snapshot of the lists when it starts. GitHub's cache keeps the labels and the closed flag of an issue, not a derived state, so an unchanged issue is also read under the lists in force.

### No state label

An open issue without any configured label has an empty state. It is never taken for the first active state, and no setting makes Sortie take every open issue.

The empty state is not active, not terminal, and not the handoff state. So the issue is no candidate, a retry does not start it again, and as a blocker it counts as open. What happens to a running issue that loses its label is in [reconciliation.md](../orchestration/reconciliation.md).

### Several state labels

An open issue with labels of more than one configured state reads the first one in the order above. Sortie logs the warning `issue carries more than one state label` with the issue, the matched labels, and the state it reads. The warning comes again only when the set of matched labels has changed since the last one, or when the issue was read in between as closed or with at most one state label.

### Closed issues

A closed issue is terminal. Its state is the first terminal label it carries, and otherwise the first entry of `terminal_states`, whatever other labels it has. An issue is closed exactly when the forge reports `closed`. Every other value counts as open.

This is why `terminal_states` MUST NOT be empty for these kinds. A configuration without an entry is refused when it loads and when it reloads.

## Candidates

The adapter lists open issues, reads the state of each, and keeps those in an active state. It filters on its own side and never asks the forge to filter open issues by the configured state labels. On Gitea and GitLab the label filter of the route requires every named label at once, while Sortie needs any of them.

Open issues without a state label are counted. The message `skipped open issues without a state label`, at level `Info`, gives the number when it differs from that of the previous listing. The first listing logs it only when it is not zero. `sortie --dry-run` shows it too.

## How a transition changes the labels

A transition reads the issue, plans its writes against one snapshot of the lists, and applies them in order. Between two writes the issue always reads its old state or the new one, and never no state. A step that fails leaves it in one of the two, and a repeated transition carries on from there.

1. A closed issue that carries a terminal label and moves to an active state is reopened first.
2. The target label is added, unless the issue carries it, and confirmed.
3. The labels of the other configured states are removed. The label that decided the old state goes last.
4. An open issue that moves to a terminal state is closed. A closed issue without a terminal label that moves to an active state is reopened.

Afterward the issue carries the labels of exactly one configured state. All other labels stay as they were. GitLab sends the label changes of steps 2 and 3 in one request, see [its notes](../gitlab-adapter-notes.md#a-transition-takes-two-requests).

These transitions are refused with `tracker_payload_error` before any write:

- a target that is not an active, terminal, or handoff state;
- the handoff state for a closed issue, because a closed issue moves only to an active or a terminal state.

`in_progress_state` uses the same steps. It is one of the active states.

## The check for missing labels

A misspelled active label would leave its issues unseen without any error. So the adapter compares the configured names with the labels that exist, at the first candidate listing and again whenever the configured names change. The check covers:

- the active states without `in_progress_state`;
- the label names that `dispatch.candidate_order` writes, patterns left out.

| Log message | Level | Meaning |
| --- | --- | --- |
| `configured active label missing from tracker labels` | Warn | An active state has no label |
| `candidate order label missing from tracker labels` | Warn | A label in the candidate order does not exist |
| `failed to read tracker labels for the active label check` | Warn | The labels were not read; this counts as a check |

The check never fails the listing. It leaves out `in_progress_state` and `handoff_state`, because Sortie writes these labels itself and a failed write reports an error. A missing active label would never surface that way.

The existing labels are those of the repository on GitHub, of the repository and its organization on Gitea, and of the project and its parent groups on GitLab. A Gitea token may be unable to read the organization's labels, see [its notes](../gitea-adapter-notes.md#organization-labels-need-a-scope).

## Labels with another meaning

A stage label selects a dispatch rule, and a parking or escalation label marks an issue for a person. None of them is a state. They are described in [stages.md](../orchestration/stages.md), [parks.md](../orchestration/parks.md), and [escalation.md](../reactions/escalation.md).
