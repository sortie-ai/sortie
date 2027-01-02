# Settings of `agent-client-protocol`

This kind runs any agent that speaks the Agent Client Protocol, such as Copilot CLI, OpenCode, Gemini CLI, or Kiro CLI. `agent.command` names the runtime, and the block `agent-client-protocol` holds the rest.

The rules for the blocks of all kinds also hold here: which block a run uses, `$VAR`, wrong types, and the order of sources for `model` and `effort`. They are in [Settings of an agent kind](agent-kind-settings.md). How the kind and its runtimes behave is in the [adapter notes](../agent-client-protocol-adapter-notes.md).

```yaml
agent:
  kind: agent-client-protocol
  command: copilot --acp
agent-client-protocol:
  model: claude-sonnet-4.6
  args: ["--deny-tool", "shell(git push)"]
  permissions: approve-all
  mcp_config: ./mcp-servers.json
```

The kind has no default command. If a rule selects it while another kind is the default, it would launch nothing, and the check `agent.command` fails; see [`command`](agent-settings.md#command).

| Key | Type | Default | Values | Effect |
| --- | --- | --- | --- | --- |
| `model` | string | none | The runtime's model id | Sets the model of the session. |
| `effort` | string | none | The runtime's level name | Sets the reasoning level of the session. |
| `config_options` | map of strings | none | Option id to value id | Sets other options of the session. |
| `args` | list of strings | none | No empty element | Arguments added to `agent.command`. |
| `env` | map of strings | none | Variable name to value | Variables of the runtime. |
| `permissions` | string | `deny-all` | `deny-all`, `approve-all` | The answer to a permission request. |
| `mcp_config` | string | none | Path | See [`mcp_config`](agent-kind-settings.md#mcp_config). |

An empty value is allowed in `env`. An empty map or list equals an absent key, except in a dispatch rule, where it clears the inherited one.

## `args`

The elements follow the command on each launch, local or over SSH, the credential check included. Use them for tool rules and for anything a runtime takes only at launch. A switch that all rules share can stay in `agent.command`; one that a rule changes belongs here.

Each element is one argument, and Sortie never interprets it. Over SSH it reaches the remote shell as one word, whether `agent.command` is a string or a list.

Do not put a secret into `args`. Sortie masks nothing there except the user part of a URL.

`sortie validate` reports an empty element under `agent-client-protocol.args.empty_element`.

## `env`

Sortie sets these variables for the runtime on each launch: local, Windows, and SSH. This is the way to configure a runtime that reads its settings from a variable and has no switch for them.

```yaml
agent-client-protocol:
  env:
    OPENCODE_DISABLE_AUTOUPDATE: "true"
```

- **Local.** An entry replaces the inherited variable of the same name, on Windows whatever its letter case. Variables that Sortie adds for the launch come after it.
- **SSH.** The map travels on the standard input of the session, never on a command line. It does so whatever `worker.ssh_pass_env` and `worker.ssh_disallow_pass_env` list, and wins over a variable passed under the same name.
- **Dispatch rule.** The rule's map replaces the whole top-level map, so it repeats the entries it keeps.

Sortie never logs a value. Still, a secret does not belong in the workflow file. Locally the runtime inherits it from the environment of Sortie, and [`worker.ssh_pass_env`](../agents/ssh-workers.md) carries its name to an SSH worker.

A name that is not a valid variable name, or that the SSH transport reserves, is reported under `agent-client-protocol.env.invalid_name`. Messages name the key, never the value.

For OpenCode, `OPENCODE_CONFIG_CONTENT` carries a whole configuration document. Sortie adds a switch that turns off the generation of session titles, unless your document keeps it on, and, for the credential check, [a rule that denies every tool](../agents/credential-verification.md#reductions-for-protocol-runtimes). It keeps your other entries. An `env` program in `agent.command` that sets the variable replaces both. OpenCode replaces `{env:NAME}` in the document with a variable of its environment, so a secret need not stand in it. See the [OpenCode notes](../opencode-adapter-notes.md#the-configuration-document).

## `permissions`

A runtime can ask for permission before it calls a tool.

- **`deny-all`** refuses each request.
- **`approve-all`** approves a request once if it offers exactly one option to allow the call once. It refuses a request with none or several such options. It never picks the option that the runtime would remember.

Neither value changes what the runtime's own configuration denies, because no request is raised for that. Neither answers a question that the runtime sends for a person: it ends the run. OpenCode sends none, because it cancels its own question, and the model goes on.

A refusal can still end the turn. OpenCode cancels its turn when a call that the model made directly is refused, and Sortie records the turn as `turn_failed`. See the [OpenCode notes](../opencode-adapter-notes.md).

Another string is reported under `agent-client-protocol.permissions.invalid_value`. How a refusal affects a turn is in [Permission requests](../agents/adapter-contract.md#permission-requests-and-requests-for-a-person).

## Options of a session: `config_options`, `model`, `effort`

These keys set options that the runtime lists when a session opens. Sortie sets them once per session, before the first prompt, also for a continued session and for the credential check.

The order is fixed. The entries of `config_options` go first, then `model`, then `effort`. An entry can select a named agent with a model of its own, and the model decides which levels exist. Each answer of the runtime brings a new list of options, and the next value is checked against that list.

- **`model`** goes to the first option that the runtime lists in the protocol's category `model`, whatever its id. It outranks the model of a named agent, and a model switch in `args` or `agent.command`. It also names the model that a [usage limit hold](../orchestration/usage-limit-hold.md) stops.
- **`effort`** goes to the first option in the category `thought_level`. It outranks a reasoning switch on the command line.
- **`config_options`** reaches an option by its exact id, in the order the runtime lists the options. It never sets an option of the two categories above, so that the model and the level each have one place. It cannot set an on/off option either.

Ids and values are the runtime's own, and Sortie has no table of them. It sends a value only when the option offers exactly that value.

Use a switch in `args` or `agent.command` for a runtime that lists no such option, for example `--effort high` after `kiro-cli acp -a`.

## A model that is not applied

A session that silently ran another model would report a wrong cost and hold the wrong model at a usage limit. Therefore the session start fails when the runtime lists a model option and the configured model is not confirmed. The attempt fails with it, and the [retry rules](../orchestration/retry-and-backoff.md) apply.

| What happened | Error kind | Message, after `agent-client-protocol.model "<model>"` |
| --- | --- | --- |
| The option does not offer the id; nothing is sent | `response_error` | `is not offered by the agent's model option "<id>", which offers <values>` |
| The runtime refused | `response_error` | `was refused by the agent with error <code>: <text>` |
| No answer within `agent.read_timeout_ms` | `response_timeout` | `got no answer from the agent within <ms> ms` |
| The answer shows another model | `response_error` | `was not applied, because the agent reports "<current>" as its current model` |
| The answer does not list the option | `response_error` | `was not applied, because the agent's answer lists no current model` |

A long list of offered values is cut in the message.

A runtime that lists no model option is no failure. The session runs the model that its launch selects, and the log gets one warning, `model not applied by the agent`, with `reason` `no_option`. Set the same id through a switch in `args` then.

## `effort` and `config_options` that are not applied

Here the session starts anyway, at the value the runtime holds, and each value gets one warning. An entry logs `session option not applied by the agent` with `agent_kind`, `option`, and `value`. The level logs `reasoning level not applied by the agent` with `agent_kind` and `effort`, and with `option` unless the reason is `no_option`. Both carry `reason` and one more attribute:

| `reason` | Meaning | Attribute |
| --- | --- | --- |
| `no_option` | The session lists no option under the id, or none for the level | `advertised`: the ids an entry can set |
| `not_offered` | The option does not offer the value | `offered` |
| `rejected` | The runtime refused | `agent_error` |
| `no_answer` | No answer within `agent.read_timeout_ms` | `read_timeout_ms` |
| `other_value` | The runtime reports another value afterwards | `current` |

After `no_answer`, a slow runtime can still apply the value later, because Sortie cannot withdraw the request. A lost connection fails the start, as at any other step.

## What a continued session keeps

An option that no key names keeps the value the runtime holds, which an earlier session can have set. Removing a key does not reset it. To return to a default, set the default value explicitly, for example `agent: ""` under `config_options` for Copilot CLI.

When a continued session opens, the log names what it holds, at level `INFO`:

| Message | Logged when |
| --- | --- |
| `continued session keeps the agent's model` | `model` is unset and the runtime lists a current model |
| `continued session keeps the agent's reasoning level` | `effort` is unset and the runtime lists a current level |
| `continued session keeps the agent's session option` | No entry names the option, it has a value, and its category begins with `_`, which marks it as the runtime's own |

Options of other categories always hold a value and are not logged.
