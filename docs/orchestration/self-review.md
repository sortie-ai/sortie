# Self-review: the `self_review` block

With self-review on, the agent checks its own work before the run ends. After the coding turns, Sortie runs the configured verification commands, collects the diff of the workspace, and gives both to the same agent session for a verdict. If the agent finds problems, it gets a turn to fix them, and the check repeats up to a limit.

Self-review is off by default and adds nothing to a run while it is off. Comments of people and bots on a pull request are a different subject: see [review comments](../reactions/review-comments.md) and [bot review](../reactions/bot-review.md).

```yaml
self_review:
  enabled: true
  max_iterations: 3
  verification_commands:
    - "go test ./..."
    - "go vet ./..."
  verification_timeout_ms: 120000
  max_diff_bytes: 102400
  reviewer: same
```

## Settings

| Key | Type | Default | Range or values | Effect |
| --- | --- | --- | --- | --- |
| `enabled` | boolean | `false` | | Turns the phase on. |
| `max_iterations` | integer | `3` | 1 to 10 | The most reviews in one run. |
| `verification_commands` | list of strings | required when enabled | not empty | Shell commands run before each review. |
| `verification_timeout_ms` | integer | `120000` | greater than 0 | Time limit of each command. |
| `max_diff_bytes` | integer | `102400` | greater than 0 | The most bytes of the diff in a review prompt. |
| `reviewer` | string | `same` | `same` | Who reviews: the session that did the work. |

No key has an environment variable. A value outside its range is a configuration error. While `enabled` is `false`, the values of the other keys are not checked.

Sortie reads the block when a run reaches the phase, so a reload also applies to runs that are still in their coding turns. The turn time limit, `agent.turn_timeout_ms`, is the one from the start of the run.

### Extra turns and cost

With `max_iterations: N`, a run can take up to `2N - 1` more agent turns: N reviews and N - 1 fixes. The default of 3 allows up to 5. These turns come on top of `agent.max_turns`, and their tokens count toward the run.

## When the phase runs

The phase starts after the coding turns if all of these hold:

- `self_review.enabled` is `true`.
- The coding turns ended without an error: the turn limit was reached, or the agent wrote `needs-human-review` or `no-change-needed` to [`.sortie/status`](../agents/status-file.md).
- The issue is in an active state. A fix that runs while the issue is in the handoff state is therefore not reviewed.
- The run drives the issue state. Label command runs do not.
- The run was not cancelled.

`blocked` after a coding turn ends the run at once, without the phase.

### Agents on an SSH host

