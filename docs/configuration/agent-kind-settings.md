# Settings of an agent kind: shared rules, `claude-code`, and `codex`

Each agent kind has a block of its own at the top level of `WORKFLOW.md`, named after the kind. It holds what only that runtime understands: the model, the reasoning effort, tool rules, permissions, and the MCP servers. The [`agent` block](agent-settings.md) selects the kind and holds the settings that all kinds share, such as the command and the timeouts.

This page has the rules that hold for every kind, and the keys of `claude-code` and `codex`. The keys of `agent-client-protocol` are in [Agent Client Protocol settings](agent-client-protocol-settings.md). A workflow that names a removed kind is covered in [Retired agent kinds](retired-agent-kinds.md).

```yaml
agent:
  kind: claude-code
claude-code:
  model: claude-sonnet-4-6
  effort: high
  mcp_config: ./mcp-servers.json
codex:
  model: gpt-5.4
dispatch:
  rules:
    - name: docs
      match:
        labels: [docs]
      agent: codex
```

How each runtime behaves beyond its settings is in the adapter notes: [Claude Code](../claude-code-adapter-notes.md), [Codex](../codex-adapter-notes.md), and the [Agent Client Protocol kind](../agent-client-protocol-adapter-notes.md).

## Which block a session uses

A session uses the block of the kind it was dispatched on: the kind of the matching [dispatch rule](../orchestration/dispatch-rules.md), otherwise `dispatch.default.agent`, otherwise `agent.kind`. The block named by `agent.kind` therefore plays no part in a run that a rule sent to another kind.

