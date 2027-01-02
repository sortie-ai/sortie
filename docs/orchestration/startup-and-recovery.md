# Startup and recovery after a restart

At startup Sortie checks its configuration, opens its store, loads what the previous process left there, and only then polls. Agent processes do not survive a restart. Retries, parks, holds, and escalations do, so a restart neither repeats finished work nor forgets what is waiting.

The state comes back from the store, the tracker with the present states of issues, and the workspace directories on disk.

## Startup steps

1. **Load the workflow file** and run the [dispatch preflight](../configuration/validation.md). Then resolve the server settings, and take `SORTIE_SETUP_TOKEN` out of the environment, so that no hook or agent inherits it.
2. **Lock the store.** One Sortie owns a database at a time. Sortie takes the lock before it reads or migrates anything ([stores and migrations](../storage/stores-and-migrations.md)). It then removes the setup file of an earlier start; a failure is a warning.
3. **Open the store** and run its migrations.
4. **Apply the [`access` block](../server/declarative-access.md)**, and take its secrets out of the environment before a hook or agent starts.
5. **Open the host socket** for [`sortie admin`](../server/admin-commands.md). A command that connects from now on waits until the server answers.
6. **Record the [cost](../observability/pricing.md) of earlier runs** that have none.
7. **Load the [stored state](#what-is-loaded-from-the-store)**, and delete the record of which passes were running.
8. **Construct the agent adapters.**
9. **Clean up the [workspaces](workspaces.md#at-the-start) of finished issues.** A failure does not stop the start. The log record `sortie started` follows, before the remaining steps.
10. **Construct the CI and forge adapters** and check the settings of the reactions.
11. **[Recover the pending reactions](#recovery-of-pending-reactions)**, then [restore the standing escalations](#standing-escalations).
12. **Open the HTTP port**, keep the TLS certificate, and prepare the first sign-in ([HTTP server](../server/http-server.md)).
13. **Start the event loop.** It sets the timers of the loaded retries, puts a retry that is already due first in line, and runs the first poll tick at once.

An error in one of these steps stops the start with exit status 1:

- The workflow file does not load, or the preflight or the server settings fail.
- The store is owned by another Sortie, or does not open or migrate.
- The `access` block cannot be applied.
- The stored retries cannot be read (`failed to load retry entries`).
- The adapter of `agent.kind`, or a configured CI or forge adapter, cannot be constructed, the settings of a reaction are invalid, or the active reactions name different forges. An agent kind that only a dispatch rule names does not stop the start.
- A port that the operator chose is taken. Without a chosen port, Sortie warns and runs without the HTTP server.
- The state of the sign-in cannot be read, or the first sign-in cannot be prepared.

Other failures are logged, and the start goes on.

A stop signal during the start does not cancel the store writes of the `access` block or of the first sign-in. They finish, and Sortie then shuts down normally. A cancelled write would look like a broken database and fail the start.

## What is loaded from the store

Everything in this table is in place before the first tick. Apart from retries, a load that fails is logged and Sortie starts with none of that kind, until a later start reads the rows. The totals are an exception: they start at zero, and the next run that ends replaces the stored ones.

| State | Effect after the restart |
| --- | --- |
| Retries | Each fires at its stored due time, or at once if that has passed. Its issue stays claimed. A retry with a reaction kind [is not stored](retry-and-backoff.md#what-a-retry-keeps). |
| [Usage-limit holds](usage-limit-hold.md) | They still stop new sessions until the reset. An expired one has no effect. |
| [Parks](parks.md) | A parked issue stays out of dispatch. One that a person had released stays released, and its next run still gets the hand-over. |
| [Handoff holds](handoff-hold.md) | Held issues stay held, with commit, start, limit, and number of fixes. |
| [Stage hops](stages.md) | The hop count, the latest hop, and its hold continue. |
| Budget-hold notices | A hold that was already announced is not announced again. |
| [Attention acknowledgements](../observability/attention.md#what-a-restart-does) | An item that returns with the same `id` stays acknowledged. |
| Totals of all agent runs | They continue to count. |

- A notice record exists only when `budget.held` had at least one destination. A destination that is added after the restart therefore still gets the notice of a hold that nobody had heard of.
- A record without an issue ID, or an acknowledgement that cannot be parsed, is skipped with a warning.
- A [spend ceiling](spend-ceilings.md) of a day, week, or month stores no hold. The first tick or retry reads the spend from run history again, so the hold continues unchanged.
- The review comments that earlier runs were given are read when a review pass first needs them, not at startup. If that read fails, the pass waits one polling interval and starts nothing ([review comments](../reactions/review-comments.md)).
- Run history and the data of the last session of each issue stay in the store for queries.

## Runs that were active at the stop

At a stop, Sortie cancels the active runs and waits for them. It records a run that the stop cut short as `cancelled`, with the error `service shutting down` ([how long a stop can take](../observability/health-checks.md#how-long-a-stop-can-take)). After a crash, or when that wait runs out, no row exists for a run that was active.

No startup step looks for these runs. The first tick runs at once and finds their issues as ordinary candidates. An issue that is still active, and that no hold, park, or ceiling keeps back, starts again as a first attempt with a new session in the same workspace. This includes an issue that Sortie had moved to `tracker.in_progress_state`, which has to be an active state.

A fix that was running on an issue in the handoff state is not a candidate. Its [watch](../reactions/watch.md) returns through the recovery below.

## Recovery of pending reactions

A watch on a pull request is not stored. Sortie rebuilds it from run history, the tracker, and `.sortie/scm.json` in the workspace, because an issue that waits in the handoff state gets no further run that could create it. Recovery runs when `tracker.handoff_state` is set and a CI or forge adapter is configured.

Recovery narrows the issues in this order:

1. Take the newest run of each issue that was recorded as `succeeded`, had a workspace, and completed within the last 30 days, for at most 200 issues, the newest first.
2. Drop the issues that are running, have a retry, or are claimed.
3. Read the states of the rest. Keep an issue in the handoff state, and an issue with a handoff hold in any state that is not terminal.
4. Read the workspace metadata. Drop an issue without it, and one whose last push (`pushed_at`) is older than 30 days. Without a recorded push, the end of the run counts.

Because the cap comes before the tracker read, the state of an issue beyond it is never read. Its watch returns with a later run of the issue, or at a later start that reaches it.

A run whose handoff was withheld is `failed` and does not count in step 1. A run whose withheld handoff was lifted because the issue turned out to be terminal is `succeeded` and does.

Each reaction kind is rebuilt on its own, when it is configured and the metadata holds what it needs. CI, human review, bot review, merge conflict, auto-merge, and fix label need a head branch. The review label and merge completion need only the pull request.

For a held issue, recovery leaves the `ci` watch to the [handoff hold](handoff-hold.md), which creates it due at once, and the `merge-completion` watch to the end of the hold.

The number of tries, and whether a subject that already had its fix gets another, are in [What a restart rebuilds](../reactions/watch.md#what-a-restart-rebuilds).

`workspace.retention_days` has a lower bound of the same 30 days. The two windows MUST stay equal: with a shorter retention, the sweep could remove a workspace whose reactions recovery still needs.

### When recovery fails

If run history or the tracker cannot be read, recovery rebuilds nothing, logs `pending reaction recovery failed`, and runs again at the start of later poll ticks, before reconciliation, until it succeeds. Apart from a standing escalation, nothing else would bring back those watches before the next restart.

- After the failure at startup it runs on each tick for the first five failures. It then waits 30 seconds after the sixth, and twice as long after each later failure, up to 5 minutes.
- Each of these passes ends after one minute, which counts as a failure.
- It skips each kind that is already watched, and each issue that by then runs, has a retry, or is claimed.
- The first failure and every twentieth after it log `pending reaction recovery retry failed` at `Warn`, the others at `Debug`. Success logs `pending reaction recovery completed` with its counts.

Under [`--once`](once-mode.md) a failed recovery is not repeated.

### Standing escalations

A standing [escalation](../reactions/escalation.md) has its own record, and Sortie restores it after the recovery above, with its time, cause, subject, and number of tries. The restart therefore grants no second set of fixes and repeats no label or comment.

- A watch that recovery rebuilt takes its escalation back.
- For an issue that recovery did not reach, Sortie builds the watch from the newest successful run, whatever its age, and the pull request in the record. This reads neither the tracker nor the workspace.
- A record ends when its kind is no longer configured or its issue has no successful run (`reaction escalation record has no configured kind or run row, ending it`).
- A restored `merge-completion` escalation tries its [transition](../reactions/merge-completion.md) once more.
- The first tick then reads the issue. It releases the escalation of a terminal issue, and ends one whose issue has left the handoff state while Sortie does not drive it. Both happen before a reaction pass runs.

The log record `reaction escalation restore completed` holds the totals. If the records cannot be read, no escalation is restored (`reaction escalation restore failed`).

### What a restart costs a held issue

The waits of the check, the count of refused reads, the backoff, the end of the last run, and the commit of a run that failed are kept only in memory, so the waits and the count start again.

- **A fix that was running** is covered by the stored count. If its commit still fails, the next fix starts within `reactions.ci_failure.max_retries`.
- **A fix that was queued** had not been counted, and is scheduled again.
- **A rebase that was running** is lost, and the recovered watch starts another if the conflict is still there.
- **If the database is lost**, each held issue costs one more run, and none is stranded.

The label and the reason of a hold that ended with an escalation return with the escalation record and the [issue outcome](issue-outcome.md).
