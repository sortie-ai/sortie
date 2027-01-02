# Triage command: a script that answers a reaction before an agent runs

Some problems on a pull request need no agent: a flaky check to start again, a lock file to regenerate, a comment that only a person can answer. A triage command is an operator's script that Sortie runs in the workspace of the issue once a reaction has found something to act on, and before it starts a fix. Its answer decides whether an agent runs at all, so a solved case costs no run, no try, and no tokens.

The words watch, subject, fingerprint, mark, and try are defined in [watch.md](watch.md).

```yaml
reactions:
  merge_conflicts:
    provider: github
    triage:
      script: |
        ./scripts/merge-conflict-triage.sh
      timeout_ms: 120000
```

## Settings: `reactions.<key>.triage`

| Key | Type | Default | Values | Applies | Effect |
| --- | --- | --- | --- | --- | --- |
| `script` | string | required | Not blank | Restart | The body of a shell script. |
| `timeout_ms` | integer, also as a quoted string | `60000` | `1` to `600000` | Restart | The longest time of one run. |

No key has an environment variable. The upper bound of `timeout_ms` is below the smallest default watch window, so a script that hangs does not keep a watch alive.

The block is allowed under `ci_failure`, `review_comments`, `bot_review`, and `merge_conflicts`. Under any other key of `reactions` it is an error, and `sortie validate` reports it. `auto_merge` and `merge_completion` start no agent, so there is nothing to decide. `label_commands` has no escalation, so one of the answers would have no meaning.

## When the command runs

