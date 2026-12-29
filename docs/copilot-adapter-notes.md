# Copilot CLI adapter notes

Working notes for anyone changing how Sortie drives GitHub Copilot CLI: through the `agent-client-protocol` kind running `copilot --acp`, with the runtime's readers in `internal/agent/clientprotocol/usagesource`.

Eligibility: qualified

Product conformance: qualified

This file is checked against the tracked measurement under `tools/qualify/probe/testdata/copilot-cli/`. Changing a grade row below fails the staleness gate until a fresh run replaces that measurement.

## Where to get the volatile facts

Nothing here pins a flag list, an event vocabulary, or a payload shape. Read the flags off `copilot --help` on the version you target, and the output format, permission flags, hooks, and telemetry from GitHub's Copilot CLI reference. Check the upstream issue tracker when the docs and the binary disagree. The readers in `internal/agent/clientprotocol/usagesource` define what Sortie actually sends and reads.

## Token accounting: records in the journal

The Copilot declaration of the `agent-client-protocol` kind reads the journal, and the shared usage component does the arithmetic. The reader parses lines and states what each record means; it subtracts no baseline, hands no figure over to the next run, and decides no completeness.

The source is the journal's `session.usage_record` lines: one per model request, with the counts, the serving model, and an identity under `data.usage`. Cache reads and writes sit inside the input count, and reasoning sits inside the output count (`reasoningTokens` is not read). The runtime does not write the journal at once, so a kill can leave a completed request's record unwritten, even the whole file absent. The reader scans the records in two places: at the start of a resumed session, where their total is the session's starting point, and at the end of every turn, where the records past that point are the turn's spend. The read runs locally or through the shared remote read on the session's SSH launch, so an SSH-worker run is measured like a local one. A read that fails (unsafe session ID, file above the size cap, line above the line cap, SSH failure, timeout) leaves the starting point or the turn's records unknown, never zero; a later turn reads again. A missing file is no failure and reads as no records.

The runtime's session-state tree opens only by a known ID, and the shared read validates that ID against a path-segment character set before any file opens or process starts. Both properties are security boundaries, not stylistic choices. The journal's location, the ID rule, and the read size and line caps live in `internal/agent/clientprotocol/usagesource`.

Each record also carries the request's `cost`, its `initiator`, and `copilotUsage.totalNanoAiu`, and the source declares both units as per-request amounts, `premium requests` and `AI credits`, each in its own unit and never added to a token figure or converted to the other. `cost` is the multiplier applied to every call, so a record's premium requests are `cost` when `initiator` is `user`, 0 when it is `agent` or `sub-agent`, and unknown for any other or absent initiator, which leaves the amount a lower bound. AI credits are `totalNanoAiu` divided by 10^9 whatever the initiator. Summing every record's `cost` overshoots wherever an agent-initiated record exists.

A resumed process's counter starts from the total of every usage record the journal holds, so the records a killed process did write count. When the read at the start fails, the first turn's journal records cannot be separated from history. That turn then settles only from the live usage counter, which starts at zero in each process, and settles no figure when it has none. Later turns settle their own deltas, and none of them claims to cover the whole session.

Counts decode only as JSON integers. An absent, null, or non-integer count makes the reading unknown instead of zero. The journal writes `cost`, `requests.cost`, and `totalNanoAiu` as floats such as `1.0`, so they decode as JSON numbers, never as integers, and `1.0` reads 1. An amount that is absent, null, not a number, not finite, or negative reads unknown instead of zero.

Under a custom model provider (`isByok: true`) the runtime writes the journal in one piece when the turn ends and exits within milliseconds of SIGTERM, so a session killed while a request is in flight leaves no journal at all. After SIGKILL the journal can lack the records of completed requests too, and a request in flight at a kill leaves no record either, so a turn can end with no figure, its amount unknown and its spend unaccounted. The protocol cancels a turn without killing the process, so a cancelled turn settles a figure whenever its usage data is available.

