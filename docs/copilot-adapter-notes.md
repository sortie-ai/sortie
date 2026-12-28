# Copilot CLI adapter notes

Working notes for anyone changing how Sortie drives GitHub Copilot CLI: through the `agent-client-protocol` kind running `copilot --acp`, with the runtime's readers in `internal/agent/clientprotocol/usagesource` and the conversion of the removed `copilot-cli` kind in `internal/agent/copilot`.

Eligibility: qualified

Product conformance: qualified

This file is checked against the tracked measurement under `tools/qualify/probe/testdata/copilot-cli/`. Changing a grade row below fails the staleness gate until a fresh run replaces that measurement.

## Where to get the volatile facts

Nothing here pins a flag list, an event vocabulary, or a payload shape. Read the flags off `copilot --help` on the version you target, and the output format, permission flags, hooks, and telemetry from GitHub's Copilot CLI reference. Check the upstream issue tracker when the docs and the binary disagree. The conversion in `internal/agent/copilot` and the readers in `internal/agent/clientprotocol/usagesource` define what Sortie actually sends and reads.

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

The conversion is covered by `retired_test.go` and `command_test.go` in `internal/agent/copilot` and by the retirement and validation tests in `cmd/sortie`. The route itself is covered by the Copilot fixtures of the `clientprotocol` gated suite: a scripted-model scenario, the usage-limit answer and the config-option answer under that suite's `testdata/`, run locally and over SSH. The suite skips cleanly without its gate, which the head of `internal/agent/clientprotocol/integration_test.go` documents. Traps:

- The working case needs a real credential: one of the token variables the CLI accepts, or an authenticated `gh`.
- The scripted-model case uses the CLI's own-provider settings, with the offline switch turning off GitHub authentication, telemetry, and update traffic.
- The scripted-model case isolates `HOME` and the XDG directories and puts the runtime home inside them, so a version-manager shim that reads `HOME` fails to start. Name the binary by an absolute path.

## Entry points

One route drives this runtime: the generic `agent-client-protocol` kind running `copilot --acp`, which keeps one process open for the session. The runtime's usage and quota readers live in `internal/agent/clientprotocol/usagesource`. A workflow that names the removed `copilot-cli` kind converts onto this route at load, through the conversion in `internal/agent/copilot`, which registers no adapter. This page records how the route meets the generic adapter and how it compares with the removed native kind. The sample workflow for the route is `examples/WORKFLOW.agent-client-protocol.copilot.md`.

`--acp` is the only protocol entry point. The route delivers session continuation, spend through the shared usage component, and Sortie's own tool server over HTTP.

`--allow-all-tools` sets the posture. It approves every tool permission request, so removing it brings back asking for every tool, Sortie's and the runtime's own. No other switch is needed for a declared tool server to arrive; the trust section below explains why.

`--model <id>` pins the model, and it goes in `agent-client-protocol.args`. Without it the account default applies. Set `agent-client-protocol.model` to the same id. Where the session lists a select option of the `model` category, Sortie sets that option to the id each time a session opens, and an id the option does not offer fails the session start. Where the session lists none, Sortie logs one warning and the run uses the `--model` id. An id the account does not offer fails `session/new`.

A stored login authenticates a run. Every grade on this page was measured under a stored login with no token variable passed to the runtime.

## Route parity

