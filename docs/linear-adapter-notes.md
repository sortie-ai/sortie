# Linear adapter notes

Working notes for whoever changes the Linear tracker adapter (`tracker.kind: linear`), and the meaning of the `tracker` keys for this kind. Linear has one GraphQL endpoint and real workflow states. The adapter sends its queries through the shared HTTP client. There is no GraphQL library among the dependencies, and none SHOULD be added. What every tracker adapter must do is in the [tracker contract](trackers/tracker-contract.md), and the order and confirmation of writes in [tracker-writes.md](trackers/tracker-writes.md).

## Settings

The keys are those of every tracker, described in [tracker-settings.md](configuration/tracker-settings.md). For Linear they mean:

| Key | Meaning |
| --- | --- |
| `endpoint` | `https://api.linear.app/graphql` when unset. Linear cannot be self-hosted, so another value serves tests only. |
| `api_key` | A personal API key, which begins with `lin_api_`. |
| `project` | The team key, for example `ENG`. |
| `active_states`, `terminal_states`, `handoff_state`, `in_progress_state` | Names of the team's workflow states. |
| `query_filter` | A Linear `IssueFilter` as a JSON object, see [Query filter](#query-filter). |

The key is sent in the `Authorization` header as it is. A `Bearer` in front of it is refused, and so is white space around it. `SORTIE_LINEAR_API_KEY` is only the variable name that `sortie validate` suggests, as in `api_key: $SORTIE_LINEAR_API_KEY`. It is no setting of its own.

```markdown
---
tracker:
  kind: linear
  api_key: $SORTIE_LINEAR_API_KEY
  project: ENG # the prefix in ENG-123
  query_filter: '{ "labels": { "name": { "eq": "agent-ready" } } }'
  active_states: [Todo, In Progress]
  terminal_states: [Done, Canceled, Duplicate]
  handoff_state: In Review

agent:
  kind: claude-code
  max_turns: 10
---

Fix {{ .issue.identifier }}: {{ .issue.title }}
{{ if .issue.description }}
{{ .issue.description }}
{{ end }}
```

### The team key, not a project

`tracker.project` names a team and not a Linear project. Workflow states belong to a team, and so do the numbers in `ENG-123`. A Linear project spans teams and owns neither.

### Query filter

The value is parsed as JSON and becomes part of the filter of the candidate listing, beside the adapter's own conditions for team and state. Linear requires all of them together. These values are configuration errors that stop the start:

- text that is not JSON, or JSON that is not an object;
- an object with `team` or `state` at its top level, which would replace the adapter's own conditions.

```yaml
tracker:
  kind: linear
  # Only issues with the label "Bug" and an assignee.
  query_filter: '{ "labels": { "name": { "eq": "Bug" } }, "assignee": { "null": false } }'
```

`sortie validate` does not check this filter. The filter travels in the variables of the request and never in the query text, and its map is built anew for each call, because calls run at the same time.

### Checks of `sortie validate`

These checks run without a request and never print the key. An error blocks dispatch, and a warning does not.

| Check | Severity | Reported when |
| --- | --- | --- |
| `tracker.endpoint.invalid` | error | The address is not an absolute `http` or `https` address with a host |
| `tracker.project.format` | error | The team key contains white space |
| `tracker.project.format` | warning | The team key contains a `/`, as `owner/repo` would |
| `tracker.api_key.sortie_linear_api_key_hint` | warning | The key is empty, but `SORTIE_LINEAR_API_KEY` is set |
| `tracker.api_key.sortie_linear_api_key_missing` | warning | The key is empty and the variable is not set |
| `tracker.api_key.linear_whitespace` | warning | White space stands around the key |
| `tracker.api_key.linear_prefix` | warning | The key does not begin with `lin_api_` |
| `tracker.active_states.untrimmed_element`, `tracker.terminal_states.untrimmed_element` | error | White space stands around a state name |
| `tracker.states.overlap` | warning | One name is in both lists |

White space around a state name is an error here and only a warning on the other trackers, because the start fails on such a name. Whether the key works and the states exist is checked at the start, see [States](#states).

## Errors are in the body, not in the status

Linear answers many failed requests with status 200 and a list `errors` in the body. So the adapter looks at `errors` first and at the HTTP status only when that list is absent. A new query MUST go through this check before it reads `data`. Otherwise it finds a null field and reports the wrong failure.

The rules are applied in this order:

| Sign in `errors` | Kind |
| --- | --- |
| A message that begins with `entity not found` | `tracker_not_found` |
| The code `RATELIMITED` or the type `ratelimited` | `tracker_api_error` |
| The type `authentication error`, `forbidden`, or `feature not accessible` | `tracker_auth_error` |
| The type `invalid input`, `user error`, or `graphql error`, or any other marked as a user error | `tracker_payload_error` |
| The type `internal error`, `network error`, `lock timeout`, or `bootstrap error` | `tracker_transport_error` |
| Anything else | `tracker_api_error` |

- **The message decides about "not found".** A missing entity has the same type as a wrong argument. If this rule moves behind the types, a deleted issue looks like a broken query.
- **The type decides the rest.** Several codes share one type, so the code serves diagnosis. The rate limit is the exception, because Linear reports it under the type for wrong input.
- **A feature missing from the plan is an auth error on purpose.** It means that the workspace does not pay for the feature. As an API error it would be tried again forever.

A mutation has failed when `errors` is not empty, whatever its `success` says. `success: false` without errors is `tracker_api_error`. Data that comes together with errors is never used.

### One missing issue can empty a whole answer

The `issue` field of the schema cannot be null. When one issue is missing, Linear empties the whole `data`, including the other issues asked for in the same query. So the state reads MUST NOT ask for several issues by aliases in one query. They use a filter on ids or numbers, where a missing issue is simply absent. Deleted issues are normal in these reads.

## Identifiers

An issue has a UUID, a readable key such as `ENG-123`, and a number that is unique in the team. Sortie's `id` is the UUID and its `identifier` the key. Queries and changes of one issue accept either, and the adapter passes on what it was given.

The issue filter has no field for the key. To read states by key, the adapter takes the number after the last hyphen and filters by these numbers and the configured team. A key without a number at its end is skipped. The team part of the key is not read, because every key Sortie passes belongs to the configured team.

Both state reads ask for at most 50 issues in one request.

## States

A team's states have names, and each has a fixed category: `triage`, `backlog`, `unstarted`, `started`, `completed`, `canceled`, or `duplicate`. Sortie works with the names and keeps their spelling. The category selects nothing, because several states of a team can share one.

At the start the adapter checks the key, then reads the team's states once:

- An unknown team, or a name in `active_states`, `terminal_states`, or `handoff_state` that the team does not have, stops the start.
- An active state in a category that closes the issue logs the warning `active state has terminal category`. The opposite logs `terminal state has non-terminal category`. Neither stops the start.
- The spelling of every state is remembered.

**Every listing sends the remembered spelling.** Linear's filter compares names with their letter case and has no other way. A name in another case would find no issue, without an error. The state lists follow a reload, but the remembered spellings do not: a state created after the start is sent as configured, and a name unknown to the team is no longer refused.

A move needs the id of the target state. The adapter [looks the name up](trackers/tracker-writes.md#state-transitions) in the query that also reads the issue, and in the team of that issue. This keeps it right in a workspace with several teams.

## Writes add and remove, they never replace

The input for changing an issue has a field that replaces a whole collection, and a pair of fields that add and remove. The adapter uses only the pair. A replacement would need all current members first. They come in pages, and a write after the first page would delete the rest.

Before you write to another collection, look for its `added` and `removed` fields in the schema. If there is none, read all pages first.

A comment is posted as Markdown, exactly as given. An address of an issue or a person in it stays a plain link. Linear's editor makes an interactive mention only while a person types, so never write a comment that needs one.

Sortie's writes start the webhooks and automations of the workspace like any other change.

## Labels

Linear attaches a label by its id, so `add_label` first looks the name up, ignoring letter case. A label of the configured team comes before one of the workspace, and labels of other teams are ignored. When none exists, the adapter creates one for the issue's team, because labels of the workspace often need more rights.

- **Compare `tracker.project` with the team's key, not with its id.** The label's team object has both. A comparison with the id never matches, and every label of the team is then silently passed over in favor of one of the workspace. A test with workspace labels only does not notice.
- **Somebody else can create the label at the same moment.** After a create that fails as invalid, the adapter looks the name up once more, and reports the first error only when it still finds nothing.
- **A key with all needed scopes can still be refused.** A setting of the team decides whether all members or only owners may create labels. The refusal is `tracker_auth_error`. Change that setting, or create the label once by hand.

`remove_label` takes the ids from the labels of the issue, never from a search by name. Linear can have a label of the team and one of the workspace with the same name, and the search could return the one the issue does not carry. All matching labels go in one request.

Both changes return up to 50 labels of the issue. When there are more, the answer confirms nothing, and the adapter reads the labels instead.

### Single-select label groups

A label group can allow one of its labels per issue. A group counts as such unless its type is `multiSelect`. Linear does not document what happens when an issue already has another label of the group: it may replace that label, refuse the change, or accept it and do nothing.

So the adapter tries the plain addition first. When the label is not on the issue afterward, whatever the answer was, it reads the issue's labels, removes the others of the group, and adds the label again. If the last request fails, the issue has none of the group's labels, and the error is returned.

## Paging

Lists are connections with a cursor. One loop reads the listings, the comments, and the labels of an issue to the end. The states of the team and the search for a label by name read one page of 50, so a configured state beyond it stops the start as unknown. A cursor is passed back unchanged. Its form differs even inside one response, so never build or parse one.

- **A next page without a cursor is `tracker_missing_end_cursor`.** Ending the loop there would lose data without a sign.
- **The loop can start from a cursor.** The direct read of an issue brings its first page of comments along, and the loop continues from there. A change that starts it from the beginning would return these comments twice, and a test with one page would not notice.
- **The order of the server is only a hint.** The adapter sorts comments by time itself, because Linear returns the newest first. It does not sort candidates, which is the orchestrator's task.

### Labels and blockers inside an issue

The listings, the direct read, and the read of states with labels bring the first 25 labels of each issue. The listings and the direct read also bring the first 25 relations.

An issue with more labels gets the others from a separate query, which starts from the cursor. If that fails, the whole read fails, because a missing label could hide a stage label from dispatch.

More relations are not read. The adapter logs the warning `nested connection truncated` and marks the blockers as incomplete, which [holds the issue](orchestration/blockers.md#which-trackers-report-blockers).

### Changes of comments

The change read filters by update time and starts 30 seconds before the last point. Linear stamps a comment before it is stored, 14 to 170 ms earlier in our measurements, so a comment could otherwise fall between two reads. With fewer than 50 changed comments it costs one request. The result can hold comments nobody edited, for example those of a resolved thread.

## Fields

- **Priority**: `0` means "no priority" and becomes null, like null itself. The levels 1 to 4 are Urgent, High, Medium, and Low. Linear does not send these names as a list, so the adapter holds them.
- **Branch name**: `branchName`, always present. Its form is a template of the workspace, by default with the user's handle in front, so never parse it.
- **Assignee**: the display name, else the name, else the email. Only people are assignees. Linear reports agents in other fields, which the adapter does not read, so an issue that only an agent works on has no assignee.
- **Blockers**: relations of the type `blocks`, read from the side of the blocked issue. The source of the relation is the blocker.
- **Text**: descriptions and comments are Markdown and pass unchanged.
- **Issue type**: always empty, because Linear has none.

### Authors of comments

| The comment has | Identity | Kind |
| --- | --- | --- |
| A user that is an app | The user's id | `bot` |
| A user and a bot actor | The user's id | `app`: an app acted for a person |
| Any other user | The user's id | `person` |
| An external user | The external user's id | `external` |
| Only a bot actor | The actor's id, empty when it has none | `bot` |
| None of these | Empty | Empty |

The name to show comes from the user, else from the bot actor. A comment by an external user through a bot actor therefore shows the name of the bot.

## Rate limits

No limit is in the code, and none SHOULD be added. Linear sets the number of requests by the number of paid seats, so a published figure or the one of a test workspace fits no other workspace. Only the headers of a response tell the limit.

- **The limit belongs to the person, not to the key.** All keys of one person share it.
- **There is a second budget for complexity.** A header gives the cost of the query just made. The published formula is an upper bound, because it counts the page size asked for and not the rows returned. Do not shrink a page because of the formula.
- **The adapter only watches.** When no request is left, it logs the warning `rate limit exhausted`.
- **Reset times are in milliseconds.** Divide by 1000 before you compare them with a Go time.

## Testing a change

The live suite runs with `SORTIE_LINEAR_TEST=1` and is skipped without it. It needs `SORTIE_LINEAR_API_KEY` and `SORTIE_LINEAR_TEAM_KEY`. `SORTIE_LINEAR_ENDPOINT` and `SORTIE_LINEAR_ACTIVE_STATES` are optional. A key for this one team that may read, write, and create comments is enough, except for creating a label.

The team needs states for the configured active, terminal, and handoff names, and an issue with a label, a comment, a blocking relation, and a sub-issue. The tests undo their writes, apart from one comment with a timestamp.

For schema, filter fields, and values, ask the endpoint by introspection. It is right even where the documentation is not.