The practical rule: the "measured" flag distinguishes an unknown spend from a genuine zero. Assertions that ignore that distinction pass for the wrong reason.

## Quota windows are pulled, not streamed

Neither the runtime's output nor the session-state journal carries a quota figure. The runtime's quota snapshot event is ephemeral and never reaches the journal, so the reader asks for the quotas after a turn that reached the runtime has ended. A cancelled turn and a credential-verification session do not ask. A pull the runtime cannot answer ends the session's pulls; any other failure leaves the next turn to try again.

There are two paths, tried in one pull. Both yield one reading per quota that is not unlimited. Test the unlimited flag, not the entitlement: the SDK documents `-1` for an unlimited entitlement, while a live answer for an unlimited quota carries `0`.

The endpoint route is `GET https://api.github.com/copilot_internal/user` with `Authorization: token <T>`. `T` is the first non-empty of `COPILOT_GITHUB_TOKEN`, `GH_TOKEN`, `GITHUB_TOKEN`, read from the turn's environment. The fields read, trimmed:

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

`percent_remaining` is the share left, so the used share is its complement. `timestamp_utc` is when the snapshot was taken, and `quota_reset_date_utc` is the instant the quotas reset. The answer is fresh on every call. The sibling `quota_reset_date` is a bare date and is not read. A 401, 403, or 404 falls through to the headless route. Any other HTTP error is reported as its status code alone. The token goes in that one header and nowhere else, and the response body is never logged.

The headless route runs when no token variable is set, or when the endpoint refuses the token. It starts `copilot --headless --no-auto-update --stdio` on the runtime's host, locally or over the session's SSH launch, and speaks JSON-RPC with `Content-Length` framing on the standard streams. The exchange is `connect` first, with the parameters `@github/copilot-sdk` sends, then `account.getQuota` with `{}`, then stdin closes. The answer, trimmed:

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

Two traps live in this answer. First, the runtime serves it from a cached copy of the endpoint's answer, kept in its user cache file outside `COPILOT_HOME`, with no network round trip. Authenticated headless runs did not refresh that cache, so the figure can trail the endpoint. Second, `resetDate` is the time the cached snapshot was taken, not a reset: it equals the cache's `timestamp_utc` and differs from the endpoint's `quota_reset_date_utc`. The reader reads it as the observation time and reports no reset on this route. An error answer, such as `Not authenticated`, means the runtime holds no GitHub sign-in of its own, and it ends the session's pulls.

The Copilot declaration of `agent-client-protocol` runs this pull, reading the token variables from the session's launch environment. Its headless command is the configured command cut after the `copilot` word: `--acp` and every later word are dropped, a launcher, environment assignments, or a path before the word stay, and the headless arguments follow. The protocol's live channel carries no quota: `initialize` acknowledges no quota opt-in, a `usage_update` carries only `used` and `size`, and the ACP connection answers `account.getQuota` with method-not-found.

A custom provider reports no quota. With `COPILOT_PROVIDER_BASE_URL` set in the runtime's environment the turn spends no Copilot quota, so the pull returns unsupported before any request on either route.

The endpoint request is made from Sortie's host, also for a remote session. A token that only the remote host sets is invisible there, so such a session reaches the quotas through the headless route on the remote host.

## Failure modes worth recognizing

A launch whose process exits before the handshake, whether from a configuration file the CLI cannot parse or a rejected switch, fails the run before its first turn with the runtime's exit status and the tail of its standard error, which holds the diagnosis. Look there first when a run fails with no events at all.

Two failures worth recognizing come from outside our code entirely, and both are worth checking before you go looking for a bug in the adapter. A resume that comes back with no conversation history, on a session whose journal is present on disk, points at the journal itself rather than at our resume logic: the journal is line-delimited JSON and a raw character sequence that breaks a line-oriented parse takes the whole history with it. And a subprocess that starts, prints nothing, and never exits has been seen under environment managers that wrap the shell and rearrange its file descriptors; there is nothing on our side to fix, and stall reconciliation is what ends such a turn. If either reproduces, confirm it against the current release before treating it as known.

