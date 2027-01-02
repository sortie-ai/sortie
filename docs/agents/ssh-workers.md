# SSH workers: the `worker` block

With the `worker` block, one Sortie process runs its agents on remote hosts over SSH. Polling, claims, retries, hooks, and the store stay on Sortie's host. Only the agent, and the short commands that its adapter needs, run on the remote host, and Sortie speaks with it over the SSH connection. Without hosts in `worker.ssh_hosts`, all agents run locally.

```yaml
worker:
  ssh_hosts:
    - build01.internal
    - build02.internal
  max_concurrent_agents_per_host: 2
  ssh_strict_host_key_checking: accept-new
  ssh_pass_env:
    - EXAMPLE_API_KEY
  ssh_disallow_pass_env:
    - GITHUB_TOKEN
```

## Settings

No key has an environment override. Sortie reads the block again at each poll tick. A change applies to sessions that are dispatched after it, and a running session keeps what it started with.

| Key | Type | Default | Values | Effect |
| --- | --- | --- | --- | --- |
| `worker.ssh_hosts` | list of strings | none | SSH destinations | The hosts that run agents. |
| `worker.max_concurrent_agents_per_host` | integer | none (no cap) | 1 or more | How many sessions one host runs at once. |
| `worker.ssh_strict_host_key_checking` | string | `accept-new` | `accept-new`, `yes`, `no` | The `StrictHostKeyChecking` option of `ssh`. |
| `worker.ssh_pass_env` | list of strings | none | Variable names | Variables to carry from Sortie's environment to the agent. |
| `worker.ssh_disallow_pass_env` | list of strings | none | Variable names | Variables that Sortie never carries from its own environment. |

### Values that Sortie ignores

A wrong value in this block does not stop Sortie, and `sortie validate` does not report it as an error:

- An `ssh_hosts` value that is not a list gives no hosts, so agents run locally. Empty entries and duplicates are dropped. None of this is logged, except for the start warning below.
- A cap that is not a positive integer, a quoted number included, means no cap. This is not logged either.
- An unknown host key value falls back to `accept-new`, with the warning `rejected unrecognized ssh_strict_host_key_checking value`.
- An entry of a name list that is not a valid variable name is skipped, with a warning that gives its position.
- An entry written as `$VAR` is skipped, with a warning that gives its position and never its value. The lists take names literally, and such an entry holds the value of the variable.

The warnings appear in the log of a run and in the output of `sortie --dry-run`. At start, Sortie also warns when the cap or a name list is set without any host.

Use `yes` when `known_hosts` is filled by configuration management. Use `no` only in isolated test environments.

## Choosing a host

A new run goes to the host with the fewest sessions. A tie goes to the host that comes first in the list. Hosts at their cap are skipped.

A retry or a follow-up run prefers the host of its previous run, if that host is still in the list and below its cap. Otherwise it goes to another host by the rule above. Sortie does not remember the previous host across a restart.

When every host is at its cap, the run waits. Sortie never falls back to local execution. The issue is then [held](../orchestration/polling-and-selection.md) with the reason `ssh_hosts_full`, and a waiting [retry](../orchestration/retry-and-backoff.md) has the error `no available SSH hosts`.

A run stays on one host, with one workspace, for all of its turns. If the host fails, the run fails and a retry starts. There is no failover within a run. A host that is removed from the list gets no new run, and its running sessions continue.

Sortie does not test hosts in advance. An unreachable host fails each run that is sent to it.

## Workspaces and hooks

The workspace has the same absolute path on both hosts:

- On Sortie's host, Sortie creates and validates the [workspace](../orchestration/workspaces.md), runs the hooks there, and keeps its session files in it.
- On the remote host, the agent works in the directory with that path. Sortie does not create it. A hook has to, and the remote host enforces the file permissions.

If the directory is missing on the remote host, no part of the agent command runs, also when the command contains `||` or `;`. A path with spaces, quotes, or `$` is used as written.

