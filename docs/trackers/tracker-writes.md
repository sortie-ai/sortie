# What Sortie writes to a tracker

Sortie moves an issue to another state, adds and removes labels, and posts comments. It does this only to report an event that it observed itself: a run started, a run ended, a pull request was merged. It never writes a judgment about the work. Whether a pull request that was closed without a merge means "done" or "abandoned", for example, is a decision for a person or for the agent.

Any other change to an issue belongs to the agent, which uses the tracker tools in [tools.md](../agents/tools.md). A successful run often ends in the handoff state, for example `Human Review`, and not in a terminal state.

## Where each write is described

This document says what is written and how a write is confirmed. The conditions are in the documents linked here.

| Write | Setting that names it | When |
| --- | --- | --- |
| State: in progress | `tracker.in_progress_state` | At dispatch, see [run-lifecycle.md](../orchestration/run-lifecycle.md) |
| State: handoff | `tracker.handoff_state`, or `tracker.no_change_state` | After a run, see [handoff.md](../orchestration/handoff.md) and [handoff-hold.md](../orchestration/handoff-hold.md) |
| State: after the merge | `reactions.merge_completion.target_state` | See [merge-completion.md](../reactions/merge-completion.md) |
| Label: next stage | `stage` of a dispatch rule | In place of the handoff, see [stages.md](../orchestration/stages.md) |
| Label: parked | `reactions.review_comments.escalation_label` | When an issue is parked, see [parks.md](../orchestration/parks.md) |
| Label: escalation | `escalation_label` of a reaction | See [escalation.md](../reactions/escalation.md) |
| Comment | The `tracker_comment` destination | On each subscribed event, see [notifications.md](../observability/notifications.md#comments-on-the-issue-tracker_comment) |

Sortie writes no other state. Each state is one name from the configuration.

No label Sortie applies through `add_label` is a state. Such a label does not make an issue active or terminal, and it has no effect on reconciliation, on workspace cleanup, or on concurrency limits per state. A stage label does select a dispatch rule. On GitHub, Gitea, and GitLab a state write changes labels too, which is a separate mechanism: see [label-states.md](label-states.md#how-a-transition-changes-the-labels).

## State transitions

`transition_issue` moves one issue to one named state.

| Tracker | How the move is made | Target cannot be reached |
| --- | --- | --- |
| Jira | The first transition the issue offers whose target status has the name | No offered transition leads there |
| Linear | The state of that name in the issue's team; any state can follow any other | The team has no such state |
| GitHub, Gitea, GitLab | Labels, and closing or reopening the issue | See [label-states.md](label-states.md#how-a-transition-changes-the-labels) |
| File | In memory only | Never: the target is not checked |

Jira and Linear ignore letter case in the name. A target that cannot be reached is `tracker_payload_error`.

## Label writes

`add_label` adds one label and removes no other. The only exception is a Linear label in a single-select group, which replaces the group's other label. `remove_label` removes every label that names the given one, and no other label.

A stored label names the given label when the two are equal ignoring letter case. An issue with both `Stage-Plan` and `stage-plan` has neither after `remove_label("stage-plan")`. The given label is compared as written, without trimming. The removal of a [command label](../reactions/label-commands.md) from a pull request is another operation: on Gitea and GitLab it trims the configured name first, and on GitHub it does not. A label of white space only is refused with `tracker_payload_error` before any request.

### A success is confirmed, never assumed

A returned success means that the issue's labels, as the tracker reports them after the write, show the result. The status code alone proves nothing. GitHub answers 404 both for a label that is already gone and for a missing issue, and GitLab answers 200 to an edit that the token may not make.

All adapters use one shared mechanism:

1. `remove_label` reads the issue's labels. When none matches, it succeeds without a write. When this read fails, its error is returned and nothing is written.
2. The write is sent. It names the labels to add or remove, each removal by its stored spelling or id.
3. When the response lists the issue's labels and shows the result, the write has succeeded. Otherwise the labels are read again, and that read decides.

| Outcome of the write | Confirming read shows | Result |
| --- | --- | --- |
| Accepted | The result | Success |
| Accepted | No change | `tracker_payload_error` |
| Removal rejected as not found or invalid | The label is gone | Success |
| Removal rejected as not found or invalid | The label is still there | The rejection |
| Accepted, or removal rejected as not found or invalid | The read itself fails | The error of the read, for example `tracker_not_found` when the issue is gone |
| An add that failed, or a removal that failed in any other way | Not read | The error |

Jira answers a label edit without a body, so there every accepted write is followed by a read. A Linear label in a single-select group needs further steps, see [its notes](../linear-adapter-notes.md#single-select-label-groups).

### Only additions and removals

An adapter MUST NOT use the form of a tracker's route that replaces the whole label set. That form would drop a label a person adds between the read and the write.

No adapter accepts a label write and records nothing, and none keeps labels of its own that a read returns in place of the tracker's. The file tracker keeps label writes in memory, and there this memory is the tracker, see [file-tracker.md](file-tracker.md#writes-stay-in-memory).

## Comments

`comment_issue` posts a text as a new comment and returns the comment's identity. The adapter converts the text to the tracker's format where that is needed: Jira Cloud gets one paragraph for each line, and every other tracker gets the text as it is.

Every comment Sortie posts is an event that the `tracker_comment` destination received. What its text may reveal to readers outside the deployment is in [What a comment may reveal](../observability/notifications.md#what-a-comment-may-reveal).

### Comment identity

The identity is the `id` that every later read of the issue gives for the same comment. Sortie recognizes its own comments by it, by exact comparison with [the record of posted comments](../observability/notifications.md#the-record-of-posted-comments).

- It comes from the response to the create request. The adapter sends no second request and no search for it.
- A response without an identity is `tracker_payload_error`, also when the comment exists. On GitLab it can mean that the text held only commands and no comment was made, see [its notes](../gitlab-adapter-notes.md#a-comment-can-run-commands).
- A failed call returns no identity. This includes a call whose response was lost after the tracker created the comment.
- GitHub gives a comment two ids. Sortie uses the decimal `id`, never the `node_id`, because every read reports the decimal one.

A comment is never posted again by the adapter, because the create request is not safe to repeat.
