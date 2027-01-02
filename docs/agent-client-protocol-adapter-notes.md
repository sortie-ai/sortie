# Agent Client Protocol adapter notes

Working notes for whoever changes the `agent-client-protocol` kind in `internal/agent/clientprotocol`. This one kind drives every runtime that speaks the Agent Client Protocol (ACP), so these notes hold what is common to all of them: the pinned schema, the usage declaration of a runtime, refusals and token limits, session load, tool delivery, and session options.

The facts of one runtime are in its own notes: [Copilot CLI](copilot-adapter-notes.md), [OpenCode](opencode-adapter-notes.md), [Kiro CLI](kiro-adapter-notes.md), and [Gemini CLI](gemini-adapter-notes.md). The settings of the kind are in [agent-client-protocol-settings.md](configuration/agent-client-protocol-settings.md), and the steps to add a runtime in [adding-an-agent-adapter.md](contributing/adding-an-agent-adapter.md#add-a-runtime-over-the-agent-client-protocol).

## Pinned schema artifact

The generated wire types in `wire_gen.go` come from a pinned release of the protocol's stable schema. The tag and commit live in `schemagen/generate.go` and in `PROVENANCE.txt` beside the schema copy under `testdata/`. Changing them is a pin move, not a routine edit.

A scheduled check reports when the publisher's stable schema releases differ from the pin. It never moves the pin, and it closes its own report on the first run that finds no difference.

The client fills in a default for a field it cannot read, and does not refuse the message. So a change in the shape of a message it already handles does not fail at run time. Only the shape assertions of the gated suite show it.

### Members that are left unread

- **Notices and compaction.** The client does not advertise the capabilities for the `notice` and compaction session updates of the schema, and does not read those updates.
- **The `name` of a tool call** is optional in the protocol and is not used. A call is named by its tool kind, and a call of kind `other` or `switch_mode` has no name. A declaration can name a call of kind `other` from its title and raw input through `OtherToolCall`, as the one of Copilot CLI does for a skill. A call of that kind that no declaration recognizes stays unnamed.

## Where a runtime's support belongs

A runtime that is new to Sortie is built on this kind from the start, because the protocol route already has the boundary and the test machinery that every adapter needs. A runtime that is reachable through a kind of its own and through this kind is in a migration, and a measured route-parity record ends it.

Codex CLI and Claude Code are the exceptions. They keep their own kinds as their routes. This kind reaches them only through a bridge, which keeps the same coupling to their CLIs, adds a Node runtime to every host, and drops part of the spend and usage-limit data. The `claude` CLI has no protocol entry point, and `codex app-server` speaks another JSON-RPC dialect.

## Command and switches of each runtime

The kind names no default runtime. `agent.command` picks the binary and the flag or subcommand that puts it into protocol mode. The adapter records the runtime's version per session from the `initialize` handshake, so no version is pinned here.

A launch needs up to three switches: one for the protocol, one that trusts the workspace so that declared tool servers are not dropped, and one for a posture that does not ask before a tool runs. Each runtime spells them differently, and no shared code branches on the runtime.

| | `gemini` | `kiro-cli` | `copilot` | `opencode` |
| --- | --- | --- | --- | --- |
| Protocol | `--acp` | `acp` subcommand | `--acp` | `acp` subcommand |
| Trust | `--skip-trust` | `-a` | none | none |
| Posture | `--approval-mode yolo` | `-a`, the same switch | `--allow-all-tools` | none |
| Name in the handshake | `gemini-cli` | `Kiro CLI Agent`; none with `--agent-engine v3` | `Copilot` | `OpenCode` |

Commands that Sortie runs on the runtime's host beside the session, such as a usage pull, cut `agent.command` at the word that names the runtime. They never receive the elements of `agent-client-protocol.args`. The credential check does read them before it decides on a [reduction](agents/credential-verification.md#when-a-reduction-is-not-applied), so a switch there that the reduction would also set leaves the full context, as in `agent.command`.

Some runtimes send many messages under a vendor method prefix. They are notifications, not requests, so the client answers none of them. Only a usage declaration reads some of them, and the rest are logged as `unhandled notification` at debug level. Do not add handlers to quiet a log.

Run history and `sortie stats` record every run of this kind under `agent-client-protocol`, whatever the runtime.

## Usage declarations: selection

The same wire field means different things in different runtimes. Each runtime therefore has a usage declaration in `internal/agent/clientprotocol/usagesource`, which says how the runtime reports spend, windows, refusals, and token limits. The transport, the domain model, and the orchestrator never branch on the runtime.

A session selects its declaration once:

1. **The name in the handshake** decides. A name without a declaration selects the default declaration.
2. **Without a name**, the launch command decides: a command line that names the runtime selects its declaration. So a runtime whose newer engine sends no `agentInfo` is still measured. A command that names no known runtime selects the default declaration.

The command is the configured agent command. On an SSH worker that is the remote command line, never the `ssh` executable. The words of a list-form command are its elements as written, on an SSH worker as on a local launch, so a launcher element that holds a space stays one word.

When the handshake names another runtime than the command does, the handshake wins. The session logs one warning, `agent runtime differs from its configured command`, with `configured_runtime`, `handshake_runtime`, and `usage_declaration`.

Where Sortie must know the runtime before the handshake, it takes the identity from the configured command, or from the name that an earlier handshake of the same launch setup reported. The handshake confirms it. The subscription in the `initialize` request is such a case.

## Usage declarations: spend

How figures settle, what counts as complete, and what a resumed session leaves out is in [usage-accounting.md](agents/usage-accounting.md). This section holds what the protocol adds.

### What is no token figure on the wire

The stable protocol carries no token counter.

- A `usage_update` session update reports the occupancy of the context (`used` and `size`) and stays out of every token figure. Its optional `cost` member is read as a reported amount, and only under the default declaration.
- The `_meta.quota` block on a prompt result is a presence signal and a lower bound, never the figure.
- The `usage` member of a prompt result is an optional extension. Only the declaration says what its counts mean: per turn or cumulative over the process, and whether cache and reasoning tokens are inside or beside the input and output.

A declaration's readers run only once the session is established. So a frame that a session load replays before its result is never read.

### The default declaration

A runtime without a declaration of its own runs under the default one. It reads the `usage` member of each prompt result:

| Member | Read as |
| --- | --- |
| `inputTokens` | Input, with cache inside it |
| `outputTokens` | Output, with reasoning inside it |
| `cachedReadTokens`, `cachedWriteTokens` | Cache read, cache write |
| `thoughtTokens`, `totalTokens` | Not read |

- The counts are read as cumulative over the runtime's process, and a lower reading is a restart of the counter. The protocol has not settled whether these counts are per turn or cumulative.
- The figure is exact for a runtime that reports cumulative counts, and never more than the true spend for one that reports per turn. It is therefore always a lower bound, and its turn has unaccounted spend.
- A missing member or `usage` object is unknown, never zero. A runtime that reports no usage leaves its turns as spend of unknown amount.

The default declaration also reads `cost` of a `usage_update`, with `amount` and `currency`, as an amount cumulative over the session. The unit is what `currency` names: a three-letter code, uppercased, or any other unit, such as `credits`, as reported.

- An empty `currency`, and an absent or null `cost`, yield no reading. An `amount` that is not a finite number of zero or more reads as unknown in that unit.
- A created session counts the amount from 0. The first reading of a continued session counts nothing and makes the amount a lower bound.
- A declaration that maps a token shape or an amount of its own leaves `usage_update.cost` unread.

### What a declaration can add

- **A records source**: the runtime's own records, one per model request. See [below](#reading-the-runtimes-records).
- **A launch addition**, which turns off a model request that the runtime makes by itself and no source records, such as a session title. A session where it cannot take effect is a lower bound throughout.
- **Child sessions**: sessions in which the runtime runs part of a turn's work. The live source does not count their requests, so their own records count in the turn that ran them.
- **Sessions with unrecorded requests**, recognized from the result that opened the session. Each turn of such a session that reached the model is a lower bound.
- **Amounts** in the runtime's own units, read off session updates and other notifications.

Registration refuses a declaration that maps neither a token shape nor an amount.

### The `token counts` capability

A session raises `token counts` from `gap` to `ours` at the handshake when its declaration maps a token shape. The first turn that reached the model and ends with no figure, while no earlier turn produced one, lowers it to `gap` for the rest of the session.

### Reading the runtime's records

The records are read on the host where the runtime runs, also over SSH. A remote read of a journal file finds the runtime's home as the worker's shell resolves it, from the variables that the launch carried and the worker's own login environment. The read streams the file line by line under the same limits as a local read. Each read moves the whole journal, which costs time over SSH and must finish within `agent.read_timeout_ms`.

Some records files have a name with a part that Sortie cannot compute. Such a file is found by a name pattern: one read-only command lists the regular files under the home whose path matches, and each listed file is then streamed. The pattern is passed as quoted arguments, so that no wildcard option of the remote shell applies.

A session id is checked by the path-segment rule of the shared runtime read before any file is opened or any process starts. An id that is not a plain file name is refused. This is a security boundary.

## Usage windows at the end of a turn

When a pull runs, and when it must not, is in [usage-windows.md](agents/usage-windows.md#windows-that-sortie-asks-for). For this kind:

- The pump starts the pull in a goroutine of its own when the prompt response arrives, or, if the turn needs a read of the runtime's records, when that read has ended. Do not run the two at once: each can start the runtime in the same workspace, and the contention can make the read fail.
- The pump publishes the windows ahead of the turn's terminal event and finalizes the turn once the pull has answered, so the bound of the pull caps the wait.
- The pump sends the declaration's request without naming the runtime. The declaration reaches the connection, the launch environment, and the runtime's home files only through the pull runtime that the transport hands it.
- A declaration can also run the runtime's own command on its host, in the workspace with the launch environment, and exchange messages with it over its standard streams.
- A runtime whose declaration has no pull reports no window.

## Declaring a refusal or a token limit

The transport names no runtime and reads only these members of the declaration:

| Member | What it states |
| --- | --- |
| `PromptError` | Reads the error response of `session/prompt`: a refusal, a token limit, or a transient failure of the provider. |
| `TurnNotification` | Reads a notification other than `session/update` and `session/request_permission`, for a runtime that reports the ending this way and then ends the turn normally. |
| `UsageUpdateBeforeRequest` | The runtime sends a `usage_update` before each model request. |
| `OwnRequest` | Names a session update that shows a model request the runtime makes itself and no source records, such as a compaction. |
| `InitializeMeta` | The `clientCapabilities._meta` object of the `initialize` request, for a runtime that sends its events only to a client that subscribed. |
| `ReadRecords` | Returns the spend records, and the refusal that the records hold for the turn with its reset. |

- **`PromptError`** outranks the rule that `-32000` is a refused credential. Use the verdict "transient" for a throttle that would otherwise read as one.
- **`TurnNotification`** receives the context report of the turn: `used` and `size` of the newest `usage_update`, and whether the newest compaction failed for a cause other than the context limit. It can report a refusal, a token limit, the end of a compaction, or an announced retry. After an announced retry, a later notification of the same turn does not count as a refusal.
- **`OwnRequest`** makes the turn count as reaching the model. A turn with no figure then has spend of unknown amount. A turn that settled with a figure keeps it, and the figure leaves that request out.
- **`InitializeMeta`** requires `Launches`, so the subscription goes only to a launch whose command names the runtime, locally and over SSH.

A refusal carries these values:

- `ModelOnly`: true wherever the allowance is per model, or is not known to cover the account.
- `WindowReset`: true when the reset comes from the exhausted windows of the pull. A pulled window states the model it meters in `Span.Model`; leave it empty for a window that meters every model.
- `RetryAfter`: the delay in the report itself, if it has one. A reset from `ReadRecords` replaces the one counted from it.
- `ShowsRequests`: the runtime is known to show every model request it makes in a turn, its own compaction included. What it changes is in [When a refused run does not count](orchestration/usage-limit-hold.md#when-a-refused-run-does-not-count).

### What may be recognized

Recognize only members that the runtime itself produces: an error name, a typed error class, or a notification method. Never read message text, a provider's status or body, or a field that a stand-in upstream wrote, because a runtime can reword a message between releases. A refusal or token limit without such a member stays unrecognized, and the runtime's notes list it with the reason.

Prove a refusal with `agenttest.AssertUsageLimitRefusal` on a recorded refusal of the runtime, and add a negative case for each throttle or capacity error that has a similar shape. Prove a token limit with a replay row in `testdata/usage_limit/replay_cases.json` that expects `turn_token_limit`, beside one for each look-alike ending that must keep its outcome.

Keep the provenance of each capture: which frames are the runtime's own, and which are the stand-in's. Every refusal capture under `testdata/usage_limit/` comes from a real runtime that talked to a local stand-in upstream. The frames are the runtime's. The provider's status, headers, and body are the stand-in's, and no refusal of a real provider was captured.

### Usage-limit refusals of each runtime

Everything that follows from a refusal, such as the reset and the hold, is in [usage-limit-hold.md](orchestration/usage-limit-hold.md).

| Runtime | Shape of the refusal | Held on |
| --- | --- | --- |
| [OpenCode](opencode-adapter-notes.md#usage-limits) | A prompt error whose `data.errorName` is one of the refusal names | The configured model |
| [Copilot CLI](copilot-adapter-notes.md#usage-limit-refusals) | A `session.error` event with `errorType` `quota` or `rate_limit`, then `end_turn` | The configured model |
| [Gemini CLI](gemini-adapter-notes.md#usage-limits) | A prompt error with code `429` | The configured model |
| [Kiro CLI](kiro-adapter-notes.md#usage-limit-refusals), `--agent-engine v3` | A prompt error, sent as `-32000`, whose `data.errorType` is `UsageLimitReachedError` or `OverageLimitReachedError` | The whole kind |
| Kiro CLI, default engine | A `_kiro.dev/error/rate_limit` notification without an earlier `retry_warning` in the turn, then a prompt error that is not `-32000` | The whole kind |

## Turn token limits

A turn that ends at a token limit of the model ends `turn_token_limit` and [is not retried](agents/adapter-contract.md#token-limit-of-the-model). The stop reason `max_tokens` means this on every runtime. Other shapes come from the runtime's declaration. Which endings are recognized and which are not is in the notes of each runtime: [Copilot CLI](copilot-adapter-notes.md#token-limits), [OpenCode](opencode-adapter-notes.md#token-limits), [Kiro CLI](kiro-adapter-notes.md#token-limits), and [Gemini CLI](gemini-adapter-notes.md#token-limits).

A token limit that a notification reports does not end the turn by itself:

- **A later model request voids it**, because the limit did not end the turn. With `UsageUpdateBeforeRequest`, the next `usage_update` shows that request. This covers a cut answer that the runtime continues to its end. The newest report of the turn wins.
- **When the prompt returns a result**, the stop reason `cancelled` keeps its own handling. Otherwise a usage-limit refusal ends the turn `usage_limit`, and after that the report ends it `turn_token_limit`.
- **When the prompt returns an error**, a report from a notification plays no part. The declaration's refusal verdict wins. Its token-limit verdict applies when no notification reported a refusal.

A report erases no mark that the turn reached the model. With `UsageUpdateBeforeRequest`, agent text before the first `usage_update` of the turn is the runtime's own, and so is text after a report until the next `usage_update`. Neither counts as output of the model. A prompt that was rejected before any model request therefore has no unaccounted spend, and marks the turn earned earlier stay. A usage-limit refusal resets nothing.

A token limit during credential verification ends `credential_unverified` and is retried, because that prompt carries nothing of the issue.

## Session close and delete

Teardown sends `session/close` when the handshake advertises `sessionCapabilities.close`. When it advertises `sessionCapabilities.delete`, the teardown of a credential-verification session sends `session/delete` instead, so that the conversation does not stay in the runtime's store. A working session is never deleted.

## Errors at start and prompt

- A `-32000` answer to `initialize`, `session/new`, or `session/prompt` is a refused credential. The exceptions are in [credential-verification.md](agents/credential-verification.md#a-refused-credential-on-any-turn).
- A runtime that exits before it answers any startup request gets the [early-exit report](agents/process-lifecycle.md#a-runtime-that-exits-before-it-responds), not a credential diagnosis.
- A connection that is lost while the runtime stays alive past the observation grace ends `port_exit` with the message of the transport.

The wait for `initialize` is longer than an ordinary request, see [Timeouts](agents/adapter-contract.md#timeouts). Do not shorten it to `agent.read_timeout_ms`: a runtime may talk to its own backend before it answers, and with the longer wait a refused key fails its first prompt with an error that names the cause.

## Continuing a session

`session/load` is preferred to `session/resume`. Before the first continuation call, the adapter sends one request for a method in a namespace of its own, which no runtime implements. This negative control tells an unimplemented continuation method from a broken one by the error code.

A successful answer to `session/load` is not enough. The session counts as continued only when the runtime also replays at least one chunk of it, before the answer or within `agent.read_timeout_ms` after it. An answer to `session/resume` is enough, because no replay is expected there. What happens otherwise is in [Session continuity](agents/adapter-contract.md#session-continuity).

### Session load spacing

The adapter holds a `session/load` until the clock leaves the UTC minute in which this process created the session. The wait runs on the open connection, after the handshake and the negative control, and lasts at most one minute.

**This wait is load-bearing. Do not trim it as dead time.** One runtime's `session/load` inside that minute fails and permanently destroys the session's resumability ([Gemini CLI](gemini-adapter-notes.md#three-traps-of-sessionload)). Without the wait the defect returns silently, and nobody notices until a run comes back with no history.

The capability record of session continuation cannot do this job, because the call that would observe the defect is the call that causes it. So the adapter keeps a record of when this process created each session.

Limits:

- A session that an earlier process created is not covered, because the record lives in memory.
- A wall-clock step backward that is larger than the deferral can still put the load inside the creation minute. The deferral is clamped at one minute, and the clock is not read again.
- On an SSH launch the wait uses the clock of Sortie's host. Skew between the hosts that is larger than the deferral has the same effect.

## What a delivered tool server needs to be callable

Delivery itself is in [Tools](agents/tools.md#what-each-kind-receives). The protocol lets a header value travel only inside the request that opens the session, so that request holds the bearer of Sortie's tool server. A runtime can write it to its log, as [Kiro CLI](kiro-adapter-notes.md#where-to-get-the-volatile-facts) does.

A delivered tool can still be out of reach. The runtime gets the declaration, reaches the server, and lists its tools. But if it asks the client for consent before a call, the default `permissions: deny-all` refuses it, and the tool does not run. The protocol's server declaration has no trust or approval field, so Sortie cannot mark a server as approved in advance. What helps is one of these:

- a switch of the runtime that does not ask, or a rule in its own configuration that approves the tools of Sortie's server;
- [`permissions: approve-all`](configuration/agent-client-protocol-settings.md#permissions), which answers the request.

Under a posture that asks and the default `deny-all`, the server reaches `gemini`, `kiro-cli`, and `copilot`, and its tool never runs. The same holds for `opencode` when its configuration has a rule that asks about every tool. Without such a rule it asks about none of the server's tools, and they run. What a refusal does to the turn differs, and the notes of each runtime say so. A runtime can also drop the servers before any question of posture: [Kiro CLI with an API key](kiro-adapter-notes.md#an-api-key-removes-sorties-tools), and [Gemini CLI in an untrusted workspace](gemini-adapter-notes.md#trust-decides-whether-tool-servers-arrive).

### How a refused request becomes visible

Each refused permission request emits a notification, except one that arrives while the turn is already being ended: it is answered as cancelled and reported nowhere. In a session to which tool servers were delivered, the first one also draws a second notification and the warning `a tool call was gated by consent in a session that delivered tool servers`, with `reason` `permission_refused`, once per session. Look for the warning. The text of a notification is replaced as the last agent message by the next one.

The warning needs a refused request. It does not appear under a posture that never asks. Under `approve-all` it appears only for a request that is refused all the same, one that offers no `allow_once` option or several. An untrusted workspace that silently drops the servers leaves no signal on this path.

## Session options and the reasoning level

What `config_options`, `model`, and `effort` do, their order, and the messages for a value that is not applied are in [Options of a session](configuration/agent-client-protocol-settings.md#options-of-a-session-config_options-model-effort). For whoever changes the code:

- All three keys go through one path and are sent as `session/set_config_option`. That request is declared by hand in the package, because the schema generator cannot emit it.
- The option of the model and of the level is found by its category and never by its id. Ids differ per runtime, and a table of them would put the identity of runtimes into the generic kind.
- Reading the options picks targets. It changes no capability record.
- The model step sends at most one request per session open. When it fails, the runtime is torn down as for every failed start.
- A lost connection or an ended start context fails the start, as for any start request.
- On a verification session an entry applies after the switches of the verification addition, so the check carries what the option adds.

A runtime that lists its models only in the unstable `models` member of the session result counts as listing none, because the kind does not read that member. There, `model` draws the warning and selects nothing, and a switch selects the model.

The completeness test requires the shared effort assertion in this package, because the kind declares `EffortForwarded`. Its probe reads the level of each turn off the last `session/set_config_option` request that the session sent before the prompt, and reads `""` when there was none.

## Verifying a change

The live tests are gated on `SORTIE_CLIENTPROTOCOL_TEST=1` and need `SORTIE_CLIENTPROTOCOL_COMMAND`, because the kind has no default runtime. The other variables are in [Variables of the protocol kind's suite](contributing/testing.md#variables-of-the-protocol-kinds-suite), and the settings of each runtime are in the nightly workflow. Traps:

- The scripted tool-server case needs the trust and posture switches of the runtime in the command. Without the trust switch `gemini` drops the declared server. Without the posture switch it asks, gets a refusal, and the call never reaches the server.
- `SORTIE_CLIENTPROTOCOL_ASKING_COMMAND`, for the scripted refusal case, MUST leave out the posture switch. A runtime that never asks runs the guarded command, and the case fails.
- The scripted cases isolate `HOME` and the XDG directories. A version-manager shim that reads `HOME` then fails to start, so name the runtime by an absolute path.
- Whether a live model calls a tool when asked is the model's choice. The live suite logs a missing call as a `model-dependent observation` and does not fail on it. It still fails when a tool call arrives without a normalized tool result. The scripted cases drive the call and do fail without it.
- `SORTIE_CLIENTPROTOCOL_SPEND_DECLARATION=default` registers no declaration for the run and expects the scripted figure marked as a lower bound. The nightly run has a [Copilot CLI row](copilot-adapter-notes.md#verifying-a-change) for it.

What a runtime can do, and the grades, come from [runtime qualification](contributing/runtime-qualification.md), which has a gate of its own and drives a live model.