| Axis | `copilot-cli` kind | Protocol route (`agent-client-protocol` running `copilot --acp`) | Verdict |
| --- | --- | --- | --- |
| Spend and the token and money ceilings, local launch | The stream's usage checkpoint per served model, and the journal's usage records for a turn the checkpoints leave unsettled. A cancelled or killed turn can end with no figure, its amount unknown | The prompt result's usage, split by served model from the journal's usage records at every turn end. A cancelled turn is measured; a killed turn can end with no figure, its amount unknown. A live run stopped at `agent.max_tokens` | The protocol route delivers at least what the kind delivers: it also measures a cancelled turn |
| Spend and the token and money ceilings, launch over SSH | The journal is read on the worker host through the session's SSH launch, so the run is measured as a local run is | The records are read on the worker host. The scripted SSH runs report the figures the local runs report, through a kill, a cancellation after output and a continuation | Parity |
| The served model a run is priced at | Each checkpoint names the models that served the session | Each usage record names the model that served its request | Parity; a records read that fails is an accepted difference |
| Provenance and amounts in vendor units | Premium requests and AI credits, each in its own unit, with the settling source and strategy, through the usage component | The same units from the same records, through the same usage component | Parity |
| Provider usage windows | Pulled after a turn that reached the runtime: the quota endpoint with the first token variable set, else the runtime's headless server | The same pull, reading the token variables from the launch environment and starting the headless server from the configured command up to its `copilot` word | Parity |
| Usage-limit refusal | A `session.error` of type `quota` or `rate_limit` ends the turn `usage_limit` | The same event, through the same parser. The runtime sends it only to a client that subscribed, and the subscription goes only to an `agent.command` that names the `copilot` executable or the `@github/copilot` package | Parity at the cost of a configuration edit: `agent.command` names the runtime |
| Tool-server delivery | Sortie's server through the merged configuration file on a local launch, and inline on a launch over SSH | Sortie's server over HTTP on a local launch (graded usable), and through a reverse forward over SSH | Parity |
| Session continuation | Resumes the session by identifier once its journal is found (graded usable) | Loads the session by identifier from a fresh process, its memory included (graded usable) | Parity |
| Turn outcome, retry classification, permission handling | A gap on the native stream: no outcome for an endpoint failure, a cancellation, or a question for a person | Graded usable; eligibility qualified, product conformance qualified | The protocol route meets the richest native reference |
| Credential verification before the first session | Shared verification step. A refused or absent credential exits failing, with the runtime's message on standard error, before the first turn | Shared verification step. A stored login passes it. A refused, malformed or absent credential fails `session/new` with `-32000 "Authentication required"` before any prompt, and Sortie ends the run `credential_unverified`, which retries on the exponential backoff | Parity |
| Configured credentials on a remote launch | `COPILOT_GITHUB_TOKEN`, `GH_TOKEN` and `GITHUB_TOKEN` are carried automatically | Carries the names `worker.ssh_pass_env` lists | Parity at the cost of one configuration line |
| What `sortie validate` refuses offline | Wrong-typed `copilot-cli` keys. It warns, without refusing, when `allowed_tools` replaces the blanket grant | Its block keys' types and the `permissions` value. A switch the runtime rejects fails before the first turn with the runtime's exit status and error text | Parity: no refusal guards a failure the protocol route can reach |
| `model` | `--model` | `--model <id>` in `agent-client-protocol.args`, with `agent-client-protocol.model` set to the same id. An id the account does not offer fails the session start | Parity: a switch on the protocol entry point, measured to take effect |
| `effort` | `--reasoning-effort` on every turn | `--reasoning-effort <level>` in `agent-client-protocol.args` | Parity: a switch on the protocol entry point, measured to take effect |
| `max_autopilot_continues` | `--max-autopilot-continues`, `50` when unset | Nothing carries it. `agent.max_turns` bounds the continuation turns | Covered by Sortie's continuation turns, which `agent.max_turns` bounds |
| `agent` | `--agent` | `agent-client-protocol.config_options` with `agent: <name>`. `--agent <name>` in `agent.command` is accepted and selects no agent | Parity at the cost of a configuration edit: a hand probe and the nightly gated case measured the entry to select the agent and apply its instructions. The agent's tools and profile model were measured on neither route. A name the session does not offer runs the current agent with a warning, where the `copilot-cli` kind exits 1 with `No such agent` |
| `allowed_tools` | `--allow-tool` in place of the blanket grant. A call the rule does not match is denied and the turn goes on | `--allow-tool <rule>` in `agent-client-protocol.args`, without `--allow-all*`. A call the rule does not match asks, Sortie refuses, and the turn ends `end_turn`, graded a success. The continuation turn resumes the session with the refusal in the model's history, within `agent.max_turns` | Parity at the cost of a turn |
| `denied_tools` | `--deny-tool` | `--deny-tool <rule>` in `agent-client-protocol.args` | Parity: a switch on the protocol entry point, measured to take effect |
| `available_tools` | `--available-tools` | `--available-tools <list>` in `agent-client-protocol.args` | Parity: a switch on the protocol entry point, measured to take effect. Its effect on the verification request is an accepted difference |
| `excluded_tools` | `--excluded-tools` | `--excluded-tools <list>` in `agent-client-protocol.args` | Parity: a switch on the protocol entry point, measured to take effect |
| `mcp_config` | The operator's file, merged with Sortie's server, passed to `--additional-mcp-config` | HTTP and SSE servers in `agent-client-protocol.mcp_config`. Stdio servers in a file passed with `--additional-mcp-config @<file>` in `agent.command`, measured with a stdio server. A `timeout` member of such a server reaches the runtime through the file and bounds tool discovery. A server member the protocol kind does not read, such as `timeout`, fails the session start through the key | Parity at the cost of a configuration edit |
| `disable_builtin_mcps` | `--disable-builtin-mcps` | `--disable-builtin-mcps` in `agent-client-protocol.args` | Parity: a switch on the protocol entry point, measured to take effect |
| `no_custom_instructions` | `--no-custom-instructions` withholds the instruction files | `--no-custom-instructions` is accepted and withholds no instruction file. | Withdrawn: withholding the instruction files, until the runtime honors the switch over ACP |
| `experimental` | `--experimental` | `--experimental` in `agent-client-protocol.args`, or `experimental` in the runtime's own settings | Parity: the switch is accepted; its effect was measured on neither route |
| Autopilot | `--autopilot` on every launch. The runtime's task-completion report decides the turn, and a turn without one ends `turn_incomplete` | Nothing carries it. An issue still active after a successful turn gets a continuation turn in the same session, and a turn ends on its stop reason. A `config_options` entry can set the `mode` option to its autopilot value, which turns on allow-all | Covered by Sortie's continuation turns, so no turn ends `turn_incomplete` |
| Asking the user | `--no-ask-user` on every launch | No asking path appeared, with or without the switch | Parity |
| Blanket grant | `--allow-all` on every launch while `allowed_tools` is unset or blank, granting tool approval, path verification and URL access | `--allow-all` in `agent.command` turns the runtime's `allow_all` option on. `--allow-all-tools`, the posture of the sample workflow, approves every tool request and leaves that option off | Parity: a switch on the protocol entry point, measured to take effect |
| Accepted differences | None | The credential-verification conversation stays in the runtime's store, because the runtime offers no session delete. A session load within the UTC minute this process created the session waits up to a minute. Runs after the move are recorded under the kind `agent-client-protocol`, which every protocol runtime's runs carry, so the `copilot-cli` series in run history and `sortie stats` ends at the move, and the by-model table continues only where both kinds record the same model name. The credential-verification request keeps the tools the launch configures when `agent.command` or `agent-client-protocol.args` already sets `--available-tools` or `--no-custom-instructions`, where the kind's first request keeps the `view` tool alone, and the instruction files load either way. A records read that fails leaves a settled turn's amount without its split by served model, so that share is unpriced, where the kind's checkpoint still names the served model. Personal instruction files in the operator's Copilot home still load. A refused call ends its turn | Accepted differences |

