# Event stream (`GET /api/v1/events`)

`GET /api/v1/events` is a server-sent event stream with which a client follows Sortie without polling. It sends a change signal when the orchestrator's state has changed or the workflow file was loaded, and the client then fetches what it shows. It also sends the agent events of the runs that the client names with `run`.

A change signal never carries data. It names no issue, message, or figure, and an agent event has the same members as in `GET /api/v1/runs/{dispatch_id}/events`. So the stream shows nothing that the JSON API does not show.

The parameters, the status codes, and the members of each frame are in [openapi.json](../openapi.json): operation `GET /api/v1/events`, schemas `AgentEventFrame`, `RunEndedFrame`, and `RunResetFrame`. This page holds the rules over several frames and connections. Which events Sortie keeps, and for how long, is described under [event retention](../observability/event-retention.md).

## Frames

| `event` | `data` | Sent |
| --- | --- | --- |
| `change` | `{}` | After a change of the orchestrator's state or a load of the workflow file |
| `heartbeat` | `{}` | Every 15 seconds from the start of the stream |
| `agent_event` | One event of a run | For each retained event after the cursor of a run |
| `run_ended` | The last `seq` of the run | After the last event of a run that has ended |
| `reset` | The reason | When a run cannot continue from its cursor |

```text
id: 1792000000000000000;RLQFSIOFERWGDW2HZY45W55VXK:43
event: agent_event
data: {"dispatch_id":"RLQFSIOFERWGDW2HZY45W55VXK","seq":43,"at":"2026-02-24T20:14:59Z","event":"notification","message":"Working on tests","text":"Working on tests"}

```

`data` of a change signal is an empty object and not empty text, because a browser drops an event without data. A browser delivers a heartbeat to `heartbeat` listeners only, not to `message` or `change` listeners. The heartbeat also keeps a proxy from closing an idle stream.

The answer has the type `text/event-stream` and the header `Cache-Control: no-cache`. The header `X-Accel-Buffering: no` keeps nginx with its default settings from buffering it.

### The frame `id`

Every frame carries an `id`, which a client sends back unchanged. It is the revision, followed by `;<dispatch_id>:<seq>` for each subscribed run in the order of the `run` parameters:

- **The revision** is a decimal counter that rises with every change that sends a signal. It starts from the clock at the start of the server, in nanoseconds, so a restarted process does not repeat earlier values. In a frame it is the revision of the last change signal on this stream, or the one the stream opened with. A frame of a run or a heartbeat never raises it, so the client does not miss a change.
- **The `seq`** is the cursor of the run: the last event written, or the cursor the run started with. After a `cursor_expired` reset it is `first_seq` minus one. A starting cursor above the newest `seq` of the run is lowered to that `seq` at the first read of the run, so the opening change signal can still carry it as sent.

A stream without a run carries the revision alone. A heartbeat carries the full `id` too, because a browser would otherwise forget the position that it sends when it reconnects.

## Change signals

A signal is sent after the change is visible to readers, so a fetch made after the signal sees it. These events send one:

- the end of a poll tick or refresh, of a worker, and of the handling of a retry whose time came;
- a retry or a reaction check made due on request, and an acknowledgement recorded on request;
- each message that the orchestrator takes from a running worker, such as an agent event, a turn start, self-review progress, or a new read of its issue;
- the start of shutdown;
- each load of the workflow file by the file watcher, whether it succeeds or fails.

Values that only follow the clock change without a signal. Examples are `agent_totals.seconds_running`, the time shares of a running session, the times a client computes from `started_at`, relative times in sentences, a `rate_limits` window that resets, and a statistics range with a relative `since`. The stall sentence is one too: a client that shows it on time fetches the state at `quiet_at`.

These changes send no signal either, so a client that shows them fetches them on its own:

- a finished or failed download of a price table, which `GET /api/v1/prices` shows at once;
- a change of a user, a service account, or a token, which only makes the open streams check their callers;
- the events of a finished run that Sortie could store only at a later try.

A stream sends at most one change signal per second. The first change after a quiet second is sent at once. Changes within a second are sent as one signal when it ends, and none is lost. A signal that falls due while many run events are written goes out between them.

## Runs on the stream

A client subscribes with `run=<dispatch_id>` or `run=<dispatch_id>:<seq>`, for up to 16 runs. The cursor is a query parameter because `EventSource` can set no header on its first connection.

- A dispatch ID has 1 to 64 characters from `A` to `Z` and `2` to `7`. A `seq` has 1 to 19 digits and fits a signed 64-bit integer.
- A value of another form, an empty value, a repeated dispatch ID, or too many values answer `400` with `invalid_parameter` and open no stream. The message names the rule and repeats no input.
- Without a `seq`, the stream starts with the oldest retained event. With one, it starts after that event.

