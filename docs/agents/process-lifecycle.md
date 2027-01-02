# Agent process lifecycle

This page describes how Sortie launches an agent process, reads its output, stops it, and cleans up what it leaves behind. The rules exist so that a stopped run leaves no process, a slow or stuck descendant cannot hold a run, and Sortie never signals a process that is not its own.

They apply to the kinds that launch a command: `claude-code`, `codex`, and `agent-client-protocol`. For a remote launch they apply to the local `ssh` client, and [ssh-workers.md](ssh-workers.md) describes the remote side. What the end of a process means for the turn is in [How a turn's outcome is decided](adapter-contract.md#how-a-turns-outcome-is-decided).

## The agent command

Sortie launches the command written for the session's own kind, or else the default command of that kind. `agent.command` is the command of the default agent kind. The setting is in [agent-settings.md](../configuration/agent-settings.md).

| Form | Local launch | Launch over SSH |
| --- | --- | --- |
| String | Split on whitespace. The first word is the executable. | Passed to the remote shell as written |
| List | Element zero is the executable, whitespace included. Nothing is split, expanded, or quoted. | Each element is quoted as one word |

- A local launch starts the executable directly, without a shell. The remaining words or elements come before the arguments that the adapter adds.
- A name without a path separator is looked up on `PATH`. A name with one is used as given.
- A command that is empty or only whitespace, or whose executable is not found locally, fails the start with `agent_not_found`. The message is `agent command is empty or whitespace-only`, or names the executable that was not found.
- One shared resolver reads both forms for every launch, the credential check included.

`agent-client-protocol` appends the elements of `agent-client-protocol.args` to the command on every launch, local and remote. Each element is one argument, taken as written: no splitting, no `~`, and no `$VAR`. Sortie does not interpret them, so only the runtime can report a misspelled switch.

`sortie validate` refuses a reachable kind that launches a command but has neither a command of its own nor a default. The check is `agent.command`.

## Environment and working directory

The working directory is the workspace. Its path is verified when the session start resolves the command, and again immediately before each launch. A remote `agent-client-protocol` session skips the second check when it launches the agent. A path that is missing, a symbolic link, or not a directory fails with `invalid_workspace_cwd`.

A local agent receives Sortie's own environment with these changes:

- `PWD` names the verified workspace path.
- Variables that the kind's settings define, such as `agent-client-protocol.env`, replace inherited ones of the same name.
- Variables for the headers of configured HTTP tool servers are added, and so is a variable that [reduces the credential check](credential-verification.md#reductions-for-protocol-runtimes).
- Variables that the session withholds are removed. `claude-code` withholds `CLAUDE_CODE_EFFORT_LEVEL` when `effort` is set.

Standard output and standard error are separate streams.

## Process group and Job Object

Each agent process runs in a process group of its own, so that Sortie can stop it together with its descendants.

On Windows the process also belongs to a Job Object, which ends the whole tree if Sortie crashes. The order of the launch guarantees that nothing runs outside the job:

1. The process starts suspended, in a new process group.
2. It is assigned to the Job Object. If this fails, Sortie logs `process group assignment failed` and continues without the job.
3. It is resumed.

If the launch is already cancelled when step 3 is reached, the process is ended without having run, and the turn or session start is reported as cancelled. An auxiliary launch that is refused this way fails with the ended time limit as its cause. If the resume itself fails, the process is ended and the launch is a failed start, logged as `process resume failed`, whatever time limit passes during the resume.

## Stopping an agent

`StopSession` and the cancellation of a run stop the agent in stages. For `claude-code`, the cancellation of a single turn does too.

When only the turn is cancelled, for example at its time limit, `codex` and `agent-client-protocol` do not signal the process. They ask the runtime to interrupt the turn and wait up to `agent.read_timeout_ms` for its answer. `StopSession` stops the process afterwards.

The stages are:

1. **Graceful.** Sortie signals the process group: `SIGTERM` on POSIX, `CTRL_BREAK_EVENT` on Windows.
2. **Forced.** When `agent.stop_grace_ms` has passed, or an earlier deadline of the caller, Sortie ends the whole tree: `SIGKILL` to the group on POSIX, termination of the Job Object on Windows. The call is repeated until nothing is left or 2 seconds have passed.

When `StopSession` has to force the end, the log says `agent did not exit inside the graceful period and was force-terminated`, with the `outcome` `grace elapsed` or `caller deadline`.

`agent-client-protocol` first uses part of the grace period to answer open requests and, when the runtime advertised a method for it, to close the session through the protocol. Each step is bounded by half of the grace, or of what remains of it, so neither extends the stop.

On a remote launch the signal reaches only the `ssh` client. The remote shell then [stops the agent on its host](ssh-workers.md#stopping-a-remote-agent).

### A stop never reaches another process

An operating system can give the number of an ended process to a new one. Each termination therefore MUST act only on the process group or Job Object of its own launch:

- On POSIX, Sortie signals the group by number only while the agent process is not yet reaped, because that keeps the number reserved. No signal follows the reap.
- On Windows, Sortie ends a job only through a handle that belongs to the launch. It sends the console signal only while it holds a handle to the agent process.
- The forced stage is prepared when the stop begins and runs later. It does nothing if the launch has ended in the meantime. On Windows it keeps a handle of its own to the job until it is done.

### When an exit counts as cancelled

A launch is cancelled only if a stop began while the agent process was still running. If the process had already exited, its own exit status decides, however long the wait for its output lasted. A start that is refused because of an existing cancellation is a cancellation. Any other failed start is a failed start.

## Reaping and leftover processes

Every launch is reaped, and every reap also ends what the process left behind, whether or not Sortie asked it to stop.

- On POSIX, Sortie waits until the agent process has exited, sends `SIGKILL` to the group until no other member is alive, and only then reaps the process. If it cannot observe the exit, it sends nothing and logs the warning below.
- On Windows, Sortie reaps the process first and then ends the remaining members of the Job Object.

Both repeat for at most 2 seconds. If a process is still alive after that, or the membership cannot be read, the log says `subprocess group termination failed after the launch returned`. A process may then have survived. A Windows launch without a Job Object ends only the direct process, not its descendants.

## Reading and writing the agent's streams

Sortie owns the read ends of both output pipes, and reaping does not wait for the readers. A descendant that inherited a pipe and outlives the agent can therefore not hold up the reap, the cleanup, or the result of the turn.

- After the reap, a wait for standard output or standard error lasts at most 5 seconds. Output that was already read is kept.
- A reader that is given up loses what the process writes after that. Sortie logs a warning with `drain_bound`.
- Giving up on standard output is not a read failure: the exit status still decides the turn. But if the runtime's final report was in the lost part, the turn is judged without it.
- Collected standard error ends with a marker when its collection was given up.

`codex` and `agent-client-protocol` answer requests over standard output, and for them more rules hold:

- The reader never waits for the code that handles messages. A response that the adapter waits for is handed over as soon as it is read. Every other message is queued in order, without a size limit and without loss.
- The output is read at every moment while the runtime lives, also between turns and during the handshake. A message outside a turn is processed, and each request of the runtime gets exactly one reply.
- A send returns when the line is queued, not when the runtime has read it. The caller bounds the wait for a response.
- When the runtime has been reaped and its output does not end within 5 seconds, Sortie closes the stream, so that a handshake or turn cannot wait forever.

The longest line that Sortie accepts on standard output is 10 MiB for `claude-code` and `agent-client-protocol`, and 1 MiB for `codex`. A longer line ends the reading.

## A runtime that exits before it responds

A runtime that exits by itself before it responds fails with the message `the agent runtime exited before responding`, its exit status, and the end of its standard error. The text is at most 8,192 bytes, and [secrets in it are masked](../security.md). The error kind is `port_exit`.

What counts as a response depends on the session model:

- **One process per session** (`codex`, `agent-client-protocol`): the answer to the startup handshake. An exit before it fails the start.
- **One process per turn** (`claude-code`): a line on standard output that the adapter accepts as its output. A line that it cannot decode is not a response. An exit before any accepted line fails the turn, whatever the exit status.

These exits are never reported this way: one that Sortie caused, and an [SSH connection failure](ssh-workers.md#when-a-remote-launch-fails). The report is never treated as a credential refusal.

## How a turn with its own process ends

For a kind with one process per turn, the first case that applies decides:

1. Sortie stopped the process while it ran: cancelled.
2. The adapter ended the turn because of something in the output: failed, with the kind and message that the adapter gives. Later lines are not parsed.
3. The first-event deadline passed: failed with `response_timeout`.
4. Reading standard output failed: failed with `port_exit`.
5. A remote launch lost its SSH connection, and the runtime had not reported an outcome: failed with `port_exit`.
6. The process exited before it responded: the report above.
7. Exit status 127: failed with `agent_not_found`.
8. Otherwise the runtime's report and exit decide.

Cases 2, 3, and 4 stop a process that is still running with the same stages as any other stop. If Sortie's own stop began before one of them, the turn is cancelled.

The first-event deadline is an option of the shared code, and `claude-code` does not set it. It runs only while the process runs. A line that the adapter rejects restarts it at the full value, and an accepted line or the reap ends it.

### Usage is settled last

Once the process is reaped and its standard error is collected, the adapter settles the [usage of the turn](usage-accounting.md). This happens once for each started turn except in case 2, so a cancelled or failed turn also reports what the runtime had recorded. A turn that never started settles nothing. Settling is not cut short by the cancellation of the turn, and the adapter sets its own time limit.

On a remote launch that Sortie stopped, settling first [waits for the remote agent](ssh-workers.md#the-turn-waits-for-the-remote-agent), because it may read files that the agent still writes.

## Auxiliary launches

An adapter can start a short process to get an answer, such as a runtime command that reports usage. It follows the same rules for ownership, cleanup, and output. A descendant that holds its output open delays it by at most the 5 seconds above, and the exit status still decides whether the launch succeeded. A caller that needs the whole output, such as a read of the runtime's records, treats output that was cut off as a failed read.

Over SSH, an auxiliary launch runs on the session's host, in the workspace. The usual time limit is twice `agent.read_timeout_ms`, at most 30 seconds.

## How long a stop can take

The sums are for the default `agent.stop_grace_ms` of 5 seconds:

| Launch | Parts | Sum |
| --- | --- | --- |
| Turn of `claude-code` | Grace, 5 s for standard output, 5 s for standard error | 15 s |
| Session of `codex` | Grace, 2 s for the exit after the forced stop, 2 s for the reader, 5 s for standard error | 14 s |
| Session of `agent-client-protocol` | Grace, 5 s for standard error, 5 s for the reap, 5 s more if standard error is still open | 20 s |
| Auxiliary launch | Its own limit, grace if it passes that limit, 2 s for leftovers, 5 s for its output | varies |

Ending leftover processes can add up to 2 seconds to each stop of a turn or session. A remote `claude-code` turn can also add the wait for the remote agent. The worker gives `StopSession` the grace period plus 15 seconds.