Session state accumulates under the user's home directory, outside the workspace, so removing a workspace does not reclaim it. The runtime offers no session delete on the protocol route, so the credential-verification conversation stays there too.

A `session.error` event whose `data.errorType` is `quota` or `rate_limit` is a provider usage-limit refusal: every HTTP 402 quota answer ends `quota`, and every HTTP 429 answer ends `rate_limit` after the runtime's own retries of a short throttle. The runtime sends session events only to a client that subscribed in `initialize`. Sortie subscribes to `session.error`, `assistant.usage`, and `session.compaction_complete`, and only when `agent.command` names the runtime. The refused turn ends with `end_turn`, which without the event reads as a successful turn. The turn ends `usage_limit` and holds the configured model, because a premium-request quota leaves the included models serving and some rate limits name one model. A `quota` refusal waits for the latest reset among the exhausted quota windows of the turn-end pull; an exhausted window with no future reset leaves the refusal with no reset, retried on the exponential backoff. A `rate_limit` refusal has no window and retries on the exponential backoff. The refusal parser lives in `internal/agent/clientprotocol/usagesource`. An `errorType` of `context_limit` ends the turn `turn_token_limit`. `query` keeps the turn's outcome except in the over-window case that "Protocol-specific observations" describes, and any other `errorType` keeps it too. A refused run with no token figure counts toward `agent.max_sessions`, because no figure Sortie reads holds the runtime's compaction request, so the declaration does not set `ShowsRequests`, and the `Error:` text announcing the refusal marks the turn as reaching the model. A refusal followed by an automatic switch to another model (`eligibleForAutoSwitch`) has not been observed, so a turn that switches and finishes would read as refused. `docs/agent-client-protocol-adapter-notes.md` describes the subscription condition and the reset sources.

## Verifying a change

The route is covered by the Copilot fixtures of the `clientprotocol` gated suite: a scripted-model scenario, the usage-limit answer and the config-option answer under that suite's `testdata/`, run locally and over SSH. The suite skips cleanly without its gate, which the head of `internal/agent/clientprotocol/integration_test.go` documents. Traps:

- The working case needs a real credential: one of the token variables the CLI accepts, or an authenticated `gh`.
- The scripted-model case uses the CLI's own-provider settings, with the offline switch turning off GitHub authentication, telemetry, and update traffic.
- The scripted-model case isolates `HOME` and the XDG directories and puts the runtime home inside them, so a version-manager shim that reads `HOME` fails to start. Name the binary by an absolute path.

## Entry points

One route drives this runtime: the generic `agent-client-protocol` kind running `copilot --acp`, which keeps one process open for the session. The runtime's usage and quota readers live in `internal/agent/clientprotocol/usagesource`. This page records how the route meets the generic adapter. The sample workflow for the route is `examples/WORKFLOW.agent-client-protocol.copilot.md`.

`--acp` is the only protocol entry point. The route delivers session continuation, spend through the shared usage component, and Sortie's own tool server over HTTP.

`--allow-all-tools` sets the posture. It approves every tool permission request, so removing it brings back asking for every tool, Sortie's and the runtime's own. No other switch is needed for a declared tool server to arrive; the trust section below explains why.

`--model <id>` pins the model, and it goes in `agent-client-protocol.args`. Without it the account default applies. Set `agent-client-protocol.model` to the same id. Where the session lists a select option of the `model` category, Sortie sets that option to the id each time a session opens, and an id the option does not offer fails the session start. Where the session lists none, Sortie logs one warning and the run uses the `--model` id. An id the account does not offer fails `session/new`.

A stored login authenticates a run. Every grade on this page was measured under a stored login with no token variable passed to the runtime.

## Load-bearing capability observations

