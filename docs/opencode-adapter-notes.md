# OpenCode adapter notes

Working notes for anyone changing how Sortie drives OpenCode: through the `agent-client-protocol` kind running `opencode acp`, with the runtime's readers in `internal/agent/clientprotocol/usagesource`.

Last updated: December 2026

Eligibility: qualified

Product conformance: qualified

Every load-bearing row was measured, and no measured row puts the protocol surface below the native reference, so the protocol route can stand in for the native one. The effective adapter meets every load-bearing obligation, counting what Sortie's own code supplies outside the protocol.

This file is checked against the tracked measurement under `tools/qualify/probe/testdata/opencode/`. Changing a grade row below fails the staleness gate until a fresh run replaces that measurement.

## Where to get the volatile facts

Nothing here pins a flag list, an event vocabulary, a permission key set, or an exit code. Read the flags off the runtime's own `--help` on the version you target. Take permissions, provider configuration, and the server surface from the docs at `opencode.ai`. Go to the upstream repository when the docs and the binary disagree, which for this CLI happens often. The readers in `internal/agent/clientprotocol/usagesource` define what Sortie actually sends and reads.

## Permissions

OpenCode's permission control is config-driven. Each key resolves to allow, ask, or deny through an ordered rule list; the last matching rule wins. The runtime's own default allows every tool except reads of `.env` files, which ask. A project's saved approvals apply after every configured rule and override any of them except a deny. The document in `OPENCODE_CONFIG_CONTENT` applies after the operator's own configuration files. Rules the operator writes for one agent apply after it, for the agent `default_agent` selects and for the default agent alike, and still decide their keys.

OpenCode deep-merges that document into the rules from every other configuration source; it does not replace them.

The runtime accepts more permission keys than its docs list.

The runtime refuses every permissioned tool call unless the route approves it, as `agent-client-protocol.permissions: approve-all` does. With a `*` deny rule in the document's `permission` member the shell tool was not offered to the model, and no permission request arrived.

The hosted free-tier model refuses any request whose tool set lacks its shell tool or its read tool, and that refusal arrives as a run-level error.

## Usage accounting

The records source is the session export, which holds one message per finished request, keyed by the message identity and named by provider and model. The usage component normalizes the counts, adding cache to input and reasoning to output. An export message carries every count, and a message with a count that is absent, null, or not an integer is unknown, never zero. An unknown export message stops the known records before it, so that turn and every later turn of the session are lower bounds.

The reader sums per-message figures and ignores the export's session aggregate, for two reasons. The aggregate covers the whole session, including earlier runs, while Sortie reports per run. And its total also includes cache and reasoning tokens, so it is not input plus output.

A finished message's `cost` is read in US dollars as a per-request amount beside its tokens, under the message's `providerID/id` model, and the records source declares it. The export's `info.cost` aggregate is not read. A free model reports `cost` 0 beside non-zero tokens, and a 0 beside tokens is no amount, so the model's amount is a lower bound. A child session's cost is never added to its parent's: the child's tokens count and mark the model's amount a lower bound.

A message counts only once its `finish` field is set. The runtime saves an assistant message with zero tokens before calling the model, so a turn killed mid-step exports a placeholder, not a measurement. A finished message without tokens after the boundary is an aborted request whose spend is recorded nowhere, so it is unknown like any missing count, while one inside the history stays history.

A resumed session reads the export once when it starts. Every message it holds becomes history by identity and never counts as this run's spend, whatever its creation time. A new session starts with no history, and so does a resumed session whose export did not confirm it, because that session starts new.

A turn that hands work to a subagent runs the work in a child session, and the parent's export holds none of the child's messages. Each named child session has its own export read at the end of the turn, and each child message counts once in the turn that ran it. The turn is complete only when every subagent call completed, named its session, and had its export read. Otherwise the turn is a lower bound, and the children that did read still count. A turn short of a child's records leaves no later turn covering the session, because the session's own records hold no child request.

A turn covers the session only when its figure is the complete total of the session's records, and no turn after one that left a child session's records uncounted does.

