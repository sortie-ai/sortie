# Notifications: the `notifications` list and its events

The `notifications` list in `WORKFLOW.md` decides where Sortie sends messages about its work: to Slack, Telegram, Discord, or an HTTP endpoint, and as comments on the tracker issue. Each entry is one destination, and its `events` list names the event types it receives.

Events come from the agent and from Sortie. The agent creates `agent.message` by calling the [`notify_operator` tool](../agents/tools.md#notify_operator), and Sortie creates every other event in the [catalog](#event-catalog). How an event is sent, and the JSON body of a webhook, are in [Notification delivery](notification-delivery.md). How an operator replaces the text is in [Notification template rules](notification-template-rules.md).

```yaml
notifications:
  - kind: tracker_comment
    events: [session.completed, session.stopped, session.failed, escalation.ci_failure, auto_merge.merged, budget.held]
  - kind: slack
    webhook_url: $SORTIE_SLACK_WEBHOOK_URL
    events: [agent.message, session.stopped, session.failed]
    max_per_session: 20
  - kind: telegram
    bot_token: $SORTIE_TELEGRAM_BOT_TOKEN
    chat_id: -1001234567890
    events: [agent.message, session.failed]
  - kind: discord
    webhook_url: $SORTIE_DISCORD_WEBHOOK_URL
    events: [agent.message, session.failed]
  - kind: webhook
    url: $SORTIE_OPS_WEBHOOK_URL
    events: [session.started, session.completed, session.stopped, session.failed]
```

## Settings of an entry

The value is a list, so a second channel is a second entry. Without the key, or with an empty list, Sortie sends only comments on the issue: the [default comments](#default-comments-without-an-entry) and those that [deprecated settings](#deprecated-comment-settings) enable.

No key has an environment override. For reloads, see [When a configuration change applies](notification-delivery.md#when-a-configuration-change-applies).

| Key | Type | Default | Values | Effect |
| --- | --- | --- | --- | --- |
| `kind` | string | required | `webhook`, `slack`, `telegram`, `discord`, `tracker_comment` | Selects the destination. |
| `events` | list of strings | `[agent.message]`; required on `tracker_comment` | Names from the catalog, none repeated | The event types the entry receives. |
| `max_per_session` | integer | `20` | `0` or more; `0` selects the default | Cap on `notify_operator` calls in one agent run. |
| `templates` | map | none | Event type to template; not on `webhook` | Replaces the text of an event. |
| `locale` | string | `en` | A BCP 47 language tag; not on `webhook` | Selects the plural rules for the entry's templates. |

### `events`

There is no wildcard and no filter beyond the event type. An empty list on a backend entry receives nothing. On `tracker_comment` it receives only the comments that [deprecated settings](#deprecated-comment-settings) enable.

### `max_per_session`

The cap belongs to the agent run, not to the entry. When several entries receive `agent.message`, the largest non-zero value among them is the cap. The default applies only when each of them has `0`, `null`, or no value. `0` never means unlimited.

The value has no effect on an entry that does not receive `agent.message`. Sortie's own events never count against the cap, and it never suppresses one. What counts as a call is in the description of the [`notify_operator` tool](../agents/tools.md#notify_operator).

### Fields of each backend

`$VAR` references in these fields are resolved. For secrets, follow [Secrets in an entry](notification-delivery.md#secrets-in-an-entry).

| `kind` | Field | Required | Value |
| --- | --- | --- | --- |
| `webhook` | `url` | yes | Endpoint that receives the JSON body |
| `slack` | `webhook_url` | yes | Slack incoming webhook URL |
| `telegram` | `bot_token` | yes | Token of the bot |
| `telegram` | `chat_id` | yes | Target chat: an integer or a string |
| `discord` | `webhook_url` | yes | Discord channel webhook URL |
| `discord` | `allowed_mentions` | no | Map of the users and roles a message may ping |

`chat_id` takes a numeric id, written as a number or as a string, or the `@username` of a public channel or supergroup.

`allowed_mentions` takes the lists `users` and `roles`, each with at most 100 Discord ids. An id consists of digits and is written as a string or an integer. Any other key, a longer list, or an id that is not digits is rejected, [not always at load](notification-delivery.md#a-wrong-entry-that-receives-only-agentmessage). What the setting changes is in [Mentions](notification-template-rules.md#mentions).

A `tracker_comment` entry takes only `kind`, `events`, `templates`, and `locale`.

## Who receives an event

Routing depends only on the configuration and the event, and the agent never chooses a destination. An event is routed to the entries that list it, plus the issue comments that [`tracker_comment` adds](#comments-on-the-issue-tracker_comment). However many settings select a destination, it gets one copy of an event, except when [one escalation](notification-delivery.md#events-sortie-creates) is sent again. `agent.message` is also routed to backend entries without `events`.

`notify_operator` is offered to the agent only when at least one entry receives `agent.message`. A call changes nothing in the orchestrator: it does not stop retries, hand off the issue, or release a claim. An agent that needs that effect writes the [`.sortie/status` file](../agents/status-file.md).

## Event catalog

The catalog is closed: validation accepts exactly these names.

| Event type | Sent when | Severity |
| --- | --- | --- |
| `session.started` | A run starts, after the in-progress transition and before the workspace is prepared | `info` |
| `session.completed` | A run exits normally without a stop status from the agent | `info` |
| `session.stopped` | A run exits normally on `blocked`, `needs-human-review`, or `no-change-needed` | `warning`; `info` for `no-change-needed` |
| `session.failed` | A run exits with an error, or its handoff is withheld | `warning` |
| `handoff.held` | A new [handoff hold](../orchestration/handoff-hold.md) starts | `info` |
| `escalation.ci_failure` | The CI reaction hands its subject to a person, or a handoff hold needs one | `warning` |
| `escalation.review_comments` | The review reaction hands its subject to a person | `warning` |
| `escalation.bot_review` | The bot review reaction hands its subject to a person | `warning` |
| `escalation.merge_conflicts` | The merge conflict reaction hands its subject to a person | `warning` |
| `escalation.auto_merge` | The auto-merge reaction hands its subject to a person | `warning` |
| `escalation.merge_completion` | The merge completion reaction hands its subject to a person | `warning` |
| `auto_merge.merged` | Auto-merge merges a pull request, or its merge call finds it already merged | `info` |
| `budget.held` | `agent.max_sessions`, `agent.max_tokens`, or `agent.max_cost_usd` holds an issue out of dispatch; once per hold | `warning` |
| `stage.advanced` | A [stage hop](../orchestration/stages.md#what-a-hop-does) is made | `info` |
| `stage.not_advanced` | A stage hop is due and not made | `warning` |
| `agent.message` | The agent calls `notify_operator` | set by the agent |

A run that Sortie cancels sends no session event when it ends. Its `session.started` may already have been sent.

**Runs without `session.started`.** Only a run that drives issue state sends it. Runs that a pull request label starts do not, because they never move the issue ([`label_commands`](../reactions/label-commands.md)).

**Withheld handoff.** Before the handoff, Sortie looks for evidence that the run did work. Without it, [`tracker.handoff_evidence`](../orchestration/handoff.md#withheld-handoff) can withhold the handoff, and the run counts as failed.

**Escalations.** An `escalation.*` event is sent under every value of `reactions.<kind>.escalation`, `none` included. With [one exception](notification-delivery.md#events-sortie-creates), that setting decides only the label and the [deprecated comment](#deprecated-comment-settings).

**End of a handoff hold.** `escalation.ci_failure` is also sent when a hold ends for a reason that needs a person, and when the tracker refuses the handoff write at the end of a hold. See [How a person is told](../orchestration/handoff-hold-end.md#how-a-person-is-told).

**Provider usage limit.** Repeated refusals of one issue by a provider's usage limit send one `session.failed`, and the retries between them send no `session.started`. See [One notification per refusal episode](../orchestration/usage-limit-hold.md#one-notification-per-refusal-episode).

**Stage hops.** A run that ends with a stage hop sends its session event too, and the text of that event names no re-queue. `stage.advanced` is sent even when an old stage label could not be removed. `stage.not_advanced` carries the reason: `failed` when the next label could not be added, or `ceiling` when the hop ceiling was reached.

## The built-in text

Sortie builds a title and a body from the facts of each event. The title is the issue and the event type, as in `PROJ-123: session.failed`. For `agent.message` both are the agent's own words.

Slack, Telegram, and Discord receive one text: a line with the severity and the title, as in `[WARNING] PROJ-123: session.failed`, then the body. A tracker comment receives the body alone. Both end with the [agent's statement](#the-agents-statement-on-sessionstopped) when the event carries one.

What the body of a session event says:

- `session.started` says only that a session started.
- `session.completed` and `session.stopped` give the duration and the number of turns. The first also says when the issue is re-queued, and the second names the agent's status.
- `session.failed` gives the duration and whether a retry is scheduled, never the error.

What the body of an escalation says:

- `escalation.*` names the pull request or the commit, what Sortie tried, and what a person has to do.
- After used-up CI fixes, `escalation.ci_failure` also lists each failing check with its conclusion and, if known, its details link. With `hold_handoff` on, the list can include checks that the base branch does not require.
- At the end of a handoff hold, `escalation.ci_failure` says instead that the issue was handed off without passed checks, or that the tracker refused the move. The reason follows.

What the other bodies say:

- `handoff.held` names the first seven characters of the pushed commit, or the pull request when the commit is unknown, and the longest time the handoff waits.
- `stage.*` names the source and target rules, the hop count, and the chain identifier. `stage.not_advanced` adds the reason.
- `auto_merge.merged` names the pull request, the merge strategy, and the merge commit when the forge reports one.
- `budget.held` says when the hold was recorded, and names the ceiling that was reached and the setting that raises it. It states the use of each budget that is set and was read, and the number of sessions stopped in flight when there are any. The estimated cost appears only while `agent.max_cost_usd` is above `0`. A token count or cost that leaves spend out reads `at least`, and `not measured` or `unknown` when nothing of it is known.

## Comments on the issue: `tracker_comment`

A `tracker_comment` entry posts each event it receives as a comment on the event's issue, through the configured tracker. Every comment Sortie posts goes through this destination. The tracker adapter converts the text to the format of its tracker.

- At most one entry has this kind, and `tracker.kind` MUST be set.
- The entry MUST write `events`.
- It MUST NOT list `agent.message`, so messages from the agent never reach the issue.

### Which events become comments

The destination receives the union of these sets:

- the events its entry lists;
- the events that the [deprecated settings](#deprecated-comment-settings) `tracker.comments.*` and `escalation: comment` select;
- while no `tracker_comment` entry exists, the [default comments](#default-comments-without-an-entry).

An entry never withdraws a comment that a deprecated setting enables.

### Default comments without an entry

While a tracker is configured and no `tracker_comment` entry exists, the issue receives these comments:

- `auto_merge.merged`;
- `budget.held`;
- `escalation.ci_failure`, only when it reports a handoff hold that needs a person or whose write the tracker refused.

An entry ends all of these. It is the operator's full statement of what the issue receives, so it posts these events only when it lists them, or when `reactions.ci_failure.escalation: comment` selects the CI event.

### What a comment may reveal

People outside the deployment can often read a tracker issue. Sortie's own text in a comment MUST NOT hold error text, the agent's session identifier, or the agent kind. The same holds for what a [template can see](notification-template-rules.md#the-public-view). What an operator writes as literal template text is the operator's responsibility.

### The record of posted comments

After a successful post, Sortie stores the comment's identity under the issue before the delivery counts as complete. This record is how Sortie later tells its own comments from those of people.

- If the record cannot be written, Sortie logs an error and the delivery still succeeds. A failed delivery could make the producer post the comment again.
- If the post fails, or its response is lost, nothing is recorded, and nothing is added to the comment text in its place.
- The tracker lists a comment from the moment it creates it, and the record exists once the delivery returns. Only a reader that waited for that delivery is sure to find it.

## The agent's statement on `session.stopped`

An agent that stops with a status can write its reason below the status in `.sortie/status`. This is the agent's statement. Only `session.stopped` carries it, and never in the body. `session.failed` has none, even when a `needs-human-review` handoff was withheld.

| Destination | Where the statement goes |
| --- | --- |
| `tracker_comment`, `slack`, `telegram`, `discord` | After the body and a blank line, as written |
| `webhook` | In the key `agent_text`, apart from `body` |
| An entry with a template for `session.stopped` | Only where the template puts it |

Without a statement, the message has no extra line and no extra key.

Before the statement leaves Sortie, it is [cleaned, and known secrets are masked](../agents/status-file.md#how-the-statement-is-cleaned). Masking [does not cover](../agents/status-file.md#what-masking-does-not-cover) every kind of private text.

## Deprecated comment settings

These older forms keep working, and no removal date is set. Each one in use draws one warning that names the replacement. It is logged when the form first appears in the configuration, and again only if the form was gone in between, never per event. `sortie validate` and the dry run show it too, and it changes neither the verdict nor the exit status.

| Deprecated form | Replacement | Check name |
| --- | --- | --- |
| `tracker.comments.on_dispatch: true` | List `session.started` | `tracker.comments.on_dispatch.deprecated` |
| `tracker.comments.on_completion: true` | List `session.completed` and `session.stopped` | `tracker.comments.on_completion.deprecated` |
| `tracker.comments.on_failure: true` | List `session.failed` | `tracker.comments.on_failure.deprecated` |
| `reactions.<kind>.escalation: comment` | Set `escalation: none` and list `escalation.<kind>` | `reactions.<kind>.escalation.deprecated` |
| Default comment for `auto_merge.merged` | List `auto_merge.merged` | `notifications.tracker_comment.implicit_auto_merge` |
| Default comment for `budget.held` | List `budget.held` | `notifications.tracker_comment.implicit_budget_hold` |
| Default comment for a handoff hold | List `escalation.ci_failure` | `notifications.tracker_comment.implicit_handoff` |
| A backend entry without `events` | Add `events: [agent.message]` | `notifications[<i>].events.missing` |

"List" means in the `events` of a `tracker_comment` entry. Remove a `tracker.comments` key after its events are listed.

When each warning appears:

- **`tracker.comments.*`**: the key resolves to `true`, from the file or from `SORTIE_TRACKER_COMMENTS_ON_DISPATCH`, `SORTIE_TRACKER_COMMENTS_ON_COMPLETION`, or `SORTIE_TRACKER_COMMENTS_ON_FAILURE`.
- **`escalation: comment`**: the reaction has a `provider`. This covers every reaction with an `escalation.*` event.
- **Default comments**: `tracker.kind` is set, no `tracker_comment` entry exists, and the feature is on. For `auto_merge.merged` that means `reactions.auto_merge.provider`. For `budget.held` it means `agent.max_sessions`, `agent.max_tokens`, or `agent.max_cost_usd` above `0`. For a handoff hold it means `reactions.ci_failure.provider` with `hold_handoff: true`.

### Example: moving to `tracker_comment`

Each example is a complete `WORKFLOW.md`. The old form, with completion and failure comments, a commenting CI reaction, and a Slack channel for the agent:

```markdown
---
tracker:
  kind: github
  api_key: $SORTIE_GITHUB_TOKEN
  project: acme/billing-api
  active_states: [todo]
  terminal_states: [done]
  comments:
    on_completion: true
    on_failure: true

reactions:
  ci_failure:
    provider: github
    escalation: comment

notifications:
  - kind: slack
    webhook_url: $SORTIE_SLACK_WEBHOOK_URL
---

Work on {{ .issue.title }}.
```

The same messages without deprecated settings:

```markdown
---
tracker:
  kind: github
  api_key: $SORTIE_GITHUB_TOKEN
  project: acme/billing-api
  active_states: [todo]
  terminal_states: [done]

reactions:
  ci_failure:
    provider: github
    escalation: none                 # no label; the comment comes from the entry below

notifications:
  - kind: tracker_comment
    events: [session.completed, session.stopped, session.failed, escalation.ci_failure, auto_merge.merged, budget.held]
  - kind: slack
    webhook_url: $SORTIE_SLACK_WEBHOOK_URL
    events: [agent.message]
---

Work on {{ .issue.title }}.
```

## Configuration errors

Every mistake below stops the start, is reported by `sortie validate`, and [rejects a reload](notification-delivery.md#when-a-configuration-change-applies). `N` is the position of the entry, and `M` the position in `events`, both from 0.

A failed start prints `sortie: config: ` before the message, and a rejected reload logs it after `config: `. `sortie validate` prints `error: config.notifications[N]...`. Errors in `templates` and `locale` are in [The check at load](notification-template-rules.md#the-check-at-load).

| Message | Fix |
| --- | --- |
| `notifications: expected sequence, got <type>` | Write a list of entries. |
| `notifications[N]: expected map, got <type>` | Write a map. |
| `notifications[N].kind: kind is required and must be a non-empty string` | Add the `kind`. |
| `notifications[N].kind: expected string, got <type>` | Write the kind as a string. |
| `notifications[N].max_per_session: must not be negative` | Use `0` or more. |
| `notifications[N].max_per_session: invalid integer value: <value>` | Write an integer. |
| `notifications[N].events: expected sequence, got <type>` | Write a list. |
| `notifications[N].events[M]: expected string, got <type>` | Write the event name as a string. |
| `notifications[N].events[M]: unknown event type "<v>"; valid: <catalog>` | Use a name from the message. |
| `notifications[N].events[M]: event type "<v>" is listed more than once` | Remove the repeat. |
| `notifications[N].events[M]: agent.message cannot be posted as a tracker comment` | Remove it from the `tracker_comment` entry. |
| `notifications[N].events: a tracker_comment entry must list its events; write [] to post only what the deprecated settings enable` | Add `events`. |
| `notifications[N].kind: only one notifications entry may have kind tracker_comment` | Merge the entries. |
| `notifications[N].kind: kind tracker_comment requires a configured tracker` | Set `tracker.kind`, or remove the entry. |
| `notifications[N].<key>: kind tracker_comment takes only kind, events, templates, and locale` | Remove the key. |
| `notifications[N].kind: <reason>` | Use a kind from the settings table. |
| `notifications[N]: <reason>` | Fix the backend field the reason names, often a secret that resolved to an empty string. |

The messages that end in `<reason>` cover an entry that receives an event Sortie creates. For the others, see [A wrong entry that receives only `agent.message`](notification-delivery.md#a-wrong-entry-that-receives-only-agentmessage).
