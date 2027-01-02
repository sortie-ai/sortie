# Codex adapter notes

Working notes for whoever changes the `codex` kind in `internal/agent/codex`. The fact that explains most of the adapter: one `codex app-server` process lives for the whole session, and a turn is a request on one thread. So there is no exit code per turn, and the signals of a failure are in the channel.

What every adapter must do is in the [adapter contract](agents/adapter-contract.md). The settings of the kind are in [agent-kind-settings.md](configuration/agent-kind-settings.md#codex).

## Where to get the volatile facts

The binary describes its own protocol. `codex app-server generate-json-schema --out <dir>` writes the JSON Schema of the wire protocol, and `codex app-server generate-ts --out <dir>` the TypeScript declarations. Both come from the types that the running binary uses, so consult them before you believe a payload shape from anywhere else, this file included. Top-level help marks their parent command as experimental, and both need an output directory.

Cautions about that schema:

- **It is reliable for what the app-server declares, not for what it enforces.** One request rejects every value that a field does not declare. Another field is marked required and is not enforced at all. Probe the field you care about.
- **Two schemas cover this ground.** The vendor's published configuration schema describes the agent's own configuration file. The generated protocol schema describes what may travel on a request. Where they disagree, the surface that the value crosses governs, and Sortie's settings reach wire fields. The configuration type accepts aliases that the wire type does not. So a value that works in an operator's own file can be rejected when Sortie sends it.

Before you probe anything, resolve what the name on the path is. A version manager puts a shell shim there. `file`, `strings`, and argument probes then describe the launcher, and a clean exit or a failure can be the shim's.

## Shape of the integration

`StartSession` launches the app-server once, performs the handshake, authenticates if the runtime has no credentials of its own, and starts or resumes a thread. Every turn after that is a request on that thread, over JSON-RPC on stdio. The thread ID is the session ID. The default command has two words, and only the first is resolved on the path.

The process outlives the turn, and that has these consequences:

- The failure signal is the channel itself: stdout closes before the turn reports completion, a read of stdout fails, or the turn request cannot be written.
- Teardown belongs to the session. That is why the staged shutdown is in `StopSession` and not on the path of a cancellation.

The handshake requests the experimental capability, but the adapter registers no client-side tools when it starts a thread. Sortie's tools reach the agent through the [tool server](#how-the-tool-server-reaches-this-adapter).

**Resume is soft.** When the app-server answers `thread/resume` with an error, or gives no answer within the read bound, the adapter starts a new thread. The run stays alive, but a session that looks resumed can be a thread without any history. The session then reports that it carried none, and the shared warning names the requested ID and the verdict. A `thread/resume` that loses the connection fails the start instead.

## Turns, cancellation, and what an interrupt means

A turn is one request and the events after it, until the runtime reports completion. On cancellation, the adapter writes one best-effort interrupt straight to the runtime's stdin, deliberately not through the cancelled context. It then reads until the runtime's completion arrives, stdout closes, or the read timeout passes. After that it returns as cancelled.

The runtime acknowledges no client response. That is why this bound exists, and it also backs every refusal described in the next section.

Any status in a `turn/completed` that arrives after Sortie cancelled the turn is reported as a cancellation, whatever word the runtime used. The same `interrupted` status while the context was live stays a failure. An interruption that nobody asked for must lead to a retry and not release the claim.

## Approvals and requests only a person can answer

The approval policy of the thread defaults to never-ask, and validation [refuses any other value](configuration/agent-kind-settings.md#codex).

Requests still arrive, and the response schema of each request dictates how it can be refused:

- **The response can express a decline.** The agent goes on by another route in the same turn.
- **The response has no value that means no**, because its schema requires a grant object or an answer. The only refusal is a JSON-RPC error. Such a request ends the turn as `turn_input_required`, because the agent has nothing to continue with.

When you recognize a new request, read its response schema to decide which of the two it is, and let `agentcore.DecideHumanRequest` classify it. The adapter never constructs a posture itself.

The code and message of an error refusal are pinned. The schema lists no values for either, and the runtime acknowledges nothing, so a code it does not accept produces silence and not an error. The bounded wait after a cancellation keeps that silence from hanging a turn.

A cancellation outranks all of this: a request that arrives after the context is done finalizes as cancelled.

## The trusted-project trap

On thread start the runtime can record the working directory as a trusted project in the user's configuration. It does so without a prompt on this surface, while the interactive UI asks first. The conditions are that the request carries a working directory, the path has no trust level yet, and the requested sandbox permits writing there. That is the shape of a normal Sortie run.

The record outlives what you would expect to reset it:

- It is recorded once, against the resolved repository root or the working directory. It is in the user's own configuration, so deleting the workspace does not undo it.
- A trusted path loads that project's configuration on later runs, and starts the MCP servers it declares, whatever sandbox is requested. The sandbox is consulted only to decide whether to record trust.
- Sortie derives the workspace path from the issue identifier and reuses it. So one earlier run arms every later run at that path.

Two consequences matter most. What arrives with the checkout under the agent's configuration directory is live in the same run that grants the trust. And servers started from that layer are children of the app-server and not confined by the sandbox that Sortie sends, which governs the commands of the agent only.

What an operator can do is in [Security](security.md#what-an-operator-can-do).

## How the tool server reaches this adapter

`StartSession` parses the generated MCP configuration and expresses each server as one `-c mcp_servers.<name>=<inline table>` override on the command line of the app-server. The operator's own `[mcp_servers]` entries in `config.toml` are therefore kept. On a local launch the runtime starts Sortie's server itself, over stdio. The general rules are in [Tools](agents/tools.md#delivery-to-the-runtime).

### Approval in advance

Every override carries `default_tools_approval_mode="approve"`. The runtime asks before it calls a tool that declares no annotations, and Sortie's tools declare none. Under never-ask, that question becomes a refusal that only the model sees: the call never reaches the server, and the turn still ends as a success.

Which servers get the key is in [`mcp_config`](configuration/agent-kind-settings.md#mcp_config). Sortie's own server gets it too. An operator who declares a server for an unattended run has consented to its use. Entries in the operator's `config.toml` stay as they are. A tool item that completes as `failed` or `declined` is reported as a tool error, so a refused call never reads as a successful one.

### Values travel by name

- **Stdio servers, on a local launch.** Sortie adds their environment entries to the process environment of the app-server and lists the names in `env_vars`. The runtime gives a spawned server only a small fixed set of its own variables. So a name in `env_vars` both delivers a credential and keeps it off the command line, which the process table shows.
- **When a name cannot be used.** `env_vars` passes a variable only under its own name, so an entry with a conflicting value stays a literal `env` value. The conditions and the warning, which never shows the value, are in [`mcp_config`](configuration/agent-kind-settings.md#mcp_config).
- **HTTP servers of the operator.** The override holds `url` and, in `env_http_headers`, each header with the variable that carries its value, `SORTIE_MCP_HEADER_<k>`. A bearer header has a second form on the side of the runtime. `codex mcp add --help` and `codex mcp get` give the exact keys.

### On an SSH launch

The server stays on Sortie's host, and the runtime reaches it over HTTP through the reverse forward. The overrides depend on the outcome of the forward, so they travel on the standard input of the SSH session, beside the carried variables, and not in the arguments of the local `ssh` process. A refused or unconfirmed forward starts the app-server without Sortie's override.

The app-server connects to the tool server at `thread/start`. `StartSession` waits for that first connection within `agent.read_timeout_ms`. What a missing connection means is in [A session without Sortie's tools](agents/tools.md#a-session-without-sorties-tools).

### A server that does not start

The runtime reports the startup of each declared server on `mcpServer/startupStatus/updated`. A failure logs the warning `MCP server failed to start` with the server and the reason. It never fails the turn or the session, so the log is the only place that says the tools are gone.

## Usage accounting

The sources of this kind, and how a turn settles, are in [usage-accounting.md](agents/usage-accounting.md). The registered kind converts nothing itself: it feeds `usage.Ledger` from the notification `thread/tokenUsage/updated`, its live source, and from the thread's rollout file, its records source. The completion event of a turn carries no usage.

### The live notification

It carries two breakdowns. `tokenUsage.total` is cumulative over the thread, with every turn and every run that resumed it. So the total at the start of the run is not the run's spend. `tokenUsage.last` is the request's own counts.

- The mapping reads `inputTokens`, `outputTokens`, `cachedInputTokens`, and `cacheWriteInputTokens`. `inputTokens` already holds both cache classes. `reasoningOutputTokens` and `totalTokens` are not read, because output already holds reasoning.
- The notification names a turn, and the adapter discards none by that ID. The ledger attributes each reading.
- It follows each completed request once the tool calls of that request have drained. A request whose process dies before that never gets one, and no later total includes it.
- A reading that adds input or output to the turn's provisional counts is a new request and raises one `token_usage` event. A repeated total adds nothing and raises none. Settlement raises none either, and the terminal event carries the figure.
- A `turn/start` result without a turn ID leaves the turn with no live reading, and it settles from the records.

**Keep the count members pointers**, and the `tokenUsage` object too. A payload without a usage object emits nothing and leaves the "measured" flag alone. An absent or null count makes the reading unknown. With value types, the difference between "we do not know" and "it cost nothing" is lost without a trace.

### The replay after a resume

After the `thread/resume` response and before any `turn/start`, the app-server sends the last total that the rollout file holds, once, under the last turn ID of the previous run. The ledger takes it as the starting point, and it counts nothing.

When the replay never arrives, the ledger derives the starting point from the turn's first reading less its `last`. If that is not zero, it is an estimate that could hide history inside the turn, so the turn's figure is a lower bound. A new thread starts from zero.

### What settles a turn

The settling message is `turn/completed`. `interrupted` is a cancelled reply. `failed` is a reply and settles like `completed`. These count as no `turn/completed`: parameters that do not decode or carry no status, a closed stdout, a malformed line, and the deadline after a cancellation. Such a turn settles from the records when it reached the model.

### Where the rollout file is

It is on the host that ran the runtime, at `$CODEX_HOME/sessions/<YYYY>/<MM>/<DD>/rollout-<local date and time>-<thread id>.jsonl`. `CODEX_HOME` defaults to `~/.codex`. The date and time come from that host's local clock at the creation of the thread, so the name cannot be derived from the thread ID.

`thread/start` and `thread/resume` report the absolute path as `result.thread.path`. The schema marks it as unstable and allows null. The adapter uses only the part under the home: the last four elements, when a `sessions` element stands fifth from the end. It resolves the home from the session's own environment, where the runtime does, and over SSH the remote shell resolves it. So a reported path cannot lead a read outside the home.

Any other path, and a null one, leaves the records unavailable and logs `rollout path unrecognized` at debug level. The reader never lists a directory and never globs.

### Lines of the rollout file

| Line type | Read |
| --- | --- |
| `token_usage_record` | One model request. `payload.response_id` is its identity. `payload.usage` holds `input_tokens`, `output_tokens`, `cached_input_tokens`, and `cache_write_input_tokens`, with cache inside input. |
| `turn_context` | `payload.model` is the served model of every later record. |
| Any other | Skipped without decoding its payload. |

- **Do not read `event_msg` lines of type `token_count`.** They mirror the live notification, and reading both would count each request twice.
- **A line that does not decode**, and a record whose payload does not decode, has no `response_id`, or lacks a count, is an unknown reading, identified by `<file name>:<ordinal>`. The ordinal counts from 1 over every delivered line. At the first read of a resumed thread such a line is history, for example one that a kill cut short. Written during the run, it stops the counting, and the turn is inexact.
- **The runtime writes a record when the response completes**, before its tool calls run. So a killed process keeps every request that completed, also one killed during its tool calls, which the live stream never reports.
- **A resume appends** to the same file and writes no token record, so the lines from before the run are history.

### When the rollout file is read

It is read at the start of a resumed thread. It is read at the end of a turn only in these cases: the turn was interrupted, ended without `turn/completed`, or has no live reading, or its starting point is unknown.

Each read has the [general limits](agents/usage-accounting.md#how-a-turn-settles), runs under a context that outlives the cancellation of the turn, and is never retried. After a failed read, the live figure stands as a lower bound. Without one, the turn has no figure, and the provisional counts already reported stay.

A missing file fails the read, because a resumed thread has its file, and the file of a new thread holds every completed request. A failed read logs `rollout read failed` at debug level, except for a missing file at the end of a turn.

**A missing file at the start of a resumed thread** is the visible sign of a home that the runtime resolves differently from the session's environment. An agent command of `env CODEX_HOME=/x codex app-server` does this, and every read of the session then misses.

## Model reporting

The effective model is `result.model` in the response of `thread/start` or `thread/resume`, a sibling of the `thread` object and not a member of it. It is read once per session and stored. So it is the runtime's own report and not a mirror of the model that Sortie sent.

`model/rerouted` can change it during a turn: a `toModel` that is not empty replaces the stored model, and an empty one changes nothing. A notification event fires either way, so that stall detection sees activity. Each usage reading is stamped with the stored model. In a turn that settles from the records, the latest `turn_context` line names it.

**The shape of `model/rerouted` is unverified.** It cannot be provoked on demand, so `testdata/model_rerouted.jsonl` is derived from the generated schema. Whether a reroute writes a new `turn_context` line is unknown too. The other thread and rollout fixtures are captures of a real binary.

## Failure modes worth recognizing

- **Stdout closes before a turn completes.** This is the most common way a broken session presents: the handshake succeeded, a turn started, and then nothing. It is reported as `port_exit`.
- **A turn dies on a read error after a large diff or tool output.** Suspect the cap on a line first. It is [Sortie's own](agents/process-lifecycle.md#reading-and-writing-the-agents-streams), not a limit of the server, and a larger notification fails the read.
- **A handshake or authentication failure** tears the process down before any session exists, so it never presents as a turn failure.

## Usage limits

A usage limit ends the turn with a failed `turn/completed` whose `error.codexErrorInfo` is `usageLimitExceeded`. A standalone `error` notification with the same info comes before it. The adapter maps the name to `usage_limit`. What follows is in [usage-limit-hold.md](orchestration/usage-limit-hold.md).

**The reset** comes from the `account/rateLimits/updated` notifications that arrive before the failure. Each has `params.rateLimits` with a `limitId` and the windows `primary` and `secondary`, which hold `usedPercent` and `resetsAt` in Unix seconds.

- The reset is the latest future `resetsAt` among the windows at `usedPercent` 100 or more that name no model or the configured model. Without a configured model, every window counts.
- A window at 100 without `resetsAt`, or with one that had already passed when it was reported, leaves no reset.
- A window whose `resetsAt` passed after it was reported no longer counts.
- Never parse the error message ("try again at 3:45 PM"). It is the local time of the app-server's host, without a zone.

The hold never covers only a model. `usageLimitExceeded` also covers account states that never reset by themselves. They carry no usable reset and take the ordinary backoff.

**A refused run without a token figure counts** toward `agent.max_sessions`. The refused turn reports no usage. The adapter does not set `ShowsRequests`, because the remote compaction that the OpenAI provider can use was never run, so it is not known to leave a sign in the turn.

### Usage windows

Every window of every notification is a [usage window](agents/usage-windows.md): `windowDurationMins` is its length, `limitName` its scope, and `usedPercent` its share in percent. The usage component merges the windows of all notifications of the session, and a null window keeps the held one. `limitName` names the model of a window, except on the `codex` bucket, and except where it is null or equals the `limitId`.

## Token limits

A full context window ends a turn with `error.codexErrorInfo` `contextWindowExceeded`, which the adapter maps to [`turn_token_limit`](agents/adapter-contract.md#token-limit-of-the-model).

On a full window Codex overwrites its token counter with a marker: `inputTokens` 0, `outputTokens` 0, and `totalTokens` equal to the window. The marker does not show that the turn reached the model. A prompt refused at the full window therefore has no unaccounted spend. Messages, reasoning, and tool items still mark the turn.

These endings stay unrecognized and end `turn_failed`:

- A cut answer arrives as `codexErrorInfo` `other`, which unrelated failures also carry, so it is retried.
- A prompt above 1,048,576 characters is rejected before the model reads it.

## Verifying a change

Unit tests cover the protocol thoroughly on purpose, because there is no cheap way to derive it again. The live tests in `integration_test.go` are gated on `SORTIE_CODEX_TEST=1`. The other `SORTIE_CODEX_*` variables are described in that file. Traps:

- The scripted-model case runs the kill, cancellation, and continuation scenarios, locally and in the SSH lab. A killed turn settles from the rollout file, which the case finds under the isolated `CODEX_HOME`.
- The runtime ignores the variable `OPENAI_BASE_URL`, and a project-local config file ignores provider keys. The scripted-model case points the runtime at its loopback endpoint with `-c` overrides that define a custom provider.
- The scripted-model case sets `CODEX_HOME` inside an isolated `HOME`, which also confines the automatic trusted-project record. A version-manager shim that reads `HOME` then fails to start, so name the binary by an absolute path.
- The Linux sandbox needs user namespaces. The nightly runner enables them as [the official action](https://github.com/openai/codex-action/blob/main/action.yml) does, and runs `codex sandbox -- /usr/bin/true` first, so that a broken setup fails as a setup error.
- On a hosted runner the workspace sandbox cannot bring up loopback, so every command fails before it runs. The scripted turn case therefore runs under `dangerFullAccess`.
- Under `dangerFullAccess` the runtime calls an MCP tool without asking, so that sandbox cannot prove the approval grant. The tool-server case runs under `workspaceWrite` with the policy `never`, where the call reaches the server only if the grant works.
- A catalog model reaches MCP tools through tool search or a code-mode cell. The scripted case uses an unknown model slug, which turns both off, so the tools appear directly in the request. All routes end as the same `mcpToolCall` item under the same grant.
