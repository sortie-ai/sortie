# Auto-merge: the `auto_merge` reaction

With `reactions.auto_merge`, Sortie merges the pull request of an issue itself, as soon as the review decision, the checks, and the forge allow it. It exists for repositories where nobody needs to press the merge button after the approval.

The reaction is off by default, because a merge cannot be undone. Setting `provider` turns it on.

In logs, in the API, and in the database the kind is named `merge`, not `auto_merge`. The reaction never moves the tracker issue. That is the job of [merge completion](merge-completion.md), which also sees merges made by a person.

What holds for reactions in general is in [watch.md](watch.md): the common settings, when a watch starts, the watch window, and what a restart rebuilds. Waits and polling are in [waits.md](waits.md). How a failure reaches a person is in [escalation.md](escalation.md).

## Settings

This excerpt merges after an approval and successful checks, and sets no label when it gives up:

```yaml
reactions:
  auto_merge:
    provider: github
    strategy: squash
    require_ci: true
    delete_branch: true
    poll_interval_ms: 60000
    max_retries: 2
    escalation: none
```

| Key | Type | Default | Values | Effect |
| --- | --- | --- | --- | --- |
| `strategy` | string | `squash` | `merge`, `squash`, `rebase` | How the forge merges. |
| `require_ci` | boolean | `true` | | Whether the merge waits for the [checks](#checks-and-require_ci). |
| `delete_branch` | boolean | `true` | | Whether Sortie deletes the head branch after the merge. |
| `poll_interval_ms` | integer | `60000` | `30000` or more | Time between two checks of the pull request. |
| `watch_window_ms` | integer | `1800000` | `0` to `9223372036854`; `0` means no limit | How long the watch lasts. |
| `max_retries` | integer | `2` | `0` or more; `0` means no limit | How many [merge calls](#merge-calls-and-max_retries) Sortie makes before it escalates. |

A change to the block takes effect after a restart. `sortie validate` reports a wrong value as an error under `reactions.auto_merge`, or under `config.reactions.auto_merge.max_retries` for that key. Write `poll_interval_ms` and `watch_window_ms` without quotes: a number in quotes is refused.

On GitLab, the merge method of the project decides the result, not `strategy`. See the [GitLab notes](../gitlab-adapter-notes.md).

### Required pull request record

The agent's run MUST leave `pr_number`, `owner`, `repo`, and `branch` in [`.sortie/scm.json`](../agents/workspace-files.md). Without one of them, no watch starts.

## When Sortie merges

Each check reads the pull request again. Sortie merges when all of these hold:

- The pull request is not a draft.
- Its mergeability is `clean` or `unstable`. `unstable` means that only checks the forge does not require are failing or still running.
- The review decision is `APPROVED` or `NOT_REQUIRED`.
- `require_ci` is `false`, or the checks allow the merge.

Otherwise Sortie looks again after `poll_interval_ms`. That includes the mergeability `unknown`, which a forge reports while it still computes the value, and which on Gitea can also mean a conflict. Such a wait uses no try, and its reason is logged only at debug level, as `auto_merge deferred: ...` or `auto_merge skipped: PR is draft`.

The values of the mergeability and of the review decision are defined in the [forge contract](../trackers/forge-contract.md). How a forge arrives at them is in its adapter notes: [GitHub](../github-adapter-notes.md), [Gitea](../gitea-adapter-notes.md), [GitLab](../gitlab-adapter-notes.md).

### Review decision

`NOT_REQUIRED` allows the merge, so a repository without review rules merges without a person. To hold a merge for a review, make the forge require one, or request a reviewer where the adapter reports `REVIEW_REQUESTED` for that.

### Checks and `require_ci`

With `require_ci: true`, the checks allow the merge in these cases:

- Every reported check has completed, and none failed, timed out, or was canceled. A `skipped` or `neutral` check does not stand in the way. On GitHub, `action_required` counts as failed.
- The forge reports no check at all. A repository without CI therefore needs no change to this setting.

A check that the forge has not reported yet does not hold the merge. Only a check that the forge itself requires does.

With `require_ci: false`, Sortie does not read the checks. The forge can still refuse the merge because of them.

GitLab judges by the head pipeline, with a special rule for manual jobs. See the [GitLab notes](../gitlab-adapter-notes.md).

### While a run of the issue is active

With `tracker.handoff_state` set, Sortie does not merge while a run of the issue is active, because that run could still push commits that the merge would leave behind. The watch shows the wait `retry_slot`. A review run that a [label](label-commands.md) started does not stop the merge, since it pushes nothing.

Without `tracker.handoff_state`, an active run does not stop the merge.

A park, a spent budget, and a [handoff hold](../orchestration/handoff-hold.md) do not stop the merge either. Neither the wait for a run nor a handoff hold uses up the watch window.

## The merge call

Sortie sends the configured `strategy` and the head commit it has just checked. If the head has moved since, the forge refuses the call, so Sortie never merges a commit it did not check. Sortie sends no title or message for the merge commit, so the forge's own default applies.

After a successful merge, Sortie ends the watch and does the following:

- It records the issue's outcome as merged. See [issue outcome](../orchestration/issue-outcome.md).
- It deletes the head branch if `delete_branch` is `true`.
- It sends the event [`auto_merge.merged`](../observability/notifications.md), which carries the merge comment for the issue.

A failure in these steps does not undo the merge, and Sortie does not repeat the step. A branch that is already gone is no failure. Other failures are logged, for example as the warnings `auto_merge branch delete failed` and `auto_merge tracker comment failed`.

### The pull request is already merged

What Sortie does depends on when it learns that someone else merged:

| Sortie learns it from | Event and branch deletion |
| --- | --- |
| The check before the merge call, or a check while an [escalation](escalation.md) stands | None. Sortie records the outcome, ends the watch, deletes its count of calls and its mark, and logs `auto_merge pr found merged, dropping`. |
| The refusal of its own merge call | The same as after its own merge. The event names no merge commit. |

The refusal counts as "already merged" only when the adapter has read the pull request again and found it merged.

### When the merge call fails

| Failure | What Sortie does |
| --- | --- |
| The forge refuses the merge (HTTP `405` or `409`), for example after a new push or because of branch protection | Tries again after `poll_interval_ms` |
| Authentication or permission error | Escalates at once, with the trigger `refused` |
| The forge rejects the request as invalid (HTTP `400` or `422`), or its answer cannot be read (`scm_payload_error`) | Escalates at once, with the trigger `refused` |
| Any other error | Tries again with [backoff](waits.md#when-the-next-check-comes) |

An authentication error is logged as `auto_merge runtime auth failure: token revoked or scope removed`, once per issue while the process runs.

A failed read before the merge call, such as a timeout while reading the checks, is also repeated with backoff. It uses no try, so it never escalates.

### Merge calls and `max_retries`

`max_retries` is the number of merge calls, not of repeats: `2` means two calls. Every call counts, including one that the forge refused because of a new push or branch protection.

When the calls are used up, the next check escalates with the trigger `budget_exhausted`. This happens before Sortie reads the pull request. If a person merged it after the last failed call, the issue still gets the escalation, and its label stays.

`0` removes the limit, so Sortie repeats failed calls for as long as the watch lasts. An authentication or `scm_payload_error` failure still escalates at once. In [`merge_conflicts`](merge-conflict.md) and [`merge_completion`](merge-completion.md), `0` does not mean "no limit".

### Merging once per state of the pull request

Before the call, Sortie stores a mark: the SHA-256 of the head commit, a newline, and the review decision. Only a completed merge sets the mark as done. A failed call leaves it open, so the same commit is tried again.

The mark protects against a second merge call when a watch is rebuilt after a restart and the mark of a completed merge was not deleted. Normally Sortie deletes the mark after a merge and when an escalation begins.

## When the watch ends without a merge

When the watch window runs out, Sortie drops the watch and its count of calls. It logs the warning `auto_merge watch window elapsed, dropping`. Nothing appears on the issue, and the pull request stays open for a person to merge.

With `watch_window_ms: 0`, the watch goes on while the pull request stays open or is closed without a merge, until the issue reaches a terminal state.

### A pull request closed without a merge

Sortie does not recognize a pull request that was closed without a merge, and goes on by its mergeability, review decision, and checks. GitHub and Gitea can still report a closed pull request as mergeable. If the other conditions hold too, Sortie makes the merge call, and the forge refuses it. Such calls [count](#merge-calls-and-max_retries), so the issue can get an escalation for a pull request that nobody wants to merge.

Otherwise the watch lasts until the window ends or the issue reaches a terminal state. GitLab reports a closed merge request as `blocked`, so Sortie makes no call there. While an escalation stands, the close ends the watch, see [escalation.md](escalation.md).

## Token scope check at startup

Before the first poll, Sortie checks whether the token may merge, so that a missing permission shows at startup and not at the first merge. The check never stops the start.

| Forge | What the token needs | How Sortie checks it |
| --- | --- | --- |
| GitHub | `pull_requests:write`, and `contents:write` unless `delete_branch` is `false`; the classic scope `repo` covers both | The `X-OAuth-Scopes` header of `GET /rate_limit` |
| Gitea | `write:repository`, and a user who can write to the repository | Only the user's right: `permissions.push` of the repository in `project` |
| GitLab | `api`, whatever `delete_branch` says | `GET /personal_access_tokens/self` |

### What the scope check leads to

- **The permission is missing.** Sortie logs the error `auto_merge preflight failed: insufficient token scope` with the scope, and auto-merge is off until a restart. Replace the token, then restart.
- **The forge could not be reached or answered with an API error.** Auto-merge is off, and Sortie checks once more on the first poll after five minutes. If that check passes, auto-merge is on. Otherwise it stays off until a restart.
- **The check failed in another way**, for example because the forge rejected the token. Auto-merge is off until a restart. The warning `auto_merge preflight transport failure, scheduled one-shot retry` appears here too, but no second check follows.
- **The forge does not tell.** Auto-merge is on, with a warning that the verification was skipped. A missing permission then shows at the first merge call, as an authentication error.

While auto-merge is off, each poll drops the watches of this kind that have no escalation, with the warning `auto_merge skipped: preflight failed`. This includes the five minutes before the second check. A dropped watch does not come back when the check passes, only after a later run of the issue or a restart.

### Tokens whose scopes cannot be read

The check MUST let a token pass when the forge does not report its scopes. Refusing it would block every fine-grained GitHub token, which is the kind with the fewest rights. These cases pass:

- **GitHub**: fine-grained tokens and GitHub App installation tokens, which get no scope header.
- **Gitea**: every token of a user with write access, because Gitea does not report scopes. A read-only token of such a user fails at the first merge or branch deletion, and the error names `write:repository`. Without an `owner/repo` value in `project`, Sortie does not check the user's right either.
- **GitLab**: a fine-grained token (`granular`), an empty scope list, an unreadable answer, and a `404` from the route.