A workflow that names the removed `copilot-cli` kind converts onto this route at load, so the native column records what the conversion replaces. The settings table below maps each setting.

The key rows rest on the launches in the next section. The eligibility row rests on the tracked capture and the verdict lines above. The spend, refusal and delivery rows rest on the gated suite's scripted runs, locally and over SSH, which run every night and gate every release. The window row rests on the pull code both routes share.

## Where the `copilot-cli` settings go on the protocol route

The launches below ran the installed Copilot CLI locally on Linux, under the host's stored login and with no token variable set, in fresh untrusted workspaces. Each launch added `--log-level all --log-dir <dir>` after the switches under test, and a launch that sent a prompt added `--model mai-code-1.1-flash`. The client answered as the `agent-client-protocol` kind does: it refused a permission request where the request offered a refusing option, cancelled it otherwise, and answered every other client request with method-not-found. A switch in `agent-client-protocol.args` or `agent.command` rides every launch of a session, credential verification included, so a switch that withdraws a tool or an instruction file also changes the verification request. An `args` element holds a value with a space as written.

| Setting | `copilot-cli` kind | Protocol route | Launch and observation | What an operator loses |
| --- | --- | --- | --- | --- |
| `model` | Forwarded to `--model`. | The switch `--model <id>` in `agent-client-protocol.args`, with `agent-client-protocol.model` set to the same id. | `--model mai-code-1.1-flash` started a session whose `model` option and current model were that id, and each prompted launch's journal names it as the serving model. `--model no-such-model-xyz` completed the handshake and then failed `session/new` with error -32603, `Model "no-such-model-xyz" is not available`. No native comparison was run. | Nothing for a known id. Where the session lists no `model`-category option, `agent-client-protocol.model` draws one warning and scopes the usage-limit hold, and the `--model` id runs. Where it lists one, `agent-client-protocol.model` sets it. On both, an id the account does not offer fails the session start. |
| `effort` | Forwarded to `--reasoning-effort` on every turn. | The switch `--reasoning-effort <level>` in `agent-client-protocol.args`. | `--reasoning-effort low` and `--reasoning-effort high` on the default model were accepted, and the `reasoning_effort` option reported the level. `--reasoning-effort no-such-level` exited 1 before the handshake, with the accepted levels on stderr. `--model claude-haiku-4.5 --reasoning-effort high` completed the handshake and then failed `session/new` with error -32603, because that model does not support reasoning effort configuration. | Nothing. A launch that fails (an exit, or an error from `initialize` or `session/new`) fails the run before its first turn with the runtime's error. A session that starts runs the level its `reasoning_effort` option reports, silently. Copilot lists `reasoning_effort` under the reasoning-level category (`thought_level`) with values low, medium, high, xhigh, and max, so a block `effort` key targets it, and it draws a warning in Sortie's log when the session lists no such option; the switch stays the measured route. |
| `max_autopilot_continues` | Forwarded to `--max-autopilot-continues`, always passed, default `50`. | Nothing. `agent.max_turns` bounds Sortie's continuation turns. | Same measurement as the autopilot row: `--allow-all-tools --autopilot --max-autopilot-continues 3`, with the prompt "Reply with exactly SORTIE_BASELINE_OK and do not call any tool.". The switches were accepted. The turn showed one `usage_update`, no continuation, no `session.task_complete` in the journal, and stop reason `end_turn`. | The ceiling on autopilot continuations within a turn has no carrier. The conversion reports the key as not carried and names `agent.max_turns`, which bounds the turns; a continuation turn picks up an agent that stopped early. |
| `agent` | Forwarded to `--agent`. | The key `agent-client-protocol.config_options` with `agent: <name>`. | `--agent <name>`, with a name taken from the handshake's `agent` option, exited 0. The `agent` option in `session/new` stayed empty. The `agent` option, category `_agent`, lists the profiles the workspace and the user define plus `""`, the default Copilot agent, with current value `""`; without any profile the option is absent. `session/set_config_option` with a profile answered with that current value, and the profile's instructions applied to the turn. `session/load` of that session in a fresh process listed `agent` at the value set earlier. The gated case's document defines a workspace profile that ends every reply with a marker word. A prompt-mode launch with `--agent <a name no profile defines>` exited 1 with `No such agent: <name>, available: ...`. | The agent's tools and profile model were measured on neither route. A name the session does not offer runs the current agent with a warning in Sortie's log, where the native kind exits 1. Removing the entry leaves the agent in force on a continued session; the entry `agent: ""` selects the default Copilot agent. |
| `allowed_tools` | Forwarded to `--allow-tool`; a non-whitespace value replaces `--allow-all`. | The switch `--allow-tool <rule>` in `agent-client-protocol.args`, without `--allow-all*`. | `--allow-all` set the `allow_all` option to `on`, and `--allow-all-tools` left it `off`, so the native kind's unset state corresponds to `--allow-all`. With `--model mai-code-1.1-flash --allow-tool shell` and the prompt "Run the shell command `pwd`, then reply with exactly SORTIE_PROBE_DONE.", the model ran one shell call and replied, and no permission request arrived. | Nothing for a call the rule matches. An unmatched call asks, Sortie refuses, and its turn ends `end_turn`, graded a success; the continuation turn carries the work on within `agent.max_turns` (see `## Protocol-specific observations`). The native kind denies the call and goes on within the turn. |
| `denied_tools` | Forwarded to `--deny-tool`; composes with `--allow-all`. | The switch `--deny-tool <rule>` in `agent-client-protocol.args`. | `--allow-all-tools --model mai-code-1.1-flash --deny-tool shell` with the same prompt: the shell call failed with the error code `denied`, no permission request arrived, the turn went on, and the model reported the tool as blocked by policy. | Nothing. |
| `available_tools` | Forwarded to `--available-tools`; the first verification request sends `--available-tools view` instead. | The switch `--available-tools <list>` in `agent-client-protocol.args`. | `--allow-all-tools --model mai-code-1.1-flash --available-tools view --no-custom-instructions` with the credential verification prompt: the reply opened with `Info: Disabled tools:` naming every tool but `view`. | Nothing for tool scoping. In `agent-client-protocol.args` or `agent.command` the switch leaves verification unclaimed (`usagesource.ClaimVerification`, `setsSwitch`): verification then runs with the configured tools and without `--no-custom-instructions`. |
| `excluded_tools` | Forwarded to `--excluded-tools`; the first verification request sends nothing for it. | The switch `--excluded-tools <list>` in `agent-client-protocol.args`. | `--allow-all-tools --model mai-code-1.1-flash --excluded-tools view` with the prompt "List the names of the tools you can call, one per line, and call none.": the reply opened with `Info: Disabled tools: view`, and the list the model gave held no `view`. | Nothing. |
| `mcp_config` | Reads the operator's file, merges Sortie's tool server, and passes the result to `--additional-mcp-config`. | HTTP and SSE servers: the key `agent-client-protocol.mcp_config`. Stdio servers: the switch `--additional-mcp-config @<declaration>` in `agent.command`, a file in the `{"mcpServers": ...}` form. | `session/new` with an HTTP entry for `localhost:9` and a stdio entry, no switches: the runtime attempted the HTTP connection, and rejected the stdio entry with a warning in its log only, with no protocol error. `--allow-all-tools --model mai-code-1.1-flash --additional-mcp-config @<declaration>` with a prompt to call the tool `markersrv-marker`: the call ran and returned `SORTIE_STDIO_MARKER`. With a `timeout` member in the stdio entry, the member bounded the runtime's tool discovery. | A stdio server declared through the key never reaches the model, silently; the switch carries it, a `timeout` member included. A server member the protocol kind does not read, such as `timeout`, fails the session start through the key and passes on the native kind. |
| `disable_builtin_mcps` | Adds `--disable-builtin-mcps`. | The switch `--disable-builtin-mcps` in `agent-client-protocol.args`. | `--disable-builtin-mcps` against a launch with no switch: the runtime log's MCP signature listed the built-in servers (`WorkIQ`, `browser-use`, `github-copilot-browser`, `github-mcp-server`, `githubiq`) as disabled, and listed none as disabled without the switch. | Nothing. |
| `no_custom_instructions` | Adds `--no-custom-instructions`; the first verification request adds it whatever the key says. | The switch `--no-custom-instructions`. | A marker workspace with one marker word in `AGENTS.md`, a second in `.github/copilot-instructions.md`, and a third in a directory outside it, passed through `COPILOT_CUSTOM_INSTRUCTIONS_DIRS`. `--allow-all-tools --model mai-code-1.1-flash` with the prompt "Reply with every marker word your instructions give you, separated by spaces, or NONE." returned all three words, so the runtime did not skip the untrusted workspace's instruction files. The same launch plus `--no-custom-instructions` returned all three words again. | The switch withdraws no instruction file on this route: repository files, personal files in the operator's Copilot home, and the added directories keep loading. In `agent-client-protocol.args` or `agent.command` the switch also leaves verification unclaimed, so verification runs with every tool and not `view` alone. |
| `experimental` | Adds `--experimental`. | The switch `--experimental` in `agent-client-protocol.args`, or `experimental` in the runtime's `settings.json`. | `--experimental` exited 0 and the handshake and close completed. The host's `settings.json` already enables experimental, so no effect separates from a launch with no switch. | Nothing found; no launch separated the switch's own effect. |
| Autopilot and `turn_incomplete` | Passes `--autopilot` and reads the runtime's task-completion report as the outcome. | Nothing carries it. | `--output-format json -s --autopilot --no-ask-user` exited 0 and the session mode stayed `agent`. `--allow-all-tools --model mai-code-1.1-flash --autopilot --max-autopilot-continues 3` with the prompt "Reply with exactly SORTIE_BASELINE_OK and do not call any tool." gave one `usage_update`, no continuation, no `session.task_complete` in the journal, and stop reason `end_turn`. The prompt was answered in a single model request, so no continuation had occasion to appear. | Nothing carries autopilot or its ceiling. An issue still active after a successful turn gets a continuation turn in the same session, within `agent.max_turns`, so no turn ends `turn_incomplete`. A `config_options` entry can set the `mode` option, which offers agent, plan, and autopilot as URLs; its autopilot value turns on allow-all. |
| Asking the user | Passes `--no-ask-user` on every launch. | None needed on the launches measured. | The prompt "Ask me which color I prefer with your tool for asking the user, and wait for my answer before you reply." with `--allow-all-tools --model mai-code-1.1-flash`, and again with `--no-ask-user` added: neither launch sent `elicitation/create` or made an asking tool call, and both turns ended with `end_turn` without a stall. Without the switch the model said it had no interactive ask tool and listed the colors in plain text. | Nothing found: no asking path appeared with or without the switch. |
| Verification conversation | Deletes the verification session at the end of the step with `session.delete`. | `session/close` at teardown; no delete exists on this route. | The handshake with no switch advertised `close` and `list` in `sessionCapabilities` and no `delete`. After the credential verification launch exited, `session-state/<id>/events.jsonl` remained in the runtime's store. | Each verification leaves its conversation in the runtime's store, where the native kind removes it. |
| Credentials over SSH | Carries `COPILOT_GITHUB_TOKEN`, `GH_TOKEN`, and `GITHUB_TOKEN` on a remote launch by declaration. | `worker.ssh_pass_env`, a Sortie key listing the variable names to carry. | Graded from Sortie's code, which no runtime launch exercises. The `agent-client-protocol` registration calls `registry.DeclareCredentialEnv()` with no name, and `carriedEnvNames` joins the declared names with the names `worker.ssh_pass_env` lists. | A name left out of `worker.ssh_pass_env` does not travel, and the remote host's own login or environment applies. A workflow the load converts from a removed kind carries that kind's names through `convertedCredentialEnv`, so it loses nothing. |
| Run history and `sortie stats` | Records the kind `copilot-cli` in `run_history.agent_adapter`. | Nothing. | Graded from Sortie's code, which no runtime launch exercises. `ByAdapter` keys on the stored kind. The by-model table (`sharesOf`) groups a run under the model names of its token-spending parts, and a run with no such part under `modelOf`: the model the runtime reported, else the block's `model` key. Both kinds take the reported name from the runtime's own model member, the event stream on the native kind and the journal record on the protocol kind. | `by_adapter` keys on the kind, so the `copilot-cli` series ends at the move and the `agent-client-protocol` series mixes every runtime that kind drives. The by-model table continues only if both kinds record the same model names; reading does not show them to be byte-identical, and a protocol run with no token-spending part and no reported model falls under the block's `model` key, or under no model. |