Sortie turns the runtime's title agent off, under the conditions `docs/agent-client-protocol-adapter-notes.md` states. Its request is billed but recorded in no message, so the sum would miss it.

A failed or empty export never lowers a figure the run has already reported.

The export's invocation and parsing live in `internal/agent/clientprotocol/usagesource`, which refuses another session's document and one above 64 MiB. The export is sanitized so tool output never reaches a log, and it also runs over SSH, so remote launches are measured too. A failed export logs one debug record without the output.

## Usage limits

Two places carry a subscription window: the usage-limits command, and the refusal the free hosted model reports.

The pull runs `opencode api --standalone experimental.usage.limits` once a turn that reached the runtime has ended, with the configured command cut after the `opencode` word like the export, locally or over the session's SSH launch, while the session's `opencode acp` process runs. It runs on empty stdin. The `--standalone` flag keeps the call off the host's shared background service: without it the call starts that service, which detaches into its own session on a fixed local port and outlives the call and the process-group stop, so every worker would leave one behind. A cancelled turn and a credential-verification session do not pull. The command exists only on releases that ship the usage-limits subsystem. On an older build it fails or hangs until the bound, and a command that fails to start, exits non-zero, outlives the bound, or prints no object ends the session's pulls. A failed SSH connection costs that turn's limits only, and the next turn pulls again. Do not gate the pull on a version check.

The answer is a JSON object, with the payload under `data` next to a `location` member. Trimmed:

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

`percent` is the share used, from 0 to 100. `limited` marks an exhausted window. `resetsAt` is epoch milliseconds, so convert before comparing it with Unix seconds. A member of `go` can be null, and it yields no reading. The `budgets` list holds spend budgets in dollars and is not read.

The command answers only for a runtime signed in to the OpenCode console. Without that sign-in the payload is `{"data":null}`, which carries no `go` and ends the session's pulls. The runtime makes the console calls itself with the console credential it holds; Sortie neither reads nor sends that credential.

With `--standalone` the command answers in its own process, so it neither starts the background service nor reads the state of one an operator already runs. A plain `opencode serve` route returns 401 without the service credential that `api` supplies, so do not call the HTTP route directly.

The free hosted model reports its limit as an error named `provider.free-limit` with status 429 and `retryAfterMs`. `retryAfterMs` is milliseconds, relative to the moment of the failure. It derives from the response's `retry-after-ms` or `retry-after` header, which is why a header of 3600 seconds arrives as 3600000. The reader turns it into one exhausted window that resets that long after the failure time the runtime recorded, not after the moment Sortie observed it. The `usage_limit` the turn ends with carries the same instant. Other quota errors, such as `provider.budget-limit`, and a `provider.quota` that carries no delay, have no usable window of their own, and they end `usage_limit` all the same.

The `agent-client-protocol` kind ends the turn as `usage_limit` for every one of `provider.free-limit`, `provider.quota`, `provider.budget-limit`, `provider.model-budget-limit`, and `provider.go-limit`, and holds the configured model, because one OpenCode configuration reaches models of several providers and a refusal comes from the provider serving the run's model. `provider.rate-limit` is a throttle and is not a refusal. `provider.go-active` asks for another model, so waiting does not fix it, and it ends `response_error`. The names live in one shared vocabulary. The reset is the instant the session export records for the same error name, else the delay the prompt error carries, counted from the time the error arrived, else the latest `resetsAt` among the exhausted console windows, because the rolling, weekly, and monthly windows meter one subscription and a request passes only when all of them have room. An exhausted window with no future `resetsAt` leaves the refusal with no reset. The `provider.quota` name takes no console window, because any provider can send it, so without a delay it retries on the exponential backoff.

Over the protocol the prompt error's code is `-32003` for `provider.quota` and `-32603` for the other names seen, and Sortie reads neither. `data` carries the name in `errorName` and, when the provider sent a delay, the delay in `retryAfterMs`. The kind also reads the last error the session export records after the turn's own user message, in the same export read that settles spend, and takes its instant when it names the same error and carries a delay, because that instant counts the delay from the failure itself. A refusal recorded before the turn's user message belongs to an earlier turn and is ignored. When the export read fails, the delay on the error still supplies the reset.