No row blocks transport parity. Turn disposition and retry classification are usable on the protocol surface and a gap on the native stream, which reports no outcome for an endpoint failure, a cancellation, or a question for a person. Token accounting is a gap on the protocol surface only, and the native stream carries the figure, so the routes differ on that row.

No prompt response in the capture carried a token figure, although Sortie reads one from the wire when it is present. Sortie took the figure from the runtime's own records, the session-state journal. The effective adapter returned a measured figure from that source, and the ceiling stop worked: a live run through Sortie's orchestrator stopped at the figure ("stopped at ... token(s), the issue entered the token budget hold") and dispatched nothing in the quiet window after it. The grade stays a gap because it describes the wire, the way the Gemini notes record theirs.

In the tracked capture the native stream's `session.usage_checkpoint` line carried the token figure the recognizer reads, per served model, under `accountingSnapshot`. Current releases send that line without `accountingSnapshot`: it holds the premium requests and AI credits of the session, and no token spend. The terminal event reports no token counts either, so the recognizer finds no figure there and the native token row stands only until the next live capture.

Other gaps on the protocol route, each with an owner:

- The documentation site has no page for the protocol route of this runtime. The sample workflow points at the generic reference page.

The refusal cases, a turn ending in `runtime_refusal` and a retry classified as `non_retryable_refusal`, are declared, not measured, on both surfaces as never produced. On the protocol surface a request the model declines ends `end_turn` with the refusal as the model's prose, and so does a refusal or a content filter answered by a local stand-in upstream, after only the stand-in's own text; the runtime writes no text of its own. On the native stream a request the model declines ends the launch with `exitCode` 0, and the terminal event has no member a refusal could set. `limit_reached` is declared on the protocol surface as folded into a completed turn: an over-budget prompt, and a context-length error from a local stand-in endpoint, each arrive as `Error:` agent text followed by `end_turn`, and the runtime's journal records the over-budget rejection as a `session.error` whose `errorType` is `query`. On the native surface it was not induced, because the prompt channel cannot carry a request big enough. The protocol declaration, and the `limit_reached` lines under "Excluded capability cases", predate Sortie's token-limit recognition and stand until the next live capture.

On the protocol surface, retry classification excludes the human-input case as not applicable. The consent request the asking-posture launch raised offered a refusing option, the client refused it inside the protocol, and the turn went on. That exclusion does not cover a question addressed to a person. The native stream has no terminal vocabulary for the human-input outcome, so the case is not inducible there.

An endpoint failure is a declared outcome on the protocol surface and not inducible on the native one; the next section gives the frames. Cancellation passed on the protocol surface, where the turn ended in cancellation after its own context was cancelled. The native stream writes its terminal only at exit, so cancellation cannot be induced there. The retryable failure case passed on both surfaces: after one SIGKILL to its group, the launch reported transport loss. The `unknown_outcome` case has no deterministic inducer on either surface, so it carries no obligation.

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

A case that was induced and that the surface reported no outcome for keeps its obligation. It counts against that surface; it is not forgiven.

## Protocol-specific observations

The handshake reports the agent's own name, `Copilot`, and its version, which the gated suite's identity rule reads. It advertises `mcpCapabilities.http`, and `sessionCapabilities` carries `close` and `list` but not `resume`.

Session continuation restores the session and its memory: the recall turn runs under the seed's own session identifier and returns what the seed asked it to remember. A successful load alone does not prove that; only the recall answer does.

Copilot loads a tool server declared in `session/new` only over HTTP. A stdio declaration is ignored: the model is not offered the tool, the turn completes, and nothing on the wire marks the failure, though the runtime's own log holds a warning. Sortie's own tool server arrives over HTTP, so only an operator's stdio server is affected. A tool call is titled `<server>-<tool>`, on this route and on the native one.

