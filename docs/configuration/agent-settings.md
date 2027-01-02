# Agent settings: the `agent` block

The `agent` block selects the coding agent and bounds its work: how it is launched, how long a turn may take, how many agents run at once, and how much an issue or the whole instance may spend. This page declares each key with its default and range, and links to the document that describes what Sortie does with it.

Settings of one runtime, such as its model, are in a block named for the kind. See [Agent kind settings](agent-kind-settings.md).

```yaml
agent:
  kind: claude-code
  max_turns: 5
  max_sessions: 3
  max_concurrent_agents: 4
  max_concurrent_agents_by_state:
    in progress: 3
    to do: 1
  max_cost_usd: 20
  max_daily_cost_usd: 150
```

The column "A change applies" uses these terms:

- **Next attempt:** the next run attempt of any issue, a retry included. A running session keeps the old value.
- **Next tick:** the next [poll tick](../orchestration/polling-and-selection.md). If the key also affects running sessions, the table says so.

## Kind and command

| Key | Type | Default | Values | Environment variable | A change applies | Effect |
| --- | --- | --- | --- | --- | --- | --- |
| `kind` | string | `claude-code` | `claude-code`, `codex`, `agent-client-protocol`, `mock` | `SORTIE_AGENT_KIND` | Next dispatch of an issue that Sortie does not hold | The agent for every issue that no dispatch rule gives another one. |
| `command` | string or list of strings | depends on the kind; required for `agent-client-protocol` | See [`command`](#command) | `SORTIE_AGENT_COMMAND`, text form only | Next attempt | The command that launches the agent. |

### `kind`

Runtimes such as Copilot CLI and OpenCode run through `agent-client-protocol`. `mock` is for tests and launches no process. Another kind exists only if a build of Sortie registers it.

A [dispatch rule](../orchestration/dispatch-rules.md) or `dispatch.default.agent` can select another kind for an issue. An issue that Sortie already holds, for example for a retry, keeps its kind after a reload.

A kind that is going to be removed draws the advisory `agent.kind.deprecated`. For a kind that is already removed, see [Retired agent kinds](retired-agent-kinds.md).

### `command`

`agent.command` belongs to the default kind alone: the kind in `dispatch.default.agent` if that is set, and otherwise the one in `agent.kind`. Any other kind launches its own default command and never reads this key, because a wrapper written for one runtime would break another. A kind that replaces a removed one launches the converted command.

Both forms launch the program without a local shell:

- **Text:** `command: claude --verbose`. Locally, Sortie splits it at white space. Quotes, `~`, and `$VAR` have no meaning. On an SSH host the text goes to the remote shell as it is.
- **List:** `command: ["/opt/my tools/claude", "--verbose"]`. The first element is the program, and each other element is one argument, passed as written. On an SSH host each element reaches the remote shell as one word. Use this form when a path or an argument contains a space.

A text that ends in `&` puts the agent in the background on an SSH host, and the session then fails, because Sortie waits for the process it started. How the process is launched is in [Process lifecycle](../agents/process-lifecycle.md#the-agent-command).

When a kind would launch nothing, the preflight fails under the check `agent.command`. For the default kind it says `agent.command is required for agent kind "<kind>"`. For any other kind it names the key or rule that selects it. A kind that launches no process, such as `mock`, is not checked.

## Time limits

| Key | Type | Default | Values | Environment variable | A change applies | Effect |
| --- | --- | --- | --- | --- | --- | --- |
| `turn_timeout_ms` | integer | `3600000` (1 h) | `1` or more | `SORTIE_AGENT_TURN_TIMEOUT_MS` | Next attempt | Longest time of one turn. |
| `read_timeout_ms` | integer | `5000` | `1` or more | `SORTIE_AGENT_READ_TIMEOUT_MS` | Next attempt | Longest wait for one answer of the agent at startup and for a direct request. |
| `stall_timeout_ms` | integer | `300000` (5 min) | Any; `0` or less switches it off | `SORTIE_AGENT_STALL_TIMEOUT_MS` | Next tick, running sessions included | Longest silence of an agent before Sortie stops it. |
| `stop_grace_ms` | integer | `5000` | `1` to `9223372036854` | `SORTIE_AGENT_STOP_GRACE_MS` | Next attempt | Time an agent has to exit by itself before it is killed. |
| `max_retry_backoff_ms` | integer | `300000` (5 min) | `1` or more | `SORTIE_AGENT_MAX_RETRY_BACKOFF_MS` | Next time a retry is scheduled | Upper limit of the delay before a retry. |

- **`turn_timeout_ms`** cannot be switched off, because it is the last limit on a turn that nobody watches. It also covers the turns of a self-review. See [Cancellation and the turn timeout](../orchestration/run-lifecycle.md#cancellation-and-the-turn-timeout).
- **`read_timeout_ms`** does not shorten a wait that depends on the model provider. Those waits are in [Timeouts](../agents/adapter-contract.md#timeouts).
- **`stall_timeout_ms`** is measured from the last event of the agent. See [Stall detection](../orchestration/reconciliation.md#stall-detection).
- **`stop_grace_ms`** also lengthens the shutdown of Sortie, because Sortie waits for sessions that are still stopping. A second Ctrl-C ends that wait. The sums are in [How long a stop can take](../agents/process-lifecycle.md#how-long-a-stop-can-take).
- **`max_retry_backoff_ms`** does not limit the wait for a provider's usage limit. See [Delay before a retry](../orchestration/retry-and-backoff.md#delay-before-a-retry).

## Turns and concurrency

| Key | Type | Default | Values | Environment variable | A change applies | Effect |
| --- | --- | --- | --- | --- | --- | --- |
| `max_turns` | integer | `20` | `1` or more | `SORTIE_AGENT_MAX_TURNS` | Next attempt | Most coding turns in one session. |
| `max_concurrent_agents` | integer | `10` | `1` or more | `SORTIE_AGENT_MAX_CONCURRENT_AGENTS` | Next tick | Most agents that run at once. |
| `max_concurrent_agents_by_state` | map of state to integer | empty | `1` or more for each state | none | Next tick | Most agents for issues in one state. |

After each turn Sortie checks the issue, and starts another turn while the issue is active and `max_turns` is not reached. See [The turn loop](../orchestration/run-lifecycle.md#the-turn-loop).

State names in `max_concurrent_agents_by_state` are compared without regard to letter case. A state without an entry has only the global limit. An entry that is no number, or is `0` or less, is ignored, and `sortie validate` warns `type_mismatch`. An entry outside the range of an integer is an error. A lower limit stops no running agent. See [Slots and concurrency limits](../orchestration/polling-and-selection.md#slots-and-concurrency-limits).

## Ceilings

A ceiling limits spend that nobody watches. The value `0` means no ceiling, except for `max_consecutive_absences`.

| Key | Type | Default | Values | Environment variable | A change applies | Limits |
| --- | --- | --- | --- | --- | --- | --- |
| `max_sessions` | integer | `0` | `0` or more | `SORTIE_AGENT_MAX_SESSIONS` | Next tick or retry | Finished sessions of an issue |
| `max_tokens` | integer | `0` | `0` or more | `SORTIE_AGENT_MAX_TOKENS` | Next tick, running sessions included | Tokens of an issue, without cache reads |
| `max_cost_usd` | number | `0` | `0` or more, finite | `SORTIE_AGENT_MAX_COST_USD` | Next tick, running sessions included | Estimated cost of an issue in US dollars |
| `max_daily_cost_usd` | number | `0` | `0` or more, finite | `SORTIE_AGENT_MAX_DAILY_COST_USD` | Next tick or retry | Estimated cost of all issues in a UTC day |
| `max_weekly_cost_usd` | number | `0` | `0` or more, finite | `SORTIE_AGENT_MAX_WEEKLY_COST_USD` | Next tick or retry | The same for a UTC week, from Monday |
| `max_monthly_cost_usd` | number | `0` | `0` or more, finite | `SORTIE_AGENT_MAX_MONTHLY_COST_USD` | Next tick or retry | The same for a UTC calendar month |
| `token_warning_percent` | integer | `0` (off) | `0` to `99` | `SORTIE_AGENT_TOKEN_WARNING_PERCENT` | Next tick, running sessions included | Part of `max_tokens` at which the agent is warned |
| `max_consecutive_absences` | integer | `3` | `1` or more | `SORTIE_AGENT_MAX_CONSECUTIVE_ABSENCES` | Next end of a run, retry, or tick | Runs in a row without evidence of work |

- What counts, what a reached ceiling does, and how a hold ends are in [Spend ceilings](../orchestration/spend-ceilings.md). Each ceiling works without the others.
- `token_warning_percent` has no effect while `max_tokens` is `0`, and it does not apply to the money ceilings. It is never compared with `max_tokens`, so a lower ceiling cannot make a reload fail. After a reload, a running session that was not warned yet is measured against the new threshold. See [Warning before the token ceiling](../orchestration/spend-ceilings.md#warning-before-the-token-ceiling).
- `max_consecutive_absences` [parks](../orchestration/parks.md) an issue whose runs do nothing. It cannot be switched off here. With [`tracker.handoff_evidence: off`](tracker-settings.md#handoff_evidence) no run is judged, so it is never reached.

## Zero and negative values

An absent key and `null` give the default. For other values outside the range, the result depends on the key:

| Key | `0` | Negative |
| --- | --- | --- |
| `turn_timeout_ms`, `stop_grace_ms`, `max_consecutive_absences` | `must be greater than 0` | `must be greater than 0` |
| `max_sessions`, `max_tokens`, and the money ceilings | No ceiling | `must be non-negative` |
| `token_warning_percent` | Off | `must be between 0 and 99` |
| `stall_timeout_ms` | Off | Off |
| `read_timeout_ms` | The default | Accepted, and acts as 30 seconds |
| `max_turns` | The default | Accepted, and acts as `1`; each run logs `clamped agent max_turns to 1` |
| `max_retry_backoff_ms` | The default | Accepted, and acts as the default |
| `max_concurrent_agents` | The default | Accepted, and no agent starts |

## Errors

The errors have the form of every [configuration error](validation.md#form-of-configuration-errors). Those for values that are not numbers are in [Values of another type](loading-and-reload.md#values-of-another-type).

| Setting | Message | Cause |
| --- | --- | --- |
| `agent.kind` | `expected string, got <type>` | Another type |
| `agent.command` | `expected string or list, got <type>` | Another type |
| `agent.command` | `must not be an empty list` | A list without elements |
| `agent.command[<i>]` | `expected string, got <type>` | An element of another type |
| `agent.command[<i>]` | `must not be empty` | An empty element, or a first element of white space only |
| `agent.stop_grace_ms` | `must not exceed 9223372036854 (about 292 years), got <value>` | More than a duration can hold |
