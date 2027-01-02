# OpenCode adapter notes

Working notes for whoever changes how Sortie drives OpenCode: through the `agent-client-protocol` kind running `opencode acp`, with the runtime's readers in `internal/agent/clientprotocol/usagesource`. What is common to every protocol runtime is in the [protocol notes](agent-client-protocol-adapter-notes.md).

The fact that explains most of this page: OpenCode takes its settings from one configuration document, and Sortie merges its own entries into the operator's.

Eligibility: qualified

Product conformance: qualified

No measured row puts the protocol surface below the native reference, so the protocol route can stand in for the native one. Product conformance counts what Sortie's own code supplies outside the protocol.

This file is checked against the tracked measurement under `tools/qualify/probe/testdata/opencode/`. Changing a grade row fails the staleness gate until a fresh run replaces that measurement.

## Where to get the volatile facts

Nothing here pins a flag list, an event vocabulary, a set of permission keys, or an exit code. Read the flags off the runtime's own `--help` on the version you target. Take permissions, provider configuration, and the server surface from the docs at `opencode.ai`. Go to the upstream repository when the docs and the binary disagree, which for this CLI happens often.

## Permissions

OpenCode's permission control is in its configuration. Each key resolves to allow, ask, or deny through an ordered list of rules, and the last matching rule wins. The runtime's own default allows every tool except reads of `.env` files, which ask. It accepts more permission keys than its docs list.

The order of the rules:

1. The operator's own configuration files.
2. The document in `OPENCODE_CONFIG_CONTENT`. OpenCode deep-merges it into the rules of every other source and does not replace them.
3. Rules that the operator writes for one agent. They still decide their keys, for the agent that `default_agent` selects and for the default agent alike.
4. A project's saved approvals. They override any configured rule except a deny.

