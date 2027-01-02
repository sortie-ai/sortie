# Once mode: `sortie --once`

With `--once`, Sortie polls the tracker once, finishes the issues it found, and exits with a status that says how they went. It is meant for a scheduler or a CI job that starts Sortie, waits for it, and reads the result.

```sh
sortie --once --once-result result.json WORKFLOW.md
```

## Which issues it takes

The first tick is the only poll for new work. It selects candidates as a [usual tick](polling-and-selection.md) does, under the same slot limits. Later ticks start only candidates of that first poll that still wait, and check each of them again on fresh tracker data. An issue that appears in the tracker after the first poll is never started, and a waiting candidate that a later list no longer contains is dropped.

What happens to a candidate that cannot start at once depends on the reason:

| Reason | What happens | Outcome recorded |
| --- | --- | --- |
| No free slot or SSH host | It waits until a session ends. | none |
| Its blockers were not read or the read failed, or it stands behind an unread issue | It waits for the next tick. | none |
| A stage hop is unconfirmed, or the comments for a released park could not be read | It waits for the next tick. | none |
| It is not eligible, has an open blocker, or has an incomplete blocker list | It is dropped. | none |
| A spend window or a usage limit holds it | It is dropped, because the wait for the reset would outlast the run. The issue keeps its tracker state, so a later run can start it. | `stopped` |
| Its agent kind, prompt template, or agent settings are refused | It is dropped. | `failed` |

If the preflight or the candidate list fails on a later tick, the waiting candidates keep waiting for the next tick, and the exit status is not affected.

If a tick ends with no running session and no [slot kept for a retry](polling-and-selection.md#slots-kept-for-retries), the candidates that wait for a slot are dropped, because nothing is left that could free one.

## What the run waits for

The run ends when the poll is done, no candidate waits, and no issue is running, claimed, or queued for a retry. It then shuts down as after a signal, so the comments and notifications of the last runs are still delivered.

- **Retries and continuations** of the issues are made and awaited. A run that a usage limit refuses gets no retry if the refusal names a reset in the future. Without such a reset it is retried with the ordinary backoff, and the run waits for that retry. A run whose agent could not be launched on this host gets no retry.
- **Retries of an earlier process** that are in the database are awaited too, until they are due. A retry that a long-running Sortie scheduled for the reset of a usage limit can be due up to 7 days later, and the run does not end before that.
- **Held retries** are not awaited further. If a spend window or a usage limit holds a retry when it comes due, the run releases its claim and keeps the stored retry for a later process. The warning is `retry held by spend ceiling, releasing claim` or `retry held by usage limit, releasing claim`. If the issue has no outcome yet, it gets `stopped`.
- **Session limits** matter here. `agent.max_sessions`, `agent.max_tokens`, and `agent.max_cost_usd` bound the retries. When all three are `0`, an issue keeps starting sessions until it leaves the active states, and Sortie logs a warning about this at startup.
- **Pull request reactions and label commands** do not run, also not on an operator's request. A reaction that a finished run sets up is neither started nor awaited. A later long-running process recovers it.
- **Handoffs** are not held for checks. Holds that an earlier process left are ended. See [Waiting for checks](handoff-hold.md).
- **Stage chains** advance by one stage. Only a new poll starts the next stage, so the status describes the stage that ran. See [Stages](stages.md).

## The outcome of an issue

Sortie records an outcome for an issue when a run of it ends, when its start is refused, and when a spend window or a usage limit holds it. Only the latest outcome counts, so an issue that fails and then succeeds on a retry is `succeeded`.

| Outcome | Status of the run |
| --- | --- |
| `succeeded` | `succeeded`, also when the agent ended the run with `needs-human-review` or `no-change-needed` |
| `stopped` | `needs_person`, `budget_stopped`, `usage_limited`, or `succeeded` when the agent ended the run with `blocked` |
| `cancelled` | `cancelled` |
| `failed` | `failed` and any other status, also when the evidence policy withheld the handoff |

## Exit status

| Status | Meaning |
| --- | --- |
| `0` | The poll succeeded, the run ended by itself, and the latest outcome of each issue is `succeeded`. Nothing ready also gives `0`. |
| `1` | Startup failed, or the poll failed: the preflight refused the configuration, or the candidate list could not be read. |
| `2` | A signal interrupted the run, or the latest outcome of at least one issue is not `succeeded`. |

- An interruption outranks a failed poll, and a failed poll outranks failed work. A list request that fails because the signal cancelled it counts as the interruption.
- The first signal starts the usual shutdown, and a second one ends the wait for it. A signal after the run has ended by itself does not change the status.
- Candidates that were dropped without an outcome do not change the status. The log record `once run finished` counts them as `not_run`. So if every candidate is blocked, the run exits with `0`, and the result file has an empty `issues` list.

Without `--once`, a shutdown gives `0`.

## The result file

`--once-result <path>` writes the outcomes as JSON after the run, for each status the run itself returns. It replaces an existing file.

```json
{"issues":[{"identifier":"MT-101","outcome":"succeeded"},{"identifier":"MT-102","outcome":"stopped"}]}
```

`issues` holds the latest outcome of each issue that has one, sorted by identifier, and is empty when none has. An issue that was dropped without an outcome is not in it.

When startup fails, no file is written, and an older file stays as it was. If the file cannot be written, for example because its directory does not exist, Sortie logs `failed to write once result file` and keeps the exit status.

## Refused combinations

Both end the program with status `1` before it starts:

- `--once` with `--dry-run`: `sortie: --once and --dry-run cannot be used together`
- `--once-result` without `--once`: `sortie: --once-result requires --once`