Sortie makes the diff, runs the commands, and reads the verdict and status files on its own host. For an agent on an [SSH host](../agents/ssh-workers.md#workspaces-and-hooks), self-review therefore works only when both hosts share the workspace directory. Otherwise no verdict arrives, and the phase runs to its limit.

## One iteration

1. Sortie collects the diff.
2. It runs the verification commands in order.
3. It removes an old `.sortie/review_verdict.json` and gives the agent a review turn. The prompt holds the title and description of the issue, the diff, and the result and output of each command.
4. It reads the verdict.
5. On `pass` the phase ends. On `iterate`, or without a usable verdict, the agent gets a fix turn with the listed issues, and the next iteration begins.

The last iteration has no fix turn. If it does not pass, the phase ends at its limit, and Sortie logs `self-review cap reached`.

With the [comment feed](comment-feed.md) on, review and fix turns also carry new issue comments.

### Diff

The diff is the output of `git diff HEAD`: uncommitted changes to tracked files, and new files. Work that the agent has already committed is not in it. To include new files, Sortie runs `git add --intent-to-add .` in the workspace, which adds them to the index without their content. This changes the index, which the [evidence of work](handoff.md#baseline) compares.

A longer diff is cut at `max_diff_bytes`, and the prompt says so. If the diff is empty or cannot be made, the prompt says `[Diff unavailable]` and the review goes on. A failure logs `self-review diff generation failed`.

### Verification commands

Each command runs as `sh -c` in the workspace directory on Sortie's host.

- Its exit status alone decides whether it passed.
- A command that fails, times out, or cannot start does not stop the remaining commands. The result goes into the prompt, and the agent judges it.
- Standard output and standard error are each kept up to 64 KB, with registered secrets masked.

When a command exits, times out, or is cancelled, Sortie also ends the processes it left running. It repeats the termination until no process of the group is alive, for at most 2 seconds. On Windows the group is a Job Object. A command whose Job Object could not be created or assigned still runs, and the failure is logged, but only the command itself is then ended.

| Log record | Level | Meaning |
| --- | --- | --- |
| `verification command timed out` | info | The command reached its time limit |
| `verification command failed to start` | warn | The command could not run |
| `leftover processes terminated after the command exited` | info | The command exited by itself and left processes, which Sortie ended |
| `subprocess group termination failed after the launch returned` | warn | Sortie cannot confirm that all processes are gone |

The last record names the shell in `command`, not the configured command. On Windows, a process that Sortie cannot open or query counts as alive.

## Verdict file `.sortie/review_verdict.json`

The agent writes its verdict to this file during a review turn:

```json
{
  "verdict": "iterate",
  "summary": "The error path is not tested",
  "issues": [
    {
      "file": "path/to/file.go",
      "line": 42,
      "severity": "error",
      "message": "Description of the issue"
    }
  ]
}
```

| Key | Required | Value |
| --- | --- | --- |
| `verdict` | yes | `pass` or `iterate`; letter case and outer spaces are ignored |
| `summary` | no | One line, written to the log on `iterate` |
| `issues` | no | Findings for the fix prompt; `severity` is `error`, `warning`, or `info` |

The file is not usable if it is missing, is larger than 65,536 bytes, is not valid JSON, or has another `verdict`. It is also refused if it, `.sortie/`, or the workspace directory is a link or of the wrong type, or is replaced while Sortie opens it.

Without a usable verdict, an iteration before the last counts as `iterate`. Sortie logs `self-review verdict missing or invalid` with the cause, and the fix prompt names it. On the last iteration it does not count as `pass`: the final verdict is `none`, and the limit counts as reached.

## Status file during the phase

During the phase only `blocked` in `.sortie/status` has an effect: it ends the phase, and the issue is [parked](parks.md). What each value means here, and when the file is read and removed, is in [Status values during self-review](../agents/status-file.md#status-values-during-self-review).

## How the phase ends

The phase does not judge the run. After `pass` and after the limit, the run ends normally, and the [conditions of the handoff](handoff.md#conditions-of-a-handoff) decide what follows. Other events in the phase have these effects:

| Event in the phase | Effect on the run |
| --- | --- |
| A turn exceeds `agent.turn_timeout_ms` | The run fails with `turn_timeout` and can be retried |
| The agent writes `blocked` | The run takes the blocked exit |
| A spend ceiling stops the run | The run ends as `budget_stopped` |
| The run is cancelled for another reason, such as shutdown or a stall | The phase ends, and the run still ends normally |
| A turn fails in another way, a token limit included | A warning; the phase ends, and the run ends normally |

So work that did not pass its own review is still handed off. The result is visible in the [record of the run](#result-of-the-phase).

### Declaration `no-change-needed`

For a run that declared `no-change-needed`, the phase decides whether the declaration stands. It stands only if the phase recorded exactly one iteration that ended with `pass`, and no verification command failed, timed out, or could not start.

Otherwise Sortie retracts it and logs `no-change declaration retracted` with the cause. The run then continues as if it had reached its turn limit without a status file. If the phase did not run, the declaration stands.

## Result of the phase

A run that went through the phase stores its iterations, verification results, and final verdict in run history. This holds however it entered the phase. A run without the phase stores none.

The `after_run` hook receives the result:

| `SORTIE_SELF_REVIEW_STATUS` | Meaning |
| --- | --- |
| `disabled` | The phase did not run |
| `passed` | The final verdict is `pass` |
| `cap_reached` | The last allowed iteration was recorded and did not pass, also when its review turn failed or the agent wrote `blocked` |
| `error` | The phase ended before its limit without `pass` |

`SORTIE_SELF_REVIEW_SUMMARY_PATH` is the absolute path of `.sortie/review_summary.md`, a readable summary that Sortie writes at the end of the phase, also when `blocked` ended it. It is absent if the phase did not run or the file could not be written. A retracted declaration changes neither value.

Counters and durations are in [metrics](../observability/metrics.md#self-review).

## Example workflow

```yaml
---
tracker:
  kind: jira
  endpoint: $SORTIE_JIRA_ENDPOINT
  api_key: $SORTIE_JIRA_API_KEY
  project: PROJ
  active_states: [To Do, In Progress]
  terminal_states: [Done]

agent:
  kind: claude-code
  max_turns: 10

self_review:
  enabled: true
  max_iterations: 3
  verification_commands:
    - "make fmt"
    - "make lint"
    - "make test"
  verification_timeout_ms: 180000
  max_diff_bytes: 102400
  reviewer: same

hooks:
  after_run: |
    echo "Self-review status: $SORTIE_SELF_REVIEW_STATUS"
    if [ -f "$SORTIE_SELF_REVIEW_SUMMARY_PATH" ]; then
      cat "$SORTIE_SELF_REVIEW_SUMMARY_PATH"
    fi
---

Fix {{ .issue.identifier }}: {{ .issue.title }}
```