**A call that the rules resolve to ask** raises a permission request. Sortie refuses it, unless [`permissions: approve-all`](configuration/agent-client-protocol-settings.md#permissions) is set. What the refusal does depends on how the model called the tool:

- **From inside the runtime's `execute` code tool**, which is how OpenCode 2.x offers MCP tools. The refusal comes back to the model as the result of `execute` (`Permission.DeclinedError`), so the model carries on and the turn succeeds.
- **Directly**, such as the built-in `read` or shell tool. The runtime answers the prompt with the `cancelled` stop reason, and Sortie records `turn_failed`.

With a `*` deny rule in the document's `permission` member, the shell tool was not offered to the model, and no permission request arrived.

The hosted free-tier model refuses any request whose tool set lacks its shell tool or its read tool. That refusal arrives as a run-level error.

**A question to a person** never reaches Sortie. OpenCode sends no protocol request for a person's input (`elicitation/create`). It cancels its own question, and the model continues, so the run does not end there as it does for a runtime that sends the request.

## Entry points

`opencode acp` is the only protocol entry point. It keeps one process open for the session. The sample workflow is `examples/WORKFLOW.agent-client-protocol.opencode.md`. A stored provider login authenticates a run, and every grade on this page was measured under one.

### The configuration document

OpenCode reads its settings from a document that `OPENCODE_CONFIG_CONTENT` carries. Set it in `agent-client-protocol.env`, or in Sortie's environment, which counts when `env` sets none. Sortie keeps every member written there.

| Setting | Member of the document |
| --- | --- |
| Named agent | `default_agent`; the session reports it as its mode |
| Automatic compaction off | `compaction` with `auto` set to `false` |
| Tool policy | `permission` |
| Session sharing off | `share` set to `disabled` |

The update check is turned off by a variable of its own, `OPENCODE_DISABLE_AUTOUPDATE` set to `"true"` in `agent-client-protocol.env`.

OpenCode substitutes its own `{env:NAME}` reference inside the document before it parses it. A secret can therefore stay in the environment when the document itself is in the workflow file, in `OPENCODE_CONFIG_CONTENT` under `agent-client-protocol.env`.

No launch on this route measured the guards of the agent that `default_agent` names, the `compaction` and `share` members, a `permission` rule that allows, an operator's `mcp_config` servers, the reasoning that the runtime streams as `agent_thought_chunk` whatever any setting says, or its cancellation of a question to a person.

### Model and level

`opencode acp` takes no model switch, and it does not read a `#<level>` suffix on the document's `model`. The model comes from one of these:

- **`agent-client-protocol.model`**, a `provider/model` id, which sets the session's `model` option. An id that the option does not offer fails the session start.
- **The document's `model` member.** An id that OpenCode cannot resolve there does not fail. The runtime silently selects its default model, on this surface and on `run`. So a mistyped id runs the turn on a model nobody chose, with nothing in the output to mark it.

The session lists an `effort` option in the category of reasoning levels when its model has levels, so `agent-client-protocol.effort` reaches it. Its `mode` option offers `build` and `plan` and holds `build`.

## Usage accounting

How a turn settles is in [usage-accounting.md](agents/usage-accounting.md). The declaration pairs the prompt result with the session export.

### The prompt result

The `usage` member has the counts of that turn alone, the sum of its steps in this session. So a reading below the previous one is a smaller turn and never a restart of a counter.

- Cache reads and writes are outside input, and reasoning is outside output. The figure adds cache to input and reasoning to output, and reports the cache counts apart.
- The runtime omits a counter that is zero. So an absent `thoughtTokens`, `cachedReadTokens`, or `cachedWriteTokens` reads as zero. An absent `inputTokens` or `outputTokens`, and any member that is null or not an integer, is unknown.
- It names no model.

### The session export

The records source is `opencode session export --standalone --sanitize <session id>`, run in the session's workspace with the launch environment, on the runtime's host. It uses the binary and settings that the session runs on. The command is the configured one cut after the runtime's name: a launcher, `env` assignments, and a path before it stay, and `acp` does not. A command that does not name the runtime runs `opencode` from `PATH`.

`--sanitize` keeps tool output out of the document. The parser refuses the document of another session and one above 64 MiB. A failed export logs one debug record without the output and never lowers a figure that the run has reported.

Each finished assistant message is one record, keyed by the message id and named by provider and model, which is the alias when one is configured.

- **A message counts only once `finish` is set.** The runtime saves an assistant message with zero tokens before it calls the model, so a turn killed in a step exports a placeholder, not a measurement.
- **A finished message without tokens** is an aborted request whose spend is recorded nowhere. It is unknown, like a message with a count that is absent, null, or not an integer. In the history it stays history.
- **An unknown message stops the known records before it**, so that turn and every later turn of the session are lower bounds.
- **The session aggregate is not read.** It covers earlier runs and requests that no message records, and its total adds cache and reasoning, so it is not input plus output.

**Cost.** A finished message's `cost` is read in US dollars as an amount per request, under the model `providerID/id`. The aggregate `info.cost` is not read. A free model reports `cost` 0 beside tokens, which is no amount, so the model's amount becomes a lower bound.

### Subagents

A subagent works in a child session, and its requests are in neither the parent's prompt result nor the parent's export. The transport reads the start and the session of each subagent from the parent's update stream. At the end of the turn it reads the export of that session.

Each message of the child counts once, in the turn that ran it, toward the run and `agent.max_tokens`. Its cost is not added to the parent's. So its tokens make the model's amount a lower bound.

The turn is complete only when every subagent it started completed, named its session, and had its export read. Otherwise the turn is a lower bound, and the children that did read still count. No later turn then covers the session, because the session's own records hold no request of a child.

### The session title is turned off

OpenCode's title agent makes a billed request that no message records, so the sum would miss it. Sortie therefore turns off title generation on every session it launches, locally and over SSH. Those sessions have no title, and the first turn of a created session is complete.

The switch goes into the document: `agents.title.disabled` when the document defines `agents.title`, because the runtime then replaces the legacy entry whole, and `agent.title.disable` otherwise.

The operator's setting stands, and the figures of the session are lower bounds, in each of these cases:

- The document has a title switch other than `true`.
- The value is not a JSON object, or its `agent` or `agents` entry has a form that the switch cannot be added to.
- An `env` program in the command assigns the variable.
- The configured command does not name the runtime, because that launch carries no addition.

The credential check merges its [denial of every tool](agents/credential-verification.md#reductions-for-protocol-runtimes) into the same document.

### Compaction

The runtime announces each compaction in `_meta["opencode/compaction"]` of a session update. Sortie reads that member, whatever its status, and marks the turn as reaching the model, because no figure covers the summary request. A turn with a figure keeps it, and the figure leaves that request out.

## Usage limits

The usage windows come only from the usage-limits command. A refusal adds no window, but it can carry a delay that sets the reset.

### The usage-limits command

The pull runs `opencode api --standalone experimental.usage.limits` [at the end of a turn](agents/usage-windows.md#windows-that-sortie-asks-for), with the configured command cut as for the export, while the session's `opencode acp` process runs. It runs on empty stdin.

**`--standalone` is required.** Without it, the call starts the host's shared background service. That service detaches into its own session on a fixed local port and outlives the call and the stop of the process group, so every worker would leave one behind. With the flag, the command answers in its own process and does not read the state of a service that an operator already runs. Do not call the HTTP route directly: a plain `opencode serve` returns 401 without the service credential that `api` supplies.

**The command exists only on some releases.** On an older build it fails or hangs until the bound. A command that fails to start, exits non-zero, outlives the bound, or prints no object ends the session's pulls. A failed SSH connection costs only that turn's limits, and the next turn pulls again. Do not gate the pull on a version check.

The answer is a JSON object with the payload under `data`, next to a `location` member. Trimmed:

```json
{
  "data": {
    "workspace": { "id": "wrk_...", "name": "...", "usageURL": "..." },
    "go": {
      "rolling": { "percent": 37.5, "limited": false, "resetsAt": 1793199600000 },
      "weekly": { "percent": 12, "limited": false, "resetsAt": 1793577600000 },
      "monthly": { "percent": 100, "limited": true, "resetsAt": 1794700800000 }
    },
    "budgets": []
  }
}
```

- `percent` is the share used, from 0 to 100, and `limited` marks an exhausted window.
- `resetsAt` is epoch milliseconds. Convert it before you compare it with Unix seconds.
- A member of `go` can be null and then yields no reading.
- `budgets` holds spend budgets in dollars and is not read.

The command answers only for a runtime that is signed in to the OpenCode console. Without that sign-in the payload is `{"data":null}`, which ends the session's pulls. The runtime makes the console calls itself. Sortie neither reads nor sends that credential.

### Usage-limit refusals

A refusal is a prompt error with the name in `data.errorName`. The code is `-32003` for `provider.quota` and `-32603` for the other names seen, and Sortie reads neither.

| `errorName` | Meaning | Takes the reset of a console window |
| --- | --- | --- |
| `provider.free-limit`, `provider.budget-limit`, `provider.model-budget-limit`, `provider.go-limit` | Refusal, `usage_limit` | Yes |
| `provider.quota` | Refusal, `usage_limit` | No, because any provider can send it |
| `provider.rate-limit` | A throttle, `response_error` | |
| `provider.go-active` | Asks for another model, so waiting does not fix it, `response_error` | |

The hold covers the configured model. One OpenCode configuration reaches models of several providers, and a refusal comes from the provider that serves the run's model.

**The delay.** When the provider sent one, `data.retryAfterMs` has it in milliseconds, relative to the failure. It derives from the response header `retry-after-ms` or `retry-after`, which is why a header of 3600 seconds arrives as 3600000. Whether a live refusal carries a delay is not established, so treat it as optional. It still supplies a reset when the export read fails, and in a credential check, which runs no pull.

**The record of the failure.** The same export read that settles spend also returns the last error after the turn's own user message. When it names the same error and has a delay, its reset replaces the one of the prompt error, because it counts from the failure itself. An error recorded before that user message belongs to an earlier turn and is ignored.

The order of all reset sources is in [When the limit resets](orchestration/usage-limit-hold.md#when-the-limit-resets). The rolling, weekly, and monthly windows meter one subscription, so a request passes only when all of them have room. An exhausted window without a future `resetsAt` leaves the refusal without a reset.

**A refused run without a token figure** does not count toward `agent.max_sessions` under [the general conditions](orchestration/usage-limit-hold.md#when-a-refused-run-does-not-count), because the declaration sets `ShowsRequests`. Text, thoughts, tool calls, and the compaction marker each mark the turn. In a session whose figures are a lower bound, such as one with title generation on, the title request leaves no sign, so the run counts.

## Token limits

When a provider cuts a reply at its output-token limit (finish reason `length`), the runtime does not end the turn. It inserts a hidden continue message and runs the step again. If a later reply finishes normally, so does the turn. After the third truncated reply in a row, the runtime fails the turn with an `output-limit` error, "Response still truncated after two output token limit continuations".

A step limit configured for the agent ends the turn normally, and there is no stop by a count of requests. All this holds on both surfaces.

**On the protocol**, a prompt therefore never ends with `max_tokens` or `max_turn_requests`. Truncated replies to the end are a JSON-RPC internal error whose `data.errorName` is `output-limit`. Sortie ends the turn `turn_token_limit`, by the [common rules](agent-client-protocol-adapter-notes.md#turn-token-limits).

**On the native stream**, the run writes a `step_finish` with reason `length` for each truncated reply, and then an `error` line whose `error.type` is `output-limit`. That line can come before the lines of the last step. The profile's recognizer looks for this limit before it looks for an error, so the line is not read as a runtime failure.

**An overflowing prompt or conversation stays unrecognized.** It ends `response_error` and is retried, because nothing separates it from other failures:

- Overflow after compaction ends as `provider.invalid-request`, which an ordinary bad request also uses.
- A failed compaction ends as `compaction.failed`, which a malformed summary also produces.
- A compaction marker precedes some bad requests, and the session export adds only the provider's own body, which Sortie does not read.

## Load-bearing capability observations

**Token accounting** is a gap on both surfaces, so it does not separate the routes. No prompt response in the capture carried a token figure, although Sortie reads one from the wire when it is present, and the figure came from the session export. The ceiling stop worked: a live run through Sortie's orchestrator stopped at the figure. The grade stays a gap because it describes the wire.

**Turn disposition on the native stream** is a gap because of cancellation. An interrupt or termination signal makes the run write one `error` event about the lost connection to its own server, with type `unknown`, and exit with status 130. Only the exit status marks the cancellation. The success, runtime-failure, and limit cases are recognized there.

**Retry classification on the native stream** is a gap because the stream has no human-input terminal. `opencode run` cannot ask a person. It rejects a permission request itself, tells the model to continue without the action, and prints a notice on standard error. The tool part fails, the turn goes on, and the run exits 0.

**Refusals** are declared as never produced, on both surfaces. A request built to trigger one completed normally.

**How the induced cases are made.** The configuration document declares a provider that points at a local stand-in upstream. It answers HTTP 400 for the runtime failure and cuts every reply at the output limit for `limit_reached`, so neither spends provider quota. A refused model id cannot induce a failure, because the runtime replaces it with its default model. For the failure that can be retried, one SIGKILL goes to the group, and the launch reports transport loss.

**Permission handling** was measured with the tool of the declared server, called from inside `execute`. Sortie refused it with the reject option, and the policy marker stayed absent.

- protocol turn_disposition: Observed: usable
- protocol retry_classification: Observed: usable
- protocol token_ceiling: Observed: gap
- protocol tool_server_delivery: Observed: usable
- protocol session_continuation: Observed: usable
- protocol permission_handling: Observed: usable
- native_stream_json turn_disposition: Observed: gap
- native_stream_json retry_classification: Observed: gap
- native_stream_json token_ceiling: Observed: gap
- native_stream_json session_continuation: Observed: usable

What the grades mean is in [Runtime qualification](contributing/runtime-qualification.md#grades).

## Protocol-specific observations

The handshake reports the name `OpenCode` and a version. It advertises `loadSession` true, `mcpCapabilities.http` true with `sse` false, and `sessionCapabilities` with `close`, `delete`, `fork`, `list`, and `resume`. So Sortie deletes the session of a credential check through the protocol. `authMethods` names one login method, which points at `opencode auth login`.

With the model pinned in the environment of the Sortie process, the qualification's money run served exactly one model, and no request was attributed to a title agent. The credential-check session was deleted before it could be read again, so that check covers the run's session only.

The nightly credential case, on a host without a stored login, verifies a working key from the environment and ends a refused one `credential_unverified`. No run measures an absent credential on such a host.

**Continuation** is proven only by the recall answer, because a successful load alone does not show that the history came back. Both surfaces returned the phrase of the seed, the protocol under the seed's own session identifier. A recall prompt that asks for "the phrase from earlier" lets a small model answer with its own earlier reply, `STORED`, which reads as lost history. The profile asks which phrase it was told to remember.

## Native headless observations

The native reference of the qualification is `opencode run --standalone --format json`, with `--session` to resume. `--auto` approves permission requests, and the asking posture leaves it out. On both surfaces the asking posture also adds an ask-every-tool `permission` rule to the document, because without it the runtime asks about none of the probe's tool calls.

It prints JSON Lines on stdout: `step_start`, `tool_use`, `step_finish`, and `text`. There is no envelope at the start or the end. The stream ends with the final `text` event, that step's `step_finish`, or nothing. Current releases close the final text step with a `step_finish` whose `reason` is `stop`; earlier 2.x releases usually drop it. So the profile's recognizer keys on:

- the first `text` event, for a completed turn;
- an `error` line whose nested `error.type` is `output-limit`, for a limit stop;
- any other `error` event, for a failed turn.

A turn with none of them has no terminal.

**`--standalone` is required here too.** Without it, `opencode run` attaches to the host's shared background service, which keeps the environment of the client that started it first. It then ignores the model variable of the launch and serves its own default model every time.

The profile treats the plain-JSON surface as absent, because the output-format flag accepts only the default text and JSON Lines. A declared absence is checked by an ordinary headless run in which no structured terminal appears. A launch that fails to start would prove nothing.

## Workspace trust and process boundary

The containment boundary held under measurement: every launch ran inside the run-scoped root, no project settings applied, and every process-group member observed was the launched command or its descendant. The profile treats `opencode.json`, `.opencode`, and `AGENTS.md` in a workspace as project settings.

## Verifying a change

The OpenCode fixture of the gated `clientprotocol` suite runs this route against the real runtime. The gate is in the [protocol notes](agent-client-protocol-adapter-notes.md#verifying-a-change). Traps:

- A first launch on a clean machine runs database migrations before the first event, and the free hosted model can be slow to answer. Give the suite a generous read timeout.
- The scripted-model case isolates `HOME` and the XDG directories, so a version-manager shim that reads `HOME` fails to start. Name the binary by an absolute path.
- OpenCode 2.x offers MCP tools only inside code mode, and it offers a server's tools only from the request after the tool listing. A scripted endpoint has to script an `execute` call (`SORTIE_CLIENTPROTOCOL_STATUS_CALL`) and wait for the listing before it answers.

## Excluded capability cases

- retry_classification human_input: induced, and the surface reported no outcome (terminal_vocabulary_closed), so the case keeps its obligation
- retry_classification human_input: not applicable on protocol: the request offered a refusing option and was answered inside the protocol, so the turn went on and no human-input outcome arose
- retry_classification non_retryable_refusal: declared outcome_never_produced
- retry_classification unknown_outcome: no deterministic inducer on any runtime, so the case carries no obligation
- turn_disposition cancellation: induced, and the surface reported no outcome (terminal_written_at_exit_only), so the case keeps its obligation
- turn_disposition runtime_refusal: declared outcome_never_produced

## Unobserved surfaces

Windows live qualification is unobserved.
