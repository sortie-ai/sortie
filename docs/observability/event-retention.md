# Event retention: the stored agent events of a run

Sortie keeps the agent events of each run: its messages, tool calls, and ended turns. With them an operator can watch what an agent does, and see later what a run did before they looked. This page holds which events are kept, for how long and within which limits, and how Sortie words the sentences `text` and `tool_line`.

The members of an event are in [openapi.json](../openapi.json). The event types are in [Agent events](../agents/events.md). How a client follows a run is in [Event stream](../server/event-stream.md).

## The unit is one run

Events belong to one dispatch and are found by its dispatch ID. Sortie makes a new ID for each dispatch and never uses one again, also after a restart, so a position in one run can never match another run.

Within a run, `seq` numbers the kept events from 1 in steps of one. Dropping old events changes no number. A run whose first served event has a `seq` above 1 has lost its earlier events, and a client MUST say so instead of showing the list as the whole run. The run events route serves that number as `first_seq`, which is `null` when a running run has no kept event yet.

## Limits

| Where | Limit |
| --- | --- |
| A running run, in memory | The newest 1,000 events, and at most 256 KiB |
| Ended runs, in the database | At least 365 days after the end of the run, while the total allows |
| All ended runs together, in the database | 2 GiB |
| Events of ended runs that wait for another try to store them, in memory | 4 MiB |

Sizes count the encoded events: time, type, and content. None of the limits is a setting.

### While the run is running

The events are in memory only. Whichever limit of the table is reached first, the oldest events go. The run's list of skill calls (`skills`) is kept apart from them, so it stays complete.

### When the run ends

Sortie writes the events once, in the transaction that stores the run in `run_history`, and then frees the memory. So they are as durable as the run's record: an orderly shutdown that ends every worker keeps both, and a crash loses both for every run in progress.

If the events cannot be written but the run can, the run is stored without them, and the log says `failed to persist run events`. Sortie then keeps the events in memory and tries again up to five times, waiting 4, 8, 16, 32, and 64 seconds before the tries. A success logs `stored run events on retry`.

Waiting events are lost in these cases, each with the `warn` record `dropped run events`:

- The last try failed.
- Another run needs the room within the 4 MiB. The run that has waited longest goes first.
- Sortie stops.

When the record of the run itself cannot be stored, its events are lost with it, and the log says `failed to persist run history`.

### Pruning

Old events are deleted only when the events of another run are written. Each write does this, and never touches the run being written:

1. It deletes the events of up to 4 runs that ended more than 365 days before that run.
2. It deletes the events of whole runs, those that ended first, until the total is within 2 GiB.

So the events of a run stay for at least 365 days unless the 2 GiB are used up. They can stay longer: an instance that ends no more runs deletes nothing, and a backlog of expired runs goes at 4 per write.

Pruning deletes events only. The run stays in the history, and its list of skill calls (`skills`) stays complete, because it is stored apart from the events.

## When a run has no events

Sortie keeps no events of a run in these cases:

- They were pruned, or could not be stored.
- The run was lost in a crash.
- The run was recorded by a Sortie that did not keep events yet.
- The run ended without an event worth keeping.
- No run has the dispatch ID.

While the events of an ended run wait for another try, they are not served either.

Every surface says so, and none shows such a run as an empty one:

- The run events route answers `404` with `run_events_not_retained`.
- The event stream sends a reset with the reason `not_retained`.
- `recent_events` of the issue detail is `[]`.

## Which events are kept

Every [event type](../agents/events.md) is kept, except:

- **A `notification` or `other_message` without text**, which only shows that the agent is alive.
- **`token_usage`**. The token totals of the run are on the events that end a turn.
- **A repeat**: a `notification`, `other_message`, or `malformed` event with the type and message of the newest kept event.

An event that is not kept still moves `last_event_at` of the running run and still tells clients that something changed.

When an adapter reports no `startup_failed` event for a failed start, Sortie [adds one](../agents/events.md#event-types) to the events of the run.

### What an event holds

- `message`, `tool_name`, and `tool_argument` are masked and then cut to 999 characters, followed by `…`. Masking comes first, so a secret at the cut is never half shown. They are [masked again](../security.md#text-that-the-api-serves) when they are served.
- `tool_name` and `tool_argument` are [cleaned](../agents/events.md#what-the-orchestrator-does-to-a-call) before that.
- `usage` on an event that ends a turn is the total of the run up to then. It is `null` while the run has no measured usage, so an unknown figure never reads as zero.
- `tool_kind` and `tool_argument` are absent on events stored before Sortie recorded them.

The process ID, the model name, the usage windows, and the time spent in the provider's API are not kept. They say nothing about the progress of the run, or the state answer and the totals of the run already have them.

Sortie writes no log file per session, and the API serves no path of one. A path would show the layout of the host to every viewer, and a raw transcript would bypass the normalized events.

## Wording of `text` and `tool_line`

The server words both when it serves an event, and stores neither. A client SHOULD show them instead of wording an event itself.

`tool_line` is on a `tool_result` only, and is the call as one line:

1. For a shell call with a command: the command, such as `go test ./...`.
2. For another call with an argument: the name and the argument, such as `Read internal/foo.go`.
3. Otherwise the name.

When the runtime gave no name, the kind stands in: `Command`, `Read`, `Edit`, `Skill`, or `Tool` for a call without a kind.

`text` is on every event and is one sentence:

| Event | `text` |
| --- | --- |
| `notification`, `other_message` | The message itself |
| `tool_result` | The tool line and the duration, such as `Ran git status in 1.2 s.`, and whether the tool returned an error |
| `session_started` | `Session started.` |
| Any other type | What happened, followed by the message when it adds something |

The message of a `notification` or an `other_message` is never introduced as the agent's words, because adapters put descriptions of their own into these types.