Events of a run arrive in the order of `seq`. Sortie writes them as soon as they are applied, and does not merge them or hold them to one per second. Subscriptions change nothing about the change signals, and every agent event also causes one.

### End of a run

`run_ended` follows when the run has ended and every retained event after the cursor was written. The run keeps its final cursor in the `id`, so a reconnect gets `run_ended` again and no event twice.

### Reset

- **`cursor_expired`**: the events between the cursor and `first_seq` are no longer kept. Every retained event follows in the same stream. The client keeps the events it has, marks the gap, and fetches nothing. A run without a cursor whose oldest retained `seq` is above 1 starts with this reset. It also comes in the middle of a stream when a slow client falls behind the retention, because each read of a run checks the cursor.
- **`not_retained`**: Sortie keeps no events of the run, the case in which the run events route answers `404`. The run leaves the `id`, and no frame of it follows. A reconnect with the same `run` gets the same reset while none are kept.

### Failed read of stored events

When the stored events of a finished run cannot be read, the stream writes nothing for that run and sends no reset. It keeps the cursor and reads again at the next heartbeat. Other runs and the change signals go on. The log record is `run events read failed`, and the run events route answers `503` for this run.

## Reconnect

A browser sends the `id` of its last frame in the header `Last-Event-ID` when it reconnects.

- **Change signal.** Sortie compares the text before the first `;` with the current revision, as text and not by size. If they are equal, no signal is sent until the next change. An older revision, one of an earlier process, any other text, or no header gets one signal at once, and the client fetches.
- **Runs.** The `run` parameters alone decide which runs are subscribed. For each of them, a cursor in the header replaces the cursor of the parameter. The first valid part for a run counts.
- **Malformed header.** A part that is not `<dispatch_id>:<seq>`, or names a run without a parameter, is ignored. The header never causes a `400`, and its text is never sent back.

## What a client has to do

1. **Reopen a closed stream.** A browser gives up when `EventSource.readyState` is `CLOSED` after an `error` event, for example after an answer other than `200`, such as the `502` of a reverse proxy while Sortie restarts. The client then opens a new stream after a delay that doubles from 1 second to 30 seconds while new streams fail, and returns to 1 second once one opens.
2. **Keep the position.** A new `EventSource` sends no `Last-Event-ID`. The client puts the last `seq` it has of each run into the `run` parameter, so that no event is missed or sent twice. The opening change signal makes it fetch the rest.
3. **Stop on `401`.** The client waits for a credential and does not reopen. `EventSource` shows no status, so the client learns it from a request such as `GET /api/v1/state`.
4. **Close a silent stream.** When an open stream delivers nothing for 45 seconds, neither a signal nor a heartbeat, the client closes it and opens a new one in the same way. A laptop that wakes up can hold a connection that the server dropped long ago. On a healthy stream, at most 16 seconds pass between two frames.

A client ignores members and event names that it does not know.

## Access while the stream is open

The route needs the role `viewer`. A browser sends the session cookie with its same-origin `EventSource`, and a script sends `Authorization: Bearer`. The query string never carries a credential.

Sortie asks for an open stream again what it asks for a new request (mode, credential, and role): before each heartbeat, and at once after a change that this process makes to an account, a token, a session, or the authentication mode. When the access has ended, or cannot be checked, Sortie writes no further frame and closes the stream. This holds also while the stream catches up with a slow client: no write begins later than 5 seconds after the revocation of its token, or 20 seconds after the expiry. The stream gives no reason, but the next request does: `401` or `403` for ended access, `503` for a failed check.

Neither opening the stream nor these checks extend a browser session, because `EventSource` reopens without the person.

## Slow clients and shutdown

**Slow clients.** The write timeout of the HTTP server does not end a stream. Each frame has its own write deadline of 2 seconds, which is cleared when nothing is left to write. Sortie drops a client when a write cannot complete within that time. Until then the client holds at most one pending change and no queue of events, so it delays no other client and not the event loop. A client that keeps reading is never dropped for the length of a catch-up.

**Shutdown.** The start of shutdown sends a change signal, and the streams stay open while Sortie waits for its workers, so a client still sees their last events. The streams end when the HTTP server itself stops, each before its next frame, so the server does not wait for clients. A stream that is checking its caller then ends when the check returns, at most 3 seconds later. A stream that opens after that point answers `200` and ends at once.

The route never answers `503` because of shutdown, because a browser does not reconnect after an answer other than `200`. It still answers `503` with `authentication_unavailable` when the access of the caller cannot be checked. How long a stop can take is described in [health-checks.md](../observability/health-checks.md#how-long-a-stop-can-take).

The debug record `event stream closed` names why a stream ended: `client_gone`, `write_failed`, `shutdown`, `access_ended`, or `access_unverified`.
