# Blockers of an issue

A blocker is an issue that the tracker says must be finished first. Sortie does not start an issue while one of its blockers is unfinished or unknown, so that no agent works on top of missing work. This page describes that rule and how Sortie limits the tracker requests it costs.

## When a blocker stops an issue

- A blocker is finished when its state is in `tracker.terminal_states`, ignoring case. An issue whose blockers are all finished can start.
- A blocker in any other state, or without a state, holds the issue with the reason `blocked_by`. This applies to candidates in every state of `tracker.active_states`, because no active state has a special meaning.
- A blocker list that Sortie could not read completely also holds the issue, because an unread list must not pass for an empty one. A later tick tries again.

The rule applies when a run starts. A blocker that is added while a session runs does not stop the session. A [retry](retry-and-backoff.md) checks the blockers again when its timer fires.

The tracker adapter and the dispatch pass can use different state lists during the tick in which an edit of `WORKFLOW.md` changes them. The adapter reads the lists when its operation starts, and the pass takes them from the configuration of its tick. The same can happen when a retry fires. The next operation uses the new lists in both places.

## Which trackers report blockers

Each tracker adapter declares where its blockers come from. Sortie relies on that declaration and never infers it from an empty list.

| `tracker.kind` | Source of the blockers |
| --- | --- |
| `jira`, `linear`, `file` | The candidate list carries them, so they cost no extra read. |
| `github`, `gitea` | The candidate list cannot carry them. Sortie reads them for one issue at a time. |
| `gitlab` | None. The adapter declares that there is no blocking relation, so an empty list is complete. |

These cases differ from their row:

- A GitHub candidate whose listing says that it has no dependencies at all needs no read.
- A Linear issue with more relations than one page of the listing holds has an incomplete list, and is held with `blockers_incomplete`.

How each tracker stores the links is in its adapter notes, for example [GitHub](../github-adapter-notes.md) and [Jira](../jira-adapter-notes.md).

## The read budget of a pass

On GitHub and Gitea, a dispatch pass reads the blockers of at most 4 issues, in [candidate order](candidate-order.md). It reads them only for a candidate that has a free slot and passes the eligibility check, so an issue that could not start costs no request. See [the dispatch pass](polling-and-selection.md#the-dispatch-pass).

The budget must not let a later issue overtake an earlier one. So when a candidate needs a read and the budget is spent:

- That candidate is held with `blockers_not_read`.
- Each later candidate that is otherwise ready is held with `earlier_issue_unread`, also when it needs no read itself.

A candidate without a free slot for its state is not evaluated. It holds back no other issue.

## The blocker round

If each pass started again from the first candidate, blocked issues at the top would take every read, and ready issues behind them would never be reached. Sortie therefore remembers, for one round of passes, which issues it does not need to read again:

- **Issues found not ready.** They have an open blocker, or their read failed in a way that [did not stop the reads](#when-a-read-fails).
- **Ready issues that a later check of their own stopped.** The check is a usage limit, an unavailable agent kind or prompt template, refused agent settings, an unconfirmed stage hop, or a failed read of the comments for a released park.

Later passes of the round hold these issues with `blockers_not_read` and read the next ones instead. They do not count as unread, so the issues behind them can start. A ready issue that a spend window holds is not remembered, and the next pass reads it again.

The round ends with the first pass that evaluated at least one candidate and left none unread for lack of budget. Because a candidate in a full state is not evaluated, a pass that evaluates only candidates in other states can end the round. The round is not stored, so a restart begins a new one.

## When a read fails

A failed read holds the issue with `blockers_unresolved` and logs the warning `candidate blockers unresolved, holding issue`. What happens to the other candidates depends on the failure:

- **The next read can succeed**, for example after a network error or a server error. The pass goes on and reads the next candidate. The failed read counts toward the budget.
- **The next read would fail in the same way.** The pass reads nothing more. This holds for a refused credential, a missing resource, an answer that cannot be understood, and the HTTP statuses 403, 405, 410, 423, and 429.

After a failure of the second kind, each remaining candidate that needs a read is held with `blockers_unresolved`. Candidates that need none can still start. The pass logs one error, `blocker reads halted for this tick`, with the kind of the error and the number of candidates left unread. Those candidates do not extend the round, so the next pass reads from the first candidate again.

An issue whose read fails in this way on every pass therefore stops the reads behind it on every pass. The issues behind it that need a read do not start until its read succeeds or it is no longer a candidate. Issues ahead of it are still read.

If every read of a pass failed without stopping the reads, and the pass started nothing, Sortie logs the warning `tick dispatched nothing: every attempted candidate blocker read failed`.