A block gives its kind no command. A kind that `dispatch` selects beside another default kind launches its own default command, and one without a default command, such as `agent-client-protocol`, fails the check `agent.command` even when its block exists; see [`command`](agent-settings.md#command).

A rule can carry a block for its kind, which is laid over the top-level block key by key. A key with a map or a list, such as `codex.turn_sandbox_policy` or `agent-client-protocol.env`, is replaced whole. A key set to `null` in the rule removes the inherited value.

Sortie resolves the block at the start of each attempt. A change applies from the next attempt without a restart, and a running session keeps its settings. This holds for the keys of all three kinds.

Sortie passes the block to the adapter and checks no key name, so a misspelled key draws no warning. No key has an environment override.

### `$VAR` in a block

String values resolve `$VAR` references, also inside a rule's block, and `sortie validate` warns with `unresolved_extension_var` when a variable is unset. There is no way to escape the sign: in `claude-code.system_prompt`, the text `$5` becomes empty.

`agent-client-protocol.env` and `agent-client-protocol.args` are the exceptions. Their strings load as written, without `$VAR`, without `~`, and without splitting, in the top-level block and in a rule. A JSON document that holds `$schema` arrives intact.

### Wrong types

`sortie validate` reports a value of the wrong type under `<kind>.<key>.wrong_type`. Such a fault stops the start of Sortie and blocks dispatch after a reload. Only kinds that the configuration can select are checked.

These keys are exceptions, where a wrong type counts as absent and nothing reports it:

| Key | Expected |
| --- | --- |
| `claude-code.max_turns` | integer |
| `claude-code.max_budget_usd` | number |
| `claude-code.session_persistence` | boolean; the string `"false"` leaves it on |
| `codex.turn_sandbox_policy` | map |
| `codex.mcp_config` | string; the MCP servers of the file are then missing |
| `agent-client-protocol.model` | string |

The block of `agent.kind` is ignored in the same silent way when it is not a map, as in `claude-code: 5`. For a kind that `dispatch` selects, this is the error `dispatch.agent.missing_block`; see [Dispatch rules](../orchestration/dispatch-rules.md).

## `model` and `effort`

Both keys mean the same in the block of each of the three kinds. Absent, `null`, and an empty string leave the value unset. Any other string goes to the runtime exactly as written: Sortie does not trim it, change its case, or compare it with a list, because the names depend on the version of the runtime, and levels also on the model.

The value comes from the first of these that sets it:

1. The block of the dispatch rule.
2. The top-level block of the kind.
3. The runtime's own settings on the host.
4. The runtime's default.

A cap in the runtime's own settings, such as `maxEffortLevel` of Claude Code, applies on top. A rule that sets `null` skips to the third source.

A level applies to every turn, the [credential check](../agents/credential-verification.md) included, and outranks any host setting that names a level.

On a continued session, `agent-client-protocol` differs: with the key unset, the session keeps the model and the level that the runtime holds for it.

### When a runtime does not accept the value

| Kind | Model | Effort |
| --- | --- | --- |
| `claude-code` | The request fails at the provider | Runs at the default level of the model; one warning per session |
| `codex` | Passed on unchecked | The provider refuses it with HTTP 400 and the turn fails, first in the credential check |
| `agent-client-protocol` | [The session start fails](agent-client-protocol-settings.md#a-model-that-is-not-applied) | Runs at the level the session holds; [one warning](agent-client-protocol-settings.md#effort-and-config_options-that-are-not-applied) |

The warning is the log record `reasoning level not applied by the agent`.

Two advisories concern `effort`:

- `agent.effort.not_forwarded`: the configuration sets a level for a kind that passes none. Of the built-in kinds this is `mock`, which launches no agent.
- `agent.effort.inherited`: a dispatch rule sets `model` but inherits the level, which was chosen for another model. Set `effort` in the rule, or `null` to send none.

## `mcp_config`

The key names a JSON file with MCP servers for the agent. All three kinds read it. A relative path starts at the directory of `WORKFLOW.md`.

At the start of each attempt, Sortie merges the file with its own tool server. Which servers reach a local or a remote session, and which files are refused, is in [Servers of the operator](../agents/tools.md#servers-of-the-operator-mcp_config). A refused file fails the attempt with `mcp config generation` in the error. `sortie validate` does not open the file.

Each runtime receives the servers in its own form:

| Kind | Form |
| --- | --- |
| `claude-code` | A file derived from the merged copy, given to `--mcp-config`; inline on an SSH worker |
| `codex` | One `-c mcp_servers.<name>=<table>` argument per server |
| `agent-client-protocol` | In the request that opens the session |

- **Codex** gets every tool of these servers approved in advance. Its approval policy `never` would otherwise refuse each tool that asks.
- **Codex** receives the `env` values of a stdio server through its own environment. A name stays on the command line only when the environment already holds it with another value, or when servers declare it with different values. Sortie then logs a warning with the server and the variable.

## `claude-code`

Sortie runs `claude -p --output-format stream-json --verbose` once per turn and turns the keys into arguments.

```yaml
claude-code:
  permission_mode: bypassPermissions
  model: claude-sonnet-4-6
  fallback_model: claude-haiku-4-5
  max_turns: 50
  max_budget_usd: 5
  effort: high
  allowed_tools: "Read Edit Bash(git diff *)"
  disallowed_tools: WebFetch
  system_prompt: Prefer table-driven tests.
  mcp_config: ./mcp-servers.json
```

| Key | Type | Default | Values | Effect |
| --- | --- | --- | --- | --- |
| `permission_mode` | string | none | `bypassPermissions` | `--permission-mode`; without it, `--dangerously-skip-permissions`. |
| `model` | string | none | Alias such as `sonnet`, or a full name | `--model`. |
| `fallback_model` | string | none | One model, or several with commas | `--fallback-model`; see [below](#fallback_model). |
| `max_turns` | integer | none | above `0` | `--max-turns`: the turns Claude Code takes inside one turn of Sortie. |
| `max_budget_usd` | number | none | above `0` | `--max-budget-usd`: the spend limit of one turn of Sortie. |
| `effort` | string | none | `low`, `medium`, `high`, `xhigh`, `max`, `ultracode` | `--effort` on each turn. |
| `allowed_tools` | string | none | Tools separated by commas or spaces | `--allowedTools`: tools that run without a permission prompt. |
| `disallowed_tools` | string | none | Tools separated by commas or spaces | `--disallowedTools`: tools that are denied. |
| `system_prompt` | string | none | Text | `--append-system-prompt`: added to the built-in system prompt. |
| `mcp_config` | string | none | Path | See [`mcp_config`](#mcp_config). |
| `session_persistence` | boolean | `true` | `true` | `false` is refused; see [below](#permission_mode-and-session_persistence). |

Apart from the two keys that are refused, Sortie does not judge a value. A zero or negative limit is not sent.

- **`max_turns` is not `agent.max_turns`.** The latter limits how many turns Sortie runs in a session. The two usually need different values.
- **`max_budget_usd` starts again on each turn.** A session can therefore spend up to this value times `agent.max_turns`. Limits that Sortie itself enforces are in [Spend ceilings](../orchestration/spend-ceilings.md).
- **Scoped tool rules** such as `Bash(git diff *)` work in both lists. In `disallowed_tools`, a bare name removes the tool from the model's view, and a scoped rule denies only matching calls.
- **`system_prompt`** is not part of the first request of the credential check, which uses a short prompt of its own. A [second try with the full context](../agents/credential-verification.md#second-try-with-the-full-context) includes it.

### `permission_mode` and `session_persistence`

Both are checked before a run, because one wrong value would break an unattended run:

- **`permission_mode`** other than `bypassPermissions` fails the check `claude-code.permission_mode.interactive`. In another mode, the agent can stop and ask for approval, and nobody is there to answer. The check is a list of accepted modes, so a mode that Claude Code adds later is refused until somebody has established what it does.
- **`session_persistence: false`** fails the check `agent.kind.session_resume`. Sortie continues a session with `--resume`, and that reads the session file which this setting prevents. Only the first turn of a new session works without it.

### `effort`

Which levels exist depends on the model. `ultracode` starts the session at `xhigh` with ultracode enabled.

- A set key outranks `CLAUDE_CODE_EFFORT_LEVEL`: Sortie removes that variable from each launch of the session, also over SSH. With the key unset, the variable stays in effect.
- A name that Claude Code does not know, `auto` included, runs at the default level of the model, and Sortie logs the warning.
- A level that the model lacks runs at the highest level below it that the model has. A model without levels runs with none. Nothing reports either case.

### `fallback_model`

Claude Code switches to the fallback when the primary model is overloaded, unavailable, or answers with another server error that cannot be retried. Errors of authentication, billing, rate limit, request size, and transport never cause a switch.

The switch lasts for the current turn, and the next one starts on the primary model again. Claude Code uses at most three models of the chain, without duplicates, and ignores the rest.

## `codex`

Sortie starts `codex app-server` once per session, keeps it running across turns, and sends the keys in its requests `thread/start` and `turn/start`.

```yaml
codex:
  model: gpt-5.4
  effort: medium
  approval_policy: never
  thread_sandbox: workspaceWrite
  turn_sandbox_policy:
    networkAccess: true
  personality: concise
  mcp_config: ./mcp-servers.json
```

| Key | Type | Default | Values | Effect |
| --- | --- | --- | --- | --- |
| `model` | string | none | Model name | `model` of a new thread and of each turn. |
| `effort` | string | none | The model's level, for example `low` or `high` | `effort` of each turn; overrides `model_reasoning_effort`. |
| `approval_policy` | string | `never` | `never` | `approvalPolicy` of a new thread. |
| `thread_sandbox` | string | `workspaceWrite` | `workspaceWrite`, `readOnly`, `dangerFullAccess`, `externalSandbox` | The sandbox of the thread and the turns. |
| `turn_sandbox_policy` | map | none | Keys of Codex's `sandboxPolicy` | Changes single keys of the turn's sandbox. |
| `personality` | string | none | Preset name | `personality` of a new thread. |
| `mcp_config` | string | none | Path | See [`mcp_config`](#mcp_config). |

**Approval.** A value other than `never` fails the check `codex.approval_policy.interactive`, because nobody is there to answer. Codex also accepts an object with a `granular` member. Sortie reads the key as a string only, so an object is a wrong type.

**Sandbox.** With the default `workspaceWrite` and without `turn_sandbox_policy`, the agent writes only inside the workspace (`writableRoots`) and has no network (`networkAccess: false`). With another `thread_sandbox`, Sortie sends the same two keys, and Codex decides what they mean for that type. They do not confine `dangerFullAccess`.

A key in `turn_sandbox_policy` replaces the default key of the same name, `writableRoots` included. The policy is sent on the first turn of a session, and on each later turn when the key is set. Sortie does not check the value of `thread_sandbox`.

The credential check always runs in a read-only sandbox. Like `system_prompt` of Claude Code, `personality` is sent there only on a second try.

## Another agent kind

A block for a further kind works the same way: Sortie passes the whole block to the adapter registered under that name.

```yaml
my-custom-adapter:
  option_one: value
  option_two: true
```

Writing an adapter is described in [Adding an agent adapter](../contributing/adding-an-agent-adapter.md).
