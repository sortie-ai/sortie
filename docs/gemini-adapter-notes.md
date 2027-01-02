# Gemini CLI adapter notes

Working notes for whoever changes how Sortie drives Gemini CLI: through the `agent-client-protocol` kind running `gemini --acp`, with the runtime's readers in `internal/agent/clientprotocol/usagesource`. What is common to every protocol runtime is in the [protocol notes](agent-client-protocol-adapter-notes.md).

Eligibility: qualified

Product conformance: qualified

Both verdicts turn on token accounting. The figure of the protocol route comes from the counts of the prompt result and the runtime's chat journal, which puts it level with the richest native reference. A live run through Sortie's orchestrator with a one-token `agent.max_tokens` ceiling stopped at the ceiling and dispatched nothing after it.

This file is checked against the tracked measurement under `tools/qualify/probe/testdata/gemini-cli/`.

## Where to get the volatile facts

Read the flags off `gemini --help`. The account's model set comes from Google's model-listing endpoint, because it depends on the subscription of the key.

Upstream source is `google-gemini/gemini-cli`. When a symptom looks like a protocol bug, treat the bundled JavaScript of the installed version as the source of record. The TypeScript tree and the shipped bundle can drift apart.

## Entry points

`gemini --acp` is the protocol entry point; the older `--experimental-acp` is deprecated. The handshake name is `gemini-cli`, which selects the usage declaration, so a wrapped command line still reports token usage. The generic transport has no place to special-case a Gemini quirk.

**Model.** Gemini lists its models only in the unstable `models` member of the session result (`testdata/usage_limit/gemini_daily_quota.jsonl`) and has no model option. `agent-client-protocol.model` therefore draws one warning and selects nothing, but it still scopes the usage-limit hold. Select the model with a switch in `agent-client-protocol.args`, or in `agent.command` when every dispatch rule shares it, and set `model` to the same id.

**Level.** The captures list no reasoning option. `effort` draws `no_option`, and the runtime's own switch stays the route.

## Token accounting

How a turn settles is in [usage-accounting.md](agents/usage-accounting.md). The declaration pairs the prompt result with the chat journal, on a local launch and on an SSH worker.

### The prompt result

The `usage` member has the counts of that turn alone:

| Member | Read as |
| --- | --- |
| `inputTokens` | Input, with cache reads inside it |
| `outputTokens` plus `thoughtTokens` | Output |
| `cachedReadTokens` | Cache read |
| `cachedWriteTokens` | Cache write; the runtime never sends it |

- The runtime omits a counter that is zero. So an absent `thoughtTokens`, `cachedReadTokens`, or `cachedWriteTokens` reads as zero. An absent `inputTokens` or `outputTokens`, and any member that is null or not an integer, is unknown.
- `totalTokens` leaves reasoning out and is never read.
- The per-model block of `_meta.quota` is not read. After a tool call it names the requested model, not the one that served the request.

### The chat journal

The split by model comes from the journal, a JSON Lines file under `.gemini/tmp/<project>/chats` in `GEMINI_CLI_HOME`, else in the user's home directory.

