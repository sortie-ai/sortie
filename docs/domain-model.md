# Domain model: issue, run attempt, live session, and retry entry

These records are what the orchestrator works with, whichever tracker and agent runtime are configured. Adapters turn the answers of a tracker or a runtime into them, so the core never sees a vendor's own format. This document gives the meaning of their fields, the rules for identifiers, and who owns each state in memory.

Table columns are in [storage](storage/tables-runs.md), and the members of the JSON API are in [openapi.json](openapi.json).

## Issue

An issue is one tracker item in normalized form. Dispatch, prompt templates, and the API all read it. A text the tracker does not supply is an empty string.

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | string | Stable ID inside the tracker. |
| `identifier` | string | Readable key, such as `ABC-123`. |
| `display_id` | string | Qualified form of `identifier`, such as `owner/repo#9`. Empty when `identifier` needs none. |
| `title`, `description` | string | Text of the issue. |
| `priority` | integer or none | The tracker's own number. Rule conditions and templates read it; it does not order dispatch. |
| `priority_name` | string | The tracker's own word for the priority. |
| `priority_rank` | integer or none | Place in the tracker's priority order, lower first. |
| `state` | string | Tracker state name, in its original letter case. |
| `branch_name` | string | Branch named by the tracker. |
| `url` | string | Web link. |
| `labels` | list of strings | Lowercase. Empty, not absent, when there are none. |
| `assignee` | string | Identity as the tracker gives it. |
| `issue_type` | string | The tracker's type, such as Bug or Story. |
| `parent` | object or none | `id` and `identifier` of the parent issue, for prompts. |
| `comments` | list or none | [Comments](#comment), oldest first. None means that they were not fetched. |
| `blocked_by` | list | [Blockers](#blocker). |
| `created_at`, `updated_at` | timestamp | Times reported by the tracker. |

### Fields with a rule of their own

- **`priority_rank`** can be compared only among the issues of one listing, and only the [candidate order](orchestration/candidate-order.md) reads it.
- **`state`** can be empty on a tracker that derives it from labels, and such an issue is not dispatched ([no state label](trackers/label-states.md#no-state-label)).
- **`assignee`** and **`issue_type`** can be conditions of a [dispatch rule](orchestration/dispatch-rules.md) and are available to templates.

### Comment

| Field | Meaning |
| --- | --- |
| `id` | ID of the comment in the tracker. |
| `author` | Display name or user name. |
| `body` | Text. |
| `created_at` | The tracker's timestamp, unchanged. |
| `author_id` | Login or account ID, never a display name; compared exactly. Empty when the tracker reports no author. |
| `author_kind` | Kind of the account, see below. |
| `updated_at` | The tracker's timestamp of the last change, or empty. |

Prompt templates receive only `id`, `author`, `body`, and `created_at`. A tracker without accounts, the [file tracker](trackers/file-tracker.md), reports its one author string as `author_id`.

Both timestamps are RFC 3339 with optional fractional seconds and an offset of `Z` or `±hh:mm`, or the same with `±hhmm`. One parser reads exactly these forms. `updated_at` narrows a read and never decides whether a comment is new.

| `author_kind` | Account |
| --- | --- |
| `person` | A person |
| `bot` | An automation account |
| `app` | A person's account, where the tracker reports that an app created the comment for it |
| `external` | A person outside the tracker's own users, such as a service-desk customer, or someone without an account whose comment an integration relayed |
| empty | The read cannot tell |

### Blocker

Each entry of `blocked_by` has `id`, `identifier`, `state`, and `display_id`. An unknown value is an empty string. A blocker with an empty or unknown state counts as not finished. An adapter that qualifies the `display_id` of its issues qualifies that of blockers in the same way.

The list is authoritative unless the issue is marked `blockers_unresolved`. That mark means the blockers were not read. Dispatch then treats the issue as blocked. [Blockers](orchestration/blockers.md) says when they are read.

## Identifiers and normalization

| Name | Rule |
| --- | --- |
| Issue ID | Used for tracker calls and as the key of state in memory and in the store. |
| Issue identifier | Used in logs and for the name of the workspace. |
| Workspace key | The issue identifier with each character outside `[A-Za-z0-9._-]` replaced by `_`. It is the name of the workspace directory. |
| Issue state | Compared without regard to letter case. |
| Session ID | Opaque string from the agent adapter. How it is composed, for example from a thread and a turn, is the adapter's matter. |
| Dispatch ID | Opaque string that Sortie makes at each dispatch and never reuses. |

An identifier that is empty, or whose key would be `.`, `..`, or `.sortie` in any letter case, is refused. The rest of the path rules are in [workspaces](orchestration/workspaces.md).

A session ID and a dispatch ID differ because a resumed session keeps its session ID over several dispatches. The dispatch ID identifies the running session to the tool server, and it is the key of the run's history row and of its stored agent events.

## Run attempt

A run attempt is one execution of the agent for one issue. It becomes a row of run history when it ends. A failed CI check also gets a row, which no dispatch produced, with the status `ci_failed`.

- **Identity**: issue, dispatch ID, workspace path, SSH host (empty for a local run), and the agent session. In memory the attempt number is absent for a first run and 1 or more for a retry or continuation. Run history counts from 1, so a first run is 1 there.
- **Time**: start and end, and `last_prompt_at`, the moment the last turn began, self-review turns included, taken before its prompt was sent. It is empty when no turn started. A [park](orchestration/parks.md#the-park-template-variable) uses it as the start of its comment window.
- **Selection**: agent kind, `rule_name`, `template_id`, `configured_model`, and `configured_effort`, as they were at dispatch. `rule_name` is empty for the workflow-wide fallback and `default` for `dispatch.default`. An empty `template_id` is the body of `WORKFLOW.md`.
- **Model**: `configured_model` is what the operator asked for, and `reported_model` is what the runtime last named. They can differ for good reasons, such as aliases and fallbacks, so Sortie never compares them or overwrites one with the other.
- **Effort**: an empty `configured_effort` leaves the runtime's default. Some agent kinds set the level in the session. A continued session of such a kind then keeps the level it has.
- **Cause**: `trigger` is what started the retry that dispatched the run, kept when the retry is put back. It is empty for a dispatch from a poll tick and for a reaction other than a CI fix. `reaction_kind` names the reaction, if any.
- **End**: `status`, `error`, `declared_outcome` (the recognized value of [`.sortie/status`](agents/status-file.md)), and `agent_text`, the statement beside it.
- **Stage**: the chain, the stage before, and the hop decision at the end, in [stages](orchestration/stages.md).
- **Usage**: token figures, their sources and completeness, and amounts the runtime reported, in [usage accounting](agents/usage-accounting.md).

A value that a row does not record is unknown, which differs from empty. Empty says that there was none.

### Run status

The status is not just how the worker ended. Sortie's own decisions can change it:

| `status` | Meaning |
| --- | --- |
| `succeeded` | The agent ended normally, and the handoff was not withheld. |
| `failed` | The run ended with an error, or its [handoff was withheld](orchestration/handoff.md#withheld-handoff). |
| `needs_person` | The run ended as `turn_input_required`. |
| `cancelled` | Sortie stopped the run for a reason other than a budget, outside self-review. |
| `budget_stopped` | The token or money ceiling of the issue stopped the run. |
| `usage_limited` | A provider usage limit refused the run before it did any work. |
| `ci_failed` | A failed CI check, not an agent run. |

**`succeeded` does not say that work was observed.** It also covers a handoff with an undeterminable verdict under `observed`, each normal exit under `off`, and a withheld verdict whose verification read found the issue terminal. No column stores the verdict. So a success rate says nothing about whether agents produced work, and runs recorded under different `tracker.handoff_evidence` policies do not compare.

**A run cancelled during [self-review](orchestration/self-review.md#how-the-phase-ends)**, other than by a budget, ends normally and gets the status of a normal end.

**`cancelled`** rows carry the reason in `error`, which replaces an error the worker reported while it was stopped:

| `error` | Cause |
| --- | --- |
| `stall timeout exceeded` | Stall detection |
| `issue reached terminal state: <state>` | The tracker reported a terminal state |
| `issue left the active states: <state>` | A state neither active nor terminal; without `: <state>` when the tracker reported none |
| `service shutting down` | Shutdown |

**`budget_stopped`** covers a run stopped in flight, and one whose [self-review](orchestration/self-review.md) the ceiling cut short or kept from starting. A run that was cancelled for another reason first, or that ended by itself before the stop reached it, keeps the status it would have had. For the money ceiling, `error` names the estimated cost and the ceiling.

**`usage_limited`** needs proof that no work was done, and a missing token figure alone is never read as zero. These runs do not count toward `agent.max_sessions`, but they do count as runs of the issue. The conditions are in [usage limit hold](orchestration/usage-limit-hold.md).

## Live session

A live session is what Sortie tracks while the agent of a run is active.

| Field | Meaning |
| --- | --- |
| `session_id`, `thread_id`, `turn_id` | Identifiers from the adapter. |
| `agent_pid` | Process ID of the agent, if known. |
| `last_agent_event`, `last_agent_timestamp`, `last_agent_message` | Type, time, and short text of the newest agent event. |
| `agent_input_tokens`, `agent_output_tokens`, `agent_total_tokens` | Tokens of the run so far. |
| `last_reported_*_tokens` | The last absolute values the agent reported, kept so that a repeated report is not counted twice. |
| `reported_amounts` | Amounts of the run so far in the units the agent reported. |
| `turn_count` | Turns started in this run. |
| `dispatch_labels` | Labels of the issue as read at the dispatch. No later read changes them, and a [stage hop](orchestration/stages.md#what-a-hop-does) works from them. |
| `retained_events` | The run's agent events, numbered from 1 and limited in count and bytes. |

- The worker counts a turn when it starts, self-review turns included, whichever events the agent emits.
- Of the `reported_amounts`, the running cost estimate and the money ceilings read only US dollars. Another unit is recorded and never counts toward a ceiling.
- The retained events are stored with the history row when the run ends. Limits are in [event retention](observability/event-retention.md).

## Retry entry

A retry entry is a run that is scheduled for later. An issue has at most one. The rules are in [retry and backoff](orchestration/retry-and-backoff.md).

| Field | Meaning |
| --- | --- |
| `attempt` | Number of the retry, from 1. |
| `due_at_ms` | When it is due, as Unix time in milliseconds, in memory and in the store. |
| `error` | Why the run before it failed, or empty. |
| `trigger` | What created this entry, such as `error`, `continuation`, or `usage_limit`. Empty for a reaction other than a CI fix, and for a label command. |
| `origin_trigger` | What started the retry. A put-back keeps it, and the run records it as its `trigger`. |
| `usage_limit_notified` | The run before it ended in a usage-limit refusal, so that refusal is not announced again. |
| rule, template, agent kind, model, stage, pass, session | Taken from the run it follows. The pass is its chain identifier and the start of its first run. |
| title, link, type, labels, state | The issue as last read for this entry. |
| timer, `keeps_slot`, `reaction_kind` | Exist only in memory. |

Labels that were not read differ from an empty list. An entry with a title or link and no labels takes type, labels, and state from its next read and keeps the title and link.

An entry for a reaction or a label command has no stored row, so it does not survive a restart. After a restart, the timers of the other entries are rebuilt from `due_at_ms`.

## Runtime state and its owner

The orchestrator holds one authoritative state in memory. Only its event loop changes it, so two parts of Sortie never decide about the same issue at once. Workers, reads, and API requests send messages to the loop or read a published snapshot.

| State | Holds | After a restart |
| --- | --- | --- |
| `running` | Live session of each running issue | Empty |
| `claimed` | Issues that are running, queued for a retry, or being dispatched | Rebuilt from stored retries |
| `retry_attempts` | Retry entries | Loaded, except reaction and label command entries |
| `parked`, `park_releases` | [Parks](orchestration/parks.md) and releases no run has used yet | Loaded |
| `stage_hops` | Consecutive [stage hops](orchestration/stages.md) | Loaded |
| `handoff_holds` | [Held handoffs](orchestration/handoff-hold.md) | Loaded |
| `usage_limit_holds` | [Usage limit holds](orchestration/usage-limit-hold.md) | Loaded |
| `attention_acknowledgements` | Acknowledged [attention items](observability/attention.md) | Loaded |
| `agent_totals` | Tokens and run time of ended sessions | Loaded |
| `pending_reactions` | [Watches](reactions/watch.md) of pull requests | Recovered from run history and stored escalations |
| `budget_exhausted` | Issues at a [spend ceiling](orchestration/spend-ceilings.md) | Recomputed from run history |
| `held` | Candidates the last dispatch pass held back | Empty until the next pass |
| `usage_windows` | Newest usage window reports per agent kind | Empty |
| `completed` | Issues with a normal exit; bookkeeping that decides nothing | Empty |
| `poll_interval_ms`, `max_concurrent_agents` | Values in force | Read from the configuration |

The [issue outcome](orchestration/issue-outcome.md) is not part of this state. It is kept only in the store.
