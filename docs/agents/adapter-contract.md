# Agent adapter contract

An agent adapter lets Sortie drive one coding agent runtime, or one family of them, without the orchestrator knowing which runtime it is. It starts and stops the agent, runs turns, and turns whatever the runtime prints or sends into Sortie's own events, results, and error kinds. This page is the contract that every adapter meets.

Neighboring subjects have pages of their own:

- How an agent process is launched, read, and stopped: [process-lifecycle.md](process-lifecycle.md).
- The events of a turn: [events.md](events.md). Token counts and reported amounts: [usage-accounting.md](usage-accounting.md). Provider quotas: [usage-windows.md](usage-windows.md).
- The check that runs before the first turn: [credential-verification.md](credential-verification.md).
- Steps to add a kind: [adding-an-agent-adapter.md](../contributing/adding-an-agent-adapter.md).

The handshake, framing, and quirks of one runtime are in its adapter notes.

## Built-in agent kinds

`agent.kind` names the adapter. The kinds differ most in how a session maps to processes:

| Kind | Session model | What the adapter reads |
| --- | --- | --- |
| `claude-code` | One subprocess per turn | Newline-delimited JSON of `claude -p --output-format stream-json --verbose` |
| `codex` | One `codex app-server` subprocess per session | JSON-RPC 2.0 on standard input and output |
| `agent-client-protocol` | One subprocess per session, where a turn is one open request that ends with a declared stop reason | Newline-delimited JSON-RPC of the runtime that the agent command names |
| `mock` | No process | Canned events for tests |

Every kind but `mock` runs locally or [over SSH](ssh-workers.md).

## Operations

| Operation | Input | Result |
| --- | --- | --- |
| `StartSession` | Workspace, agent configuration, settings block, an optional session id to resume, the SSH host | A session handle |
| `RunTurn` | The session, the prompt, the issue, a callback for events | The turn result and, for a turn that did not complete, an error |
| `StopSession` | The session | The agent is stopped |

- `StartSession` launches or connects to the agent in the workspace. An adapter with one process per turn does not launch the agent here.
- `RunTurn` runs one turn and returns when it has completed, failed, or been cancelled. It delivers events through the callback while the turn runs. The result carries the outcome, not the events. An adapter MUST NOT call the callback after `RunTurn` has returned.
- `StopSession` is called once per started session, also after a failed turn.
- One adapter instance serves all concurrent runs of its kind, so it MUST be safe for concurrent use.

The worker calls them in this order: the [credential check](credential-verification.md) in a session of its own, unless a fresh proof exists, then `StartSession`, then `RunTurn` once per turn on the same session, then `StopSession`. The whole run is in [run-lifecycle.md](../orchestration/run-lifecycle.md).

The handle is opaque to the orchestrator. It may read the session id, the process id, whether the session carried its history, and whether the runtime can reach Sortie's tools.

## Settings reach a session, not an adapter

Sortie constructs an adapter once per process, without settings, and the adapter keeps none. Each `StartSession` receives the settings block that was resolved for this run. The adapter keeps what it parsed in the state of that session, so a reloaded block or the model of a dispatch rule reaches the next session. The block is read-only, and a missing block reads as an empty one.

A block with a fault that the adapter reports fails `StartSession` before anything launches, with the error kind `agent_not_found` and the same text that `sortie validate` prints for the fault. This is a second line of defense: the orchestrator refuses such a block before it dispatches, with the log message `agent settings refused`.

### Model and effort