**Finding the file.** Sortie can compute neither the project directory nor the start minute in the file name. It looks for `session-*-<first 8 characters of the session id>.jsonl` with the [name pattern of the shared read](agent-client-protocol-adapter-notes.md#reading-the-runtimes-records). A session id whose first 8 characters are not ASCII letters, digits, or `-` is refused before any file is opened or any process starts. A matched file counts only when its first line is a header whose `sessionId` equals the session id. So another session's file contributes nothing.

**Reading it.** Each `gemini` line that carries `tokens` is one record, keyed by the message `id` and named by the message `model`. Input is `input` plus `tool`, output is `output`, reasoning is `thoughts`, and cache read is `cached`.

- A line that repeats an `id` counts once. Every control line is skipped.
- `$rewindTo` and `$patch` remove nothing, because a rewound or compressed request was still billed.
- A model alias that the API serves under another name appears as the alias.
- The line of a request is written when the request completes, so a request that streams at a cancel or a kill is in no record. A line that does not decode is an unknown reading, never zero.

### Requests that no source records

**An auto selector makes every turn that reached the model a lower bound.** When the current model of the session, from the result of `session/new` or `session/load`, is `auto`, begins with `auto-`, or is absent, the runtime makes a request that picks the model and records it nowhere. A session on a concrete model reports complete figures.

**These requests are missing although the turn reads complete:** web search, web fetch, the loop check, history compression, invalid streams, and subagents. Dynamic routing escapes too, but only when the operator adds a model definition with `tier: "auto"` under a name that does not start with `auto`. So a token or cost budget can undercount a Gemini run without any mark.

## Usage limits

No usage window reaches the protocol as data. A `usage_update` has context use, and `_meta.quota` has token counts despite its name. The runtime itself fetches its quota per model from Google's Code Assist service, so Sortie asks that service [at the end of a turn](agents/usage-windows.md#windows-that-sortie-asks-for), with the runtime's own Google sign-in.

### The refusal

A prompt error with code `429` ends the turn `usage_limit`. The error has a message and no data, so its code is the only structured member. The hold covers the configured model, because the quota buckets are per model. The runtime sets the code from the provider's HTTP status, after its own retries.

A capacity refusal arrives as `503` and stays `response_error`. So does a quota hit during chat compression, one of the [refusals that stay unrecognized](orchestration/usage-limit-hold.md#refusals-that-stay-unrecognized).

Which bucket supplies the reset depends on `agent-client-protocol.model`, see [Resets of each protocol runtime](orchestration/usage-limit-hold.md#resets-of-each-protocol-runtime). Set the key to avoid a wait on a model the run did not use.

The declaration does not set `ShowsRequests`, because no source records the requests that the runtime makes itself. What follows for `agent.max_sessions` is in [When a refused run does not count](orchestration/usage-limit-hold.md#when-a-refused-run-does-not-count).

### Where the sign-in comes from

The pull takes the access token and its expiry from the first of these, in the runtime's own order, and drops the rest of the bytes:

1. `GOOGLE_CLOUD_ACCESS_TOKEN`, when `GOOGLE_GENAI_USE_GCA` is set too in the runtime's environment. It has no expiry.
2. The store that the runtime reads, which depends on `GEMINI_FORCE_ENCRYPTED_FILE_STORAGE`:
   - Not `true`: the plain file `oauth_creds.json` under `.gemini` in `GEMINI_CLI_HOME`, else in the home directory. It has `access_token` and `expiry_date`.
   - `true`: the OS keychain, then the encrypted file `gemini-credentials.json` in the same directory, then the plain file, which the runtime migrates away from. The first store with a sign-in wins.

The keychain is skipped, as the runtime skips it, when `GEMINI_FORCE_FILE_STORAGE` is `true`, or when `WSL_DISTRO_NAME`, `WSLENV`, or `WSL_INTEROP` is set.

Every store is read on the machine that runs the agent. For a remote session these variables come from those that the launch forwards, else from the remote shell, which is where the runtime inherits them.

Traps:

- **The key of the encrypted file contains a host name and a user name.** They belong to the machine that runs the agent, not to Sortie's, so a remote session reads them there (`uname -n` and `id -un`). The format and key derivation are in `gemini_encrypted_store.go`, and the names of the keychain entry in `gemini_credentials.go`.
- **On macOS the first read can prompt.** The system can ask for access to a keychain entry that another program created. The time bound of the pull ends the wait.
- **A missing keychain entry is not the end.** The runtime confirms a working keychain by writing a probe entry, and the pull does not write. So with an empty keychain the pull goes on to the encrypted file, where the runtime would stop. A host without the keychain tool and a locked keychain count as empty too.
- **An expired token means no request and no window.** A session signed in with Google refreshes its store itself while it works.
- **An API-key or Vertex session can report another account's quota.** It has no Code Assist sign-in and normally reports no window. But the pull looks only at the stores, not at the authentication type of the session. A Google sign-in that other runs on the same home keep fresh is used.

When no store has a sign-in, the session's pulls end.

### The quota requests

Both are POSTs to `{base}/v1internal:<method>` with `Authorization: Bearer <access_token>`. The base is `https://cloudcode-pa.googleapis.com`, or `CODE_ASSIST_ENDPOINT` from the runtime's launch environment. The token goes only to this host and is never logged.

The project comes from `GOOGLE_CLOUD_PROJECT` in the launch environment, then `GOOGLE_CLOUD_PROJECT_ID`, as in the runtime's own user setup. With neither set, `loadCodeAssist` returns it as `cloudaicompanionProject`. The body is the one that the user setup sends. For an account without a project it is only the client metadata:

```json
{"metadata": {"ideType": "IDE_UNSPECIFIED", "platform": "PLATFORM_UNSPECIFIED", "pluginType": "GEMINI"}}
```

`retrieveUserQuota` takes `{"project": "<id>"}` and answers one bucket per model and token type, as the runtime's client types declare it:

```json
{"buckets": [{"modelId": "<model>", "tokenType": "<type>", "remainingFraction": 0.82, "remainingAmount": "<count>", "resetTime": "<RFC 3339>"}]}
```

- `remainingFraction` is the share left, from 0 to 1. `remainingAmount` is not read.
- A bucket without `modelId` or `remainingFraction` is skipped, as the runtime skips it.
- Each bucket is one window named by the model, plus `/` and the token type when present. A model with several token types shows several windows.
- A 403 means that the account has no Code Assist access, and it ends the session's pulls.

## Token limits

`max_tokens` is the one token-limit ending that Sortie recognizes on this runtime. It comes only from the runtime's own predictor of a context overflow, before the stream runs out, and ends the turn `turn_token_limit`, by the [common rules](agent-client-protocol-adapter-notes.md#turn-token-limits). These endings stay unrecognized:

- **An answer cut at a token limit** looks like an ordinary success, and the turn ends completed. The handler for an invalid stream folds it into `end_turn`, and the chat journal records no finish reason.
- **A length refusal of the provider** reaches the client as the same error as any 400. The turn ends `response_error` and is retried.

A passing `limit_reached` row does not test the provider's ceiling. The runtime's own guard rejects the oversize prompt locally, so the row measures the client's guard and not Gemini's context window.

## Load-bearing capability observations

Token accounting is the one row that carries both verdicts. Session continuation works on every surface. Both native surfaces report token counts directly: the JSON surface per model, the streaming one in a flatter form.

The native surfaces have no terminal vocabulary for the human-input outcome.

- protocol turn_disposition: Observed: usable
- protocol retry_classification: Observed: usable
- protocol token_ceiling: Observed: gap
- protocol tool_server_delivery: Observed: usable
- protocol session_continuation: Observed: usable
- protocol permission_handling: Observed: usable
- native_json turn_disposition: Observed: gap
- native_json retry_classification: Observed: gap
- native_json token_ceiling: Observed: usable
- native_json session_continuation: Observed: usable
- native_stream_json turn_disposition: Observed: gap
- native_stream_json retry_classification: Observed: gap
- native_stream_json token_ceiling: Observed: usable
- native_stream_json session_continuation: Observed: usable

What the grades mean is in [Runtime qualification](contributing/runtime-qualification.md#grades).

## Protocol-specific observations

**`end_turn` does not mean that the turn ended cleanly.** The runtime produces `end_turn`, `max_turn_requests`, `max_tokens`, and `cancelled`, and never `refusal`. Loop detection reports as `max_turn_requests`. The safety and recitation blocks of the model are folded into `end_turn`, so a safety refusal reads as a completed turn.

The handshake advertises no `sessionCapabilities`, so Sortie never closes or deletes a session here.

### Three traps of `session/load`

Check a failing load against these before you blame the session.

1. **The answer can overtake the replay.** This is an upstream ordering defect: the response to `session/load` can reach the wire before the replay notifications finish, although the protocol expects it after the full replay. Sortie starts watching for replayed chunks before it sends the load, and waits a bounded time after the response. That wait is load-bearing. Do not trim it.
2. **A load in the creation minute destroys the session.** A `session/load` in the same UTC minute as the `session/new` that created the session fails and permanently destroys its resumability, including every later load. This is an open upstream defect, confirmed live: a load in the following minute from a separate process replayed the full history, and a load in the same minute failed every time. The adapter [spaces the load](agent-client-protocol-adapter-notes.md#session-load-spacing) when the same process created the session. A load from any other process, or by hand, is still exposed.
3. **The authentication type must be in the settings.** `session/load` needs an authentication type recorded in the runtime's own settings. With only the API key in the environment, the load fails. Check this first when a load fails on a session that the same process just created and drove correctly.

## Native headless observations

Turn disposition and retry classification are gaps on both native surfaces. The cases were induced, and the surfaces reported no outcome. Cancellation cannot be told apart, because both surfaces are one-shot launches that write their terminal output only at exit.

## Workspace trust and process boundary

Tool servers declared in `session/new` are merged over the servers in the runtime's own settings, matched by name, and the request wins. Stdio, SSE, and HTTP transports all work.

### Trust decides whether tool servers arrive

Delivery needs a trusted workspace. An untrusted one fails closed without a signal: `session/new` succeeds, the declared servers are dropped, and nothing reports it. The runtime treats protocol mode as interactive, so the guard that rejects an untrusted workspace on the command line never fires here.

`--skip-trust` grants trust for the session and is more than a quieter prompt. It sets the runtime's workspace-trust environment variable, which the trust check reads before any other source.

A server that arrives is not yet callable. Because protocol mode counts as interactive, a tool call that matches no policy rule raises a permission request. Under the default `permissions: deny-all` Sortie refuses it. The call never reaches the server, and the turn still ends normally. A tool reaches its server when the workspace is trusted and one of these holds:

- a policy rule names the tool as `mcp_<server>_<tool>`;
- the approval mode allows unmatched calls;
- [`permissions: approve-all`](configuration/agent-client-protocol-settings.md#permissions) approves the request.

### Processes outside the group

The containment boundary held under measurement: every launch ran inside the run-scoped root, no project settings applied, and every process-group member observed was the launched command or its descendant.

That last clause covers only the launch's own process group. The runtime's shell tool starts each command in a new process group, and a signal to the launch group does not reach it. On POSIX, [a stop](agents/process-lifecycle.md#a-stop-never-reaches-another-process) of Sortie signals the launch group only.

The qualification run looks further. It finds such a child while the parent runs, by tracing it through the parent, and kills it by its process ID if it survives the shutdown. A child that starts and loses its parent between two readings is never traced. So a clean cleanup row means that nothing the run could attribute to itself was left, [not that the runtime left nothing behind](contributing/runtime-qualification.md#grades).

Teardown leaves room for a graceful exit. Gemini's history flush finishes inside the [grace period](agents/process-lifecycle.md#stopping-an-agent): a session ended this way loaded, replayed, and answered from its history.

## Excluded capability cases

- retry_classification human_input: induced, and the surface reported no outcome (terminal_vocabulary_closed), so the case keeps its obligation
- retry_classification human_input: not applicable on protocol: the request offered a refusing option and was answered inside the protocol, so the turn went on and no human-input outcome arose
- retry_classification non_retryable_refusal: declared outcome_never_produced
- retry_classification unknown_outcome: no deterministic inducer on any runtime, so the case carries no obligation
- turn_disposition cancellation: induced, and the surface reported no outcome (terminal_written_at_exit_only), so the case keeps its obligation
- turn_disposition limit_reached: not induced (prompt_channel_too_small), so the case stays unmeasured on this surface
- turn_disposition runtime_failure: induced, and the surface reported no outcome (output_channel_silent_on_failure), so the case keeps its obligation
- turn_disposition runtime_refusal: declared outcome_never_produced

## Unobserved surfaces

Windows live qualification is unobserved.
