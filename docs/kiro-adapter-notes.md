# Kiro adapter notes

Working notes for whoever changes how Sortie drives Kiro CLI: through the `agent-client-protocol` kind running `kiro-cli acp`. What is common to every protocol runtime is in the [protocol notes](agent-client-protocol-adapter-notes.md).

Two facts explain most of this page. The runtime reports spend in credits and never in tokens, and with an API key it silently drops Sortie's tools.

Eligibility: qualified

Product conformance: not_qualified

The two verdicts diverge. No load-bearing row puts the protocol surface below the richest native reference, so the protocol route can stand in for the native one. Product conformance fails on token accounting, because no route supplies a token figure.

This file is checked against the tracked measurement under `tools/qualify/probe/testdata/kiro-cli/`. Changing a grade row fails the staleness gate until a fresh run replaces that measurement.

## Where to get the volatile facts

Read the flags off `kiro-cli chat --help` and `kiro-cli acp --help`. Read the account's model set from the CLI's model-listing command in JSON format; the backend serves that list per subscription. The docs at `kiro.dev` cover the headless path and exit codes, but they are the vendor's claim and the binary is the fact, and the two disagree.

This CLI is a distribution of Amazon Q Developer CLI, so `aws/amazon-q-developer-cli` is the source of record for its behavior. Search there for a CLI bug. The public Kiro tracker is for product feature requests.

The runtime keeps its own log at `kiro-log/kiro-chat.log` under its runtime directory. Some failures on this page are explained only there. At its debug log level it writes the `Authorization` value of an HTTP tool server to that log, which is the bearer of Sortie's tool server. The bearer is useless once its session ends.

## Entry points

`kiro-cli acp` is the protocol entry point. The subcommand is missing from `kiro-cli --help` and listed only under `--help-all`.

**Trust and posture.** One switch, `-a` (`--trust-all-tools`), sets both, so you cannot take back one without the other. Without it, every tool asks, Sortie's and the runtime's own. `--trust-tools=<names>` narrows it to a list. A tool of a declared server is named there as `@<server>/<tool>`, the form that the runtime prints in the title of a tool call.

**Model.** `--model <id>` on `acp` takes effect, and the answer that creates the session reports the model. Put the switch into `agent-client-protocol.args` or `agent.command`.

