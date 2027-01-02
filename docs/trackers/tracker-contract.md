# Tracker adapter contract

A tracker adapter connects Sortie to one issue tracker. It reads issues, states, labels, and comments, translates them to Sortie's own issue model, and performs the few writes Sortie makes. The orchestrator knows only this contract: it finds the adapter for `tracker.kind` in the adapter registry, so that no vendor name or vendor rule reaches the core.

These kinds ship: `jira`, `linear`, `github`, `gitea`, `gitlab`, and `file`. On GitHub, Gitea, and GitLab the same integration also reads pull requests and checks, as [forge-adapters.md](forge-adapters.md) describes. The traps of one service are in its adapter notes: [Jira](../jira-adapter-notes.md), [Linear](../linear-adapter-notes.md), [GitHub](../github-adapter-notes.md), [Gitea](../gitea-adapter-notes.md), [GitLab](../gitlab-adapter-notes.md). The file tracker has [a document of its own](file-tracker.md).

Other documents hold how labels become an issue state on a forge ([label-states.md](label-states.md)) and how Sortie writes labels, comments, and states ([tracker-writes.md](tracker-writes.md)).

## Rules for every operation

- **State lists are read live.** At the start of an operation that needs them, the adapter takes `active_states`, `terminal_states`, `handoff_state`, and `in_progress_state` from the orchestrator. It adds no default list. A reload of the lists therefore applies to the adapter's next operation.
- **An empty input sends no request.** An empty `active_states` gives no candidate, and an empty list of states, ids, or identifiers gives an empty result, on every kind.
- **The adapter does not retry a failed operation.** It classifies the error, and the orchestrator decides about a retry and its delay. The one exception is the [check at construction](#checks-at-construction).
- **Errors have a kind.** Every failure is mapped to one of the [error kinds](#error-kinds). A canceled context can come back as the plain context error.
- **Operations can run at the same time.** The poll loop, workers, and reactions call one adapter concurrently.

## Required operations

Every tracker kind implements these operations.

| Operation | Returns | Used for |
| --- | --- | --- |
| `fetch_candidate_issues` | Issues of the configured project in an active state | The poll tick, `--dry-run`, and the agent's issue search |
| `fetch_issue_by_id` | One complete issue with its comments | A due retry, and each decision that needs a direct read |
| `fetch_issues_by_states` | Issues in the given states | Nothing: no part of Sortie calls it |
| `fetch_issue_states_by_ids` | State per issue id | The check of a worker between turns, the read before a handoff, recovery of reactions, merge completion |
| `fetch_issue_states_and_labels_by_ids` | State and all labels per issue id | Reconciliation, the read after the in-progress write, parked issues missing from a listing |
| `fetch_issue_states_by_identifiers` | State per readable key | Workspace cleanup, at the start and in the periodic sweep |
| `fetch_issue_comments` | All comments of one issue, oldest first | The comment feed without a change read, the release of a park, and the agent's tools |
| `transition_issue` | Nothing | Every state write, by Sortie or by the agent's tools |
| `comment_issue` | The identity of the new comment | The `tracker_comment` destination |
| `add_label`, `remove_label` | Nothing | Stage, parking, and escalation labels |

### `fetch_candidate_issues`: the candidate listing

The listing is paged to its end, up to the [page limit](#paging-and-timeouts). Comments are not read: the comment list of a listed issue is null, which means "not fetched" and not "none".

Each issue either carries its complete list of blockers or is marked as unresolved, according to what the kind declared at registration. How an unresolved list is completed is in [blockers.md](../orchestration/blockers.md).

A listing that the tracker serves from a search index can be older than a write Sortie has just made. This is the case for Jira, for GitHub with a `tracker.query_filter`, and for Gitea with a keyword filter (`q`). On Jira the reads of states by id are searches too, and can be just as old. So after a [stage hop](../orchestration/stages.md), Sortie reads the issue directly when the listing lacks the label it added.

A label that Sortie wrote MUST appear in the candidate listing and in `fetch_issue_states_and_labels_by_ids` as soon as the tracker's own read path shows it, because a [park](../orchestration/parks.md#confirmation-and-repeated-writes) is confirmed and released by these reads. This relies on successive reads of one issue never going back to an older version. A late index then only delays the confirmation or the release, and never turns one into the other.

### `fetch_issue_by_id`: the direct read

It returns the issue with all comments and, where the tracker has them, blockers and parent. An issue that does not exist is `tracker_not_found`. On a forge, some other items are [not found either](forge-adapters.md#pull-requests-among-issues).

A direct read that starts after a successful label write shows that write, unless somebody else changed the labels in between.

### Reads of states by id or key

An issue that the tracker does not return is left out of the result, and this is not an error. A failed request fails the whole read and never shows up as a missing entry. GitLab also leaves out a value that cannot be an id or key of its own. Jira does so for ids only, and Linear for keys only.

On GitHub, Gitea, and GitLab an issue can have an [empty state](label-states.md#no-state-label).

For `fetch_issue_states_and_labels_by_ids` these rules come on top:

- It leaves out an issue exactly when `fetch_issue_states_by_ids` does.
- The label set is complete. An adapter that cannot read every label of an issue fails the call.
- It sends no request that the state read would not send for the same ids, except for further pages of labels.
- On an error it returns no result at all.

What Sortie does with a read that is older than its own state write is in [reconciliation.md](../orchestration/reconciliation.md).

### `fetch_issues_by_states`

No orchestrator code and no agent tool calls this operation. Adapters have it because the interface requires it. Derive no requirement from it, and do not remove it in one adapter alone.

Matching of names differs. GitHub, Gitea, GitLab, and the file tracker ignore letter case. Jira sends each name as written and leaves the comparison to the server. Linear first looks a name up in the states of the team, ignoring letter case, and sends a name it does not find as written.

## Optional operations

An adapter implements these when its tracker can answer them. A caller asks the adapter whether it has the operation.

| Operation | Implemented by | Purpose |
| --- | --- | --- |
| `fetch_issue_comment_changes` | All kinds | Comments created or edited since an earlier read |
| `fetch_issue_blockers` | GitHub, Gitea | Blockers of one candidate |
| `comment_author_can_write` | GitHub, Gitea, GitLab | Whether a comment's author has write access to the project |
| `lookup_comment_author_kind` | GitLab | Person or bot, where a full comment read cannot tell |
| `priority_names` | Linear, GitHub | The priority names the tracker knows |
| `project_url` | All but the file tracker | The web address of the configured project |

`project_url` is built from the endpoint and the project. Linear is the exception: its adapter takes the workspace URL key from the team query it already runs, and returns no address when the answer names no workspace. Sortie serves the address as `config.tracker.project_url`, and only when it is an absolute `http` or `https` URL with a host. It removes user information, query, fragment, and a trailing slash, so an adapter need not clean its own address.

The comment operations, with their points, caches, and failures, are described in [comment-feed.md](../orchestration/comment-feed.md).

`priority_names` serves the [check of the written priority names](../orchestration/candidate-order.md#warnings), which runs after a successful candidate listing. Linear returns its fixed names. GitHub returns the names of the last field definition it read, without a request, and no answer before the first such read, which leaves the check for the next poll. A failed read counts as a check.

## The query filter

`tracker.query_filter` narrows the candidate listing and never a read by id or key. A running issue has passed the filter already. If the filter applied again, a narrower filter would hide a running session from Sortie.

The form of the filter and its checks differ per kind and are in the adapter notes. In `fetch_issues_by_states`, Jira and Linear apply the filter, Gitea and GitLab apply it to open issues only, and GitHub does not apply it.

## Normalization

The fields of an issue are in [domain-model.md](../domain-model.md). Every adapter follows these rules when it fills them:

- `labels` holds every label the issue carries, in lower case.
- `created_at` and `updated_at` are the tracker's own timestamp texts. A reader that parses them accepts RFC 3339 with optional fractional seconds, and the same form with an offset without a colon (`+0200`), which Jira sends.
- `blocked_by` names the issues that block this one. It is an empty list, never null, when there are none.
- A field the tracker does not have stays empty. An adapter invents no replacement.

### Priority and issue type per tracker

A number, a name, and an order are different facts, so an issue has a [field for each](../domain-model.md#issue). An issue without a priority has no rank.

| Tracker | `priority` | `priority_name` | `priority_rank` | `issue_type` |
| --- | --- | --- | --- | --- |
| Jira | Filled | Filled | Filled | Filled |
| Linear | Filled | Filled | Filled | Empty |
| GitHub | Null | Filled | Filled | Filled |
| GitLab | Null | Empty | Null | Filled |
| Gitea | Null | Empty | Null | Empty |
| File | Filled | Empty | Filled | Filled |

"Filled" means that the adapter passes the value on when the issue has one. What the rank of each tracker is made from is in [candidate-order.md](../orchestration/candidate-order.md#where-the-priority-rank-comes-from), and the source of a number or name in the adapter notes.

Each adapter MUST declare at registration which of the fields in this table it fills, also when it fills none. A registration without the declaration fails the adapter contract test. Configuration checks use the declaration to warn about a rule condition that can never match.

### Comments

Comments come oldest first from every operation, except that the full reads of the file tracker keep the order of the file. Their fields are in the [domain model](../domain-model.md#comment). The `id` of a comment MUST be the same in every read of the issue. `author_kind` comes from the tracker's account data and never from a pattern in the name. `created_at` MUST parse, because Sortie computes from it which comments the first run after a park release receives.

## Paging and timeouts

A network request has a timeout of 30 seconds on every kind but the file tracker, which uses no network.

| Tracker | Page size of the candidate listing | Page limit | Next page found by |
| --- | --- | --- | --- |
| Jira | 50 | None | Cursor on version 3, offset on version 2 |
| Linear | 50 | 200 | Cursor |
| GitHub | 50 | 200 | `Link` header |
| Gitea | 50 | 200 | `Link` header |
| GitLab | 100 | 200 for each served issue type | `Link` header |

At the page limit the adapter logs the warning `pagination limit reached` and returns what it has. A missing `Link` header is the normal end of a list. A missing cursor is an [error of its own](#error-kinds).

## Error kinds

| Kind | Meaning | Another try can help |
| --- | --- | --- |
| `tracker_transport_error` | The network failed, or the server answered with a 5xx status | Yes |
| `tracker_api_error` | The tracker refused for a reason that can pass, such as a rate limit, or gave an unexpected status | Yes |
| `tracker_missing_end_cursor` | A page announced a next page without a cursor; only Linear returns it | Yes |
| `tracker_auth_error` | The credential is invalid or lacks a right | No |
| `tracker_not_found` | The issue does not exist or is not visible; on GitHub, Gitea, and GitLab also the configured project | No |
| `tracker_payload_error` | The data is wrong: the response, a setting, or what a write asks for | No |
| `missing_tracker_api_key`, `missing_tracker_project` | The setting is absent at construction | No |

`tracker_payload_error` covers what a repetition cannot repair:

- a response that does not parse or lacks a required part;
- a configuration value of the wrong type or form;
- on Linear, a configured team or state that does not exist;
- a target state the tracker cannot reach;
- a blank label;
- a label write that the tracker rejects as invalid, or accepts without applying it.

The kind `unsupported_tracker_kind` is defined, but no code returns it. A start with an unknown kind fails before an adapter exists.

Error messages hold at most a short beginning of the response body, and never the credential. Keep both properties when you change a classifier.

### HTTP statuses

The HTTP adapters agree on these statuses: 400 is a payload error, 401 an auth error, 404 not found, 429 an API error, and 5xx a transport error. A status that an adapter does not name is an API error. They differ here:

| Status | Jira | GitHub | Gitea | GitLab |
| --- | --- | --- | --- | --- |
| 403 | Auth | Auth, or API at a rate limit | Auth | Auth |
| 410 | API | API; not found when one issue is read | API | API |
| 412 | API | API | Payload | API |
| 414 | API | API | API | Payload |
| 422 | API | Payload | Payload | Payload |

Linear reports most errors inside a response with status 200. [Its notes](../linear-adapter-notes.md#errors-are-in-the-body-not-in-the-status) have the mapping.

### What the orchestrator does on an error

A failed read does not stop Sortie. What follows is described with each read: the [candidate listing](../orchestration/polling-and-selection.md#the-poll-tick-in-order), the [state refresh of running issues](../orchestration/reconciliation.md#state-refresh), and the [workspace cleanup at the start](../orchestration/workspaces.md#at-the-start).

Neither does a failed write. What follows from it is described with [each write](tracker-writes.md#where-each-write-is-described).

## Credentials and project

The adapter reads `tracker.endpoint`, `tracker.api_key`, and `tracker.project`, which [tracker-settings.md](../configuration/tracker-settings.md) describes. The default address, the header that carries the key, and the form of the project differ per tracker: see the notes for [Jira](../jira-adapter-notes.md#credentials), [Linear](../linear-adapter-notes.md#settings), [GitHub](../github-adapter-notes.md#settings), [Gitea](../gitea-adapter-notes.md#settings), and [GitLab](../gitlab-adapter-notes.md#settings).

### Checks at construction

Linear, Gitea, and GitLab check the credential and the project against the service before the first poll, so a wrong setting stops the start instead of failing every poll. Linear and GitLab read the configured states or labels as well. An error that another try can help is repeated after 1, 2, and 4 seconds. Any other error fails at once.

Jira and GitHub send nothing at construction. A wrong token shows up as a failed candidate listing.

### Offline checks

`sortie validate` runs the kind's own checks without a request, except for the file tracker, which has none. A check that repeats a rule of the constructor MUST call the same code as the constructor, so that the two cannot disagree. No check message contains `tracker.api_key`, and none repeats an endpoint as written, because an address can hold a password.

A kind that derives state from labels requires a non-empty `tracker.terminal_states`. The reason is in [label-states.md](label-states.md#closed-issues).
