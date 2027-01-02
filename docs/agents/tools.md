# Sortie's tools for the agent

Sortie offers tools that a coding agent can call while it works: to read and change tracker issues, to see its own progress and budget, to read earlier runs of the issue, and to send a message to the operator. The agent reaches them through a tool server that speaks the Model Context Protocol (MCP).

| Tool | Purpose | Registered when |
| --- | --- | --- |
| [`tracker_api`](#tracker_api) | Read and transition issues | A tracker and `tracker.project` are configured |
| [`sortie_status`](#sortie_status) | Turn, time, and tokens of this session | The workspace path is known |
| [`workspace_history`](#workspace_history) | Earlier runs of this issue | The database can be opened and the issue ID is known |
| [`cost_budget`](#cost_budget) | Spend and budget of this issue | As `workspace_history` |
| [`notify_operator`](#notify_operator) | Message to the operator | An entry of `notifications` receives `agent.message` |

`sortie_status`, `workspace_history`, and `cost_budget` read local state and call no external service. `tracker_api` and `notify_operator` call external services with credentials that Sortie holds, so they can also fail on transport, authentication, rate limits, and timeouts.

If the database cannot be opened, the tool server leaves out the tools that read it, logs the warning `failed to open read-only db for workspace_history and cost_budget`, and serves the others. The tool server does not start when the workflow file cannot be read or the tracker adapter cannot be built. A wrong `notifications` entry stops it too, see [Where an entry is built](../observability/notification-delivery.md#where-an-entry-is-built).

## Results and errors

Every tool returns the same envelope, as JSON text. On success:

```json
{"success": true, "data": {}}
```

`data` holds the tool's own object or list. On a failure such as invalid input, an API error, or unreadable state:

```json
{"success": false, "error": {"kind": "invalid_input", "message": "operation is required"}}
```

`kind` is one of the values listed for the tool, and `message` is for a reader. A tool MUST return such a failure as a normal result. Only an internal failure, such as a result that cannot be encoded, is an MCP result with `isError`.

A call to a name that is not registered gets a JSON-RPC error with the code `-32602`, not a result. The session goes on after either answer. Every adapter leaves tool calls to the tool server: no adapter routes or answers a call itself.

The tools that read local state use these kinds:

| `error.kind` | Condition |
| --- | --- |
| `state_unavailable` | The session state file is absent, a symbolic link, too large, or unreadable. |
| `state_malformed` | The state file is present but cannot be parsed. |
| `query_failed` | A database query failed. |

## Registration and the prompt

The set of tools is fixed when it is built: there is no plugin loading. A tool MUST NOT be registered after the set is in use, because readers do not lock it. A duplicate name is a programming error and stops the program.

The same set feeds the tool server and the tool list in the first prompt of a run. The prompt describes each tool with its name, description, and input schema. Both are limited to sessions that can call the tools:

- An agent kind declares the configuration format in which its runtime reads tool servers, or declares none with a reason. A kind that declares none gets neither tools nor the list. `sortie validate` then warns with `agent.kind.no_tool_channel`. The `mock` kind is the only such kind, because it launches no process.
- A session that reports at its start that its runtime cannot reach the tool server gets no list. The log has `no tool execution channel for this session, withholding tool advertisement`.

Some runtimes ask for consent before they call a tool. What a refusal means for these tools is in the [adapter contract](adapter-contract.md#permission-requests-and-requests-for-a-person).

## Delivery to the runtime

The tool server is the command `sortie mcp-server`. The worker writes its configuration once per dispatch, to `.sortie/mcp.json` in the workspace. The file names Sortie's server `sortie-tools` and gives it an environment: the issue, the workspace, the database path, the dispatch ID, the agent kind, and a copy of every `SORTIE_*` variable of the main process. That copy is how `$SORTIE_*` references in `WORKFLOW.md` resolve in the tool server, so the file holds secrets. Every tool server process of one dispatch gets the same environment.

| Launch | Who starts the server | How the runtime reaches it |
| --- | --- | --- |
| Local | The runtime | Standard input and output |
| Local, protocol runtime with HTTP support | Sortie | HTTP on a loopback port |
| Remote, over SSH | Sortie, on its own host | HTTP through a reverse forward on the session's SSH connection |

A runtime that starts a local server decides how many processes it starts and how long each lives. A runtime with one process per turn starts a new server each turn. Where Sortie starts the server, one process serves all turns of the session.

On a remote launch, the tool server works on Sortie's host, and the tools answer as on a local launch. Sortie does not send the server's environment, with the tracker credentials and the database path, to the worker host. A shared workspace directory can still expose it, because `.sortie/mcp.json` lies there: see [An agent on an SSH host](../security.md#an-agent-on-an-ssh-host). Each HTTP request MUST carry a bearer token. It authorizes only the server of its session and stops working when the session closes.

The tool server answers every MCP protocol version that its protocol library supports, so a runtime that opens with the newest one connects without falling back.

### What each kind receives

| Kind | Local launch | Remote launch |
| --- | --- | --- |
| `claude-code` | `--mcp-config` with a file derived from the generated one | The same declaration inline on the command line |
| `codex` | Configuration overrides on the app-server command line | The same overrides, sent on the standard input of the SSH session |
| `agent-client-protocol` | Entries in the session-creation request | Entries in the session-creation request |
| `mock` | Nothing | Nothing |

- **`claude-code`** accepts one configuration path, which is why the worker merges the operator's file into its own. The declaration marks `sortie-tools` to load upfront, so the model sees the tools without searching for them. The derived file keeps the server's environment and so holds the same secrets.
- **`codex`** gets each server with its tools pre-approved. Otherwise the runtime would ask before each call, and the refusal would reach only the model. Environment values of stdio servers travel by variable name where the runtime's environment can carry them.
- **`agent-client-protocol`** sends HTTP servers only to a runtime that advertises HTTP support. Without it, a local session gets the stdio servers, Sortie's included, and a remote session gets none.

Runtimes can also drop servers silently or write a token to a log; the notes of each runtime say so.

### A session without Sortie's tools

On a remote launch, Sortie tests the forward before the first prompt, with one extra SSH connection per session start. A problem with the tool server never fails the session. The session runs without the tools, and the gap is visible in two places: the session's opening notice, a `notification` that begins with `this session started with a declared capability gap in:` and names `tool servers`, and the warning `declared tool server gap for session` with a `reason`:

| `reason` | Meaning |
| --- | --- |
| `relay_unavailable` | The server process did not start, or it exited. |
| `forward_refused` | The worker host refused the forward. |
| `forward_unconfirmed` | The outcome of the forward is unknown. |
| `runtime_without_http` | The runtime supports no HTTP tool server. |
| `accept_refused` | The runtime's first request cannot accept the server's answer format. |
| `no_connection` | The runtime did not connect in time. |

A `codex` or `agent-client-protocol` runtime runs before the first prompt. It has `agent.read_timeout_ms` to connect to a server that Sortie started. A runtime with one process per turn cannot connect that early, so its first connection is judged when the first turn completes. By then the prompt has listed the tools. A gap found after the opening notice appears only in the log.

### Servers of the operator: `mcp_config`

`mcp_config` in the block of an agent kind names a file with more tool servers. Its servers are merged into the generated copy, and the operator's file is not changed. The run fails to start when the file cannot be read or parsed, or declares a server named `sortie-tools`. A server marked as disabled reaches no kind.

- **HTTP servers** reach local and remote sessions. The URL resolves on the host where the runtime runs. A remote session gets them only if Sortie's own tool server process started, and a protocol runtime only if it supports HTTP.
- **Stdio servers** reach local sessions only, because their command would run on the remote host. A remote session leaves them out, its opening notice declares the gap, and the log has `withheld tool servers from remote session`.
- **Header values** travel in environment variables named `SORTIE_MCP_HEADER_<k>`, numbered from 1, and the declaration names the variable. The protocol has no such reference, so `agent-client-protocol` sends the value inside the request.
- **Members that Sortie does not read**, such as `timeout`, reach `claude-code` unchanged. `codex` and `agent-client-protocol` cannot express them and fail the session start, naming the server and the member.

`mcp_config` in the block of a kind that receives no servers has no effect. `sortie validate` warns with `agent.mcp_config`, and its exit status does not change.

## `tracker_api`

`tracker_api` reads and transitions issues with the tracker credentials of Sortie, through the configured tracker adapter.

| `operation` | Required fields | Result in `data` |
| --- | --- | --- |
| `fetch_issue` | `issue_id` | The issue |
| `fetch_comments` | `issue_id` | The list of its comments |
| `search_issues` | none | The list of issues in the configured active states |
| `transition_issue` | `issue_id`, `target_state` | `{"transitioned": true}` |

The tool cannot write a comment.

### Project scope of `tracker_api`

An agent MUST NOT be able to read or change issues of another project through this tool. What limits it depends on the tracker:

| Tracker kind | `search_issues` is limited by | An operation with an `issue_id` is limited by |
| --- | --- | --- |
| `jira` | The project in the query | The identifier check |
| `linear` | The team key in the query | The identifier check |
| `github` | The repository in the request or the search query | The repository in the request path |
| `gitea` | The repository in the request path | The repository in the request path |
| `gitlab` | The project in the request path | The project in the request path |
| `file` | Nothing | The identifier check |

**The identifier check** runs for every kind. The tool reads the issue first and compares the part of its identifier before the last hyphen with `tracker.project`, ignoring case. An identifier without a hyphen passes. Issues of GitHub, Gitea, and GitLab have a plain number, so the check never refuses them.

**The [file tracker](../trackers/file-tracker.md)** has no project scope of its own. `search_issues` returns every issue of the file in an active state, whatever `tracker.project` says. An issue whose identifier has no hyphen can be read and transitioned. Only an identifier with a hyphen and another prefix is refused.

With `tracker.query_filter`, the GitHub search is the filter added to the qualifier of the configured repository, and Sortie does not check the filter for another repository.

### Errors of `tracker_api`

| `error.kind` | Condition |
| --- | --- |
| `invalid_input` | The input cannot be decoded, has an unknown field or trailing content, or lacks a required field. |
| `unsupported_operation` | The operation is not in the table of operations. |
| `project_scope_violation` | The issue is outside the configured project. |
| `tracker_transport_error` | The request was cancelled or passed its deadline. |
| `internal_error` | The adapter returned an error it did not classify. |
| a tracker error kind | The adapter's own kind, unchanged; see the [tracker contract](../trackers/tracker-contract.md). |

## `sortie_status`

`sortie_status` returns live data of the session. It takes no input. It reads `.sortie/state.json`, which the worker writes at the session start, at each turn start, and when a usage figure arrives.

| Field | Type | Content |
| --- | --- | --- |
| `turn_number` | integer | Current turn of the session |
| `max_turns` | integer | `agent.max_turns` |
| `turns_remaining` | integer | `max_turns` less `turn_number`, at least 0 |
| `attempt` | integer or null | Number of the retry or continuation; `null` on the first run |
| `session_duration_seconds` | number | Seconds since the session started |
| `tokens` | object | `input_tokens`, `output_tokens`, `total_tokens`, `cache_read_tokens`, `cache_write_tokens` |
| `tokens_measured` | boolean | Whether the figures in `tokens` are a measurement |

The figures in `tokens` are all `null` when `tokens_measured` is false, and all numbers otherwise. It is false when nothing measured them, and always false once a turn has begun in a session whose [usage arrival](usage-accounting.md#when-a-figure-arrives-and-what-it-names) is `none`.

Errors are `state_unavailable` and `state_malformed`. An invalid start time in the file counts as malformed. The file is read up to 4096 bytes.

## `workspace_history`

`workspace_history` returns the latest finished runs of the current issue, so that an agent can learn from them. It takes no input and reads the run history over a read-only connection.

`data` has `issue_id` and `entries`, at most the 10 latest runs, newest first. An entry has these fields:

- `attempt`, which counts from 1.
- `agent_adapter`, the agent kind.
- `started_at` and `completed_at`.
- `status`: `succeeded`, `failed`, `cancelled`, `ci_failed`, `needs_person`, `budget_stopped`, or `usage_limited`.
- `error`, the error or stop reason recorded for the run, or `null`. It is not the `error` of the envelope.

The only error is `query_failed`.

## `cost_budget`

`cost_budget` tells the agent what the issue has spent and what is left, so that it can finish or hand off before a [spend ceiling](../orchestration/spend-ceilings.md) stops the run or blocks the next one. It takes no input. It only advises; the orchestrator enforces the ceilings.

| Field | Content |
| --- | --- |
| `used_tokens` | [Uncached tokens](usage-accounting.md#uncached-tokens-and-fresh-input) of the issue's finished runs plus the running session |
| `budget_tokens` | `agent.max_tokens`; `0` means unlimited |
| `remaining_tokens` | Budget less use, at least `0`; `null` when unlimited |
| `used_sessions` | Finished runs, counted as `agent.max_sessions` counts them |
| `budget_sessions` | `agent.max_sessions`; `0` means unlimited |
| `unmeasured_sessions` | Finished runs without a token figure; `used_tokens` leaves them out |
| `used_tokens_complete` | False when `used_tokens` is a lower bound and `remaining_tokens` an upper bound |
| `warning_tokens`, `warning_reached` | The warning threshold in tokens, and whether `used_tokens` has reached it |
| `used_usd`, `budget_usd` | Estimated cost of the issue, and `agent.max_cost_usd` |
| `remaining_usd` | `0` once the cost reaches the budget, compared in whole micro-dollars; else the difference |
| `used_usd_complete` | False when `used_usd` is a lower bound and `remaining_usd` an upper bound |

The warning fields are present only while `agent.token_warning_percent` gives a threshold, and the dollar fields only while `agent.max_cost_usd` is above 0. Otherwise they are absent. The limits come from `WORKFLOW.md` as the tool server read it when it started.

`unmeasured_sessions` can be higher than `used_sessions`. A run with the status `usage_limited` is not a used session, but it counts as unmeasured when it has no token figure. Every other unmeasured run is a used session.

The only error is `query_failed`.

### The running session in the budget

`used_tokens` includes the running session and `used_sessions` does not. This is deliberate. A session is finished or not, but tokens accrue all the time, and a reading without them would be useless when the agent asks.

The session's part comes from the row that Sortie [writes while a run is active](usage-accounting.md#while-the-run-is-active). It can trail the figure that the orchestrator enforces by up to that write interval. The write that reaches the warning threshold is immediate, and `warning_reached` is computed from the returned `used_tokens`, so the two never disagree in one result.

The row counts only when its dispatch ID equals the one the tool server was given. The agent's session ID cannot serve as the key: most runtimes assign it after the tool server's environment is fixed, and a resumed session keeps it over several dispatches.

If the exit of a run fails to clear the dispatch ID and still records the run, a caller with that same dispatch ID counts the run twice. This is an accepted risk.

### When the figures are lower bounds

`used_tokens_complete` is false when any of these holds:

- A finished run is unmeasured.
- A finished run, or the running session, has a turn with [unaccounted spend](usage-accounting.md#turns-with-unaccounted-spend).
- No dispatch ID was given, or no row matches it. This is also the case before the session's first usage figure.

`used_usd_complete` is false in the same cases, and when some spend has no price or only a partial one.

### Cost in `cost_budget`

`used_usd` adds the recorded cost of the finished runs to the live estimate in the running session's row, by the rule the orchestrator uses for its ceiling. The tool reads no rates and prices nothing. So the two figures agree after a change of rates without a restart, apart from the write interval.

### What the description tells the agent

- Always: cache reads are not counted, so `used_tokens` is lower than a total the runtime may report, and the two are not to be compared.
- With a warning threshold: what the warning fields mean, and to wrap up or hand off when the threshold is reached.
- With a money ceiling: what the dollar fields mean, and that the figure is Sortie's estimate, not the provider's bill, and is not to be compared with a cost the runtime reports.

## `notify_operator`

`notify_operator` sends a message to the operator while the session goes on: to ask for a decision, report progress, or name a blocker. It posts to every backend entry of `notifications` that receives `agent.message`. An entry without `events` receives it by default. A `tracker_comment` entry never does, and neither it nor an entry for Sortie's own events registers the tool. Order of sending and failures are in [Messages from `notify_operator`](../observability/notification-delivery.md#messages-from-notify_operator).

The agent supplies only the message:

| Field | Required | Content |
| --- | --- | --- |
| `severity` | yes | `info`, `warning`, or `critical` |
| `title` | yes | Short summary, not empty |
| `body` | yes | Text, not empty |
| `category` | no | `decision_needed`, `progress`, `blocked`, `completed`, or `other` |

On success `data` has `delivered`, the number of backends that accepted the message, and `notification_id`.

| `error.kind` | Condition |
| --- | --- |
| `invalid_input` | The input cannot be decoded, has an unknown field or trailing content, a value outside the lists, or an empty `title` or `body`. |
| `state_unavailable` | The count of messages could not be read or claimed. Nothing was sent. |
| `rate_limited` | Every slot of the cap is taken. Nothing was sent. |
| `send_failed` | A backend failed. The message is a category without the URL, the request, or the answer. |
| `backend_unavailable` | No backend exists at the time of the call. Registration normally prevents this. |

### What Sortie adds to the message

The tool adds a notification ID, a UTC time, the host name as the source, the issue ID and identifier, the dispatch ID, the session ID, the attempt, the agent kind, and the event type `agent.message`. The agent cannot set any of them, because the input rejects unknown fields. The agent's title and body reach the backend as the agent's own text.

The **dispatch ID** is new for every dispatch, retry, and continuation. It is the same for every message and every tool server process of one dispatch.

The **session ID** is read from the [dispatch record](workspace-files.md) of the workspace for each message. It is the latest one the worker accepted. It is empty until then, for a runtime that reports none, and when the record is missing or names another dispatch. So a tool server that outlives its dispatch cannot send the session ID of the next one.

### The cap on messages

The cap is [`max_per_session`](../observability/notifications.md#max_per_session). It counts the agent's calls in one dispatch, not the sends to each backend. All tool server processes of the dispatch share the count, so a runtime with one process per turn does not restart it. A retry or a continuation starts a new count, and a changed session ID does not.

- A call claims a slot before it sends. It counts once the first backend has accepted the message.
- When the first backend fails, the slot is released and the call does not count.
- A call whose process ends before a backend accepted the message does not count, except on a file system without file locks.
- A tool server started without a dispatch ID cannot claim a slot and answers `state_unavailable`.

The agent can write to `.sortie/`, so it can reset or exhaust its own count. The cap bounds a cooperating agent, not a hostile one.

The used slots stand in files under [`.sortie/notification_slots/`](workspace-files.md#notification_slots-the-count-of-operator-messages).
