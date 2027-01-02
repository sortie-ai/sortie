# Notification delivery: routing, backends, and the webhook body

This document describes what happens between an event and the message a destination receives: how Sortie builds the backends of the `notifications` list, sends to them, and handles a failure. It also holds the contract of the JSON body that the `webhook` backend posts, and the rules for adding a backend.

Which events exist and who receives them is in [Notifications](notifications.md).

## From an event to a message

Each message passes these layers, and each layer has one job:

1. **The producer reports facts.** The orchestrator reports the typed facts of its event, and `notify_operator` reports the agent's title and body. One fact is a finished sentence that the orchestrator words itself: the reason at the end of a handoff hold.
2. **The renderer builds the text.** It is the only place that builds a title, a body, or the text of a destination, and the only place that applies an operator's [template](notification-template-rules.md).
3. **The backend sends the text.** It encodes the text in its wire format, cuts it to its own limit, and builds no text.

The notification that passes between the layers is self-contained. Every field a backend needs is in it, so a backend reads no state of the producer.

## Where an entry is built

The events of an entry decide which process builds its backend, and an entry can be built in both:

| Process | Builds for delivery | An unknown `kind` or a wrong backend field |
| --- | --- | --- |
| The main process | Entries that receive at least one event Sortie creates | Stops the start, fails `sortie validate`, rejects a reload |
| The `sortie mcp-server` tool server | Entries that receive `agent.message` | Stops that tool server, so the run has none of Sortie's tools |

Both processes use the same constructor.

### A wrong entry that receives only `agent.message`

Startup and `sortie validate` do not report an unknown `kind` or a wrong backend field in such an entry, for example an empty secret or a bad `allowed_mentions`. The one exception is an unknown `kind` in an entry with `templates` or `locale`, which the template check finds at load. Otherwise the mistake shows in each run that offers tools to its agent.

The tool server stops with the error `failed to build session tool registry`, and the prompt names none of Sortie's tools. Where to look depends on [who starts the tool server](#who-starts-the-tool-server):

- **The agent runtime starts it.** Its error goes to the runtime. Sortie's log has the warning `failed to build session tool advertisement` with the cause, because the main process also builds these entries, without sending, to list the tools in the first prompt.
- **Sortie starts it.** Its error is in Sortie's log as `agent stderr`, beside the warning `declared tool server gap for session`. Sortie normally notices the stop before it writes the prompt, and then the first warning does not appear.

In the first case, a variable without the `SORTIE_` prefix can hide the warning. The main process resolves it and lists the tools, while a tool server that does not get the variable stops.

## Secrets in an entry

Give a backend secret as `$SORTIE_NAME` or `${SORTIE_NAME}`. For an entry that receives `agent.message`, the variable name MUST start with `SORTIE_`. Sortie does not check the prefix, but only these variables are sure to reach every tool server.

A reference to a variable that the process does not have resolves to an empty string, and the backend rejects an empty required field.

An entry that receives only Sortie's own events is built only in the main process, where any variable name works. Use the prefix there too, so that adding `agent.message` later does not break the entry.

### Who starts the tool server

- **The agent runtime**, on most local workers. Sortie hands the runtime its own `SORTIE_*` variables for it. Whether other variables are inherited depends on the runtime.
- **Sortie**, on every SSH worker, and on a local worker for an Agent Client Protocol runtime that accepts HTTP tool servers. The tool server inherits Sortie's whole environment.

## Sending an event

Sortie's own events and the agent's messages are sent in different ways. In both, each request to a backend has a 10-second timeout, and Sortie does not retry it.

### Events Sortie creates

The orchestrator routes an event at the moment it decides to send it. A later configuration change does not redirect an event that is already routed.

- All destinations are sent to at the same time. A slow endpoint does not use up the time of the tracker comment.
- A failure at one destination does not stop the others.
- A whole delivery that runs in the background has 30 seconds.