A refused run with no token figure does not count toward `agent.max_sessions` when it has a future reset that Sortie accepts, it counted no output token, and no turn made a model request that no figure covers. The refusal states that the runtime is known to show every model request it makes in a turn, and text, thoughts, tool calls, and the compaction marker each mark the turn. In a session whose figures are a lower bound, such as one where the operator keeps title generation on, the title request leaves no sign, so the run counts.

## Verifying a change

The OpenCode fixture of the `clientprotocol` gated suite runs the protocol route against the real runtime, gated on `SORTIE_CLIENTPROTOCOL_TEST` and skipping cleanly without it. Traps:

- A first launch on a clean machine runs database migrations before the first event, and the free hosted model can be slow to answer. Give the suite a generous read timeout.
- The scripted-model case isolates `HOME` and the XDG directories, so a version-manager shim that reads `HOME` fails to start. Name the binary by an absolute path.
- OpenCode 2.x offers MCP tools only inside code mode, and it offers a server's tools only from the request after the tool listing. A scripted endpoint has to script an `execute` call and wait for the listing before it answers.

## Entry points

One route drives this runtime. The `agent-client-protocol` kind runs `opencode acp` and keeps one process open for the session, and its readers for the usage export, the usage limits, and the refusal names live in `internal/agent/clientprotocol/usagesource`. The sample workflow is `examples/WORKFLOW.agent-client-protocol.opencode.md`.

The `acp` subcommand is the only protocol entry point, and it takes no model switch; the protocol observations below say where the model comes from. The route carries session continuation and Sortie's own tool server over HTTP, and its spend comes from the runtime's session export.

The qualification's native reference is `opencode run --standalone --format json`, with `--session` to resume. `--auto` approves permission requests, and the asking posture leaves it out. On both surfaces the asking posture also adds an ask-every-tool `permission` rule to the configuration document, because without it the runtime asks about none of the probe's tool calls.

A stored provider login authenticates a run. Every grade on this page was measured under a stored provider credential.

## Load-bearing capability observations

Session continuation is usable on both surfaces. Permission handling and the runtime failure case are observed on the protocol surface, and the runtime failure case is observed on the native stream. Token accounting is a gap on both surfaces, so it does not separate the routes.

No prompt response in the capture carried a token figure, although Sortie reads one from the wire when it is present. Sortie took the figure from the runtime's session export. The ceiling stop worked: a live run through Sortie's orchestrator stopped at the figure ("stopped at 18857 token(s) ... token budget hold"). The grade stays a gap because it describes the wire, the way the Gemini notes record theirs.

The native stream carries no token figure on its terminal either: `opencode run --format json` has no terminal envelope, and a `step_finish` event closes each step. The success turn is recognized, and so is the runtime failure case: the run emits an `error` event, which the recognizer reads as the error terminal. The limit case passes too: the recognized terminal matched the induced case. Turn disposition on this surface is still a gap because cancellation is surface-silent: the runtime writes its terminal only at exit.

Retry classification on the native stream is a gap because the run stream has no human-input terminal. `opencode run` cannot ask a person: it rejects a permission request itself, with feedback telling the model to continue without the action, and prints a notice on standard error. The tool part fails, the turn goes on, and the run exits 0. The case was induced and the surface reported no outcome, so it counts against the surface. On the protocol surface the human-input case is not applicable: the request offered a refusing option and Sortie refused it inside the protocol, so the turn went on and no human-input outcome arose.

Cancellation passed on the protocol surface, where the turn ended in cancellation after its own context was cancelled. On the native stream the run has no cancellation event. An interrupt or termination signal makes it write one `error` event that reports the lost connection to its own server, with type `unknown`, and exit with status 130. Only the exit status marks the cancellation, so the case stays surface-silent: it was induced and the surface reported no outcome. The retryable failure case passed on both surfaces: after one SIGKILL to its group, the launch reported transport loss.