Sortie copies nothing back. It reads the `.sortie/` files of the agent, [inspects the workspace for evidence of work](../orchestration/handoff.md#evidence-of-work), and runs [self-review](../orchestration/self-review.md#agents-on-an-ssh-host) in the directory on its own host. What the agent did on the remote host counts there only when both hosts share the directory, or when a hook copies it back in time. `after_run` is in time for [`scm.json`](workspace-files.md#when-sortie-reads-scmjson) and the evidence, but too late for the [status file](status-file.md) and self-review.

The hooks `after_create`, `before_run`, and `after_run` receive the host in `SORTIE_SSH_HOST`. `before_remove` does not receive it, so it cannot use this variable to delete the remote directory.

```bash
# after_create: clone the repository on the remote host
ssh "$SORTIE_SSH_HOST" "git clone https://repo.example.com/project.git \"$SORTIE_WORKSPACE\""

# before_run: install dependencies on the remote host
ssh "$SORTIE_SSH_HOST" "cd \"$SORTIE_WORKSPACE\" && npm install"

# after_run: collect a file from the remote host
scp "$SORTIE_SSH_HOST:\"$SORTIE_WORKSPACE\"/coverage.out" ./artifacts/
```

These lines are excerpts of hooks. The settings are in [hooks.md](../configuration/hooks.md).

## Requirements of a remote host

| Requirement | Needed for | If it is missing |
| --- | --- | --- |
| Key-based SSH login | Every launch | The launch fails, because Sortie never answers a prompt |
| POSIX-compatible login shell with `sleep` | Every launch | The agent cannot be supervised |
| The agent executable and its login or credential | Every launch | The run fails |
| `dd` | A launch that carries a variable or delivers Sortie's tools | The launch fails |
| `flock` | The wait for a stopped agent | A stopped `claude-code` turn does not wait |
| `ps` | Ending what an agent leaves behind | Leftover processes stay |
| Remote port forwarding | Sortie's tools | The session runs without them |

- Every remote OpenCode launch carries a variable, and so does an `agent-client-protocol` launch whose `env` sets one. Both need `dd`. Without it, the error contains `sortie: dd is required on the remote host to receive environment variables`.
- Port forwarding needs `AllowTcpForwarding` set to `yes` or `remote`, no `DisableForwarding`, and no `restrict` or `no-port-forwarding` on the key.
- Each host also needs the tools and repository access that the work itself needs. Hosts that differ give different results.

Sortie's own host needs the `ssh` program. Without it, the start fails with `agent_not_found`.

## How the command reaches the remote shell

[The agent command](process-lifecycle.md#the-agent-command) can be a string or a list. A string goes to the remote shell unchanged: Sortie neither splits it nor looks up its first word, so a setup step such as `. ./env.sh && claude` works. A list is quoted element by element, so the remote shell expands nothing in it.

Each argument that a kind adds reaches the agent as one word that the shell neither splits nor expands. This includes a prompt and the elements of `agent-client-protocol.args`. The arguments go to the end of a string command: past blanks and newlines at its end, and before a single `;` or `&` that ends it. A command written as a YAML block scalar therefore works. The runtime therefore has to be the last command of the string.

### SSH options

| Option | Value |
| --- | --- |
| `StrictHostKeyChecking` | The configured value |
| `BatchMode` | `yes` |
| `ConnectTimeout` | `30` |
| `ServerAliveInterval` | `15` |
| `ServerAliveCountMax` | `3` |
| `ControlPath` | `none` |

`ControlPath=none` turns connection sharing off, also when the operator's `ssh_config` enables `ControlMaster`. A shared connection would outlive the launch, and the remote host would not notice the end.

A launch that delivers Sortie's tools adds `ExitOnForwardFailure=no`, `LogLevel=INFO`, and a remote forward of a loopback port that the remote host chooses.

## Environment variables of a remote agent

A remote agent gets its environment from the remote host. From Sortie's own environment it gets only:

- The variables that the agent kind declares as its credential. For `claude-code` these are `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_API_KEY`, and `CLAUDE_CODE_OAUTH_TOKEN`. The other built-in kinds declare none.
- The credential variables of a [retired kind](adapter-contract.md#deprecated-and-retired-kinds), when the configuration was converted from it.
- The variables named in `worker.ssh_pass_env`.

A name in `worker.ssh_disallow_pass_env` is not carried, whichever source names it. A carried variable overrides a value or login on the remote host.

A variable that is unset, empty, or only whitespace in Sortie's environment is not carried. For a name in `worker.ssh_pass_env`, Sortie logs a warning in that case, and also when `worker.ssh_disallow_pass_env` names it too. A credential variable that only the kind names is skipped without a warning.

Neither list affects a local launch.

### Variables that the lists do not control

- A variable that the workflow sets in `agent-client-protocol.env` is carried as written, an empty value included.
- A setting that a kind computes for its runtime is carried. It wins over a variable of the same name.
- With Sortie's tools, a launch carries `SORTIE_TOOL_SERVER_BEARER`, and a `SORTIE_MCP_HEADER_<key>` variable for each header of an HTTP tool server in `mcp_config`. An `agent-client-protocol` runtime gets these values inside the request that creates its session instead.
- A variable that the session [withholds](process-lifecycle.md#environment-and-working-directory) is never carried, even when `worker.ssh_pass_env` names it. The remote shell also unsets it before the agent starts.
- `codex` can sign in during its startup protocol. When its app server reports no account, Sortie sends the value of `CODEX_API_KEY` from its own environment as a protocol message, not as a variable. To prevent this, remove the variable from Sortie's environment or sign in on the host.

### Keeping the login of the remote host

A carried credential takes precedence over a login that is stored on the host. If Sortie's environment sets `ANTHROPIC_API_KEY` for another purpose while the hosts sign in on their own, name the variable in `worker.ssh_disallow_pass_env`.

### What is exposed

- A carried value travels on the standard input of the connection, ahead of the agent's own input. It is never part of a command line, so no process list shows it on either host.
- If the values arrive incomplete, the launch fails and the agent does not start without them.
- On the remote host, the value is in the environment of the agent. That account and root can read it, as on a local launch.
- The bearer authorizes only the tool server of its own session and is void when the session ends.
- The local `ssh` process has Sortie's whole environment. A variable that `SendEnv` in the operator's `ssh_config` names, and that the server accepts, is sent by `ssh` itself. Sortie cannot prevent this. Remove the `SendEnv` entry if the variable must not reach the host.

## Stopping a remote agent

The SSH server sends no signal to the agent when the connection ends, and an agent that waits for its model would not notice. The remote shell therefore supervises it and checks once per second whether the connection still exists.

When the connection is gone, whether Sortie ended it or the network dropped it, the remote shell:

1. Sends `SIGTERM` to the process group of the session.
2. Waits for the agent for up to `agent.stop_grace_ms`, rounded up to whole seconds.
3. Sends `SIGKILL` to the group.

Every stop that ends the local `ssh` client uses this path: a cancelled or timed-out `claude-code` turn, a session stop, and the cancellation of a run, a shutdown included. The agent also sees the end of its standard input and may exit by itself within that time.

When the agent exits on its own, the remote shell sends `SIGTERM` to the rest of the group, such as a background fetch. It does not follow with `SIGKILL`, so a process that ignores `SIGTERM` stays. A process that moved to another process group is not reached in either case.

### The turn waits for the remote agent

A stopped `claude-code` turn is not over when the local `ssh` client ends. Sortie waits on a second connection until the remote agent and all its descendants have exited, so that the [usage of the turn](usage-accounting.md) is read after the agent has stopped writing.

The wait lasts at most one second plus the rounded grace period. If that passes, the log says `remote agent exit not confirmed inside the teardown bound`. There is no wait when the host lacks `flock` or cannot be reached.

`codex` and `agent-client-protocol` keep one process for the whole session and do not use this wait.

## Sortie's tools in a remote session

Sortie's tool server stays on Sortie's host. The agent reaches it through a reverse forward on its own SSH connection. Each start of a session that gets the tools opens one extra connection, which tests the forward before the first prompt.

A launch that delivers the tools also reads the outcome of its own forward from the standard error of the `ssh` client. Sortie holds back standard input until the outcome is known, so no byte reaches the agent before.

If the host refuses the forward, the session [runs without Sortie's tools](tools.md#a-session-without-sorties-tools). Which tool servers of the operator reach a remote agent is in [Servers of the operator](tools.md#servers-of-the-operator-mcp_config).

## When a remote launch fails

An `ssh` client that exits with status 255 counts as a connection failure, for example for an unreachable host, a refused login, or a rejected host key. The exception is a `claude-code` turn that had already reported its result. The run fails with the error kind `port_exit` and the message `ssh connection failed`, and is retried with backoff. OpenSSH reserves this status for itself, so an agent that exits with 255 looks the same.

If the connection works but the agent ends before it responds, the run fails with the [early-exit report](process-lifecycle.md#a-runtime-that-exits-before-it-responds). It quotes the remote standard error, for example a missing executable, a missing workspace, or a missing `dd`.

## Complete example

```yaml
---
tracker:
  kind: jira
  endpoint: https://example.atlassian.net
  api_key: $SORTIE_JIRA_API_KEY
  project: PROJ
  active_states:
    - To Do
    - In Progress
  terminal_states:
    - Done

agent:
  kind: claude-code
  max_sessions: 4
  max_turns: 10

workspace:
  root: /srv/sortie/workspaces

worker:
  ssh_hosts:
    - build01.internal
    - build02.internal
    - build03.internal
  max_concurrent_agents_per_host: 2

hooks:
  after_create: |
    ssh "$SORTIE_SSH_HOST" "mkdir -p \"$SORTIE_WORKSPACE\" && git clone https://repo.example.com/project.git \"$SORTIE_WORKSPACE\""
---
You are a software engineer. Fix the issue described below.

{{ .issue.title }}

{{ .issue.description }}
```
