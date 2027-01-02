# Tracker settings: the `tracker` block

The `tracker` block connects Sortie to the issue tracker and names the states that drive its work: which issues it may start, which are finished, and which state it writes. This page describes the keys that all trackers share. What a key means for one tracker, such as the form of `project`, is in its adapter notes: [Jira](../jira-adapter-notes.md), [Linear](../linear-adapter-notes.md), [GitHub](../github-adapter-notes.md), [Gitea](../gitea-adapter-notes.md), [GitLab](../gitlab-adapter-notes.md), or [File tracker](../trackers/file-tracker.md).

```yaml
tracker:
  kind: jira
  endpoint: https://mycompany.atlassian.net
  api_key: $SORTIE_JIRA_API_KEY
  project: PROJ
  query_filter: "labels = 'agent-ready'"
  active_states: [To Do, In Progress]
  terminal_states: [Done, Won't Do]
  in_progress_state: In Progress
  handoff_state: Human Review
```

## Connection and selection

Sortie reads all keys of this table once, when it starts. A change needs a restart, also when it comes from the `.env` file. Until then the JSON API shows the `kind` and `project` the tracker was built with.

| Key | Type | Default | Values | Environment variable | Effect |
| --- | --- | --- | --- | --- | --- |
| `kind` | string | required | `jira`, `linear`, `github`, `gitea`, `gitlab`, `file` | `SORTIE_TRACKER_KIND` | Selects the tracker. |
| `endpoint` | string | depends on the tracker; required for `jira` and `gitea` | A URL | `SORTIE_TRACKER_ENDPOINT` | Address of the tracker's API. |
| `api_key` | string | required, except for `file` | A token | `SORTIE_TRACKER_API_KEY` | Credential for every request. |
| `project` | string | required, except for `file` | Project key, team key, or `owner/repo` | `SORTIE_TRACKER_PROJECT` | The project whose issues Sortie reads. |
| `query_filter` | string | empty | A query in the tracker's language | `SORTIE_TRACKER_QUERY_FILTER` | Narrows the issues that are candidates. |
| `issue_types` | list of strings | `[issue]` | `issue`, `incident`, `test_case`, `task` | none | Work item types to read. GitLab only. |
| `api_version` | string | `"3"` | `"2"`, `"3"` | none | REST API version. Jira only. |