The command runs when the check has found a subject that is not [marked](watch.md#marks-when-the-same-subject-gets-another-fix), no [hold](waits.md#holds-parked-budget-and-issue_state) applies, and the retry slot is free. The limit on tries comes at a different point:

| Kind | With all tries used |
| --- | --- |
| `review`, `bot-review` | The reaction escalates without asking the command |
| `ci`, `merge-conflict` | The command is asked first. The limit applies after `dispatch-agent` |

It runs beside the poll loop, so it delays no check of another issue. The check that starts it puts the watch back with the wait `triage`, and a later check reads the answer. The first look comes after the normal interval of the kind, for `ci` after its backoff. From then on Sortie looks at every poll tick until the command is done. An answer that comes quickly therefore waits for up to one interval.

While the command runs, the watch reads nothing from the forge. A new commit or comment is seen only after the command ended. The [watch window](watch.md#watch-window-watch_window_ms) goes on.

**Limit of parallel runs.** At most `max(agent.max_concurrent_agents, 1)` commands run at one time, over all issues and kinds. A watch that finds no free slot starts nothing and asks again at its next check. These runs come on top of the agents, so a host set up for N agents can have N agents and N commands at once. Counting them against the agent slots would stop triage exactly when all slots are busy, which is when a case solved without an agent helps most.

## What the command gets

The command runs like a [workspace hook](../configuration/hooks.md): in a local shell, with the workspace as working directory, the restricted environment, and the last 8 KiB of its output kept for the log. It gets the variables that every hook gets, `SORTIE_SSH_HOST` if the run had a host, and these:

| Variable | Value |
| --- | --- |
| `SORTIE_REACTION_KIND` | `ci`, `review`, `bot-review`, or `merge-conflict` |
| `SORTIE_REACTION_INPUT` | Path of a JSON file that describes the subject |
| `SORTIE_REACTION_RESULT` | Path to which the command writes its answer. The file does not exist at the start |

`SORTIE_RULE_NAME` and `SORTIE_STAGE` belong to the rule of the run that the reaction follows, with the configuration in force when the command starts. A fix takes its values when it starts itself. After a change of the configuration in between, it can run under another rule than the command was told.

Both files are in a new temporary directory outside the workspace, which is removed when the run ends. So no old answer can be read as the new one.

Text that other people wrote, such as comments, check names, and branch names, MUST reach the command only through the input file. In a variable or a shell word it could be executed.

### The input file

```json
{
  "schema_version": 1,
  "reaction_kind": "merge-conflict",
  "issue": { "id": "10432", "identifier": "MT-649", "display_id": "MT-649" },
  "attempt": 3,
  "workspace": "/var/sortie/workspaces/MT-649",
  "fingerprint": "9f2c...",
  "attempts_used": 0,
  "max_attempts": 1,
  "subject": {
    "pr_number": 128,
    "branch": "sortie/MT-649",
    "head_sha": "abc123",
    "base": "main"
  }
}
```

- `subject` is the value that the [prompt of the fix](../configuration/reaction-prompts.md) would get, so the command sees what the agent would see. For `review` and `bot-review` it is a list of comments.
- `attempts_used` is the count of tries when the command starts, and `max_attempts` is its limit.
- `attempt` is the number of the run, not the count of tries.

## The answer

The command exits with `0` and writes one JSON object to `SORTIE_REACTION_RESULT`:

```json
{ "disposition": "handled" }
```

| `disposition` | Meaning | What Sortie does |
| --- | --- | --- |
| `handled` | The subject is settled | Marks the subject and keeps watching. No run, no try, no message, and nothing on the tracker |
| `dispatch-agent` | An agent is needed | Goes on as without the block |
| `escalate` | A person is needed | Marks the subject and [escalates](escalation.md) with the trigger `triage`. No try is spent |

Unknown keys are ignored. For an issue under a [handoff hold](../orchestration/handoff-hold.md), `handled` lets the hold wait on, up to its time limit, and `escalate` ends it.

**Every failure means `dispatch-agent`**, so a broken script costs a log record and one agent run, and never leaves a problem without an answer. An exit status other than `0` is a failure even if the result file holds a valid answer.

The record `reaction triage completed` is written once for each run, at `INFO` for an answer and at `WARN` for a failure. Its `fallback` names the failure:

| `fallback` | Cause |
| --- | --- |
| `workspace_missing` | The workspace does not exist or is not a directory |
| `workspace_path_invalid` | No valid path can be built from the issue identifier |
| `start_failed` | The input could not be written or the shell did not start |
| `hook_rejected` | The run was refused before the start for another reason |
| `timeout` | `timeout_ms` elapsed, or the run was canceled |
| `exit_status` | The exit status is not `0` |
| `no_result` | The result file does not exist |
| `result_too_large` | The result file is over 64 KiB |
| `malformed_result` | The result file cannot be read or is not a JSON object of this form |
| `unknown_disposition` | `disposition` is missing or has another value |

The command never creates the workspace. If it did, the next run would take the directory for an existing workspace, skip `after_create`, and start in an empty tree.

### How long an answer holds

The answer belongs to one subject. Later checks of the same watch apply it again without a new run. A repeated `escalate` counts as `handled`, so it cannot escalate twice. When the subject has changed by the time the answer is read, Sortie discards the answer and runs the command for the new subject. The log record is `reaction triage discarded: subject changed`.

After `dispatch-agent`, the watch that follows the fix is a new one. If the same subject still needs work then, the command is asked again.

Sortie stores every answer it applies. The dashboard and the API read it, so that a bot review answered with `handled` still reads as handled after a restart. The start reads it too, and does not take a handled subject for the subject of an unfinished fix.

For an issue without a handoff hold, a stored answer is not applied again: if the mark of a subject was not saved before a restart, the command runs again for it. The [check of a held head](../orchestration/handoff-hold-checks.md#check-of-a-held-head) does use the stored answer for the same head, also after a restart: `handled` lets the hold wait on, and `escalate` ends it.

## Duties of the script

A script that ignores these duties works most of the time and causes an incident in the rest.

1. **It MUST tolerate being killed at any instruction.** Sortie kills the script and its process group when `timeout_ms` elapses, when Sortie shuts down, and when the watch ends, for example because its window elapsed or the issue became terminal. A new `ci` watch after another run of the issue also ends the old one. A script that leaves a half-done rebase or force-push turns an ordinary cancellation into an incident.
2. **It MUST be idempotent for a subject.** A run that was canceled or whose answer was discarded, and a run that was active or finished during a restart, can be followed by another run for the same subject.
3. **`handled` is a final statement about the subject.** Nothing checks it again. If the problem is still there, neither an agent nor a person hears of it until the subject changes. When the watch window ends first, the watch is dropped without a message on the issue.

For `ci`, the third duty has no time limit if the script pushes. The window is measured from the latest head, and each push gives a new one. A script that answers `handled` for each head it pushed itself keeps the watch alive without an end, with no fix and no escalation. The script MUST bound such a loop itself.

Processes that the script leaves in its process group are ended when it exits. Sortie repeats that for up to 2 seconds until none is alive, and logs `leftover processes terminated after the command exited`. If it cannot confirm the end in that time, it logs a warning.