A kind that has the keys `model` and `effort` reads each through the one shared reader. A wrong type is a fault, except for keys where it counts as absent, `agent-client-protocol.model` among them: see [Wrong types](../configuration/agent-kind-settings.md#wrong-types). The values hold for every turn of the session, and the first turn of a resumed session gets them exactly as a new session does.

- A kind MUST NOT rely on the runtime to remember a value from an earlier session. A runtime can keep a session's model and forget its reasoning level, and a resumed session runs with the settings of its own run, which can differ.
- A kind whose runtime keeps these values as session configuration sets them once when a session opens, before the first turn. This covers created, continued, and credential-verification sessions.
- Such a kind cannot send an absent value. A continued session without a configured level or model therefore runs with what its runtime holds for it, and the adapter logs that value when the session opens.
- The configured level outranks each input of the host that names one. Where an environment variable would outrank the delivered level, the adapter [withholds that variable](process-lifecycle.md#environment-and-working-directory) from every launch of a session that sets the level. A cap in the runtime's own settings still applies.

The keys, and what happens when a runtime does not apply a value, are in [agent-kind-settings.md](../configuration/agent-kind-settings.md). `agent-client-protocol` sets its session values in a fixed order, which [Options of a session](../configuration/agent-client-protocol-settings.md#options-of-a-session-config_options-model-effort) explains.

## Registration and layering

An adapter package registers its kind, a constructor without arguments, and its declarations in `init()`. `cmd/sortie` blank-imports each kind package only to trigger that registration. It resolves kinds through the registry, and the orchestrator receives an adapter as an interface value. That is why a new kind needs no change in the dispatch logic.

Registration panics on an empty kind, a duplicate kind, or usage sources that fail their check. Each of these is a programming error, and the binary stops at start.

`go build` accepts a layering violation, so a contract test over the source enforces these rules:

- The orchestrator MUST NOT import a package that registers a kind. In production code, only `cmd/sortie` blank-imports one.
- An adapter package MUST NOT import another adapter package or the orchestrator. Behavior that two adapters need goes into a shared package named for its concern, never into the domain package.
- A shared package registers no kind and holds no adapter. The contract test lists each one and says whether the orchestrator may import it.
- Production code MUST NOT import a test-support package, that is, one whose non-test files import `testing`.

An adapter normalizes at its boundary. Its exported surface speaks only domain types, and no code outside the package branches on a field or string of one vendor.

## What a kind declares

The orchestrator and `sortie validate` read these declarations instead of asking the adapter. They are read-only after registration. A missing required declaration fails a test that goes through all registered kinds and names the kind, except for usage sources, which already fail registration.

| Declaration | Required | What it says |
| --- | --- | --- |
| `RequiresCommand` | no | The kind launches a command |
| `DefaultCommand` | no | The command it launches when none is configured |
| `ValidateAgentConfig` | no | The offline check of the kind's settings block |
| `LiteralSettings` | no | Settings keys whose strings load as written, without `$VAR` resolution |
| `SessionResumeBlockedBy` | no | Which settings key, if any, stops the kind from resuming a session in a new process |
| `Deprecation` | no | The kind that replaces this one |
| `MCPDialect` | yes | The form in which the runtime takes tool servers, or `none` with a reason |
| `UsageSources` | yes | Where the runtime reports spend |
| `CredentialEnv` | yes | The variables that its runtime reads as the credential for its default provider |
| `EffortForwarding` | yes | `forwarded` or `not_forwarded` for the `effort` key |
| `VerificationContext` | yes | What the credential check still sends |
| `UsageLimitRecognition` | yes | `recognized`, or `not_recognized` with a reason |

A declaration states what the adapter does, not what its runtime could support. "None" is declared explicitly: an empty list of credential variables differs from an undeclared one.

### Command

A kind with a default command needs no `agent.command`. A kind that launches a command and has no default, such as `agent-client-protocol`, launches only a command written for it. `mock` launches none. The value of `DefaultCommand` MUST be the same package value that `StartSession` hands to the shared launch code.

### Credential variables

A [remote launch](ssh-workers.md#environment-variables-of-a-remote-agent) carries the declared variables in the declared order. Each MUST be a valid variable name, MUST NOT repeat, and MUST NOT be the name the SSH carrier reserves. `codex`, `agent-client-protocol`, and `mock` declare an empty list.

### Effort

`forwarded` means that the kind reads `effort` through the shared reader and delivers a non-empty value on every session, credential checks included. The runtime receives its own level name exactly as written and is the only judge of it. Only `mock` declares `not_forwarded`.

A configuration that reaches a `not_forwarded` kind and sets `effort` in that kind's block gets the advisory `agent.effort.not_forwarded`, as a warning of `sortie validate` and once per appearance in the run log. It blocks no dispatch.

### Resume blocked by a setting

`SessionResumeBlockedBy` returns the bare settings key, or an empty string when nothing blocks. For `claude-code` the key is `session_persistence`, when it is off. The function MUST be pure and deterministic, and MUST return an empty string for an empty block.

### Deprecated and retired kinds

A deprecated kind stays registered and runs unchanged. A configuration that reaches it gets the advisory `agent.kind.deprecated`, which names the kind and its replacement, as a warning of `sortie validate` and once per appearance in the run log.

A retired kind has no adapter. Its package registers a retirement instead: the replacement kind, the credential variables of the retired runtime, and a pure, deterministic conversion of its command and settings. A configuration that names the kind is converted when it loads. The replacement MUST be registered, and MUST NOT be deprecated, retired, or the kind itself. A name registered both ways runs as the live kind and gets only its deprecation advisory. These facts stay in the retired kind's own package, so the core names no runtime.

## Session identity

The orchestrator treats a session id as an opaque string. The worker accepts one from these sources:

1. The result of the working session's `StartSession`.
2. The non-empty id of each `session_started` event.
3. The non-empty id of each turn result, for coding turns and self-review turns.

A later report replaces the accepted id, and an empty report is ignored. Ids of the credential-verification session are never accepted. The log message for a change is `agent session id accepted`.

The id in a turn result MUST name only the session that the adapter would continue at the end of that turn. It MUST NOT name an id that the session has already replaced.

The accepted id goes into the [dispatch identity file](workspace-files.md), the result of the run, the session record of the issue, and a continuation retry, which resumes it. Some endings differ:

- **Park.** The [park record](../orchestration/parks.md) keeps the id only when the run before it had no reaction kind and ended normally. The first run after a person releases the park then resumes that session. After any other run the id is not kept.
- **Error before the start.** When a run fails before its session started, the error retry resumes the session that this run was asked to resume. When the session had started, the error retry begins a new one.
- **Stall.** When [stall detection](../orchestration/reconciliation.md) stops a run, its retry resumes the session of that run, unless a restart [loses it](../orchestration/retry-and-backoff.md#what-a-retry-keeps).

## Session continuity

The handle that `StartSession` returns says whether the session carried its predecessor's history. This report is the orchestrator's only source of continuity, which it never infers by comparing ids.

One shared step decides for every kind. A start without a session id to resume is a new session and carries nothing. Otherwise the kind's own probe asks its runtime about the requested id, and the answer decides:

| Answer | Result |
| --- | --- |
| The runtime holds the session and continues it | The session keeps the id and carries its history |
| The runtime does not hold the session, or declines to continue it | A new session with a new id |
| The check got no answer | A new session with a new id |
| The connection to the agent ended, or the start was cancelled | The start fails, no session is returned, and the retry asks for the same id again |

A new session in place of a requested one logs `session resume not continued, starting new session` once, with `resume_id` and `resume_verdict`. It never reports the requested id, so one id names one conversation across restarts.

What each kind reads as confirmation:

- `claude-code`: the runtime's session journal is present on the session's host. A new session gets an id that the adapter assigns, and the id that the runtime reports replaces it.
- `codex`: the app server answers `thread/resume` with a result. The thread id is the session id.
- `agent-client-protocol`: the agent advertised session load or resume, and the call is confirmed. Load is preferred, and it counts only when the agent also replays content of that session. The [protocol notes](../agent-client-protocol-adapter-notes.md) hold the details, such as the spacing of a load after creation.
- `mock`: the requested id equals the configured one.

A kind contributes its probe and its way to start a new session. It MUST use the requested id only through the decided start, MUST return a start failure of the shared step unchanged, and MUST NOT log the fallback itself. When the kind keeps a usage ledger, the ledger starts from the same decision.

## Permission requests and requests for a person

Every agent run is unattended: no person can grant a permission or answer a question while it runs. A request MUST NOT leave a run waiting. What happens depends on what the runtime asks for, not on which runtime asks:

| Request | Runtime can receive a refusal | Result |
| --- | --- | --- |
| Permission to act | yes | Refused in the form that lets the agent continue another way. The turn goes on. |
| Permission to act | no | The turn ends as `turn_input_required`. |
| Permission that the runtime refused by itself | | The turn goes on. |
| A question to a person | either | The turn ends as `turn_input_required`, after a refusal where one can be sent. |

Each row also emits a notification that says what was refused. `turn_input_required` is a kind of its own, distinct from a generic turn failure, so that the orchestrator does not retry the run and can [park the issue](../orchestration/parks.md#park-reasons).

The `agent-client-protocol` kind lets the operator approve instead, with `permissions: approve-all`. A permission request that offers exactly one option to allow the call once is then answered with that option. A request that offers none or several is refused as in the table. The adapter never selects an option that the runtime would remember, because that grant would outlive the setting. A question to a person ends the turn under either setting.

A setting that would let the agent stop and ask is refused before the run, by `sortie validate` and at dispatch. The checks are `claude-code.permission_mode.interactive` and `codex.approval_policy.interactive`.

Some runtimes ask for consent before they call a tool, and a refusal then makes [Sortie's tools](tools.md) uncallable. The adapter MUST report this once per session, so that the turn does not pass as an ordinary success.

## Timeouts

| Setting | Who enforces it | What it bounds |
| --- | --- | --- |
| `agent.read_timeout_ms` | The adapter | One request during the start, and each synchronous request |
| `agent.turn_timeout_ms` | The orchestrator | The wall-clock time of a turn |
| `agent.stall_timeout_ms` | The orchestrator | The time without an event |
| `agent.stop_grace_ms` | The adapter | The [graceful stop](process-lifecycle.md#stopping-an-agent) before a forced one |

Defaults are in [agent-settings.md](../configuration/agent-settings.md). An adapter sees the turn and stall limits only as a cancelled context. For a turn that the adapter reports as cancelled because the turn limit passed, the orchestrator sets the error kind to `turn_timeout` and logs `turn timeout exceeded`. A turn that completed or failed by itself after the limit keeps its own result.

A wait that can end only after the runtime has heard from its model backend has a limit of 60 seconds, or of `agent.read_timeout_ms` if that is longer. The length of such a wait depends on the provider, and a healthy provider can need far longer than the default read timeout. The `initialize` request of `agent-client-protocol` is such a wait, because a runtime may establish its credential before it answers.

## Error kinds

An adapter maps each failure to one of these kinds. The orchestrator decides by the kind and never reads the message.

| Kind | Meaning | Retried |
| --- | --- | --- |
| `agent_not_found` | The command cannot be resolved, or the settings block cannot be parsed | yes |
| `invalid_workspace_cwd` | The workspace path is missing, is not a directory, or is a symbolic link | yes |
| `response_timeout` | The runtime did not answer in time | yes |
| `turn_timeout` | The turn passed its limit | yes |
| `port_exit` | The agent process or its connection ended unexpectedly | yes |
| `response_error` | The runtime answered with a protocol error | yes |
| `turn_failed` | The turn ended in failure | yes |
| `turn_incomplete` | The runtime ended the turn without reporting the task complete | yes |
| `turn_request_limit` | The runtime used up its own budget of requests or turns | yes |
| `credential_unverified` | The credential check failed, or the runtime refused its credential | yes |
| `usage_limit` | The provider refused a request because the account's allowance is used up | yes, at the [reset](#usage-limit-of-the-provider) |
| `turn_token_limit` | A token limit of the model ended the turn | no |
| `turn_input_required` | The agent asked for something only a person can give | no |
| `turn_refused` | The agent declined to continue | no |
| `turn_outcome_unknown` | The runtime reported an outcome that the adapter cannot interpret | no |
| `turn_cancelled` | Sortie cancelled the turn | no |

Retries use [exponential backoff](../orchestration/retry-and-backoff.md). Some endings with `turn_token_limit`, `turn_input_required`, `turn_refused`, or `turn_outcome_unknown` park the issue, by the rules of [Park reasons](../orchestration/parks.md#park-reasons). In the credential check, these kinds count as [an unverified credential](credential-verification.md#what-the-outcome-means) instead.

An SSH connection failure is a `port_exit` with the message `ssh connection failed`, on a working turn and in the credential check alike. [Remote failures](ssh-workers.md#when-a-remote-launch-fails) says how it is recognized.

### Token limit of the model

`turn_token_limit` means that the prompt, the conversation, or an answer reached a token limit. An adapter recognizes it only from members that the runtime itself sets. It MUST NOT parse message text, or a provider's error code or body. An ending that no such member identifies keeps its other kind. A usage-limit refusal in the same turn outranks it. Such a run is not retried, because Sortie cannot know whether the next one fits.

### Usage limit of the provider

An adapter returns `usage_limit` from structured fields, never from message text. The error also carries:

- The instant when the allowance reopens, if the runtime reported one. The adapter only converts it, and the orchestrator validates it.
- Whether only the model of the run is exhausted, or the account.
- Whether the runtime is known to show every model request of a turn. This decides whether a refused run without a token figure counts toward `agent.max_sessions`.

What the retry does with the instant, and which other sessions wait, is in [usage-limit-hold.md](../orchestration/usage-limit-hold.md).

A kind that launches a runtime and declares `recognized` proves it against a recorded refusal in its tests. `mock` proves it with a scripted outcome.

For `agent-client-protocol`, the usage declaration of the runtime decides. It states which prompt errors and notifications are a refusal, a token limit, or a transient failure, and which opt-in the client sends in the handshake to receive them. A runtime whose declaration states none keeps its refusals in the other error kinds. A token limit yields to the stop reason `cancelled`. Where the runtime sends a usage update before each model request, a later update voids a token limit that a notification reported, because that report did not end the turn.

Where the reset instant comes from, locally and over SSH, is in [When the limit resets](../orchestration/usage-limit-hold.md#when-the-limit-resets).

## How a turn's outcome is decided

An adapter reports evidence about the end of a turn, and one shared rule turns it into the outcome, the terminal event, and the error. The adapter never decides by itself. If a runtime reports something that the rule cannot express, the rule is extended for all kinds.

The first row that matches decides:

| # | Evidence | Outcome | Error kind |
| --- | --- | --- | --- |
| 1 | Sortie cancelled the turn while it ran | `turn_cancelled` | `turn_cancelled` |
| 2 | The agent asked for something only a person can give, and the turn cannot go on | `turn_input_required` | `turn_input_required` |
| 3 | The runtime reported failure, or the adapter ended the turn itself | `turn_failed` | The reported kind, else `turn_failed` |
| 4 | The runtime reported success | `turn_completed` | none |
| 5 | The runtime ended the turn without the task-completion report that its protocol defines | `turn_failed` | `turn_incomplete` |
| 6 | No report, and the turn has no process exit of its own | `turn_failed` | `port_exit` |
| 7 | No report, and the process exited before it responded | `turn_failed` | `port_exit`, the [early-exit report](process-lifecycle.md#a-runtime-that-exits-before-it-responds) |
| 8 | No report, exit status not zero | `turn_failed` | `port_exit` |
| 9 | No report, exit status zero, no work found | `turn_failed` | `turn_failed` |
| 10 | No report, exit status zero, and the kind offers no work evidence | `turn_failed` | `turn_failed` |
| 11 | No report, exit status zero, work found | `turn_completed` | none |

- **Row 1** follows Sortie's own cancellation, not the runtime's word for it. A success report that arrives after the cancellation does not displace it. A cancellation that begins after the process of the turn has exited by itself is not this row, however long the wait for its output lasted.
- **Row 2** ranks above every failure, so such a request is never reported as a generic failure.
- **Row 3** covers a protocol violation, a timeout for the first response, and a transport failure.
- **Row 4** is final. A positive report is never questioned by counting output.
- **Row 7** ignores the exit status. No kind sorts such an exit by its status first.
- **Row 8** carries the exit status in the error. An exit by a signal names the signal.
- **Rows 9 and 10** exist because exit status zero alone never proves success.

Rows 2, 5, 9, and 10 log a warning that names the case.

### Work evidence

A turn produced work when the adapter saw text of the model or a tool call that the model requested, on the event stream of that turn. A token count, a cost, a credit figure, or an exit status is not work evidence. In particular, a usage figure that accumulates over the run is above zero on every turn after the first and would hide a turn that did nothing.

Reading the report and the work evidence out of the wire format stays in the adapter. `codex` and `agent-client-protocol` never reach rows 7 to 11, because their process outlives the turn. For them, a turn without any report is row 6.

### Turns outside the rule

`mock` emits the event `turn_ended_with_error` for its scripted outcome `error`, without the shared rule. The type is reserved for a runtime that distinguishes a transport failure from every other failure. No adapter of a real runtime emits it.