Without `--allow-all-tools`, a tool call raises `session/request_permission`. When Sortie answers `reject_once`, Copilot fails the call with "The user rejected this tool call.", prints "Info: Operation cancelled by user", and ends the turn without a follow-up model request. Nothing is left pending. So under a posture that asks, a declared tool is delivered and never called. Sortie grades that turn a success, because Copilot ends it with `end_turn`, and the continuation turn carries the work on in the same session with the refusal in the model's history.

Under `--allow-all-tools`, a shell call that `--deny-tool shell` matched failed with the error code `denied`, no permission request arrived, and the turn went on.

No asking path appeared, with or without `--no-ask-user`. A prompt telling the model to ask the user drew no `elicitation/create` and no asking tool call, and the turn ended with `end_turn`.

`--reasoning-effort` with a level the runtime does not know exits with status 1 before the handshake and lists the accepted levels on standard error. `--model claude-haiku-4.5 --reasoning-effort high` completed the handshake and then failed `session/new` with error -32603, because that model does not support a reasoning level.

An invalid `GITHUB_TOKEN` beside a stored login did not stop a run. The stored login authenticated it, and the sample workflow says the same.

Copilot reports a skill as a `tool_call` of kind `other`, titled `Using skill: <name>`, with a raw input whose `skill` member holds the name. No later update changes the title, kind or input. The Copilot declaration names such a call from its title, so the run's skills record it, and a call of kind `other` with any other title stays unnamed.

A refused, malformed or absent credential fails `session/new` with the error `-32000 "Authentication required"`, before any prompt. Sortie ends the run `credential_unverified`, which retries on the exponential backoff.

A stdio server in a file passed with `--additional-mcp-config @<file>` carries its `timeout` member to the runtime, where it bounds tool discovery.

In an untrusted workspace the runtime loaded `AGENTS.md`, `.github/copilot-instructions.md`, and the instructions in a directory `COPILOT_CUSTOM_INSTRUCTIONS_DIRS` names, with and without `--no-custom-instructions`.

No launch measured whether the `agent` option applies the profile's tools and model, what `--experimental` changes, or whether `--autopilot`, which is accepted and leaves the session mode at `agent`, continues a turn that stops early.

An endpoint failure is folded into a completed turn. When the scripted model endpoint answers HTTP 400 after its script is exhausted, Copilot renders the error as agent text and ends the turn normally. The frames of the script-exhaustion run:

- frame 6: `agent_message_chunk`, "Warning: No token count multiplier ..."
- frame 7: `usage_update`
- frames 8 and 9: `tool_call` and `tool_call_update`
- frame 10: `usage_update`
- frame 11: `agent_message_chunk`, "Error: 400 scripted model: request 2 ... arrived after the script was exhausted"
- frame 12: `{"stopReason":"end_turn",...}`

The stop reason marks no failure. A subscribed client also receives a failed request as a `session.error` event of `errorType` `query`. One that a provider answered carries a `statusCode`, which Sortie does not read as a token limit, so the turn ends completed. The profile declares the case for the protocol surface only, as an outcome folded into another case. Prompt mode differs: it exits with status 1, prints the error on stderr, and writes no result event. That is why the native surface carries the `output_channel_silent_on_failure` entry for the same case.

An over-budget prompt ends with the same stop reason, and the runtime rejects the prompt itself, before any upstream request. The last frames of an oversize turn:

- a `usage_update` whose `used` exceeds `size`
- a `session.error` event with `errorType` `query` and no `statusCode`, sent to a subscribed client
- `agent_message_chunk`, "Error: Request exceeds the model's prompt budget after reserving output (... tokens; limit ...). Reduce context or compact before continuing."
- `{"stopReason":"end_turn",...}`

Sortie reads the session events, not the text, and ends a turn `turn_token_limit`, which the scheduler does not retry, in these cases:

