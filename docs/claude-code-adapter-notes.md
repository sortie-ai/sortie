# Claude Code adapter notes

Working notes for whoever changes the `claude-code` kind in `internal/agent/claude`. The fact that explains most of the adapter: a Claude Code session is state on disk, identified by a session ID, and the process is short-lived. Each Sortie turn starts one `claude -p` process that resumes that state.

What every adapter must do is in the [adapter contract](agents/adapter-contract.md). The settings of the kind are in [agent-kind-settings.md](configuration/agent-kind-settings.md#claude-code).

## Where to get the volatile facts

This file has no flag table, no event catalog, and no payload dump. Read the flags off `claude --help` on the version you target. Read the output format, permission modes, session storage, and hooks in Anthropic's Claude Code documentation. For what Sortie sends and reads, `buildArgs` and `parse.go` are the authority.

## Shape of the integration

`StartSession` starts no agent process. It resolves the workspace and the binary, mints or adopts a session ID, and builds the shared `agentcore.ForkPerTurnSession`, which owns the subprocess. Process groups, graceful shutdown, the limit of an output line, and the order in which an ending is decided live in that runner. Change them there, not here. `claude-code` is its one production user, because the other kinds that launch a runtime keep their process for the whole session.

Sortie mints the session UUID before the first turn and passes it in, and does not wait to read an ID out of the stream. So a turn that dies before it prints anything still leaves a session that can be resumed. Continuation turns resume that exact ID. Asking for the most recent conversation in the directory would be ambiguous as soon as more than one session exists there.

### Environment of the process

The subprocess inherits Sortie's environment. The adapter manages no credentials and sets no telemetry variables, so whatever authenticates the CLI or exports its traces must be in Sortie's own environment. An operator variable that nobody thought about also reaches the process.

The exception is `CLAUDE_CODE_EFFORT_LEVEL`. When the block sets `effort`, the adapter withholds the variable from every launch, local and SSH, because Claude Code lets it silently outrank `--effort`. When `effort` is unset, the variable passes through.

An `--effort` value that the CLI does not know shows up as a stderr line that begins `Warning: Unknown --effort value`. It is the one stderr line that a successful turn raises to a warning in Sortie's log, once per session.

The CLI can also run against the hosted models of a cloud vendor or a gateway. Only the variables in Sortie's environment change. Do not add a preflight check for one provider's variable: the CLI has several ways to authenticate, and the adapter checks none of them.

## Turn boundaries and ours

Claude Code's own turn is a step of the agentic loop inside one invocation. A Sortie turn is one invocation and can hold many of them. The adapter does not bound the inner loop unless the workflow sets `max_turns`. Running the loop to its end keeps a plan from being cut in half and avoids a process start per step. The orchestrator reads the tracker again between Sortie turns.

## Approvals, and requests only a person can answer

The adapter launches with permission prompts bypassed. The one permission mode that [validation accepts](configuration/agent-kind-settings.md#permission_mode-and-session_persistence) is the equivalent of the bypass flag. Keep that check an allowlist: a mode that the runtime adds later is then refused until someone has established what it does.

Bypassing prompts does not remove every refusal. The runtime enforces the containment of workspace directories whatever the permission mode is. It denies a read or write outside the allowed directories and lets the turn go on by another route. The symptom is a denial event on the stream, then a tool result flagged as an error, then an assistant message that picks another approach.

Each such request is classified by `agentcore.DecideHumanRequest`. The adapter supplies the inputs and never constructs a posture itself. Its only own knowledge there is a tool name, a single constant in `claude.go`: one built-in tool carries a question to a person, and a denial that names it ends the turn as `turn_input_required`. If you touch it, verify against a real transcript. A headless session can leave the tool out of its set, so the case is hard to reproduce on demand.

## Usage accounting

The sources of this kind, and how a turn settles, are in [usage-accounting.md](agents/usage-accounting.md). The registered kind converts nothing itself: it feeds `usage.Ledger` from the stream, its live source, and from the session journal, its records source. What follows are the properties of the two formats.

### The stream is provisional

`ParseLine` emits one `token_usage` event per assistant message ID it sees for the first time, with the model that served the request.

Streamed usage is a snapshot, not a final count. The CLI repeats one message ID across every event of the same model request, and a later event can report a larger usage object than an earlier one. The ledger keeps the largest reading per ID, and their sum is the provisional figure of the turn. Adding up the events as they arrive multiplies the count. A message whose usage lacks a count, and the runtime's own synthetic message, yield no reading.

### The `result` event settles the turn

A turn settles from the member `model_usage_since_last_result` of its `result` events. It is a delta per model over the requests that the process made since its previous `result`, sub-agents included.

- **A process can emit more than one `result`.** With a background sub-agent, a later one carries an empty member. The adapter keeps every member of the turn, so the figure is their entries together, and an empty later member never makes the turn unknown.
- **The turn settles once**, after the process exits, split by model. Settlement emits no `token_usage` event, because the orchestrator counts each as an API request. The terminal event carries the figure.
- **These fields are not read**: the top-level `usage` leaves out sub-agents. `modelUsage`, `total_cost_usd`, and the journal's `cost-state` line span every process of the session.
- **A member that is absent or not an object, or an entry without a count**, leaves the turn to the journal.

The same entry carries `costUSD`, the dollar cost of that model's requests since the previous `result`. It is a delta per turn, so the amounts of two turns add up. A `costUSD` of 0 beside tokens is no amount, and an entry without the member reads as unknown. The journal has no cost per request. So a turn that the journal settles adds tokens for a model without an amount, and that model's amount becomes a lower bound.

A resumed process replays no earlier message, and its member counts only its own requests. Resume therefore needs no version check.

### API timing

The adapter measures API time with a clock that starts at each `system/init` event, so once per turn, and starts again after every tool-result message, because the next API call follows the tool. The time is attached to the next usage event. When no usage event of a turn carried a time, the API duration of the terminal event is used instead, so the two are never both counted.

## The session journal

### Where the journal is

The journal is under the runtime's home on the host that ran it: `$CLAUDE_CONFIG_DIR` when it is set and not empty, else `~/.claude`. `XDG_CONFIG_HOME` has no effect.

| File | Path under the home |
| --- | --- |
| Session | `projects/<dir>/<session>.jsonl` |
| Sub-agent | `projects/<dir>/<session>/subagents/agent-<id>.jsonl` |

`<dir>` is the runtime's physical working directory with every UTF-16 code unit outside `[A-Za-z0-9]` replaced by `-`. Case is kept and nothing is collapsed. So a letter outside ASCII becomes one `-`, and a character outside the Basic Multilingual Plane becomes two. Past 200 units the name is the first 200, a `-`, and the base-36 absolute value of the Java `String.hashCode` of the raw path.

The adapter takes the directory from the `cwd` of the latest `system/init` event. Before the first one it takes the directory of the journal that the resume check found, else the workspace path. The runtime reports its working directory as resolved on its own host, symlinks of a remote host included, and Sortie cannot compute that.

### Sub-agent journals

A sub-agent journal is named by one of these:

- the `task_id` of a `task_started` stream event;
- `toolUseResult.agentId` in the session journal, on the `user` line with the result of the tool that started the sub-agent. A `toolUseResult` that is a string names none.

The reader never lists a directory to find one. Claude Code can resume a sub-agent of an earlier run by its ID and then appends to that sub-agent's earlier journal in place. So every read takes the sub-agents that the session journal names, not only the read at the start.

### Reading a line

- **A line is one content block.** A request with several blocks has several lines under one `message.id` and `requestId`, each with the final counts. The first stands, and the two IDs joined are the identity of the request.
- **The runtime's synthetic message** yields nothing.
- **A line that does not decode, or an assistant line without `message.id`**, is an unknown reading, identified by file name and ordinal. Counting stops at it, so a turn is never settled as zero.
- **A resume appends** to the same file and copies nothing. That is why history is excluded by identity.
- **Order.** The reader merges the session and sub-agent files by timestamp, so the requests stand in the order in which the runtime made them.

### When the journal is read

The journal is read at the start of a continued session. It is read at the end of a turn only when the stream left the turn unsettled, its starting point is unknown, or an interrupted turn before it can have left requests uncounted. The ledger notes the requests of the first read as history.

If that first read fails or finds no session journal, the starting point stays unknown, and each turn end reads again until a read completes. No history is counted meanwhile.

A missing session journal fails the read, because the runtime resumes a session from that file, and its absence never means an empty history. A missing sub-agent journal adds nothing. A failed read leaves the turn as if the records held nothing. It logs `session journal read failed` at debug level, except when the session journal is missing, which logs nothing. A remote read runs one process per file over an SSH launch of its own, and the remote shell resolves the home.

### After a kill, the journal can lack the turn

The runtime queues its journal writes. A process that was killed after one request completed and the next was sent can leave no line for the turn. The records source therefore declares that its records are written at the end of a turn.

- **The journal holds nothing for the killed turn.** The turn is unknown and has unaccounted spend, because a streamed event carries the opening output count of a request, not the final one.
- **The journal settles the killed turn.** The figure is never complete. The run figure then holds, per class, the larger of the journal's completed requests and the streamed counts, because a reported figure never falls.

## Deciding how a turn ended

The shared rule is in [How a turn's outcome is decided](agents/adapter-contract.md#how-a-turns-outcome-is-decided). The adapter fills in the evidence for `agentcore.FinalizeTurn`.

**Take work evidence from the per-turn observer, never from the usage figure.** A `text` block with text in it is assistant output, and a `tool_use` or `tool_result` block is tool activity. The usage figure accumulates over the run and is above zero on every turn after the first. Fed with it, the rule that fails a clean exit without any work stops firing for the rest of the run.

## Usage limits

A subscription limit arrives as two events:

1. A `rate_limit_event` whose `rate_limit_info` has `status` `rejected`, `resetsAt` in Unix seconds, `rateLimitType`, and `overageStatus`.
2. A `result` with `is_error` true, `api_error_status` 429, and a `usage` object of zeros. Its `subtype` reads `success`, so never read the refusal from `subtype`.

The adapter keeps the latest `rate_limit_info` of the turn. The turn ends `usage_limit` when the `result` is a 429 and the info is `rejected` with an `overageStatus` that is empty or `rejected`. An authentication refusal keeps precedence. `resetsAt` is the reset. A `rateLimitType` of `seven_day_opus` or `seven_day_sonnet` marks an allowance that covers only the run's model.

The CLI sends the request once and does not retry the 429. A 429 on an API key comes without a rejected `rate_limit_event` and stays `turn_failed`.

### Usage windows

Every `rate_limit_event` also reports a [usage window](agents/usage-windows.md). `rateLimitType`, when present, names it. `status` says how near the limit is (`allowed`, `allowed_warning`, `rejected`), and `utilization` is the used share as a fraction that can exceed 1.

The captured `allowed` reports carry no `utilization`, so such a window has no share until the runtime warns. API-key sessions send no `rate_limit_event`. The fields that the runtime marks `@internal` (`api_error`, `api_error_params`, `unifiedWindows`) are not read.

## Token limits

A token limit ends the turn [`turn_token_limit`](agents/adapter-contract.md#token-limit-of-the-model). The adapter looks for one on a `result` whose `is_error` is true, after the authentication and usage-limit checks, and reads no message text:

| `terminal_reason` | Ends `turn_token_limit` |
| --- | --- |
| `rapid_refill_breaker`: a context that fills again right after each compaction | Yes |
| `prompt_too_long` or `blocking_limit`: a refused prompt, or the runtime's own check | Yes, unless the newest compaction of the turn failed with a `compact_error` other than `exhausted` or `too_few_groups` |
| Any other | When the `error` of the newest `assistant` event is `max_output_tokens`: an answer cut at the output limit or at a full window |

`compact_result` and `compact_error` come from the newest `system` event of subtype `status` that carries `compact_result`. They and `terminal_reason` are published in the types of the Agent SDK.

The condition on compaction keeps a healthy session out. When automatic compaction fails on a 503 or a 429, the runtime still ends with `prompt_too_long` or `blocking_limit`. The same session works once the provider is back, and `compact_error` holds the API failure. `exhausted` and `too_few_groups` are the values seen when nothing was left to compact.

These endings stay unrecognized:

- A refused prompt whose compaction failed for another cause ends `turn_failed` and is retried. A usage limit met during compaction falls here too. That shape was never captured, and the retry meets the refusal in its known shape.
- A request too large for the API, which the runtime reports with `terminal_reason` `image_error`, is not a token limit and ends `turn_failed`.
- A prompt argument above about 128 KiB on Linux fails before the runtime reads it and ends `port_exit`, because the adapter passes the prompt on the command line.

## Resuming a session

A resume of a session that the runtime cannot find fails the turn and never starts a new conversation in its place. This holds for an ID that never existed and for a session whose journal was deleted. The process exits 1, and stderr reads `No conversation found with session ID: <id>`. Stdout holds one `result` with `is_error` true, `subtype` `error_during_execution`, and `num_turns` 0, without a `system/init` before it.

The `session_id` in the stream equals the requested one either way, so it proves nothing. A resumed turn that emits `system/init` carried its history.

The adapter therefore checks, before the first turn of a resumed session, that the session journal exists under any project directory. It looks under any of them because symlinks on a remote host can make the runtime's working directory differ from the workspace path.

- **The journal is absent.** The adapter starts a new session: the first turn passes `--session-id` with a new UUID, never `--resume` and never the requested ID. The shared warning has `resume_verdict=replaced`.
- **The SSH connection is lost during the check.** The start fails, and the retry resumes the same session.

The check finds the runtime's home as the journal read does. So `CLAUDE_CONFIG_DIR` belongs in the environment of Sortie, or on the remote host for an SSH launch. A value set only inside the agent command, such as `env CLAUDE_CONFIG_DIR=... claude`, is not seen, and every resume then starts a new session.

`session_persistence: false` [is refused before the run](configuration/agent-kind-settings.md#permission_mode-and-session_persistence), because `--resume` reads the file that it prevents.

## Failure modes worth recognizing

- **The turn dies right after a large read**, with a scan error and no terminal event. One stdout line can carry a whole file body, because a tool result embeds its output, and a line over the [limit](agents/process-lifecycle.md#reading-and-writing-the-agents-streams) ends the reading.
- **Tool error text** arrives in an envelope of the runtime and with terminal color codes. The adapter unwraps and strips it, and then keeps the first line and the tail. The useful part of a failed build is at the end, and the exit-code header is at the start.
- **A tool result without a tool name** means that the matching tool-use block never reached the tracker, usually because the result arrived in a message position that the scan does not walk. That is why the adapter scans content blocks in assistant and user messages.
- **Journals collect on the host.** They are in the runtime's home and not in the workspace, so removing a workspace does not remove them.

## Sortie's own tools

What the worker generates and how it reaches the runtime is in [Tools](agents/tools.md#delivery-to-the-runtime). Keep these properties:

- The CLI is given exactly one configuration path, so an operator's file cannot be passed beside ours. The worker merges the two.
- On a local launch, the file for the runtime is derived from the merged one. It names a header value of the operator by the environment variable that carries it. It keeps the `env` block with the copied `SORTIE_*` variables, so treat it as a secret.
- On an SSH launch no file is passed. The `env` block never leaves Sortie's host, and the inline declaration names the bearer by its environment variable.

## Verifying a change

The live tests in `integration_test.go` are gated on `SORTIE_CLAUDE_TEST=1`. The other `SORTIE_CLAUDE_*` variables are described in that file. Traps:

- The working-credential case needs real credentials in the environment. Without them it fails and does not skip.
- The scripted-model case points the runtime at a loopback endpoint with `ANTHROPIC_BASE_URL`. Unless a proxy variable is set, the runtime first sends a `HEAD` request to that address, which the endpoint does not expect. The case sets an https proxy to a dead address to stop it. The plain-http loopback requests stay direct.
- The scripted-model case isolates `HOME` and the XDG directories, so a version-manager shim that reads `HOME` fails to start. Name the binary by an absolute path.
- The scripted-model case also runs the kill, cancellation, and continuation scenarios, locally and in the SSH lab. They are what exercises the journal read, so a change to usage accounting is not verified until they pass in both.
