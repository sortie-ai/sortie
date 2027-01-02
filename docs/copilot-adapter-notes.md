# Copilot CLI adapter notes

Working notes for whoever changes how Sortie drives GitHub Copilot CLI: through the `agent-client-protocol` kind running `copilot --acp`, with the runtime's readers in `internal/agent/clientprotocol/usagesource`. What is common to every protocol runtime is in the [protocol notes](agent-client-protocol-adapter-notes.md).

The fact that explains most of this page: Copilot folds failures, refusals, and token limits into a turn that ends normally with `end_turn`. Only session events, which a client must subscribe to, tell them apart.

Eligibility: qualified

Product conformance: qualified

This file is checked against the tracked measurement under `tools/qualify/probe/testdata/copilot-cli/`. Changing a grade row fails the staleness gate until a fresh run replaces that measurement.

## Where to get the volatile facts

Nothing here pins a flag list, an event vocabulary, or a payload shape. Read the flags off `copilot --help` on the version you target. Read the output format, permission flags, hooks, and telemetry in GitHub's Copilot CLI reference. Check the upstream issue tracker when the docs and the binary disagree.

## Entry points

`copilot --acp` is the only protocol entry point. It keeps one process open for the session. The sample workflow is `examples/WORKFLOW.agent-client-protocol.copilot.md`.

Every grade on this page was measured under a stored login, with no token variable passed to the runtime.

### Approval of tool calls

- `--allow-all-tools` approves every tool request, for Sortie's tools and the runtime's own. Without it, each of them asks. It leaves the runtime's `allow_all` option at `off`.
- `--allow-all` is the blanket grant. It covers tool approval, the verification of file paths, and URL access. Setting the `mode` option to its autopilot value through `config_options` also turns it on.
- `--allow-tool <rule>` without an `--allow-all` switch replaces the blanket grant, so it also restores the confinement of file access to the working directory. A rule has the form `kind(argument)`, and a bare kind names the whole kind, for example `write` or `shell(git:*)`.
- `--deny-tool <rule>`, `--available-tools <list>`, and `--excluded-tools <list>` compose with a blanket grant and do not change what the launch approves.

A shell command that Copilot recognizes as read-only, such as `cat`, runs without asking. It does so even on a file outside the working directory and with `--disallow-temp-dir`, so Sortie never sees a request to refuse. A command that also writes, such as one piped through `tee` into a file, still asks.

### Model, level, and named agent

**Model.** Give the id twice: `--model <id>` in `agent-client-protocol.args`, and the same id in `agent-client-protocol.model`. A session that lists a model option gets that option set. A session that lists none draws one warning and runs the `--model` id, or the account default without the switch. A `--model` id that the account does not offer fails `session/new`. With a custom provider (`COPILOT_PROVIDER_BASE_URL`) the runtime skips its model check, and the name reaches the provider as written.

**Level.** Copilot lists `reasoning_effort` in the category of reasoning levels, with the values low, medium, high, xhigh, and max, so `agent-client-protocol.effort` reaches it. `--reasoning-effort <level>` in `args` is the measured route.

- The switch outranks `effortLevel` in the user and repository settings of Copilot, and no environment variable carries a level.
- A level that the runtime does not know exits with status 1 before the handshake and lists the accepted levels on standard error.
- A level for a model without levels completes the handshake and then fails `session/new` with error `-32603`, as `--model claude-haiku-4.5 --reasoning-effort high` does.

**Named agent.** Use `agent: <name>` in `config_options`. `--agent <name>` is accepted under `--acp` and selects no agent. The `agent` option has the category `_agent` and is listed only when the workspace or the user defines an agent profile. Its values are those profiles plus `""`, the default agent, which a new session holds. Setting it applies the instructions of the profile to the turn, and a `session/load` in a fresh process lists the value set earlier.

Copilot also lists `mode`, with the values agent, plan, and autopilot as URLs, and `allow_all` in the category `permissions`.

### Other switches

