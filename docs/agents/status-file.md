# Status file: how an agent tells Sortie to stop (`.sortie/status`)

`.sortie/status` is a text file that a coding agent writes into its workspace to say that another turn is pointless: it is blocked, its work is ready for a person, or nothing had to change. Sortie reads the file after a turn and ends the run instead of starting more turns. Without this signal Sortie sees only a turn that ended well and an issue that is still active, so it would run the agent again.

This document is the contract for both sides. Authors of agents and workflow templates implement the writing side, and Sortie implements the reading side. MUST, MUST NOT, SHOULD, and MAY have the meaning of RFC 2119.

The complete writing side is one shell command. It needs no SDK, no network, and no support for tool calls:

```sh
mkdir -p .sortie && echo "blocked" > .sortie/status
```

With a reason on the lines after the value:

```sh
mkdir -p .sortie && printf '%s\n' "blocked" "The ticket asks for both soft and hard delete of invoices." "Which one should the API expose?" > .sortie/status
```

## Status values

The first line of the file is the status. These values are recognized:

| Value | The agent states | Typical causes |
| --- | --- | --- |
| `blocked` | It cannot make progress without a person | Missing credentials or prerequisites, an ambiguous task, a dependency outside its scope, the same operation failing again and again |
| `needs-human-review` | Its work is complete and a person should look at it | A pull request is ready, the result holds a design decision, the agent has low confidence in its solution |
| `no-change-needed` | The requested outcome held before it began, and it changed nothing | The bug does not reproduce, the behavior exists already, an earlier run finished the task |

`no-change-needed` is wrong as soon as the agent did any work. None of the values belongs into normal productive work, because each of them ends the run.

## Where the agent writes the file

The path is `.sortie/status` in the workspace of the issue, which is the working directory of the agent. The absolute form is `<workspace.root>/<workspace key>/.sortie/status`. How the key is made from the issue identifier is in [workspaces.md](../orchestration/workspaces.md).

The agent MUST create the directory `.sortie` when it is absent. Sortie creates it too, before the agent session starts, together with the [other files of this directory](workspace-files.md).

Sortie reads the file on its own host. On an [SSH worker](ssh-workers.md) the agent writes on the remote host, in the directory of the same path, and Sortie copies nothing back. The signal therefore arrives only when both hosts share that directory. Without it, `blocked` stops nothing: the run uses its remaining turns, the issue is not parked, and no log record says so.

## Format

The file is plain UTF-8 text, and the whole file has a budget of 1024 bytes, the status line included. An agent MUST write one recognized value on the first line, alone, and MUST end that line with a line feed. If it gives a reason, the reason MUST stand on the following lines. The whole file MUST stay under 1024 bytes. Sortie reads no further than that, so the end of a longer reason is lost.

Sortie MUST parse the file as follows:

1. Read at most the first 1024 bytes, and note whether the file is longer.
2. Split at the first line feed (`0x0A`).
3. Trim white space at both ends of the first part. This covers tab, carriage return, and space, and also every other character that Unicode counts as white space. The result is the **status token**.
4. Compare the token with the recognized values, byte for byte. Sortie MUST NOT normalize case or spelling, so `Blocked` and `no_change_needed` are not recognized.
5. Take the bytes after the line feed, unchanged, as the **statement**. It is empty when the file has no line feed.

A file that starts with a byte order mark, or that is UTF-16, is not recognized.

An agent SHOULD write a temporary file and rename it into place, where its platform can. This is a recommendation only, because Sortie reads only after the turn, when the agent no longer writes.

## When Sortie reads the file

