# Credential verification before the first turn

Before the first turn of a run, Sortie proves that the agent runtime can complete one model request with its credential. A wrong or expired key then fails with a message about the credential, before the agent has received the issue. Sortie remembers a proof for 15 minutes, so a run soon after another one with the same setup skips the check.

There is nothing to configure. The check runs for every agent kind, locally and [over SSH](ssh-workers.md). It covers agent credentials only, not the API key of a tracker.

## What the check does

1. The worker starts a separate session through the adapter of the run, with the parameters of the working session, so with the same settings block, `model`, and `effort`. The differences are that the session is marked as a verification, it resumes nothing, and it gets no tool-server configuration.
2. It sends one fixed prompt, `Say exactly: SORTIE_CREDENTIAL_OK`.
3. It stops the session and judges the result.

On success, the log says `agent credential verified` and the working session starts. On failure, the run ends before any working session exists.

The start and the turn together have the time limit `agent.turn_timeout_ms`. If it passes, the run fails as `credential_unverified`, with a message that names the limit.

### What it costs

A run that performs the check pays one model request at the rate of the configured model, and one short start of the runtime. The request counts in the run's tokens, request count, and cost estimate. How its usage joins the figures of the working session is in [Token usage](usage-accounting.md#the-credential-check).

## What the outcome means