- `--disable-builtin-mcps` withholds the built-in MCP servers, and `--experimental` enables experimental features.
- `--no-custom-instructions` is accepted over the protocol and withholds nothing there. In an untrusted workspace the runtime loaded `AGENTS.md`, `.github/copilot-instructions.md`, and the instructions in a directory that `COPILOT_CUSTOM_INSTRUCTIONS_DIRS` names, with and without the switch. Personal instruction files in the operator's Copilot home load as well.
- A switch in `args` or `agent.command` rides every launch of a session, the credential check included. `--available-tools` or `--no-custom-instructions` there makes the check [run with the configured tools](agents/credential-verification.md#when-a-reduction-is-not-applied).
- Autopilot and `--max-autopilot-continues` have no carrier on this route. An agent that stops early gets a continuation turn from Sortie while the issue stays active, up to `agent.max_turns`.

No launch measured whether the `agent` option applies the tools and model of the profile, what `--experimental` changes, or whether `--autopilot`, which leaves the session mode at `agent`, continues a turn that stops early.

### Tool servers of the operator

Copilot loads a server declared in `session/new` only over HTTP. It ignores a stdio declaration: the model is not offered the tool, the turn completes, and nothing on the wire marks the failure, although the runtime's own log has a warning. Sortie's server arrives over HTTP, so only an operator's stdio server is affected.

Put an operator's stdio server into a file passed with `--additional-mcp-config @<file>`. A `timeout` member in that file reaches the runtime and bounds tool discovery. The same member in `agent-client-protocol.mcp_config` [fails the session start](agents/tools.md#servers-of-the-operator-mcp_config).

### Sign-in

An invalid `GITHUB_TOKEN` beside a stored login does not stop a run, because the stored login authenticates it. A refused, malformed, or absent credential fails `session/new` with `-32000 "Authentication required"`, before any prompt, and the run ends `credential_unverified`.

## Token accounting: records in the journal

How a turn settles is in [usage-accounting.md](agents/usage-accounting.md). The reader parses lines and states what each record means. It subtracts no baseline and decides no completeness.

**The live source** is the `usage` member of each prompt result. It is a counter cumulative over the runtime's process, and a new process, which a session load starts, begins at zero. Cache is inside input and reasoning inside output, and no model is named. `totalTokens`, `thoughtTokens`, and the occupancy of `usage_update` never enter a figure.

**The records source** is the `session.usage_record` lines of the session-state journal on the runtime's host. Each line is one model request and has the counts, the serving model, and an opaque identity under `data.usage`. Cache is inside input and reasoning inside output, and `reasoningTokens` is not read.

- Counts decode only as JSON integers. An absent, null, or other count makes the reading unknown.
- A missing file is no failure and reads as no records. A failed read, such as a file or a line above the cap, leaves the turn's records unknown, never zero.
- A resumed process starts from the total of every record the journal holds, so the records that a killed process did write count as history. When that first read fails, the first turn settles only from the live counter.

The session-state tree opens only by a known session ID, and the shared read refuses an ID that is not a plain file name before any file opens or process starts. Both are security boundaries.

### The journal is written late

The runtime does not write the journal at once. A kill can leave the record of a completed request unwritten, or even the whole file absent.

Under a custom model provider (`isByok: true`) the runtime writes the journal in one piece when the turn ends, and it exits within milliseconds of SIGTERM. A session killed while a request is in flight then leaves no journal at all. After SIGKILL the journal can also lack completed requests, and a request in flight at a kill leaves no record either way. Such a turn can end without a figure, its amount unknown.

The protocol cancels a turn without killing the process, so a cancelled turn settles a figure whenever its usage data is available.

In assertions, keep the "measured" flag apart from a zero. A test that ignores the difference passes for the wrong reason.

### Premium requests and AI credits

Each record also carries amounts, which the source declares per request in the units `premium requests` and `AI credits`. Neither is converted to the other or added to a token figure.

- **Premium requests.** `data.usage.cost` is the multiplier applied to every call. So the premium requests of a record are `cost` when `data.usage.initiator` is `user`, 0 when it is `agent` or `sub-agent`, and unknown for any other or absent initiator. Summing every record's `cost` overshoots wherever an agent-initiated record exists.
- **AI credits** are `data.usage.copilotUsage.totalNanoAiu` divided by 10^9, whatever the initiator.
- **The journal writes these numbers as floats** such as `1.0`. Decode `cost`, `requests.cost`, and `totalNanoAiu` as JSON numbers, never as integers. An amount that is absent, null, not a number, not finite, or negative reads as unknown.

Over the protocol, the two amounts travel only in the `assistant.usage` session event, which is ephemeral. Sortie takes no amount from it. The declaration also leaves `usage_update.cost` unread.

## Quota windows are pulled, not streamed

The runtime's output and the journal carry no quota figure. `initialize` acknowledges no quota opt-in, `usage_update` has only `used` and `size`, and the connection answers `account.getQuota` with method-not-found. The runtime's quota snapshot event is ephemeral. So Sortie [asks at the end of a turn](agents/usage-windows.md#windows-that-sortie-asks-for), on two routes in one pull.

Both routes yield one reading per quota that is not unlimited. Test the unlimited flag, not the entitlement: the SDK documents `-1` for an unlimited entitlement, while a live answer has `0`.

With `COPILOT_PROVIDER_BASE_URL` set in the runtime's environment, the turn spends no Copilot quota, and the pull ends before any request.

### The endpoint route

`GET https://api.github.com/copilot_internal/user` with `Authorization: token <T>`. `T` is the first of `COPILOT_GITHUB_TOKEN`, `GH_TOKEN`, and `GITHUB_TOKEN` that is not empty in the session's launch environment. The fields read, trimmed:

```json
{
  "quota_reset_date_utc": "2026-11-01T00:00:00.000Z",
  "quota_snapshots": {
    "premium_interactions": {
      "unlimited": false,
      "percent_remaining": 0.0,
      "entitlement": 20000,
      "timestamp_utc": "2026-10-28T00:34:20.549Z"
    },
    "chat": { "unlimited": true, "percent_remaining": 100.0 }
  }
}
```

- `percent_remaining` is the share left. `timestamp_utc` is when the snapshot was taken, and `quota_reset_date_utc` is the reset. The sibling `quota_reset_date` is a bare date and is not read.
- The answer is fresh on every call.
- A 401, 403, or 404 falls through to the headless route. Any other HTTP error is reported as its status code alone.
- The token goes into that one header and nowhere else, and the response body is never logged.
- The request leaves from Sortie's host, also for a remote session. A token that only the remote host sets is invisible there, so such a session reaches the quotas through the headless route.

### The headless route

It runs when no token variable is set, or when the endpoint refuses the token. It starts `copilot --headless --no-auto-update --stdio` on the runtime's host and speaks JSON-RPC with `Content-Length` framing. The command is the configured one cut after the `copilot` word: a launcher, environment assignments, and a path before the word stay, and `--acp` and every later word are dropped.

The exchange is `connect`, with the parameters that `@github/copilot-sdk` sends, then `account.getQuota` with `{}`, then stdin closes. The answer, trimmed:

```json
{
  "quotaSnapshots": {
    "premium_interactions": {
      "isUnlimitedEntitlement": false,
      "entitlementRequests": 20000,
      "usedRequests": 20000,
      "remainingPercentage": 0,
      "resetDate": "2026-10-28T00:15:43.579Z"
    }
  }
}
```

Traps in this answer:

- **It is cached.** The runtime serves a copy of the endpoint's answer from its user cache file outside `COPILOT_HOME`, without a network round trip. Authenticated headless runs did not refresh that cache, so the figure can trail the endpoint.
- **`resetDate` is no reset.** It is the time of the cached snapshot and equals the cache's `timestamp_utc`. The reader takes it as the observation time and reports no reset on this route.

An error answer, such as `Not authenticated`, means that the runtime has no GitHub sign-in of its own, and it ends the session's pulls.

## Usage-limit refusals

A refused turn ends with `end_turn`. The only structured sign is a `session.error` event whose `data.errorType` is `quota` or `rate_limit`. Every HTTP 402 quota answer ends `quota`. Every HTTP 429 ends `rate_limit`, after the runtime's own retries of a short throttle.

**The subscription.** The runtime sends session events only to a client that subscribed in `initialize`. Sortie subscribes to `session.error`, `assistant.usage`, and `session.compaction_complete`, and only when `agent.command` names the runtime. What a launch without it loses, and where the reset comes from, is in [Resets of each protocol runtime](orchestration/usage-limit-hold.md#resets-of-each-protocol-runtime).

**The scope.** The refusal holds the configured model, because a premium-request quota leaves the included models serving, and some rate limits name one model.

**Other error types.** `context_limit` is a [token limit](#token-limits), and `query` can be one. An automatic switch to another model after a refusal (`eligibleForAutoSwitch`) was never captured. Any other `errorType`, and an event that names another session, leaves the turn's outcome as it is.

**A refused run without a token figure counts** toward `agent.max_sessions`. No figure that Sortie reads holds the runtime's compaction request, so the declaration does not set `ShowsRequests`. The `Error:` text that announces the refusal also marks the turn as reaching the model.

## Token limits

The runtime reports a token limit as agent text and ends the turn with `end_turn`. Sortie reads the session events, never the text. These cases end `turn_token_limit`, by the [common rules](agent-client-protocol-adapter-notes.md#turn-token-limits):

| Ending | Recognized by |
| --- | --- |
| The runtime rejects the prompt before it sends it | A `session.error` with `errorType` `query` and no `statusCode`, while the newest `usage_update` of the turn has `used` above `size`. The newest compaction of the turn must not have failed for a cause other than `context_limit` |
| The provider rejects the prompt after history was dropped | A `session.error` with `errorType` `context_limit` |
| The answer stays cut at a length limit, such as a full window | An `assistant.usage` event with `finishReason` `length`, from an `initiator` other than `sub-agent`, and no later model request |

Sortie checks only whether a `statusCode` is present, not its value. A `query` error that has one was answered by a provider and is no token limit.

**The condition on compaction** keeps a healthy session out. When the newest tool results alone do not fit and compaction fails on a 503, a 429, or a closed connection, the runtime sends the same over-window error. The same input completes once the provider is back. The newest compaction decides even when later requests succeeded, because the runtime skips compaction for a while after repeated failures. A failure that names no `failureReason` counts as another cause.

These endings stay unrecognized, and the turn ends completed:

- A provider rejection with no history to drop, or with a text that the runtime does not classify. It arrives as a `query` error with a `statusCode`, as any failed request does.
- A prompt over the window while compaction fails in an outage. A healthy session ends the same way.
- A case of the table on a launch without the subscription, or when the runtime drops the event.

### A `usage_update` precedes every model request

Every model request sends a `usage_update` before its text. The declaration rests on that order and reads no message identifier. The order held on a custom provider and on the hosted one, for text and for tool calls.

The runtime's own text can come before the first `usage_update`, so the rule reads model text and not any chunk. Two such lines were seen:

- `Warning: No token count multiplier is known ...`, for a model id that the multiplier table of the CLI does not know, such as `scripted-model`. `claude-sonnet-4.5` is known and prints no notice.
- `Info: Disabled tools: ...`, at the start of a credential-verification session on the hosted provider.

The runtime's own chunks carry no message identifier and no metadata. Model text on the captured custom-provider route carries a `messageId`.

## Load-bearing capability observations

No row blocks transport parity. Turn disposition and retry classification are usable on the protocol surface. They are a gap on the native stream, which reports no outcome for an endpoint failure, a cancellation, or a question for a person.

**Token accounting** is a gap on the protocol surface only. No prompt response in the capture carried a token figure, although Sortie reads one from the wire when it is present, and the figure came from the journal. The ceiling stop worked: a live run through Sortie's orchestrator stopped at the figure and dispatched nothing in the quiet window after it. The grade stays a gap because it describes the wire.

The native token row stands only until the next live capture. In the tracked capture the line `session.usage_checkpoint` had the figure, per served model, under `accountingSnapshot`. Current releases send that line without the member. It then holds the premium requests and AI credits of the session and no token spend, and the terminal event reports no tokens either.

**Refusals** are declared, not measured, as never produced on both surfaces. On the protocol surface a request that the model declines ends `end_turn` with the refusal as the model's prose. A refusal or a content filter that a local stand-in upstream answered ends the same way, with the stand-in's text and none of the runtime's own. On the native stream such a request ends with `exitCode` 0, and the terminal event has no member that a refusal could set.

**`limit_reached`** is declared on the protocol surface as folded into a completed turn. The [recognition](#token-limits) described on this page is newer than that grade, which stands until the next live capture. On the native surface the prompt channel cannot carry a request big enough to induce it.

**An endpoint failure** is a declared outcome on the protocol surface and not inducible on the native one. A failure that can be retried passed on both: after one SIGKILL to its group, the launch reported transport loss.

**Cancellation** passed on the protocol surface, where the turn ended as cancelled after its own context was cancelled.

**Human input** is not applicable on the protocol surface only for a consent request, which the client refuses inside the protocol. That exclusion does not cover a question addressed to a person.

- protocol turn_disposition: Observed: usable
- protocol retry_classification: Observed: usable
- protocol token_ceiling: Observed: gap
- protocol tool_server_delivery: Observed: usable
- protocol session_continuation: Observed: usable
- protocol permission_handling: Observed: usable
- native_stream_json turn_disposition: Observed: gap
- native_stream_json retry_classification: Observed: gap
- native_stream_json token_ceiling: Observed: usable
- native_stream_json session_continuation: Observed: usable

What the grades mean is in [Runtime qualification](contributing/runtime-qualification.md#grades).

## Protocol-specific observations

The handshake reports the name `Copilot` and a version. It advertises `mcpCapabilities.http`, and `sessionCapabilities` has `close` and `list` but neither `resume` nor `delete`. So the conversation of a credential check stays in the session store.

**Continuation** restores the session and its memory. The recall turn runs under the seed's session identifier and returns what the seed asked it to remember. A successful load alone does not prove that.

**A refused permission request** fails the call with "The user rejected this tool call.", prints "Info: Operation cancelled by user", and ends the turn without a further model request. Under a posture that asks, a declared tool is therefore delivered and never called. Sortie grades that turn a success, because it ends `end_turn`. While the issue stays active, the continuation turn goes on in the same session with the refusal in the model's history.

**A denied call** is different. Under `--allow-all-tools`, a shell call that `--deny-tool shell` matched failed with the code `denied`, no permission request arrived, and the turn went on.

**No question to a person appeared**, with or without `--no-ask-user`. A prompt that told the model to ask the user drew no `elicitation/create` and no asking tool call, and the turn ended `end_turn`.

**Names of tool calls.** A call to a tool server is titled `<server>-<tool>`, on this route and on the native one. A skill is a `tool_call` of kind `other`, titled `Using skill: <name>`, whose raw input has the name in `skill`. No later update changes them. The declaration recognizes only the skill call, by that title prefix, and reads the name of the skill from `skill`. A call of kind `other` with any other title stays unnamed, one to a tool server included.

### An endpoint failure looks like a completed turn

When the model endpoint answers HTTP 400, Copilot sends the error as agent text (`Error: 400 ...`) and ends the turn `end_turn`. The stop reason marks no failure. A subscribed client also receives a `session.error` of `errorType` `query` with a `statusCode`, which Sortie does not read as a token limit, so the turn ends completed.

An over-budget prompt ends the same way, but the runtime rejects it itself, before any upstream request. The last frames are a `usage_update` with `used` above `size`, the `query` error without a `statusCode`, the text `Error: Request exceeds the model's prompt budget after reserving output ...`, and `end_turn`.

## Native headless observations

Prompt mode, `-p <prompt> --output-format json`, emits JSON Lines. The terminal is a `result` event with `exitCode` and `sessionId`. The recall turn of the profile resumes with `--resume <session id>` and returns the phrase of the seed.

A recall prompt that asks for "the phrase from earlier" lets a small model answer with its own earlier reply, `STORED`, which reads as lost history. The profile asks which phrase it was told to remember.

A refused model or an endpoint failure ends with exit status 1, an error on stderr, and no `result` event, so the stream is silent on failure. The `result` event is written only at exit, so a cancellation leaves none either. A request that the model declines ends with a `result` whose `exitCode` is 0 and with empty standard error.

The CLI offers no single-document JSON output, so the profile declares the plain-JSON surface absent. The run corroborated that.

## Workspace trust and process boundary

The containment boundary held under measurement: every launch ran inside the run-scoped root, no project settings applied, and every process-group member observed was the launched command or its descendant.

A tool server declared in `session/new` needs no trust switch. It loaded over HTTP in a workspace that the runtime did not trust. `--trust-folder` is a prompt-mode switch, and the CLI refuses it beside `--acp`.

A workspace `.mcp.json` is a separate path. In prompt mode it loaded only with `--trust-folder`; without the switch the file was ignored.

## Failure modes worth recognizing

- **A run fails with no events at all.** The process exited before the handshake, for example on a configuration file it cannot parse or a rejected switch. The early-exit report has the exit status and the tail of standard error, which holds the diagnosis.
- **A resume has no history although the journal is on disk.** Look at the journal, not at the resume logic. It is line-delimited JSON, and a raw character sequence that breaks a line-oriented parse takes the whole history with it.
- **A process starts, prints nothing, and never exits.** This was seen under environment managers that wrap the shell and rearrange its file descriptors. Nothing on Sortie's side fixes it, and the stall timeout ends the turn.
- **Session state collects** under the user's home directory, outside the workspace, so removing a workspace does not remove it.

Confirm the second and the third against the current release before you treat either as known.

## Verifying a change

The Copilot fixtures of the gated `clientprotocol` suite cover this route, locally and over SSH: a scripted-model scenario, a usage-limit answer, and a config-option answer (`testdata/config_option/copilot_agent.json`, which sets the `agent` option to a workspace profile). The gate is in the [protocol notes](agent-client-protocol-adapter-notes.md#verifying-a-change). Traps:

- The working case needs a real credential: one of the token variables that the CLI accepts, or an authenticated `gh`.
- The scripted-model case uses the CLI's settings for an own provider. The offline switch turns off GitHub authentication, telemetry, and update traffic.
- The scripted-model case isolates `HOME` and the XDG directories and puts the runtime home inside them, so a version-manager shim that reads `HOME` fails to start. Name the binary by an absolute path.
- The `(default declaration)` row names `claude-sonnet-4.5`, because an unknown id makes the CLI print its multiplier notice as agent text. The interrupt scenarios would then measure a property that only the Copilot declaration describes.

## Excluded capability cases

- retry_classification human_input: induced, and the surface reported no outcome (terminal_vocabulary_closed), so the case keeps its obligation
- retry_classification human_input: not applicable on protocol: the request offered a refusing option and was answered inside the protocol, so the turn went on and no human-input outcome arose
- retry_classification non_retryable_refusal: declared outcome_never_produced
- retry_classification unknown_outcome: no deterministic inducer on any runtime, so the case carries no obligation
- turn_disposition cancellation: induced, and the surface reported no outcome (terminal_written_at_exit_only), so the case keeps its obligation
- turn_disposition limit_reached: declared outcome_folded_into_another
- turn_disposition limit_reached: not induced (prompt_channel_too_small), so the case stays unmeasured on this surface
- turn_disposition runtime_failure: declared outcome_folded_into_another
- turn_disposition runtime_failure: induced, and the surface reported no outcome (output_channel_silent_on_failure), so the case keeps its obligation
- turn_disposition runtime_refusal: declared outcome_never_produced

## Unobserved surfaces

Windows live qualification is unobserved.
