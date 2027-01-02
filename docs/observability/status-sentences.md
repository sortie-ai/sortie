# Status sentences and next outcomes

Sortie says in plain English what an issue is doing, what it waits for, how it ended, and what comes next. It writes these sentences itself, so every client of the API shows the same words and none has to interpret Sortie's state. This document holds the rules of the sentences, the translation of stored errors, and the way the list of next outcomes is made. The members that carry the sentences are described in [`openapi.json`](../openapi.json).

One table of templates words the sentences of this document, the texts of the [attention list](attention.md), the reason and the release text of a hold, agent session events, the answers to operator actions, and the [poll check](health-checks.md#poll-check). The stored text on the end of a [handoff hold](../orchestration/handoff-hold.md) is worded apart from it. Notifications have [templates of their own](notification-template-rules.md).

## When a sentence is made

Sortie makes a sentence each time it serves one, from the runtime snapshot, the configuration that the state route serves, and run history. It stores none, with one exception: the text that says why a handoff hold ended is stored with the issue outcome, because the limit, the counts, and the permission it names are stored nowhere else.

A relative time, such as "in 40s", counts from the `generated_at` of the response.

The structured members that a sentence is made from are served beside it. A client that needs data reads those members and does not parse the sentence, because the wording can change in any release.

## What a sentence may say

- **Recorded facts only.** A sentence states what Sortie has recorded for the row, in the configuration, or in run history.
- **Unknown figures.** A token figure that Sortie does not have reads `not measured`, never zero. A figure that is only a lower bound reads `at least`.
- **No clock time or date.** Sortie's own wording uses relative times. A UTC day, week, or month is named only as the window of a spend ceiling, the limit on the estimated cost of the whole Sortie instance.
- **No cost.** A status sentence and a next outcome name the money budget by its setting, `agent.max_cost_usd`, without an amount. The `why_text` of an attention item does state the estimated cost and the ceiling when the item is a money budget hold or a spend ceiling hold.
- **Stages only with stage chains.** A workflow that never had stage chains yields no wording about stages. After its chains are removed, an issue that was handed off because its last hop was not made still names the stage it did not reach.
- **No issue key.** A long status sentence, a next outcome, and the `why_text` and `clears_text` of an attention item do not name their issue, because the response already shows it. The `release_text` of a hold follows the same rule. A blocker's key does appear, because it names another issue. The `outcome_text` of an operator action can name the issue, because a client shows it alone.
- **Secrets masked.** Masking happens when the sentence is made, so a value registered as a secret after it was stored is masked too.

Text that a sentence quotes, such as an agent's message or the detail of a stored error, is passed on with its secrets masked. It can therefore hold an amount or a clock time, for example the time at which a usage limit resets.

A short status sentence ends without a period, and a long one ends with a period. Both are always present. Sentences are English and are not translated.

## When a sentence cannot be rendered

Sortie serves `Status not available` in place of a sentence that fails to render, and logs `status sentence render failed` at level `error` with the name of the template. The request is otherwise answered as usual, and an attention item stays in the list. A next outcome is the exception: a pair whose condition or text fails is left out of the list.

## Sentences of a hold

The `reason_text` of a hold is the `status_text` of its row. The `release_text` comes from the same entry of the table. It is empty for a hold whose reason says enough, such as a wait for a free agent slot.

## Sentences of a handoff hold and its end

A commit reads as its first seven characters. Commits, check names, and permissions stand between backticks.

| Where | `status_text` | `status_text_full` |
| --- | --- | --- |
| An issue whose handoff is held | `The handoff waits for the checks of commit <commit>`, or `of the pull request` while no commit is known | The same, with a period |
| A pending CI reaction whose escalation began with the end of the hold, and the issue whose state it decides | `Handed off without passed checks` | The stored text, `handoff_checks.text` |
| An issue known only from run history, whose outcome has `handoff_checks` | As for any ended issue | The stored text, `handoff_checks.text` |
| The `issue_outcome` object | As for any outcome | As for any outcome |

## Sentence of a wait for an approval

When the `review` row decides the status of an issue because it [waits for an approval](../server/issue-status.md#the-deciding-row), the short sentence is `Waiting on approval of #<number>`.

## Stall sentences

A running session that has been silent for a while carries the same warning in each client. The short form reads `No events for <silence>; Sortie stops it after <timeout>`.

The silence counts from the last agent event, or from the start of the run while there is none, up to `generated_at`. It is rounded down, so the sentence stays true until the next event arrives. The timeout is `agent.stall_timeout_ms` as of the latest poll tick.

The sentence appears once `generated_at` has reached `quiet_at`. A client that shows it on time requests the state again at `quiet_at`, because the passing of time alone sends no change signal.

`stall_off_text` says that stall detection is off and that Sortie will not stop the session as stalled. The dashboard shows the stall sentence on the issue page and in the session view, not on a list row.

## Stored errors in plain words

Sortie stores the error of a run or a retry in its original form, because queries on run history match its prefixes. The API translates it in the `error` of a run, in the `error` and the status sentence of a scheduled retry, and in `last_error` of an issue. An error that matches no form below is served as stored. Its secrets were masked when it was recorded. A run and a status sentence mask it again when they are served, but the `error` of a scheduled retry and `last_error` do not, so a secret registered later stays visible there.

A leading `worker exited: `, which a retry puts before the error of its run, is removed first.

### Withheld handoffs

The stored text begins with `handoff withheld: `.

| What follows | Served sentence |
| --- | --- |
| Absence of work was observed | `The agent finished without changing anything, so Sortie did not hand the issue off.` |
| The evidence could not be determined | `Sortie could not tell whether the agent changed anything, so it did not hand the issue off.` |
| Any other text | `Sortie did not hand the issue off: <text>.` |

### Errors of an agent session

| Stored form | Served sentence |
| --- | --- |
| `agent turn N: agent: <kind>: <message>`, `agent session start: agent: <kind>: <message>` | One sentence for each error kind of an agent adapter, then a colon and the message |
| The same with kind `turn_cancelled` | `Sortie stopped the session before the agent finished turn N.`, or `finished starting` for a session start; no message |
| The same with kind `turn_timeout` | `The agent did not finish turn N within the turn time limit, so Sortie stopped it.`; no message |
| The same with an unknown kind, or an error without a kind | `The agent reported an error: <message>.` |
| `agent turn N ended: <reason>` | The sentence of a canceled or a failed turn, or `The agent ended turn N early (<reason>).` |

An error without a kind that ends in `context canceled` reads as a canceled turn. One that ends in `context deadline exceeded` reads `The run ran out of time.`

### Errors of Sortie's own steps

| Stored form | Served sentence |
| --- | --- |
| `workspace preparation`, `mcp config generation`, `prompt render (turn N)`, or `issue state refresh (turn N)`, then a cause | `Sortie hit an error while <doing>: <cause>.` |
| The same, when the cause is a cancellation | `Sortie stopped the run while <doing>.` |
| The same, when the cause is a passed deadline | `Sortie gave up on <doing> because it took too long.` |
| `worker panic: <value>` | `Sortie hit an internal error while running the agent: <value>.` |
| `context canceled` alone | `Sortie stopped the run before it finished.` |
| `context deadline exceeded` alone | `The run ran out of time.` |

### Stops and results the orchestrator records

| Stored form | Served sentence |
| --- | --- |
| `CI checks failed on ref <sha>` | `The CI checks failed on commit <sha>.` |
| `money ceiling reached: used <amount> of <ceiling>` | `Sortie stopped the run because the issue's estimated cost, <amount>, reached its limit of <ceiling>.` |
| `token ceiling reached: used <n> of <limit> tokens` | `Sortie stopped the run because the issue used <n> tokens, reaching its limit of <limit>.`, with both figures shortened, such as `1.2M` |
| `stall timeout exceeded` | `The agent sent no event within the stall timeout, so Sortie stopped the run.` |
| `issue reached terminal state: <state>` | `Sortie stopped the run because the issue moved to <state>, a final state.` |
| `issue left the active states: <state>` | `Sortie stopped the run because the issue is no longer in an active state (now <state>).`, without the parentheses when no state was recorded |
| `service shutting down` | `Sortie stopped the run because the service was shutting down.` |

### The detail after the colon

The message or cause after the colon is cleaned first:

- The stems `agent turn N: `, `agent session start: `, and `agent: <kind>: ` are removed from its start.
- A closing `context canceled` or `context deadline exceeded` is removed.
- A detail that adds nothing is left out. It adds nothing when each of its words is in the sentence already or is a filler word such as "the" or "your". `You've hit your limit` after the sentence on a usage limit is left out. A detail that adds one word, such as a reset time, stays whole.

## Next outcomes of an issue

`next_outcomes` in the answer for one issue lists pairs of a condition and a text: what can happen next, and what Sortie then does. A client can show the branches ahead without knowing the workflow. The rules for sentences above apply to both parts.

For a work session on the stage `specify`, whose next stage is `implement`, in a workflow without budgets, the list is:

```json
[
  {"condition": "If the run succeeds", "text": "Sortie adds `stage-implement`, and a poll tick then starts stage implement in a new session."},
  {"condition": "If the run fails", "text": "Sortie retries with exponential backoff."}
]
```

At the limit of consecutive stage moves, `dispatch.max_consecutive_hops`, the pair for a success says instead that the next stage does not start and that Sortie moves the issue to the handoff state.

### Which pairs are listed, and in which order

1. **Handoff hold.** An issue under a handoff hold gets, unless it is parked (Sortie waits for a person to remove a label or move the issue), `When the checks of the pull request pass` and `Sortie moves the issue to <state>.`
2. **The work itself**, from the first of these that exists:
   - a running session: what follows its success, its failure, and a reached budget
   - a scheduled retry; a paused one gives no pair, and the label below is then not listed either
   - a wait for the label of the next stage
3. **Pending reactions**, by kind: failing CI, review comments, bot review comments, merge conflict, auto-merge, merge completion, the review label, and the fix label.

A session that a pull request reaction or a label command started gets no pairs in the second step, because the pending reactions say what follows it. A budget hold adds no pair of its own, but a pair for a waiting stage label then says that the budget holds the issue. An issue whose work has ended has only the pairs of its handoff hold and its pending reactions. The list is empty when nothing applies, and for an issue known only from run history.

While a retry is already scheduled beside a running session, the pair for a failure is left out, and without `tracker.handoff_state` also the pair for a success.

### When a reaction yields no pair

- The configuration in effect does not have the reaction. In the same way, a pair never names a stage that the dispatch rules do not have.
- The reaction has escalated, or auto-merge has used up its merge calls.
- The reaction has a watch end, and less than one second is left in which a check can still lead to the outcome.
- The issue is parked, for any reason, and the reaction is failing CI, review comments, bot review comments, or a merge conflict. Those reactions wait during a park. Auto-merge, merge completion, and the label commands keep their pairs.
- The reaction is one of those same kinds, and its `wait` is `issue_state` or `budget`.
- The reaction is a label command, and a session or a retry for the same command is ahead of it.

### How a pair is worded

- **Pull request.** A pair says "the pull request". It gives the number only when the pending reactions of the issue watch more than one pull request.
- **Time left.** For failing CI, review comments, bot review comments, a merge conflict, and auto-merge, the condition says what a check finds and how much time is left for it, up to `watch_ends_at`. For review comments Sortie subtracts one poll interval, and the [debounce time](../reactions/review-comments.md#debounce) unless it is already running, because a comment found later than that is no longer acted on.
- **Budget holds.** An outcome that would start a session says that Sortie holds the issue instead when a budget is used up. The money budget comes first, then the token budget, then the session budget, which is the order of the dispatch checks.
- **Budget stops.** A running work session also gets a pair for reaching the money budget, then one for the token budget. Each says that Sortie stops the session and holds the issue at that budget. Each needs its budget to be set and an agent kind that reports usage.
- **Triage and escalation.** An outcome that a [triage command](../reactions/triage-command.md) replaces says that the command runs. An outcome whose tries are used up says that the reaction escalates. When both apply, failing CI and a merge conflict run the triage command, and review comments and bot review comments escalate.

### What the list leaves out

The list is not complete, and a client must not read a missing branch as one that cannot happen. These are missing because the configuration does not decide them:

- a stop that the agent requests
- an edit by a person in the tracker or on the pull request, other than a label command
- a failed call to the tracker, the forge, or the store
- a withheld handoff, a token limit of the model, and the parks they lead to
- a hold at a spend ceiling of the whole instance
- a wait for a free agent slot
