# Parks: issues that wait for a person

A park holds an issue out of dispatch because a further run would not help until a person acts. Sortie parks an issue when the agent says it is blocked, when runs keep producing no work, or when a run ends with an error that no retry cures. The park is stored, and a label on the tracker issue shows it. A person ends it by removing the label or moving the issue to another state.

Two other holds look similar and have their own rules: a used-up budget ([spend ceilings](spend-ceilings.md)) and a handoff that waits for checks ([handoff hold](handoff-hold.md)).

## Park reasons

| `reason` | Parks when | Runs it applies to |
| --- | --- | --- |
| `agent_blocked` | The agent wrote `blocked` to [`.sortie/status`](../agents/status-file.md) | Runs that drive the issue state |
| `handoff_absence` | The [count of consecutive absences](handoff.md#consecutive-absences-and-their-ceiling) reached its ceiling | The count is per issue |
| `turn_token_limit` | The run ended at a token limit of the model | Runs that drive the issue state |
| `agent_refused` | The run ended as `turn_refused` | Ordinary runs |
| `input_required` | The run ended as `turn_input_required` | Ordinary runs |
| `outcome_unknown` | The run ended as `turn_outcome_unknown` | Ordinary runs |

- An **ordinary run** is a new run, a retry, or a continuation. It has no reaction kind.
- A **run that drives the issue state** is an ordinary run or a CI, review, bot review, or merge conflict fix. A label command run is neither.

None of these endings is retried. An issue that Sortie observes in a terminal state at the exit is not parked for an error ending (`turn_token_limit`, `agent_refused`, `input_required`, `outcome_unknown`) or for absences; its claim is released. A `blocked` exit is tested first and parks even then.

### Endings that park nothing

- A label command run parks nothing, whatever its ending. When it is blocked or ends with one of these errors, it releases its claim.
- A fix run that is refused, asks for input, or ends with an unknown outcome releases its claim and has used its try. A token limit parks a fix run too, because it would stop the next fix as well.
- A [credential check](../agents/credential-verification.md) that ends with one of these errors ends the run as `credential_unverified`, which is retried. Its prompt carries nothing of the issue.
- One of these errors in a [self-review](self-review.md) turn only ends the review phase.

## What a new park does

When it parks an issue, Sortie:

1. cancels the queued retry of the issue, whatever started it, deletes its stored row, and releases the claim;
2. stores the park, which replaces an earlier park or a release of the same issue that no run has used yet;
3. resets the count of consecutive [stage hops](stages.md);
4. increments `sortie_issue_parks_total` with the reason and logs `issue parked` at level `warn`, with the reason, the recorded state, and the label. For `handoff_absence` the record also names the count, the ceiling, and its setting;
5. starts the write of the parking label.

An issue can be parked while its handoff waits for checks, for example after a CI fix. A park for `agent_blocked`, or one for `handoff_absence` taken at the end of a run, also ends the issue's handoff hold. After a park for `turn_token_limit` the hold stays, and its limit does not run out during the park.

If the store rejects the park, Sortie logs `failed to persist park record`. The park then holds until the process ends, and a restart does not restore it.

### What waits during a park

- The poll tick starts no run of the issue, whatever the budgets allow.
- A retry timer that fires for a parked issue starts nothing, unless it belongs to a label command. It deletes the retry, releases the claim, and logs `issue parked, releasing claim`. This holds under every `tracker.handoff_evidence` policy.
- The CI, review, bot review, and merge conflict reactions wait as `parked`, for any park reason. The [rules of a hold](../reactions/waits.md#holds-parked-budget-and-issue_state) say how a wait moves the watch window, and [Reaction watch](../reactions/watch.md#what-the-end-of-a-fix-leaves) what happens to the try and the mark of a fix that the park ended.
- Label commands still run, because a person issues them, unless a per-issue budget holds the issue. Auto-merge and merge completion go on, because they start no agent run.

## Parking label

The label is the `escalation_label` of `reactions.review_comments`, or `needs-human` when that block or value is absent or empty. Sortie reads it once at startup, so a changed label needs a restart.

Only the name is taken from that block. The reaction need not be active, `escalation: comment` does not turn the label into a comment, and the labels of other reactions play no part. The name comes from `review_comments` because this park comes just before a human review. The labels of the CI, merge conflict, and auto-merge reactions describe other problems.

### Confirmation and repeated writes

Sortie confirms a label only when a later read of the issue shows it. A successful write confirms nothing, because a tracker listing can lag behind the write. Without this rule, a late listing would look like a person who removed the label. What an adapter owes here is in the [tracker contract](../trackers/tracker-contract.md).

A failed write logs `park label write failed` and leaves the park in place. A poll tick writes the label again when a read shows the issue still parked, without the label, and in a state that is neither empty nor terminal:

- One write runs at a time, with a limit of 30 seconds.
- The next write can start 30 seconds after the start of the first. The wait doubles after each later write, up to one hour.
- Repeated writes log at `debug`. The repeat that follows the fifth write logs `park label still not observed, writing it again with backoff` at `warn`, once.

Without the repeat, a failed first write would hold the issue for good, with no label to explain it or to remove.

### Release does not remove the label

Sortie never removes the parking label itself when a park ends. After a move to another state the label stays on the issue until a person removes it. The [label of a handoff hold](handoff-hold-end.md#the-label-of-a-hold) can have the same name and has its own removal rule.

## Release by a person

A person releases a park of any reason in either of these ways. Sortie acts on the one it observes first:

- **Move the issue to another tracker state** than the one recorded for the park. States are compared without case.
- **Remove the parking label**, after Sortie has confirmed it. Removing a label that Sortie has not yet seen releases nothing, and Sortie writes it again.

Any other change, such as a new comment, releases nothing. Change what stopped the run before releasing: after `turn_token_limit`, for example, a prompt that was too long by itself stops the next run too.

Raising `agent.max_consecutive_absences` or setting `tracker.handoff_evidence: off` releases no existing park. They affect only whether a new one is taken.

### How the poll tick observes a release

1. For a parked issue among the candidates, the tick uses the candidate's state and labels.
2. All other parked issues are read in one batched call for states and labels. The call ignores `tracker.query_filter`, so both gestures work for an issue that the filter excludes or that left the active states. If it fails, these parks stay, and Sortie logs `parked issue state read failed, retaining parks`.
3. A state that differs from the recorded one is confirmed by reading the issue directly. The listing can trail Sortie's own transition, and that must not look like a move by a person.

```text
function confirmed_park_state(park, issue_id, listed_state):
  if listed_state is empty or park.parked_state is empty or listed_state equals park.parked_state, ignoring case:
    return listed_state
  read, err = tracker.fetch_issue_by_id(issue_id)
  if err:
    return ""                # an empty state releases nothing
  return read.state
```

A failed direct read logs `parked issue state confirmation failed, retaining park`, and the next tick tries again. The tick judges releases before it looks for new absence parks, so an issue released on a tick is not parked again on the same tick.

### The recorded state

`parked_state` is the state Sortie observed when it parked the issue. At the end of a run it follows the [written-state rule](reconciliation.md#the-state-sortie-wrote-itself): a read that still shows the state from before the run's own in-progress transition is passed over. If a person moves the issue back to that earlier state, the direct read still sees a move and releases the park.

A park taken by the retry timer records no state, because the timer parks before it reads the tracker. The first later observation fills in the state and releases nothing on that tick.

### What a release does

A release by either gesture:

- sets the count of consecutive absences to zero, whatever the reason of the park, so an absence park does not return at once;
- resets the count of consecutive stage hops;
- ends the [handoff hold](handoff-hold.md) of the issue;
- keeps the park record as a pending release for [the first run](#the-first-run-after-a-release);
- logs `issue unparked` with the trigger `label_removed` or `state_changed`.

When the state that released the park is terminal, Sortie also records a `terminal` [issue outcome](issue-outcome.md).

## Release without a person

| Trigger in `issue unparked` | When |
| --- | --- |
| `evidence_observed` | A run of the issue ends with the verdict [work observed](handoff.md#evidence-of-work) |
| `handed_off` | A [handoff hold](handoff-hold.md) ends and the handoff state is written |

Both work for every park reason and reset the same counts. They are not a person's answer, so they delete the park record and hand nothing to the next run. Under `tracker.handoff_evidence: off` no verdict exists, so the first one never happens there, also not for a run that declared `no-change-needed`.

## The first run after a release

The issue's next dispatch from a poll tick uses the pending release. Retries, reaction runs, and label commands neither use nor consume it. A release into a terminal state stays pending until the issue is reopened and dispatched.

Before that run starts, Sortie reads the issue's comments and then its own record of the comments it posted. If either read fails, no run starts: the issue is held with the reason `park_comments_unread`, and the next tick reads again. So the run never starts on a partial view. Once the run exists, Sortie deletes the release and logs `park release handed to run`.

### Agent session

The run resumes the agent session of the run that the park follows if all of these hold:

- That run had no reaction kind and ended normally. A run whose handoff was withheld counts as ended normally.
- It recorded a session, and the agent still holds it.
- The agent kind and the prompt template are the same as then.

Otherwise the run starts a new session. This is always so after the token limit, refusal, input, and unknown-outcome reasons, because those runs did not end normally.

### The `park` template variable

`park` is set on turn 1 of this run only. It carries the reason, the agent's stop statement, the times, the gesture, and `park.comments`. Its fields are in [prompt templates](../configuration/prompt-templates.md#park).

With `comment_feed` off, `park.comments` holds the comments created since the parked run sent its last prompt:

- The whole second of that prompt is included, so an answer written during the last turn is not lost. A park that recorded no last prompt starts at its own time, cut to the whole second.
- A comment whose time cannot be read is included. When no start time exists, every comment is.
- Every comment that Sortie posted and recorded is left out, whatever its time. The stop statement therefore reaches the run once, through `park.statement`. Comments the agent posted with its own tools stay in.

With `comment_feed` on, `park.comments` holds the comments the [feed](comment-feed.md) delivers on turn 1, those given to earlier sessions first. `issue.comments` carries every comment of the issue in both cases.

## The run a park follows

A park stores the run it follows: dispatch rule, stage position, agent kind, configured model, and what the first run after a release needs (session, template, stop statement, last prompt).

- A park made at the end of a run follows that run.
- A park made by the retry timer takes the rule, stage position, agent kind, and model from the retry, and the rest from the newest agent run.
- A park made by a poll tick follows the newest agent run in run history.

If run history cannot be read, Sortie logs `park dispatch context read failed` and parks anyway. A park from a poll tick then has no run until it is released, and one from the retry timer lacks only what comes from run history.

### Title, link, type, and labels

A park also stores the title, link, type, and labels of the issue, without its own parking label. A park that holds none of them takes them from the next poll tick: from the candidate, or from one direct read when the candidates omit the issue and the batched read finds it. A failed direct read is tried again on the next tick.

A park that holds a title or link but no labels takes the type and labels from a candidate only. A title or link it already holds is never replaced.

## Shutdown and restart

- **Shutdown**: while Sortie waits for running workers to end, a worker exit parks under the same rules, with the same parking label and absence ceiling as in normal operation.
- **Restart**: Sortie loads parks and pending releases from the store, so a restart neither lifts a park nor loses a release. A row without an issue ID is skipped with the warning `skipping malformed park record`.
- **Label after a restart**: a label not yet confirmed is written again on the first tick that reads the issue without it.
- **Failed load**: Sortie logs `failed to load park records, starting with none` at `warn` and starts without them, so parked issues can be dispatched. The rows stay in the store, and a later start loads them again.

The stored row is described in [tables of issue state](../storage/tables-issues.md#parked_issues), and how a park appears to an operator in [attention](../observability/attention.md).
