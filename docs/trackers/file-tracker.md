# File tracker: issues from a JSON file (`tracker.kind: file`)

The file tracker reads issues from one local JSON file and needs no tracker service. It serves local tests, offline work, and CI jobs that hand Sortie one piece of work: the job writes the issue to the file and runs `sortie --once`, see [once-mode.md](../orchestration/once-mode.md).

Sortie never writes to the file. Every read loads the file again, so an edit applies to the next operation. State changes, labels, and comments that Sortie or the agent writes [stay in memory](#writes-stay-in-memory).

## Configuration

```markdown
---
tracker:
  kind: file
  active_states: [To Do, In Progress]
  terminal_states: [Done]

file:
  path: issues.json
---

Fix {{ .issue.identifier }}: {{ .issue.title }}
```

| Key | Type | Default | Effect |
| --- | --- | --- | --- |
| `file.path` | string | required | The JSON file. A relative path starts at the working directory of the Sortie process. |

No `SORTIE_` variable overrides the path, but it can be written as `$NAME`. A change needs a restart. The state lists are keys of the [`tracker` block](../configuration/tracker-settings.md), as for every kind. This kind needs neither `tracker.project` nor `tracker.api_key`.

`path` belongs in the top-level `file` block. Under `tracker` it has no effect: `sortie validate` only warns `unknown key "path" in section "tracker"` and exits with 0, and the start then fails with `missing required config key: path`.

## The file

The file is a JSON array of issue objects in UTF-8. An empty array means that there are no issues. Comments, trailing commas, and a byte order mark at the start make the file unreadable.

```json
[
  {
    "id": "10001",
    "identifier": "PROJ-1",
    "title": "Implement OAuth2 login flow",
    "description": "Add OAuth2 login with SSO support for enterprise accounts.",
    "priority": 2,
    "state": "To Do",
    "branch_name": "feature/PROJ-1",
    "url": "https://tracker.example.com/PROJ-1",
    "labels": ["feature", "Auth"],
    "assignee": "alice",
    "issue_type": "Story",
    "parent": { "id": "10000", "identifier": "PROJ-0" },
    "comments": [
      {
        "id": "c1",
        "author": "bob",
        "body": "Needs SSO support for SAML providers.",
        "created_at": "2026-03-01T10:00:00Z"
      }
    ],
    "blocked_by": [
      { "id": "10002", "identifier": "PROJ-2", "state": "In Progress" }
    ],
    "created_at": "2026-02-28T09:00:00Z",
    "updated_at": "2026-03-02T14:30:00Z"
  }
]
```

### Issue fields

An issue needs `id`, `identifier`, `title`, and `state`, each a string that is not empty. Every `id` and every `identifier` MUST be unique in the file.

**The adapter checks neither rule.** An issue without one of these fields is read, but is not eligible for dispatch. With a repeated `id`, a read of one issue finds the first entry and a read of several states reports the last.

| Field | Type | When absent | Meaning |
| --- | --- | --- | --- |
| `id` | string | | Key for every lookup, compared exactly |
| `identifier` | string | | Readable key, for example `PROJ-1`; any form is accepted |
| `title` | string | | Summary |
| `state` | string | | State, kept as written and compared ignoring letter case |
| `description` | string | Empty | Body |
| `priority` | integer | None | Lower is more urgent; also the order of candidates |
| `branch_name` | string | Empty | Branch name |
| `url` | string | Empty | Link to the issue |
| `labels` | array of strings | No labels | Converted to lower case |
| `assignee` | string | Empty | Name of the assignee |
| `issue_type` | string | Empty | Type, for example `Bug` |
| `parent` | object | None | `id` and `identifier` of the parent. `{}` is not "no parent": it gives a parent with empty values |
| `comments` | array | See [comments](#comments) | Comments |
| `blocked_by` | array | No blockers | Issues that block this one |
| `created_at`, `updated_at` | string | Empty | RFC 3339 timestamps |

An unknown field is ignored. A value of the wrong JSON type makes the whole file unreadable, except for `priority`. `null` is read like an absent field everywhere.

### Priority

Only a JSON integer is a priority, `0` and negative numbers included. Everything else, such as `"high"`, `2.5`, `2.0`, or `true`, gives no priority and no error.

### Blockers

Each entry of `blocked_by` has an `id`, an `identifier`, and optionally a `state`. Sortie takes the state from the entry and does not look for the blocking issue in the file. An entry without a state counts as an open blocker, so the issue waits.

### Comments

| `comments` in the file | Listing of issues | Direct read of the issue, or of its comments |
| --- | --- | --- |
| Absent or `null` | Not fetched | No comments |
| `[]` | Not fetched | No comments |
| With entries | Not fetched | The comments, in the order of the file |

The listing never carries comments, as [the contract](tracker-contract.md#fetch_candidate_issues-the-candidate-listing) says for every kind.

| Field | Needed | Meaning |
| --- | --- | --- |
| `id` | No | Identity of the comment; derived when absent or empty |
| `author` | Yes | Name, and also the account, compared exactly |
| `body` | Yes | Text |
| `created_at` | Yes | RFC 3339 timestamp |

A comment with an author counts as written by a person. Without an author, the kind of its author is unknown. No check in the adapter enforces the needed fields when it reads an issue.

The [comment feed](../orchestration/comment-feed.md) reads comments through a stricter operation. It returns them oldest first, with ties by `id`, and every such read is a full read. It fails with `tracker_payload_error` when a `created_at` does not parse or two comments of the issue have the same `id`.

### Identity of a comment without an id

Sortie must recognize a comment it has already given to an agent, also after a restart. So a comment without an `id` gets an identity from its content: the SHA-256 digest, in lower-case hexadecimal, of the compact JSON array `[author, created_at, body, n]`, as Go's standard JSON encoder writes it. `n` counts the earlier comments of the same issue that also have no `id` and have equal author, time, and body, so two identical comments stay distinct.

The identity stays the same as long as these values do. An edit of the text therefore looks like a new comment, not like a changed one. Give a comment an `id` when it will be edited.

## Writes stay in memory

Writes live in the memory of the Sortie process. They are laid over each later read of the file, they outlast edits to the file, and a restart loses them.

- **State.** A transition replaces the state of the issue for all later reads. Any target is accepted, whether or not it is a configured state.
- **Comments.** A posted comment gets a random id, no author, and the current time. It follows the comments of the file.
- **Labels.** The adapter keeps one entry per label with its latest spelling and whether the issue carries it. Two labels are the same when they are equal ignoring letter case. A removed label of the file stays hidden until it is added again. Added labels follow those of the file, in the order of their first write.

Because of the restart, an issue that is still in an active state in the file is a candidate again after it. A job that runs `sortie --once` on the same file twice does the work twice.

A write to an issue that the file does not hold is `tracker_not_found`.

## Errors

The adapter returns `tracker_not_found` for an issue that the file lacks, and `tracker_payload_error` for everything else. The other [error kinds](tracker-contract.md#error-kinds) do not occur, because there is no network and no credential.

| Message | Cause |
| --- | --- |
| `missing required config key: path` | `file.path` is absent or empty |
| `path: expected string, got <type>` | `file.path` has another type |
| `failed to read file: <path>` | The file is missing or not readable |
| `failed to parse file: <path>` | The file is not valid JSON, not an array, or has a value of a wrong type |
| `issue not found: <id>` | No issue has this `id` |
| `label <label> is blank` | A label write with white space only |
| `comment <id>: unparseable created_at` | Read for the comment feed |
| `duplicate comment id <id>` | Read for the comment feed |

The errors about the setting stop the start, with the log message `failed to construct tracker adapter`. An error about the file does not: Sortie logs `failed to fetch candidate issues` on every poll until the file can be read. `sortie validate` does not open the file, so use `sortie --dry-run` to check it: it exits with 1 when the file cannot be read.