- **`api_key`.** A reference to an unset variable counts as a missing key. Sortie masks the value in its log, see [Security](../security.md).
- **`query_filter`.** Sortie hands the text to the tracker adapter without reading it, and the adapter adds it to its own conditions. Which reads it narrows is in [The query filter](../trackers/tracker-contract.md#the-query-filter).
- **`issue_types`.** An unknown value fails the preflight under the check `tracker.issue_types.invalid`. Other trackers ignore the key.
- **`api_version`.** Write the value in quotes. A bare `3` works, but `sortie validate` warns `type_mismatch`. Other trackers ignore the key.

## States

| Key | Type | Default | Values | Environment variable | A change applies | Effect |
| --- | --- | --- | --- | --- | --- | --- |
| `active_states` | list of strings | empty | State names | `SORTIE_TRACKER_ACTIVE_STATES` | At the next tick | Sortie starts only issues in these states. |
| `terminal_states` | list of strings | empty; required for `github`, `gitea`, `gitlab` | State names | `SORTIE_TRACKER_TERMINAL_STATES` | At the next tick | An issue in one of these states is finished. |
| `in_progress_state` | string | none | One of `active_states` | `SORTIE_TRACKER_IN_PROGRESS_STATE` | At the next run attempt | State Sortie writes when a run begins. |
| `handoff_state` | string | none | A state in neither list | `SORTIE_TRACKER_HANDOFF_STATE` | At the next end of a run | State Sortie writes after a successful run. |
| `no_change_state` | string | the value of `handoff_state` | `handoff_state` or one of `terminal_states` | `SORTIE_TRACKER_NO_CHANGE_STATE` | At the next end of a run | State after a run that declared that nothing needed a change. |
| `handoff_evidence` | string | `observed` | `observed`, `strict`, `off` | none | At the next run attempt | How much evidence of work a handoff needs. |

State names are compared without regard to letter case. On GitHub, Gitea, and GitLab they are [labels](../trackers/label-states.md). The three keys that name a state to write need a token that may change issues.

### State lists

No tracker supplies a default list. The lists in the file, or their overrides, are the only source.

- **Both lists empty** is an error.
- **An empty `active_states`** beside a filled `terminal_states` is valid, but Sortie starts no issue. `sortie validate` warns `tracker.active_states.empty`.
- **An empty `terminal_states`** is an error for `github`, `gitea`, and `gitlab`, because a closed issue there reads as the first entry of the list.
- **A blank entry** is an error, because it would match an issue that has no state.
- **Not a list**, such as `active_states: To Do`, reads as an empty list, with the warning `type_mismatch`.

These errors refuse the whole load, so a reload keeps the previous configuration. The preflight alone could not guard the lists: reconciliation and the workspace sweep go on when it fails, and they would act on a wrong list.

After a reload, the tracker adapter uses the new state names from its next operation on, and Sortie's own decisions from the next tick. An operation reads the names once. A tick that overlaps a reload can therefore read an issue's state by the new lists and judge it by the old ones. The next tick corrects this.

### `in_progress_state`

Without this key, Sortie does not change the state when a run begins. The steps of the write, and what happens when it fails, are in [Run lifecycle](../orchestration/run-lifecycle.md).

The value MUST be one of `active_states`. In any other state, the next reconciliation would stop the run that had just begun. It MUST NOT be one of `terminal_states`, because a finished issue loses its workspace. It MUST differ from `handoff_state`, because one marks the beginning and the other the end.

### `handoff_state`

Without this key there is no handoff, and Sortie continues an issue that is still active. [Handoff](../orchestration/handoff.md) describes when the state is written.

The value MUST NOT be one of `active_states`, because Sortie would start the issue again at once. It MUST NOT be one of `terminal_states`, because the issue can still return to work.

The key is required in these cases:

- a dispatch rule carries `next`, because a [stage](../orchestration/stages.md) without a hop ends in this state;
- [`hold_handoff`](../orchestration/handoff-hold.md) is `true` in a `reactions.ci_failure` block that names a provider. A held handoff writes the state that is configured when the hold ends;
- [`reactions.merge_completion`](../reactions/merge-completion.md) names a provider.

### `no_change_state`

An agent declares through the [status file](../agents/status-file.md) that the result already existed. Without this key, such a run moves the issue to `handoff_state` like any other.

The key requires `handoff_state`, because a declared run writes nothing where no handoff exists. It is the only state Sortie writes at the end of a run that may be terminal. A terminal state ends the issue: no reaction then works on a pull request that the run left behind.

### `handoff_evidence`

This key decides whether a run may hand off when it left no sign of work, or when Sortie cannot tell. What each value permits is in [Policy](../orchestration/handoff.md#policy), and what counts as work is in [Evidence of work](../orchestration/handoff.md#evidence-of-work).

The value is compared as written, so a `$VAR` reference or another letter case is an error.

## Deprecated comment keys

`tracker.comments` holds `on_dispatch`, `on_completion`, and `on_failure`. They still work, and each one that is `true` draws an advisory. [Notifications](../observability/notifications.md#deprecated-comment-settings) says which events each key stands for and what to write in its place.

| Key | Type | Default | Environment variable | A change applies |
| --- | --- | --- | --- | --- |
| `comments.on_dispatch` | boolean | `false` | `SORTIE_TRACKER_COMMENTS_ON_DISPATCH` | To the next event |
| `comments.on_completion` | boolean | `false` | `SORTIE_TRACKER_COMMENTS_ON_COMPLETION` | To the next event |
| `comments.on_failure` | boolean | `false` | `SORTIE_TRACKER_COMMENTS_ON_FAILURE` | To the next event |

## Errors

The errors of this block have the form of every [configuration error](validation.md#form-of-configuration-errors). `<key>` stands for `handoff_state`, `no_change_state`, or `in_progress_state`.

| Setting | Message | Cause |
| --- | --- | --- |
| A text key | `expected string, got <type>` | Another type, such as a number, a list, or a date without quotes |
| `tracker.<key>` | `must not be empty` | An empty text. Leave the key out to switch it off. |
| `tracker.<key>` | `resolved to empty (check environment variable)` | The `$VAR` reference gives an empty text |
| `tracker.handoff_state` | `"<value>" collides with active state "<state>"`, or `terminal state` | The state is in a list |
| `tracker.in_progress_state` | `"<value>" is not in active_states; reconciliation would immediately cancel the worker` | The state is missing from the list |
| `tracker.in_progress_state` | `"<value>" collides with terminal state "<state>"`, or `handoff_state` | The state has another role |
| `tracker.no_change_state` | `requires tracker.handoff_state; a declared run performs no transition where no handoff path applies` | `handoff_state` is not set |
| `tracker.no_change_state` | `"<value>" must equal tracker.handoff_state or name a member of tracker.terminal_states` | Any other state |
| `tracker.handoff_evidence` | `must be one of observed, strict, or off` | Another value |
| `tracker.terminal_states` | `must name at least one state for tracker kind "<kind>": a closed issue reads as its first entry` | An empty list on a tracker that needs one |
| `tracker.active_states[<i>]`, `tracker.terminal_states[<i>]` | `needs a state name with a character other than white space` | A blank entry |
| `tracker.comments`, `tracker.comments.<name>` | `expected map, got <type>`, `expected bool, got <type>` | Another type |

Two empty lists are reported without a setting: `tracker.active_states and tracker.terminal_states are both empty; at least one must be configured`.

A missing `kind`, `api_key`, or `project` passes the load and fails the [dispatch preflight](validation.md#dispatch-preflight), which also runs the checks of the tracker adapter.