A workflow that names the removed kind converts at load by this table. The command is `copilot --acp`, or the program `agent.command` names followed by `--acp`, and every switch the conversion writes goes in `agent-client-protocol.args`. A dispatch rule whose own block sets another value converts into that rule's `model` and `args`, with its full switch list. `model` and `effort` also go to the protocol block, so a usage-limit hold stops only that model and the run records its level. `no_custom_instructions: true` is reported as not carried, because the switch withholds no instruction file on this route. `mcp_config` and `max_autopilot_continues` are reported as not carried, the first because the conversion reads no file and cannot tell an HTTP server from a stdio one, and the second with `agent.max_turns` named in its place. A row that gains a carrier changes the conversion in the same change.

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

Copilot loads a tool server declared in `session/new` only over HTTP. A stdio declaration is ignored: the model is not offered the tool, the turn completes, and nothing marks the failure. Sortie's own tool server arrives over HTTP, so only an operator's stdio server is affected. A tool call is titled `<server>-<tool>`, on this route and on the native one.

Without `--allow-all-tools`, a tool call raises `session/request_permission`. When Sortie answers `reject_once`, Copilot fails the call with "The user rejected this tool call.", prints "Info: Operation cancelled by user", and ends the turn without a follow-up model request. Nothing is left pending. So under a posture that asks, a declared tool is delivered and never called. Sortie grades that turn a success, because Copilot ends it with `end_turn`, and the continuation turn carries the work on in the same session with the refusal in the model's history.

An invalid `GITHUB_TOKEN` beside a stored login did not stop a run. The stored login authenticated it, and the sample workflow says the same.

Copilot reports a skill as a `tool_call` of kind `other`, titled `Using skill: <name>`, with a raw input whose `skill` member holds the name. No later update changes the title, kind or input. The Copilot declaration names such a call from its title, so the run's skills record it, and a call of kind `other` with any other title stays unnamed.

A refused, malformed or absent credential fails `session/new` with the error `-32000 "Authentication required"`, before any prompt. Sortie ends the run `credential_unverified`, which retries on the exponential backoff.

A stdio server in a file passed with `--additional-mcp-config @<file>` carries its `timeout` member to the runtime, where it bounds tool discovery.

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
