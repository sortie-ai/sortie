# Agent events

An agent event is one normalized message from an agent adapter about a running session: a turn ended, a tool call completed, tokens were spent. Each runtime has its own output format, and the adapter translates it into the types on this page, so that the orchestrator never reads a vendor format.

The orchestrator uses events to update the running session, to detect a stall, to count tokens, and to build the event list of a run. The meaning of the token fields is in [Token usage](usage-accounting.md). What an adapter returns when a turn ends is in the [adapter contract](adapter-contract.md).

## Event types

| Type | Meaning |
| --- | --- |
| `session_started` | The session is initialized. It carries the session identifier. |
| `startup_failed` | The session could not be initialized. |
| `turn_completed` | The turn finished successfully. |
| `turn_failed` | The turn finished with a failure. |
| `turn_cancelled` | The turn was cancelled. |
| `turn_ended_with_error` | The turn ended because of an error condition. |
| `turn_input_required` | The agent asked for a decision only a person could give, which ends the run. |
| `token_usage` | The runtime reported token usage. |
| `tool_result` | A tool call completed. |
| `notification` | An informational message from the agent or the adapter. |
| `other_message` | A message that fits no other type. |
| `malformed` | A message the adapter could not parse or does not recognize. |

The types whose name begins with `turn_` end a turn. Each of them closes one [turn record](turn-records.md).

An adapter reports a failed start through the error it returns. When it emits no `startup_failed` event, the orchestrator adds one with that error to the run's event list. A start that ended in a cancellation gets none, because Sortie stopped it.

## Fields of an event

An adapter SHOULD set the type and the timestamp on every event, and the process identifier when it has one. The other fields depend on the event.

| Field | Content |
| --- | --- |
| type | One of the types above. |
| timestamp | UTC time at which the event was observed. |
| agent process ID | Identifier of the agent process; empty when not applicable. |
| session ID | Set on `session_started` only. |
| message | Summary or text; may be empty. |
| usage | Token counts of the run so far: input, output, total, cache read, and cache write. |
| usage by model | The same counts split by model. |
| model | The model of a `token_usage` event, when known. |
| reported amounts | Spend in the runtime's own units, for the run so far. |
| usage windows | [Provider quotas](usage-windows.md), on a `notification` with an empty message. |
| API duration | Time spent waiting for the model API, in milliseconds. |
| tool fields | On `tool_result` only, see [Tool calls](#tool-calls-tool_result). |

`session_started` can come more than once in a run, because a runtime that starts one process per turn can change its session identifier. The newest identifier that is not empty replaces the earlier one.

## Messages with and without text

A frame that carries no text for a person MUST be reported as a `notification` or an `other_message` with an empty message. Examples are a protocol event type, a JSON-RPC method name, a lifecycle marker, a tool-call tag, and a fixed placeholder. An adapter MUST NOT put the frame's type name or a placeholder into the message.

An empty event of these two types is a sign of life: it restarts the stall timer, and the run's event list leaves it out. It also leaves the run's last agent message in place.

Agent text, retry notices, notices about a request to a person, and any message that Sortie words itself keep their text. A tool call is reported by its `tool_result` event, not by a message.

### Streamed replies of a protocol runtime

An Agent Client Protocol runtime streams one reply as many `agent_message_chunk` updates. Chunks of one message share a `messageId`, and a new ID starts a new message.

- Each text chunk is reported as a `notification` with an empty message. This keeps the stall timer fresh without replacing the last agent message.
- The text accumulates, capped at 500 runes, and the completed message is reported once.
- A message is complete when a chunk with another ID arrives, when a user message chunk or another update that is reported as an event arrives, or when the turn or the stream ends. An update that is only logged does not end a message.
- The completed message carries the time of its last chunk, so a reply that a session load replays is not dated into the next turn.
- A chunk that is not text belongs to its message, and is also reported as a `malformed` event of its own.

## Tool calls: `tool_result`

| Field | Content |
| --- | --- |
| tool name | The name the runtime gives the tool, or `{server}.{tool}` for an MCP or dynamic tool. Empty when the runtime names none. |
| tool kind | `shell`, `read`, `edit`, or `skill`; empty for any other tool. |
| tool argument | The call's one main argument, as the runtime sent it. |
| tool duration | Time of the call in milliseconds, when known. |
| tool error | True when the call returned an error. |

The main argument depends on the kind:

| Kind | Main argument |
| --- | --- |
| `shell` | The command. |
| `read`, `edit` | The path; several paths are joined by a comma and a space. |
| `skill` | The name of the skill. |
| any other tool | Empty. |

It is also empty when the runtime gives none. An adapter reports no other argument of a call.

An adapter MUST NOT name a call by its command, its title, or its protocol item type. A call without a name stays without one.

### What the orchestrator does to a call

An adapter passes the name and the argument on as the runtime sent them. It does not clean, mask, or shorten them. The orchestrator does that once for every adapter, before the event is stored, streamed, or served:

1. It drops a kind outside `shell`, `read`, `edit`, and `skill`, together with the argument.
2. It removes a shell wrapper from the command of a `shell` call: `bash`, `sh`, or `zsh` with `-c` or `-lc`, and the outer quotes of the script.
3. It removes the run's workspace path from the start of each path of a `read` or `edit` call.
4. It replaces control characters with spaces and removes format characters, in the name and the argument.
5. It masks registered secrets and cuts a text over 999 runes, which then ends in `…`.

## Delivery to the orchestrator

The worker hands each event to the orchestrator without waiting. When the queue is full, the event is dropped, and the log has the warning `agent event channel full, dropping event` with the event type. A dropped event still restarts the stall timer. The run's final token figure does not depend on it, see [Writing the figures of a run](usage-accounting.md#writing-the-figures-of-a-run).

Events that a worker delivered before its exit are applied before that exit is handled. The same holds for its self-review progress messages. So no message of one run is applied after its exit, or to a later run of the same issue.

A usage figure applied this way, for a run whose exit is being handled or already waits, is checked against neither an in-flight [ceiling](../orchestration/spend-ceilings.md) (token or money) nor the token warning threshold, because that run has ended. The run's recorded total carries the figure to the next dispatch decision.

## Session timing

Times are counted per running session and are separate from tokens.

- **API time** is the sum of the API duration of the session's events, whatever their type.
- **Tool time** is the sum of the tool duration of `tool_result` events.
- **The share of each** is that sum divided by the time since the session started, in percent. It is computed when an answer is built, and it is `null` when no timing data has arrived.
- **Runtime** of all sessions is a counter of ended sessions, plus the elapsed time of the running ones, added when an answer is built. A session's time joins the counter when the session ends, however it ends. No background timer is needed.

## Sentences about events

The event list of a run shows a readable sentence for each event. Such a sentence is for display only, and no orchestrator decision may depend on it. How the sentences are worded and how long events are kept is in [Event retention](../observability/event-retention.md).