- The runtime rejects the prompt before sending it. A `query` error carries no `statusCode` while the turn's newest `usage_update` reports `used` above `size`, and the turn's newest `session.compaction_complete` did not fail for a cause other than `context_limit`. A failure that names no `failureReason` counts as another cause.
- The provider rejects the prompt after history was dropped, which arrives as `errorType` `context_limit`.
- The answer stays cut at a length limit, such as a full window. An `assistant.usage` event carries `finishReason` `length` from an `initiator` other than `sub-agent`, and no later model request follows.

A later `usage_update` voids a report, so a cut answer that the runtime continues ends by its own stop reason. A cancelled turn keeps its own handling, and a usage-limit refusal outranks a token limit. The runtime's `Error:` text after a report does not count as model output until the next `usage_update`, so a prompt rejected before any model request carries no unaccounted spend, and marks the turn earned earlier stay.

These endings stay unrecognized, and the turn ends completed:

- A provider rejection with no history to drop, or with a text the runtime does not classify. It arrives as a `query` error with a `statusCode`, as any failed request does.
- A prompt over the window while compaction fails in an outage. A healthy session ends the same way when the newest tool results alone do not fit, and completes once the provider is back.

Every model request sends a `usage_update` before its model text. The Copilot usage declaration rests on that order and reads no message identifier. The runtime's own text chunks carry no message identifier and no metadata, while model text on the captured bring-your-own-key route carries a `messageId`. It held on the bring-your-own-key route, in the frames above, where a `usage_update` (frame 7) comes ahead of the first tool call and another (frame 10) ahead of the next request. It held on the hosted provider too: a text-only request runs `usage_update` at frame 6 and the first model text at frame 7, and a tool-forcing request runs `usage_update` (6), `tool_call` (7), `tool_call_update` (9), a second `usage_update` (10), then the model's text (11).

Runtime text of Copilot's own can precede the first `usage_update`, so the rule reads model text, not any chunk. Two such lines were seen. The notice "Warning: No token count multiplier is known ..." appears for a model id the multiplier table does not know, such as `scripted-model`. On the hosted provider, the credential verification session starts with `Info: Disabled tools: ...` at frame 6, then `usage_update` at frame 7, and the model's text at frame 8 (`"SORTIE_CRE"`). Neither line counts as the model being reached.

The notice depends on the model id. `claude-sonnet-4.5` is known to the installed Copilot CLI and prints no notice; `scripted-model` does. The default-declaration row of the gated suite names the known id, so that its interrupt scenarios measure the default path and not a property only the Copilot declaration describes.

## Native headless observations

Prompt mode, `-p <prompt> --output-format json`, emits JSON Lines on stdout. The terminal is a `result` event that carries `exitCode` and `sessionId`. The recall turn of the profile resumes the seed's session with `--resume <session id>` and returns the phrase the seed asked it to remember. A recall prompt that asks for "the phrase from earlier" lets a small model answer with its own earlier reply, `STORED`, which reads as lost history; the profile asks which phrase it was told to remember.

The CLI offers no single-document JSON output, so the profile declares the plain-JSON surface absent. The run corroborated the declaration.

A refused model or an endpoint failure ends a `-p` launch with exit status 1 and an error on stderr, and no result event. The stream is silent on failure, so that case is not inducible on this surface. A request the model declines ends the launch with a `result` event whose `exitCode` is 0 and with empty standard error, unlike the exit status 1 of a refused model or an endpoint failure. The result event is written at exit, so cancellation is not inducible either.

## Workspace trust and process boundary

The containment boundary held under measurement: every launch ran inside the run-scoped root, no project settings applied, and every process-group member observed was the launched command or its descendant.

A tool server declared in `session/new` needs no trust switch. It loaded over HTTP in a workspace the runtime did not trust, and the capture's tool-server row passed without one. There is no trust switch to add on this route: `--trust-folder` is a prompt-mode switch, and the CLI refuses it beside `--acp`.

A workspace `.mcp.json` is a separate path. In prompt mode it loaded only with `--trust-folder`; without the switch the file was ignored.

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