| Outcome of the check | Error of the run |
| --- | --- |
| The turn completed, or ended as `turn_incomplete` | None: the credential works |
| The runtime refused its credential in a form the adapter recognizes | `credential_unverified`, with the runtime's text |
| The runtime exited before it responded | `port_exit`, the [early-exit report](process-lifecycle.md#a-runtime-that-exits-before-it-responds) |
| The provider refused for a used-up allowance | `usage_limit`, unchanged |
| The SSH connection failed | `port_exit`, unchanged |
| The session did not start for another reason | The adapter's own error kind |
| The turn ended as `turn_token_limit`, `turn_refused`, `turn_input_required`, or `turn_outcome_unknown` | `credential_unverified` |
| The turn failed with any other retryable kind, except `agent_not_found` and `invalid_workspace_cwd`, which stay | `credential_unverified` |

A cancelled run keeps its cancellation. The errors named in the table are retried with [backoff](../orchestration/retry-and-backoff.md). `usage_limit` takes the path of the [usage-limit hold](../orchestration/usage-limit-hold.md), so that a retry at the reset waits again if the allowance is still used up.

Reasons for the rows that surprise:

- The judgment never reads the runtime's prose or its standard error. Shared code cannot tell a refused credential from a model name that the runtime rejects, so a failed request is `credential_unverified` whatever caused it.
- For the same reason, an early exit keeps its own report: the cause can be a rejected switch or a credential that the runtime mentions only on standard error. The report quotes that text.
- The kinds that can [park an issue](../orchestration/parks.md) in a working turn do not park here. The request carries nothing of the issue, so the cause is in the setup of the host.

## A refused credential on any turn

When a runtime states a credential refusal in a structured form that its adapter recognizes, the turn or start MUST end as `credential_unverified` with the message `the agent runtime refused its credential:` and the runtime's own text. This holds for working turns too. The recognized forms are:

| Kind | Form |
| --- | --- |
| `claude-code` | The `authentication_failed` marker on an assistant message of a failed turn |
| `codex` | The error class `unauthorized` of a failed turn, or a failed login at session start |
| `agent-client-protocol` | The error code `-32000` in answer to `initialize`, `session/new`, or `session/prompt` |

On `agent-client-protocol`, a prompt error that the runtime's usage declaration reads as a usage limit, a token limit, or a transient failure keeps that meaning. An error in answer to a request to continue a session leads to a new session and is never read as a refusal.

A runtime that states a refusal only on standard error, or only by exiting, keeps the kind it reports. The [cache](#when-the-check-is-skipped) still drops the proof, unless a working turn of that run had succeeded.

The 60-second minimum for the `initialize` answer of `agent-client-protocol` also matters here: see [Timeouts](adapter-contract.md#timeouts).

## What the request carries

The request carries only what the proof needs. Otherwise each check would pay for the instructions and tool definitions of a working session.

**Kept.** The verification session MUST use the same command, workspace, SSH host, environment, and credential files as the working session, and the same model, effort, provider, endpoint, and permission settings.

**Dropped.** It MUST NOT carry a context component that the runtime can drop with a qualifying switch. Where a runtime can replace its built-in system prompt, it gets a short shared one. It gets no tool server and no request to continue a session. It leaves no record in a ledger that a later session continues from, and no stored conversation where the runtime offers a way to avoid or delete it. An adapter that deletes the conversation with a runtime command MUST run it as an [auxiliary launch](process-lifecycle.md#auxiliary-launches) of the session, so that it runs on the worker host.

**Settings.** A setting whose only effect is prompt text or tool visibility MUST NOT be passed. Every other setting MUST be passed unchanged, also one whose effect is not established.

### Which switches qualify

A switch may be used only when all of these hold:

- It applies to this one launch, as an argument, an environment entry, or a protocol parameter.
- It leaves nothing behind. A file that Sortie creates for it is removed when the session stops.
- It cannot change the credential, model, provider, or endpoint.
- The runtime documents it in its help text, its configuration reference, or its published protocol schema. A switch found only in the binary does not qualify.

### Context components

Every kind declares which components its request still carries. A component that is not declared MUST be absent.

| Component | What it covers | If kept |
| --- | --- | --- |
| Some tools | Tool definitions: built-in tools, the skill tool, and tools of tool servers | Strictly fewer than in a working request |
| All tools | The same definitions | No more than in a working request |
| Project instructions | Instruction files in the workspace, such as `AGENTS.md` and `CLAUDE.md` | Present |
| User instructions | Instruction files and skill catalogs in the operator's home | Present |
| System prompt | The runtime's built-in system prompt | Present |

A kind declares at most one of the tool rows.

| Kind | Still carried | Left out |
| --- | --- | --- |
| `claude-code` | Nothing | Instruction files, memory, plugins, skills, custom agents, tools, `claude-code.system_prompt` |
| `codex` | Some tools, user instructions | Project instructions, web search, shell and other feature tools, configured MCP servers, `codex.personality` |
| `agent-client-protocol` | Everything, unless a reduction below applies | |
| `mock` | Nothing | It launches no runtime |

The login, the model, and the `env` block of Claude Code's own settings still apply to its request. The first release of Claude Code that accepts the switches is 2.1.169. A Codex build that does not know one of the configuration keys ignores it and saves less.

## Reductions for protocol runtimes

Creating a session in the Agent Client Protocol has no field for context, so each reduction is specific to a runtime. Sortie applies one when the command line names the runtime:

| Runtime | Switch | Still carried |
| --- | --- | --- |
| Gemini CLI | `GEMINI_SYSTEM_MD` names a temporary file with the short system prompt | All tools, project and user instructions |
| Copilot CLI | `--available-tools view` and `--no-custom-instructions` | Some tools, project and user instructions, system prompt |
| OpenCode | `OPENCODE_CONFIG_CONTENT` gets a rule that denies every tool | Some tools, project and user instructions, system prompt |
| Kiro CLI | `--agent` selects an agent without tools, from a temporary directory in `KIRO_AGENT_CONFIG_DIR` | Project and user instructions, system prompt |

- **Local and remote.** The OpenCode reduction only merges into an environment value, so it also works over SSH. The others apply to local launches only. They write a file, which would exist only on Sortie's host, or add an argument or a plain variable.
- **Copilot CLI** loads its instruction files over the protocol whatever the switch says, so they count as carried.
- **Kiro CLI** is reduced only when its command line sets `--model`. Selecting an agent replaces the operator's default agent, which could carry the model.
- **OpenCode** calls no tool under the rule and so writes nothing into the workspace. It can still declare its skill tool.
- **`config_options`** entries are applied after the reduction, as in a working session. The check therefore also carries what such an option adds.

### When a reduction is not applied

Replacing an operator's own setting could change the model, provider, or credential. Sortie therefore sends the full context in these cases:

- The command, an element of `agent-client-protocol.args`, or the environment already sets one of the switches, including a variable that an `env` program in the command assigns.
- The command names no runtime of the table, or more than one.
- The OpenCode document is not a JSON object, has rules in a form that Sortie cannot extend, or sets permission rules for one agent, which would override the denial.

An existing OpenCode document is otherwise kept. The denial becomes its last top-level rule, and every other member stays.

How to add one is in [Add a reduction of the credential check](../contributing/adding-an-agent-adapter.md#add-a-reduction-of-the-credential-check).

## Second try with the full context

A build of a runtime can reject a switch. Sortie starts exactly one more verification session, without any of the context-dropping switches and with a fresh time limit, when the first one never reached the model:

- its start or turn gave the early-exit report, or
- its start failed with `port_exit` or `response_error`.

The result of the second session is the result of the check. The log carries `credential verification did not reach the model, retrying with the full agent context` with the first error. There is no second try for an SSH connection failure, a cancelled run, or another failure, a timeout and `usage_limit` included.

## When the check is skipped

The process keeps recent proofs in memory. A run skips the check when its agent setup was proven less than 15 minutes ago, and logs `agent credential verification skipped` with the time of the proof.

**What makes two setups the same.** The agent kind, the command in its form and elements, the SSH host, the names of the [variables carried to that host](ssh-workers.md#environment-variables-of-a-remote-agent), and the resolved settings block. A change in any of them, for example through a reload, needs a new proof. The workspace, the process environment, and credential files are not part of it.

**What renews a proof.** A successful check, and each working turn that completes without an error. A turn that returns no error but ends in another way does not.

**What drops a proof.**

- 15 minutes without a renewal.
- A run that ends in an error, a failed check included, when none of its working turns succeeded.
- A run whose error is `credential_unverified`.

A cancellation drops no proof, and the check or turn that it interrupts records none. A failure is never remembered. Runs that start at the same time without a proof each perform the check. A restart forgets all proofs. The 15 minutes cannot be configured.

**Secrets.** The comparison uses a digest of the setup, and the settings can hold resolved secrets. The digest MUST NOT appear in a log, event, error, or stored record. If the settings cannot be encoded, the run performs the check and remembers nothing.

**Usage of a run that skips.** It adds no request and no offset. If no usage figure can arrive for its kind, the run is reported as [unmeasured](usage-accounting.md), because no verification request marked it.

### What a stale proof costs

A credential that is revoked within the 15 minutes fails the first working turn of the next run. That failure drops the proof, and the retry performs the check and names the credential.

The same happens when the project configuration in one workspace selects another provider or model while a proof from another workspace is fresh.