Two cases are declared, not measured, on both surfaces: a turn ending in `runtime_refusal` and a retry classified as `non_retryable_refusal`. A request built to trigger one completed normally, so the case is recorded as `outcome_never_produced`. The runtime failure case is not declared. It is induced through a provider the configuration document declares, pointed at a local stand-in upstream that answers HTTP 400. The protocol turn ends with a protocol-level error response, and the native run emits an `error` event that the recognizer reads as the error terminal; both pass. A refused model id cannot induce the case, because an unresolvable model id is replaced by the default model and the turn completes. The `unknown_outcome` case has no deterministic inducer on either surface, so it carries no obligation. The `limit_reached` case is measured and passes on both surfaces. A local stand-in upstream cuts every reply off at the output-token limit, and the runtime reports `output-limit`, in the prompt error on the protocol and in the `error` event on the native stream; the next section gives the shapes.

Permission handling is usable on the protocol surface. Under the asking posture the runtime raises a permission request for the declared tool server's tool, which the model calls from inside the runtime's `execute` code tool. Sortie refuses it with the reject option, and the tool does not run: the `execute` result reports `Permission.DeclinedError` and the policy marker stays absent. The refusal reaches the model as that tool's result, so the model carries on and the turn succeeds. The policy precondition passes for the same reason: the refusal was answered and the marker stayed absent. A refused call the model makes directly, not through `execute`, ends the turn instead: the runtime answers the prompt with the `cancelled` stop reason and Sortie records `turn_failed`.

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

A case that was induced and that the surface reported no outcome for keeps its obligation. It counts against that surface; it is not forgiven.

Gaps on the protocol route outside the capture:

- The documentation site has no page for the protocol route of this runtime. The sample workflow points at the generic reference page.

## Protocol-specific observations

The handshake reports the agent's own name, `OpenCode`, and its version, which the gated suite's identity rule reads. It advertises `loadSession` true, `mcpCapabilities.http` true with `sse` false, and `sessionCapabilities` carrying `close`, `delete`, `fork`, `list`, and `resume`. `authMethods` names one login method, which points at `opencode auth login`.

Tool servers declared in `session/new` reach OpenCode over HTTP.

`opencode acp` takes no model switch, and it does not read a `#<level>` suffix on the document's `model`. The model comes from `agent-client-protocol.model`, which sets the session's `model` option, or from OpenCode's configuration, and the qualification passes the latter through `OPENCODE_CONFIG_CONTENT` as a document with a `model` key holding the model id. An id OpenCode cannot resolve in that member does not fail: the runtime silently selects its default model instead, on this surface and on `run`. That is why a refused model id cannot induce a runtime failure. It also means a mistyped model id in the document runs the turn on a model nobody chose, with nothing in the output marking it.

The title agent makes a billed request that no exported message records. With the model pinned in the environment of the Sortie process, the money run served exactly one model and no request attributed to a title agent. The credential-verification session was deleted through the protocol before it could be re-read, so that check covers the run's session only.

The nightly credential-verification case, on a host with no stored login, verifies a working key from the environment and ends a refused one `credential_unverified`. No run measures an absent credential on such a host.

On the release the qualification ran on, the usage-limits pull fails: the `experimental.usage.limits` call does not exist on that release, and the session logs the pull as unsupported. The turn is unaffected. The usage limits section above describes the command on releases that have it.

Session continuation is proven only by the recall answer: a successful load alone does not show that the history came back. On the native stream, resuming through `--session` returned the phrase the seed asked the runtime to remember. On the protocol surface the recall turn runs under the seed's own session identifier and returns the phrase too. A recall prompt that asks for "the phrase from earlier" lets a small model answer with its own earlier reply, `STORED`, which reads as lost history; the profile asks which phrase it was told to remember.

The session reports the agent `default_agent` names as its mode. No launch on this route measured that agent's own guards, the `compaction` and `share` members, a `permission` rule that allows, an operator's `agent-client-protocol.mcp_config` servers, the reasoning the runtime streams as `agent_thought_chunk` whatever any setting says, or its cancellation of a question to a person.

## Token limits

