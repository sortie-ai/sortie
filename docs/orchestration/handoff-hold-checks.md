# Checks of a handoff hold: which count and how a held head is judged

While a [handoff hold](handoff-hold.md) keeps an issue out of the handoff state, Sortie reads the checks of its pull request again and again and decides each time: end the hold, start a CI fix, or wait. This document says which checks count, what the decision is, and which token rights the reads need. What an end of the hold does is in [End of a handoff hold](handoff-hold-end.md).

## Which checks count

The hold waits for every check on the pushed commit, or on a later one. The checks that the base branch requires decide whether it passed. When the branch requires none, or the list cannot be read, every check is required.

- A check that failed or timed out starts a CI fix, required or not.
- A canceled required check is unfinished. A canceled optional check counts as finished.
- Checks named in `ignore_checks` do not count. Naming a required check there does not make the others required.
- Checks that share a name all count.

On GitHub, Gitea, and Forgejo, marking your main checks as required on the base branch is what makes Sortie wait for them, because a required check that has not reported yet keeps the handoff held. The token must be able to read the list. With a GitHub token that cannot read check runs, once everything it can see has passed, a required check that has not reported two minutes after Sortie first read the commit no longer holds the handoff.

| Forge | Checks that are read | Required checks |
| --- | --- | --- |
| GitHub | Check runs, commit statuses, and Actions workflow runs | Rulesets and classic branch protection |
| GitLab | Jobs and external statuses of the head pipeline | Every job without `allow_failure` |
| Gitea, Forgejo | Commit statuses | Status check patterns of the branch protection |

- **GitHub.** A `push` or `pull_request` workflow run that is not completed, or that waits for approval, is one unfinished check with the workflow's name.
- **GitLab.** A head pipeline that failed without any job or status is one failed check named `pipeline`. A head pipeline of another commit is one unfinished check named `pipeline`, or no check when the head commit has no pipeline of its own. A merged-results or merge-train pipeline runs on a commit of its own and stands for the head. A merged-results pipeline that was made from an older head is one unfinished check, also when the head has no pipeline of its own.
- **Gitea and Forgejo.** In a pattern, `*` matches any characters, `/` included, and `?` matches one. A pattern with other glob syntax makes every check required.

### Required checks that wait for a person

A required check that waits for a person, such as an approval, holds the issue until the limit, unless `ignore_checks` names it. A GitHub Actions job needs its workflow's name in `ignore_checks` too. Sortie then no longer sees that other jobs of that workflow have not started, and can hand off before they run.

### Verdict on the checks

One rule turns the checks of a head into an outcome. The *aggregate* is the forge's combined status of the commit, which is used when a token cannot read single checks. It also counts as known and empty when GitLab has no pipeline for the head. The first row that applies decides:

| Outcome | Condition |
| --- | --- |
| `failed` | A check failed or timed out. |
| `running` | A check is unfinished, the aggregate is running, or a required check is missing while there is no aggregate or it is empty. |
| `other_app_failed` | The aggregate failed. |
| `none` | Nothing was reported, and the aggregate has not passed. |
| `other_apps_unreadable` | The token may not read the aggregate. |
| `passed` | Otherwise. |

*The required checks passed* when the outcome is `passed`. They also passed when at least one check was reported, the required list was read and applies, and every required check that is left was seen green. The list applies when a reported check is marked required or `ignore_checks` left a required one out.