- The default engine lists its models only in the unstable `models` member (`testdata/usage_limit/kiro_v2_monthly.jsonl`). `agent-client-protocol.model` therefore draws the no-option warning there and selects nothing.
- The `--agent-engine v3` capture lists a `model` option (`testdata/credits/kiro_v3_session_load.jsonl`), which `agent-client-protocol.model` sets.
- The [reduced credential check](agents/credential-verification.md#reductions-for-protocol-runtimes) needs `--model` in the launch on both engines.
- The same flag on `chat` with JSON-Lines output can fail silently. It prints a prose warning on stderr, never in the JSON stream, and runs on the default model.

**Level.** The captures list no reasoning option. `agent-client-protocol.effort` draws `no_option`, and the runtime's own switch stays the route.

**Agent definition.** Naming one, global or in the workspace, makes the session report that agent as its mode and use its model, unless a model flag names another. Without the flag, or with an undefined agent, the session reports the default agent and model. An undefined name also gets a vendor notification that names the requested and the fallback agent. The agent and model flags apply to the one session that a launch starts.

**No login.** With no stored login and no API key, `acp` exits before the handshake completes and names the login command on stderr. No nightly case covers this. A regression still ends at the bounded wait for the handshake.

### An API key removes Sortie's tools

The credential decides whether Sortie's tools arrive. With `KIRO_API_KEY` the runtime starts sessions, runs turns, and continues sessions correctly, but silently carries none of the declared tool servers. This happens before any question of posture.

The backend refuses to serve a governance profile for the key, and the runtime disables MCP for the session. The declared server never starts, the model is never offered the tool, and the turn completes normally while it says that it has no such tool. Nothing in Sortie's output marks this as a failure. The signs are:

- in the runtime's log, `Failed to get governance config from API - MCP disabled, web tools disabled`;
- on the wire, only a vendor notification `governance_disabled`.

When tools go missing, read the runtime log first. No flag turns the profile check off. Whether it fails for every API key or only on some plans is unknown, because only one key was tried.

The nightly scripted row passes `KIRO_API_KEY` and still reaches the tools. Its model document points the runtime's services at the scripted endpoint, which answers every request other than a model request or a model list with an empty object. So a green scripted run says nothing about tools under a real key.

## Credits

Sortie records the [credits](agents/usage-accounting.md#amounts-in-other-units) that each turn reports, per run, never converted. Each engine reports them in one frame type:

| Engine | Frame | Entries | Amount member |
| --- | --- | --- | --- |
| Default | Notification `_kiro.dev/metadata` | `params.meteringUsage[]` | `value` |
| `--agent-engine v3` | `session/update` with `sessionUpdate` `session_info_update` and `_meta.kiro.kind` `turn_completion` | `update._meta.kiro.promptTurnSummaries[]` | `usage` |

- An entry is read when its `unit` is `credit`. Each is one turn's own amount, and the entries of one turn add up.
- An amount that is absent, null, not a JSON number, or negative reads as unknown, never zero, and the credits then count as a lower bound.
- The other `_kiro.dev/metadata` frames, which carry context use, hold no `meteringUsage` and carry no amount.

**Order.** In every completed turn captured, on either engine, the credit frame comes before the `session/prompt` result, so the credits settle with their own turn. A cancelled or failed turn reports none: the v3 engine sends an empty `promptTurnSummaries`, and the default engine a frame without `meteringUsage`. Such a turn that reached the model makes the credits counted so far a lower bound.

**Replay.** A session load on the v3 engine replays every earlier `turn_completion`, marked `_meta.kiro.replay` true, before it answers the load. Sortie reads no frame before that answer, so none counts. Whether the default engine repeats its frames on a load was not observed. A load adds no credits as long as they come before the first prompt.

**Outside a turn.** A credit frame outside a prompt turn counts nothing, for example for a compaction between turns. Whether the runtime reports any is unobserved.

### No token or money limit bounds a run

A Kiro run carries no token or money figure and counts among the unmeasured runs. `agent.max_tokens` and the cost limits count nothing for it. What bounds it are cancellation and the limits on sessions, turns, time, and [runs without a result](orchestration/handoff.md#consecutive-absences-and-their-ceiling). A live run with a one-token `agent.max_tokens` ceiling spent tokens and finished without stopping.

The prompt result has no `usage` member. The session file of the default engine has token counts of zero; do not read them, because they are no measurement.

## Usage limits

The runtime answers a credit-usage question on the session's own connection, so no credential leaves the runtime. Sortie asks it [at the end of a turn](agents/usage-windows.md#windows-that-sortie-asks-for). The engines name the method differently, and Sortie tries them in order:

1. `_kiro.dev/commands/execute` with `{"sessionId": "<id>", "command": {"command": "usage", "args": {}}}`. This is the method of the default engine, which the runtime's own terminal client calls for its usage panel.
2. `_kiro/account/getUsage` with `{}`, when the first answers method not found. The v3 engine serves this one, and the vendor documents that it drops the first. The engine does not list it under `agentCapabilities._meta.kiro.extensionMethods`, although the vendor says it does, so the handshake cannot be used to choose.

Neither request makes the runtime emit agent text, and neither costs credits. Do not ask from a separate probe process: it leaves a session pair in the runtime's store, which the session's own connection does not.

The result is the usage object under `data`, or the result itself when `data` is absent. `success` false is an error. Trimmed:

```json
{"success": true, "message": "...", "data": {"planName": "<plan>", "billingCycleReset": "<YYYY-MM-DD>", "usageBreakdowns": [{"resourceType": "CREDIT", "displayName": "Credits", "used": 7.05, "limit": 1000.0, "percentage": 0.7, "hasLimit": true}], "bonusCredits": [], "addOnCredits": []}}
```

- Each `usageBreakdowns` entry with `hasLimit` true becomes one window: `resourceType` names it, `displayName` is its scope, and `used` and `limit` are the amount in credits.
- **`percentage` is not read.** It is an integer on some engines and builds and a float on others, and it rounds to 0 below one percent. Sortie computes the share from `used` and `limit`.
- **`billingCycleReset`** is a calendar date without a time or zone. Sortie reads it as 00:00 UTC, so the shown reset can differ from the real one by hours.
- The plan name, add-on credits, bonus credits, and overage fields are not read.
- **The figure trails the spend.** A 0.035-credit turn did not move `used` at once or a minute later, only some minutes after. So the window lacks that turn and the turns just before it.

The declaration is registered under `Kiro CLI Agent`, the handshake name of the default engine. The v3 engine sends no name, so there the launch command that names `kiro-cli` selects it.

### Usage-limit refusals

The engines report a refusal differently, and the same declaration reads both. The hold covers the whole kind, because credits and request counts belong to the account. Where the reset comes from is in [Resets of each protocol runtime](orchestration/usage-limit-hold.md#resets-of-each-protocol-runtime), and what is not recognized in [Refusals that stay unrecognized](orchestration/usage-limit-hold.md#refusals-that-stay-unrecognized).

**`--agent-engine v3`** sends every classified error as `-32000`, with the class in `data.errorType` and the retry class in `data.retryErrorType`:

- `errorType` `UsageLimitReachedError` or `OverageLimitReachedError` ends the turn `usage_limit`, whatever the code.
- `retryErrorType` `THROTTLING` (a throttle of client, service, or model) ends `response_error`.
- Both verdicts outrank the `-32000` rule, so neither reads as a refused credential.

**The default engine** sends a `_kiro.dev/error/rate_limit` notification for a usage limit, and also for throttles and capacity shortages. Then comes a `-32603` prompt error whose `data` is a string. It retries a throttled or capacity-short request first and announces each retry with a `retry_warning` update.

- A notification without an earlier `retry_warning` in the turn is a usage limit. The turn ends `usage_limit` when the prompt error that follows is not `-32000`.
- A notification after a `retry_warning` ends `response_error`, and the announcement holds for the rest of the turn.

Recognition rests on the absence of the announcement, because no structured member separates the cases. The default engine also retries a monthly limit that the service answers with HTTP 429 like a throttle. Sources disagree on which status the service uses.

The declaration does not set `ShowsRequests`, because nothing reports what a failed turn spent. What follows for `agent.max_sessions` is in [When a refused run does not count](orchestration/usage-limit-hold.md#when-a-refused-run-does-not-count).

## Token limits

These endings, all on the `--agent-engine v3` engine, end the turn `turn_token_limit`, by the [common rules](agent-client-protocol-adapter-notes.md#turn-token-limits):

| Ending | Recognized by |
| --- | --- |
| Overflow with auto-compaction off (`chat.disableAutoCompaction`) | A prompt error whose `data.errorType` is `ContextWindowExceededError` |
| An answer cut at the output limit | The `max_tokens` stop reason |

The others stay unrecognized, because nothing that the runtime sets separates them:

| Engine | Ending | Why | Outcome |
| --- | --- | --- | --- |
| `--agent-engine v3`, default settings | Overflow | It ends `max_turn_requests` after 300 requests, as a long tool-using turn does | `turn_request_limit`, retried |
| Default | Overflow | The one sign is text in a `-32603` error | `response_error`, retried |
| Default | An answer cut | The turn ends `end_turn`, and the session file records a normal end | Completed |

A request of 2 MB goes through the protocol on both engines, so the prompt channel does not stop a request from reaching the model's limit.

## Load-bearing capability observations

Every grade was measured under a stored device login. Nothing was measured under an API key.

**Token accounting** has no source on either surface. The runtime reports credits and the context use as a percentage. Parity holds on this row because both routes share the shortfall, and conformance fails because the capability works on neither.

**Refusals** are declared as never produced, on both surfaces. A request built to trigger one completes normally.

**The human-input case** is a gap on the native stream. A recognized terminal ended the turn, although the probe's marker file shows that the block was reached.

**`limit_reached`** was not induced on either surface. The recognition under [Token limits](#token-limits) is newer than that grade, which stands until the next live capture.

**Permission handling** was measured without `-a`. The runtime raises the request, Sortie refuses it, and nothing is left pending. So under a posture that asks, a declared tool is delivered and never called.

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

The handshake advertises `loadSession` true, `mcpCapabilities.http` true with `sse` false, and an empty `sessionCapabilities`. So Sortie never closes or deletes a session here, and the conversation of a credential check stays in the runtime's store outside the workspace. `authMethods` is empty, which proves nothing either way.

On the default engine `agentInfo` has a name and a version. The v3 engine sends no `agentInfo` at all.

With an API key, `kiro-cli` takes far longer than the 5-second default of `agent.read_timeout_ms` to answer `initialize`. With a stored login it answers in well under a second. A refused key fails its first prompt with a `-32603` error whose `data` names the invalid bearer token.

Continuation restores the session and its memory. The recall turn runs under the seed's session identifier and returns what the seed asked it to remember. A successful load alone does not prove that. A load shortly after the creation of a session waits briefly for the runtime's store to catch up.

## Native headless observations

`kiro-cli chat --output-format stream-json` emits JSON Lines on stdout. It opens with a run-started event and closes with a run-finished event that has a status, a stop reason, and the final text. A failure is a run-error event. The mode needs the second-generation agent engine and refuses to start on the first.

The run-started event reports the session identifier, and a later launch names it to resume. This is the only place where the native surface exposes it.

Turn disposition is a gap here. The stream stays silent on a failed launch. The launch writes its terminal only at exit, so a turn cancelled midway looks the same as one that has not finished.

The profile treats the plain-JSON surface as absent. The output-format flag accepts only text and JSON Lines and rejects anything else with a non-zero exit. A declared absence is checked by an ordinary headless run in which no structured terminal appears. A launch that fails to start would prove nothing.

## Workspace trust and process boundary

`kiro-cli acp` is a launcher, not the worker. It forks a second process that does the work and outlives a kill of the one process until its inherited stdin closes. That is why the [stop of the whole process group](agents/process-lifecycle.md#stopping-an-agent) matters here. The qualification run asserts that the group is gone, so a survivor is reported as a leak.

The containment boundary held under measurement: every launch ran inside the run-scoped root, no project settings applied, and every process-group member observed was the launched command or its descendant.

Tool servers declared in `session/new` are merged over the runtime's own configuration. A workspace configuration is at `.kiro/settings/mcp.json`, and agent definitions with their own tool lists are under `.kiro/agents`. A declared server whose entry does not match the shape that the runtime expects is dropped silently, with the reason only in the runtime log.

## Verifying a change

The gated suite of the protocol kind covers this route when its command points at `kiro-cli acp`. Its scripted contract runs with the settings of the nightly row "Kiro CLI - ACP (scripted)", with the spend declaration `Kiro CLI Agent`. Every scenario expects no token figure and asserts no credits, because the scripted endpoint emits no metering and the vendor's service computes credits. The gate is in the [protocol notes](agent-client-protocol-adapter-notes.md#verifying-a-change).

Over SSH, the install script must put `kiro-cli` on the PATH of the lab user. The nightly row installs the latest stable release (`https://prod.download.cli.kiro.dev/stable/latest/kirocli-x86_64-linux.tar.gz`). A local lab keeps the release it first fetched until its image is removed with `make ssh-lab-clean`.

## Excluded capability cases

- retry_classification human_input: not applicable on protocol: the request offered a refusing option and was answered inside the protocol, so the turn went on and no human-input outcome arose
- retry_classification non_retryable_refusal: declared outcome_never_produced
- retry_classification unknown_outcome: no deterministic inducer on any runtime, so the case carries no obligation
- turn_disposition cancellation: induced, and the surface reported no outcome (terminal_written_at_exit_only), so the case keeps its obligation
- turn_disposition limit_reached: not induced (prompt_channel_too_small), so the case stays unmeasured on this surface
- turn_disposition runtime_failure: induced, and the surface reported no outcome (output_channel_silent_on_failure), so the case keeps its obligation
- turn_disposition runtime_refusal: declared outcome_never_produced

## Unobserved surfaces

Windows live qualification is unobserved.