When a provider cuts a reply at its output-token limit (finish reason `length`), the runtime's core does not end the turn. It inserts a hidden continue message and runs the step again. If a later reply finishes normally, the turn ends normally. After the third consecutive truncated reply the runtime fails the turn with an `output-limit` error, "Response still truncated after two output token limit continuations". A step limit configured for the agent ends the turn normally. There is no request-count stop. Both surfaces share this behavior.

On the protocol, `opencode acp` therefore never ends a prompt with `max_tokens` or `max_turn_requests`. A truncated reply that the continuation completes ends with `end_turn`, and three truncated replies end with a JSON-RPC internal error that names `output-limit`. Sortie reads that name as a turn token limit and ends the turn `turn_token_limit`, which the scheduler does not retry, instead of an ordinary retryable failure. The qualification induces the case with three truncated replies from a local stand-in upstream, one for the reply and one for each continuation, so it spends no provider quota.

On the native stream, the run writes a `step_finish` with reason `length` for each truncated reply, then an `error` line whose `error.type` is `output-limit`. That line can precede the last step's lines. The recognizer reads it as the limit terminal: a limit locator keyed on the nested `error.type` value is consulted before the error locator, so the line is not read as a runtime failure. The qualification induces the case offline, through the same declared provider pointed at the local stand-in, which answers with truncated replies.

An overflowing prompt or conversation stays unrecognized on the protocol. Overflow after compaction ends as `provider.invalid-request`, which an ordinary bad request also uses, and a failed compaction as `compaction.failed`, which a malformed summary also produces. A compaction marker precedes some bad requests, so it separates nothing, and the session export adds only the provider's own body, which Sortie does not read. Both end `response_error` and are retried.

The runtime announces each compaction in `_meta["opencode/compaction"]` of a session update. Sortie reads that member, whatever its status, and marks the turn as reaching the model, because no figure covers the summary request.

## Native headless observations

`opencode run --standalone --format json` prints JSON Lines on stdout, one event per line: `step_start`, `tool_use`, `step_finish`, and `text`. Current releases also close the final text step with a `step_finish` whose `reason` is `stop`; earlier 2.x releases usually drop that one. There is no run-started envelope and no final result envelope. The stream ends with the final `text` event, that step's `step_finish`, or nothing, so the profile's recognizer keys on the first `text` event for a completed turn, on an `error` line whose nested `error.type` is `output-limit` for a limit stop, and on any other `error` event for a failed one. A turn that ends with neither has no terminal.

`--standalone` is required. Without it, `opencode run` attaches to the host's shared background service, which keeps the environment of the client that started it first. It then ignores the per-launch model variable and serves its own default model on every launch.

A cancelled turn leaves an `error` event and exit status 130, never a cancellation terminal. A failed run, such as a provider answering HTTP 400, ends in an `error` event too. The stream has no terminal for a request addressed to a person.

The profile treats the plain-JSON surface as absent. The output-format flag accepts a default text format and JSON Lines, and no structured single-document format. A declared absence is checked by running the ordinary headless invocation and finding no structured terminal; a launch that fails to start would prove nothing.

## Workspace trust and process boundary

The containment boundary held under measurement: every launch ran inside the run-scoped root, no project settings applied, and every process-group member observed was the launched command or its descendant. The profile treats `opencode.json`, `.opencode`, and `AGENTS.md` in a workspace as project settings.

## Excluded capability cases

- retry_classification human_input: induced, and the surface reported no outcome (terminal_vocabulary_closed), so the case keeps its obligation
- retry_classification human_input: not applicable on protocol: the request offered a refusing option and was answered inside the protocol, so the turn went on and no human-input outcome arose
- retry_classification non_retryable_refusal: declared outcome_never_produced
- retry_classification unknown_outcome: no deterministic inducer on any runtime, so the case carries no obligation
- turn_disposition cancellation: induced, and the surface reported no outcome (terminal_written_at_exit_only), so the case keeps its obligation
- turn_disposition runtime_refusal: declared outcome_never_produced

## Unobserved surfaces

Windows live qualification is unobserved.