The CI reaction turns the same verdict into [its status](../reactions/ci-feedback.md#what-each-status-does). The counts of checks beside that status in the API are counted over all checks, so they can disagree with it: a canceled optional check counts as pending there.

## Check of a held head

A due `ci` watch of a held issue runs this check in place of the [normal CI pass](../reactions/ci-feedback.md). The CI watch window does not apply. *Later* means after the watch's usual backoff. `later(reason)` ends the hold with that reason when the limit has run out, and otherwise looks again later. So the checks are read before the limit applies. `end(reason)` is in [The delayed handoff write](handoff-hold-end.md#the-delayed-handoff-write).

```text
if the hold is switched off: look again later (the tick ends it)
if a run of the issue is active, or a fix is queued: look again on the next tick
read the pull request
  failed or not found: later(limit_reached)
if it is merged: end(merged)
if it is closed: end(pull_request_closed)
if it has no head: later(limit_reached)
if a pushed commit is known and the head is the one from before the run:
  if no other head was accepted since the run ended and this reading has stood for two minutes:
    end(commit_missing)
  later(limit_reached)
record the head, without renewing the count of fixes
  failed: later(limit_reached)
read the checks
  refused for a missing right, second time in a row: end(checks_unreadable)
  failed or refused: later(limit_reached)
settled = two minutes have passed since this process first read this head
stuck   = settled, the pull request conflicts with its base, and nothing will resolve it
late    = optional_not_passed if the required checks passed, else limit_reached

failed:
  if the issue is parked: look again later, waiting as parked
  if the limit has run out: stop(limit_reached)
  if triage answered for this head: handled, look again later; escalate, end(triage)
  if a mark still holds this head:
    if a fix of the issue has ended in this process: look again later
    else: stop(fixes_used_up)
  if a per-issue budget holds the issue: stop(fix_refused)
  if the retry slot is taken: look again later
  run triage: waiting or handled, look again later; escalate, end(triage)
  if the fixes used have reached max_retries: stop(fixes_used_up)
  start a CI fix
running:
  if stuck and only required checks are missing: end(merge_conflict)
  later(late)
none:
  if stuck: end(merge_conflict)
  if the pull request conflicts with its base: later(merge_conflict)
  if settled and the second look finds nothing running or failed: end(no_checks)
  later(no_checks)
  (when the aggregate may not be read, other_apps_unreadable takes the place of no_checks)
any other outcome:
  if a required check is missing, the head is not settled, and the limit has not run out:
    look again later
  if a required check is missing and the outcome is not other_app_failed:
    end(other_apps_unreadable)
  end(the outcome)

stop(reason):
  if a required check failed: end(reason)
  if a check is unfinished or a required check is missing: later(late)
  end(optional_not_passed)
```

A check that does not end the hold clears a reason that an earlier end stored. The exceptions are the checks that return before they read the pull request.

**Two minutes.** They let a workflow that starts on a push register first. They count from the first reading in this process, so a restart starts them again.

**A head that a mark holds.** The head was given to a fix. When that fix has ended and the head stays the same, the mark holds it only until the forge has had time to show a push, and then the next fix starts. The rule is under [Marks](../reactions/watch.md#marks-when-the-same-subject-gets-another-fix).

**Conflict that nothing will resolve.** A pull request conflicts when the forge reports it as `dirty` ([Merge conflicts](../reactions/merge-conflict.md#when-a-conflict-is-known)). Nothing will resolve it when the issue has no `merge-conflict` watch, when that watch has a standing escalation, or when a per-issue budget holds the issue. Otherwise the rebase runs as after a handoff and the hold goes on. Rebases that push nothing use up the tries, so the watch escalates and the hold can end. A forge that never reports `dirty` ends no hold with `merge_conflict`.

**Second look.** When nothing was reported, Sortie asks the forge the question that auto-merge asks before a merge, whether CI is green. A failed read looks again later. A `success` counts as nothing found, because GitLab gives it for a skipped pipeline, which ran no check. The question is not asked, and counts as nothing found, in these cases:

- `ignore_checks` left out a reported check. The answer cannot leave names out.
- The token cannot read single checks. The answer cannot show what is hidden.
- GitLab has no pipeline for the head. The answer stays pending while the merge request names the pipeline of an older commit.

## Token rights for reading checks

| Forge | Needed right |
| --- | --- |
| GitHub, check runs | `Checks: read` |
| GitHub, commit statuses and workflow runs | `Commit statuses: read` and `Actions: read` |
| GitHub, list of required checks | `Metadata: read` and `Contents: read` |
| GitLab | `read_api` |
| Gitea, Forgejo | `read:repository` |

On GitHub, commit statuses and workflow runs are read with every kind of token, so those rights matter for a GitHub App as well. A fine-grained personal access token cannot hold `Checks: read`. On a private repository Sortie then reads the workflow jobs in place of the check runs. Without the rights for the required list, every check is required.

With a token that cannot read check runs, `ignore_checks` cannot leave out a check run of another app, because the token cannot see it. The aggregate counts ignored checks too. So while an ignored check has not passed, Sortie treats a running or failed aggregate as unreadable.