Sortie MUST read the file after each coding turn that completes, before it refreshes the issue state from the tracker and before it decides on another turn. A recognized value therefore saves that tracker request. Self-review has [reads of its own](#status-values-during-self-review).

A turn that fails, times out, or is cancelled is not followed by a read. Its run ends by the rules of [run-lifecycle.md](../orchestration/run-lifecycle.md), whatever the file says.

The last state wins. Only the content at the moment of the read counts: an agent that writes `blocked` and deletes or empties the file before the turn ends has signaled nothing. Sortie watches no file system events, so writing the file many times in a turn costs nothing.

## What a recognized value does

A recognized value is a **soft stop**. For each of the values Sortie:

1. lets the current turn finish, and never aborts it because of the file;
2. starts no further coding turn in this run;
3. enters the self-review phase first, when the value and the configuration [admit it](#status-values-during-self-review);
4. stops the agent session and runs the `after_run` hook, except in the run of a review command, which has no hooks;
5. ends the run as a normal exit, not as a failure;
6. schedules no continuation retry, which is the new run that follows a normal exit of unfinished work.

Sortie MUST NOT schedule a continuation retry after a recognized value.

The signal is advisory. It states the agent's view, and Sortie decides what follows from the configuration, the issue state, and the kind of run:

| Value | After the run | Rules |
| --- | --- | --- |
| `blocked` | No handoff. The issue is parked until a person acts, when the run drives the issue state | [parks.md](../orchestration/parks.md) |
| `needs-human-review` | The handoff, if its conditions hold and the evidence of work allows it | [handoff.md](../orchestration/handoff.md) |
| `no-change-needed` | The handoff, to a state of its own if one is set, with the declaration as evidence | [handoff.md](../orchestration/handoff.md) |

A run that does not drive the issue state, such as one that a label command started, is stopped by these values in the same way, but it parks nothing and hands nothing off. On a rule with a next stage, the [stage hop](../orchestration/stages.md) takes the place of the handoff for the last two values.

There is one exception to step 6. When the evidence of work withholds the handoff of a `needs-human-review` run, the run counts as failed and is tried again with backoff. This is a retry after a failure, not a continuation.

When the run ends without self-review, Sortie logs `agent signaled status, exiting worker` at level info, with the value in `status`.

## Status values during self-review

With [self-review](../orchestration/self-review.md) enabled, `needs-human-review` and `no-change-needed` do not end the run at the read. They admit it to the self-review phase, if the [conditions of the phase](../orchestration/self-review.md#when-the-phase-runs) hold, and otherwise end the run at once. The log record of an admission is `agent signaled a status admitting self-review, entering the phase`. `blocked` after a coding turn never admits the phase.

Inside the phase Sortie reads the file again after each completed review turn and each completed fix turn, and the values mean something else there:

| Value in the phase | Effect |
| --- | --- |
| `blocked` | Ends the phase, and the run ends as `blocked`, whatever admitted it |
| `needs-human-review` | Ignored. After a review turn the verdict file decides, after a fix turn the next verification |
| `no-change-needed` | Ignored. It ends nothing, and it does not turn another run into a declared one |

An ignored value cannot lengthen the phase, because `self_review.max_iterations` still bounds it. The review prompt tells the agent to answer through the verdict file and to use `.sortie/status` only for `blocked`.

An abort is logged as `self-review aborted by agent status`, or with `after fix` at the end when it follows a fix turn. The iteration in progress is recorded as aborted, with the value named.

### When `no-change-needed` is retracted

Self-review can disprove a `no-change-needed` declaration. Sortie then retracts it, and the run goes on as if the agent had written no status. What the phase has to confirm is in [Declaration `no-change-needed`](../orchestration/self-review.md#declaration-no-change-needed). A phase without verification commands can confirm it too, because those commands are optional. The `cause` in the log record `no-change declaration retracted` is `verification` when a command failed, and `phase_unconfirmed` otherwise.

## The statement: the agent's reason

The text after the first line is the agent's statement. It is written for the people who read the issue, and Sortie may publish it. It says:

- for `blocked`, what the agent needs from a person;
- for `needs-human-review`, what the reviewer should check;
- for `no-change-needed`, why nothing had to change.

The instructions ask the agent to leave out credentials and to name files by their path in the repository. Sortie does not parse it, so it is no place for structured data.

### Which statement is kept

A run keeps the statement that came with the value that ended it. It is dropped when that value is dropped:

| Read | Statement |
| --- | --- |
| After a coding turn, recognized value | Kept |
| In self-review, `blocked` | Kept, in place of one already held |
| In self-review, another recognized value | Discarded with the value |
| Retracted `no-change-needed` | Cleared with the value |
| Unrecognized or missing value | Never kept |

### How the statement is cleaned

Before Sortie stores or publishes the statement, it MUST clean the text in this order:

1. If the file was longer than 1024 bytes, drop an incomplete UTF-8 sequence at the end.
2. Mask every registered secret. If the file was longer than 1024 bytes, also remove an end that is the beginning of a registered secret.
3. Turn CRLF and a lone CR into LF.
4. Delete control characters (C0 and DEL), except tab and line feed.
5. Replace each invalid UTF-8 sequence with U+FFFD.
6. Mask again, as in step 2.
7. Trim whitespace at both ends. If nothing is left, there is no statement.
8. If the file was longer than 1024 bytes, append an ellipsis (U+2026).
9. If the text is longer than 1024 characters, keep the first 1024 and append an ellipsis.

Masking runs twice for a reason. The first pass finds a secret that itself holds a byte which steps 3 to 5 change. The second finds a secret that appears only once such a byte is gone.

### Where the statement appears

Sortie publishes the statement with the event `session.stopped` and with no other event. Which destination shows it, and where, is in [notifications.md](../observability/notifications.md#the-agents-statement-on-sessionstopped).

Sortie also stores it with the run, whether or not an entry subscribes to that event. The run rows of the JSON API and the dashboard show it from there. Secrets are masked before it is stored and again when an answer is built, so that a secret registered after the run is covered.

A `needs-human-review` run whose handoff was withheld sends `session.failed`, so nobody is notified of its statement, but the run row still holds it. After a person releases a park, the first prompt can show the statement of the parked run to the agent, through the [template variable](../configuration/prompt-templates.md) `park.statement`.

A file with only a value, a statement of whitespace, and a statement that the cleanup empties are the same case: the comment and the messages look as they would without a reason.

### What masking does not cover

Sortie masks only the secrets it has registered, which are the credential values it knows from its own configuration and environment, of at least 8 bytes. It does not recognize other text in the form of a token, host paths, or other private content in a statement. Only the agent keeps those out. The instructions ask it to, and that is a request, not a guarantee. What counts as registered is in [security.md](../security.md).

## Who removes the file, and when

The agent writes the file, and a `before_run` hook MAY write it too. Sortie MUST NOT write or change it. It MUST remove it before each run, so that a value of an earlier run cannot stop this one. These are all the points of removal:

| Point | Removed when |
| --- | --- |
| Before the run, ahead of the `before_run` hook | Always, whatever the content |
| Entry to self-review on a status value | The value admitted the run |
| After a review turn | The value is recognized |
| After a fix turn | The value is recognized |

The read after a coding turn removes nothing. A run that never enters self-review leaves its last value in the file, where a person can look at it.

Whether a point removes the file MUST depend on the point and on whether the value is recognized, never on which value it is. Self-review has to remove what it read, because it reads again in the same phase and would otherwise act twice on one value. The rule also settles the removal of any value that is added later.

Each removal is best effort. Sortie ignores a missing file without a log record. It logs any other error as the warning `status file cleanup failed`, and the run goes on. The removal covers only `status` and leaves the directory and its other files in place.

### A status written by a `before_run` hook

The first removal comes before the hook, so a value that the hook writes survives. It does not prevent the first turn, because the first read follows that turn. The run then stops after one turn, unless the agent overwrites or deletes the file.

To keep the agent from running at all, a hook has to fail instead. That case is in [hooks.md](../configuration/hooks.md).

## Missing, unrecognized, and unreadable files

Each failure of this channel MUST leave Sortie's behavior as it is without the file. It MUST NOT fail the run. Sortie MUST ignore an unrecognized value and SHOULD log a warning with the value. When it cannot read the file, it MUST log a warning and treat the file as missing. A missing file is the normal state of productive work.

| Condition | Result | Log record (warning) |
| --- | --- | --- |
| No file, or no `.sortie` directory | No signal | none |
| First line empty or only whitespace | No signal | none |
| Value not recognized, binary content included | No signal | `unrecognized .sortie/status value`, with the `value` |
| File cannot be opened, or is refused as a link | No signal | `failed to open .sortie/status` |
| Read fails | No signal | `failed to read .sortie/status` |
| Recognized value, invalid bytes in the statement | The value counts, and the statement is cleaned | none |

Sortie MUST NOT follow a link, neither for a read nor for a removal. What it checks and refuses is in [Links and swapped entries are refused](workspace-files.md#links-and-swapped-entries-are-refused). A refused read MUST be handled as a read error, and a refused removal leaves the entry in place. Both are logged as warnings.

## Instructions Sortie gives the agent

Sortie SHOULD tell the agent about the file, and it does so in every run: it appends a section `## Report your status` to the first prompt. The section explains when to write the file, gives a command without and a command with a reason, describes the values, and asks for a reason, without credentials and with the whole file under 1024 bytes. It says that the reason may be published, and nothing about how Sortie decides what follows.

The section comes last, after the rendered template and after the description of Sortie's tools if there is one. Continuation turns do not repeat it, because the agent still has it in the conversation.

The text is fixed and holds nothing from the issue, so it gives no opening for prompt injection. A workflow template MAY carry its own instructions for the file. The two do not conflict, and the fixed text follows the template.

## Status file or tool call

Sortie's [tools](tools.md) and this file are separate channels, and an agent MAY use both in one session. A tool call answers the agent during the turn. The status file gives the agent no answer: Sortie reads it after the turn and lets it decide whether the work goes on.

Neither channel reaches into the other. No tool writes the file for the agent, and the file starts no tool. `notify_operator` in particular only sends a message to a person, and does not stop a run. An agent without tool support, or one whose tool server is down, can still write the file. An agent that cannot write to its workspace can still call tools.

## Compatibility

This is version 1.1 of the protocol. The file holds no version field. Version 1.1 gave the lines after the first their meaning as a statement, and a reader of version 1.0 ignores them.

Later versions are bound by these rules:

- A new value MAY be added. It MUST come with a description of what Sortie does with it.
- A value MUST NOT be removed, and what it says about the agent's work MUST NOT change. What Sortie does in response depends on configuration and is not fixed by this rule.
- An unrecognized value MUST be ignored. An agent can therefore send a newer value to an older Sortie, which goes on as usual.
- The parsing of the first line MUST NOT change.
- The protocol MUST stay usable by any process that can write a file, without a library, a network connection, or a particular agent runtime.

## Inspecting the signal

```sh
cat /path/to/workspace/.sortie/status
```

A value in the file is what the agent last said and what no later step removed. After a run that ended normally without self-review, it is the value the run ended on. A missing or empty file means that the agent wrote nothing since the last removal, or that self-review already used the value.

An agent that writes `blocked` on every issue stops the work on all of them, as intended. Look for the record `agent signaled status, exiting worker` and the parked issues, correct the agent or its template, and release the issues.