`session.started` is split. The tracker comment is posted before the run goes on, and every other destination is sent to in the background, so an operator's endpoint never delays the agent's start.

A failed backend delivery is logged as the warning `notification delivery failed`, with the event type, the destination, and the kind. A failed tracker comment is logged by the code that sent the event, under its own message. See the [log records of the service](log-records-service.md).

One message is different: the `escalation.merge_completion` for a pull request that is merged but has no merge commit. Sortie stores whether the label or the tracker comment arrived, and a backend never confirms it. After a failed confirmation Sortie sends the event again, and a backend that accepted it the first time then gets it twice. See [When a person counts as told](../reactions/merge-completion.md#when-a-person-counts-as-told).

The producer of an event also decides how often to send it. The pacing of `budget.held`, for example, is described with the [spend ceilings](../orchestration/spend-ceilings.md#telling-people-about-a-hold).

### Messages from `notify_operator`

The tool sends an agent's message to the entries that receive `agent.message` one after another, in the order of the list. The first failure ends the call, and the entries after it receive nothing. With Slack before Telegram, a Slack outage also keeps the message from Telegram.

The agent sees the failure as the error `send_failed` with its [category](#what-a-failed-answer-means). The warning `notification delivery failed` is not logged for it. If an earlier entry accepted the message, the call still counts against `max_per_session`.

## When a configuration change applies

**Events Sortie creates.** A changed list applies from the next poll tick or worker exit. Backends and templates are rebuilt only when the `notifications` list changed. A list with a backend that cannot be built, or with a wrong template, rejects the whole reload. The previous configuration stays in force, but the poll tick starts no waiting issue [until the file loads again](../configuration/validation.md#dispatch-preflight). Running work and retries go on.

**Messages from the agent.** Each tool server reads `WORKFLOW.md` when it starts. A change reaches the tool servers started after it, and a running one keeps what it read. It reads the file itself, so it also meets an edit that the main process rejected. A [configuration error](notifications.md#configuration-errors) stops it. For a wrong template, see [In the tool server](notification-template-rules.md#in-the-tool-server).

**`escalation: comment`.** Of the reactions, only `ci_failure` follows a reload here. The others keep the value read at startup, for the label and for the comment alike. If the two came from different versions of the file, an escalation could end up with neither.

## Backends

Every backend posts JSON over HTTP, and any 2xx answer is a success.

| `kind` | Posts to | Body |
| --- | --- | --- |
| `webhook` | `url` | [The webhook body](#the-webhook-body) |
| `slack` | `webhook_url` | `text` |
| `telegram` | `sendMessage` of the Bot API | `chat_id`, `text` |
| `discord` | `webhook_url` | `content`, `allowed_mentions` |

Telegram receives plain text, with no formatting mode. A `chat_id` string that holds a whole number is sent as a number.

### Message length

Text over the limit of its destination is cut, never rejected or split. The limit counts UTF-16 code units, so a character outside the Basic Multilingual Plane, such as most emoji, counts as two. The cut never splits a character and adds no marker.

| `kind` | Limit in UTF-16 code units |
| --- | --- |
| `telegram` | 4096 |
| `discord` | 2000 |
| `slack`, `webhook`, `tracker_comment` | none applied by Sortie |

### What a failed answer means

An error names a category and never the URL, the request, or the response, because the URL of every backend can hold a secret.

| Category | Cause |
| --- | --- |
| `unauthorized (HTTP 401)` | The endpoint refuses the credential. On Telegram, the bot token is wrong. |
| `unauthorized (HTTP 403)` | Access is denied. On Telegram, the bot is not a member or an admin of the chat, and the token is fine. |
| `unexpected response (HTTP <status>)` | Any other status outside 2xx, such as 404. On Telegram, 400 usually means a wrong `chat_id`. |
| `rate limited (HTTP 429)` | Too many messages. On Telegram, more than about 20 a minute to one group. |
| `server error (HTTP 5xx)` | The endpoint failed. |
| `timeout`, `connection failure` | No answer came. |

A Telegram group that is upgraded to a supergroup gets a new id, so its old `chat_id` starts to fail with HTTP 400.

## The webhook body

The `webhook` backend posts one JSON object. Its keys use neutral names, so a consumer needs no knowledge of a tracker or an agent. This is an outbound request and has nothing to do with webhooks from a tracker, which Sortie [does not receive](../overview.md#polling-and-webhooks).

| Key | Type | Meaning |
| --- | --- | --- |
| `notification_id` | string | Unique id of this notification |
| `timestamp` | string | Send time, ISO 8601 in UTC |
| `source` | string | The Sortie instance: the host name, or `""` if it is unknown |
| `issue_id` | string | The tracker's internal issue id |
| `identifier` | string | The readable issue key |
| `dispatch_id` | string | The agent run; new on every retry and continuation |
| `session_id` | string | The agent's own session id |
| `attempt` | integer or null | Retry or continuation attempt; `null` on the first run |
| `agent` | string | The agent kind of the run |
| `severity` | string | `info`, `warning`, or `critical` |
| `title` | string | Short summary |
| `body` | string | The text of the event |
| `category` | string | `decision_needed`, `progress`, `blocked`, `completed`, or `other` |
| `event_type` | string | The event type from the catalog |
| `agent_text` | string | The agent's statement |
| `stage` | object | The decision of a stage hop |

### Keys that are not always present

- `category` is present only when the agent set it.
- `event_type` is present only on an event Sortie creates. An `agent.message` body has no `event_type`, which is how a consumer tells the two apart.
- `agent_text` is present only when the event carries the [agent's statement](notifications.md#the-agents-statement-on-sessionstopped).
- `stage` is present only on `stage.advanced` and `stage.not_advanced`. It holds `source_rule`, `target_rule`, `chain_id`, and `hop_count`. On `stage.not_advanced` it also holds `reason`, which is `failed` or `ceiling`.

All other keys are always present.

### Keys that can be empty

- `session_id` is `""` until the agent reports one, and always for an agent that reports none. Runs that continue one conversation share it.
- `dispatch_id`, `session_id`, and `agent` are `""`, and `attempt` is `null`, on an event that no run produced: every escalation, `auto_merge.merged`, `budget.held`, and `handoff.held`.
- `agent` is also `""` when no agent kind is resolved.

The body does not carry the display form of the issue identifier, which the title uses when the tracker has one.

## Adding a backend

A backend is one package per `kind` that registers itself with the notifier registry. The orchestrator and the tool need no change.

- It MUST implement `domain.Notifier`, whose only method is `Send(ctx, Notification) error`. One method keeps every backend interchangeable.
- It MUST apply a timeout to each call and MUST NOT log the endpoint URL, the request body, or the response body. The shared HTTP client in `internal/notify/notifyhttp` does both, and keeps the URL out of every error in the chain.
- Its constructor MUST reject a missing required field and a secret that resolved to an empty string. It receives the entry without `kind`, `events`, `max_per_session`, `templates`, and `locale`, and with `$VAR` resolved.
- A kind that sends text implements `domain.TextNotifier`, sends the text it is handed, and declares this when it registers. Only then does its entry accept templates. It also declares how a printed value is escaped, if it has to be.
- A kind with a message limit uses the shared cut of the renderer, so that every kind counts and cuts alike.
- It follows the rules of every adapter family: it imports neither another adapter nor the orchestrator, and core code uses names such as `notifier_*`, never `slack_*`.

```go
type NotifierConstructor func(config map[string]any) (domain.Notifier, error)

func init() {
    registry.Notifiers.RegisterWithMeta("slack", newNotifier, registry.NotifierMeta{SendsText: true, EscapeValue: escape})
}
```

The name `tracker_comment` is reserved, and the registry refuses it. That destination needs the tracker adapter, which a constructor cannot receive, so the routing component builds it. Neither the routing component nor the renderer registers a kind, so the orchestrator may import them.
