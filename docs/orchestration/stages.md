# Stages: stage labels, chains, and hops

A stage is a [dispatch rule](dispatch-rules.md) that an issue reaches by a label. Rules can be linked into a chain, for example specify, implement, and verify. When a run of one stage succeeds, Sortie replaces the stage label, and the next stage runs in a new session with its own prompt, agent, and settings.

| Term | Meaning |
| --- | --- |
| Stage label | The label in a rule's `stage` key. An issue that carries it runs on that rule. |
| Chain | Rules linked by `next`. It starts at a rule that has `next` and that no other `next` names. |
| Hop | The move of an issue to the next stage after a successful run. |
| Pass | The runs of one issue that share a chain identifier, from its first run through the hops that follow. |

```yaml
tracker:
  active_states: ["To Do", "In Progress"]
  handoff_state: Human Review

dispatch:
  rules:
    - name: specify
      match:
        labels: ["feature"]
      next: implement
      template: ./prompts/specify.md
    - name: implement
      stage: stage-implement
      template: ./prompts/implement.md
```

In this excerpt, an issue labeled `feature` runs `specify`. When that run succeeds, Sortie adds `stage-implement` and leaves the tracker state alone. The next poll tick starts `implement`, and when that succeeds, the issue moves to `Human Review`.

The first rule of a chain needs no stage label, so a person starts the chain with an ordinary label. Moving the issue from `Human Review` back to an active state runs `implement` again, because its label is still there. Removing `stage-implement` sends the issue back to `specify`.

## Settings

No key has an environment variable.

| Key | Type | Default | Values | When a change applies | Effect |
| --- | --- | --- | --- | --- | --- |
| `dispatch.rules[].stage` | string | none | A label, see [Rules for a stage label](#rules-for-a-stage-label) | Future claims; the value for hooks, the next run | Selects the rule by this label. |
| `dispatch.rules[].next` | string | none | The name of another rule that has `stage` | The next worker exit, also of a claimed issue | The stage that follows a successful run. |
| `dispatch.max_consecutive_hops` | integer | The larger of `10` and the hops of the longest chain; null selects it | At least `1`, and at least the hops of the longest chain | The next worker exit; the count of an issue is kept | Limit on hops of one issue in a row. |

- The hops of a chain are its rules minus one.
- A rule with `stage` or `next` must have a name. A rule with `stage` cannot have `match`.
- Each rule has at most one `next`, and the links must not form a loop. Chains can share their last rules.
- `next` requires `tracker.handoff_state`, because an issue ends there when a hop is not made.

### Rules for a stage label

A stage label is taken literally. It has no patterns and no `$VAR`, and white space around it is part of it. Tracker labels have none, so a label written with such white space loads and never selects its rule.

The case of letters is ignored everywhere: when a rule is selected, when two rules are compared, and in the check against other names. Two rules cannot have the same stage label.

A stage label must not equal a name that has another meaning. Otherwise, putting an issue on a stage would also change its state or mark it as escalated. The preflight error `dispatch.stage.collision` reports each rule and each of these names that its label equals:

- an entry of `tracker.active_states` or `tracker.terminal_states`;
- `tracker.handoff_state`, `tracker.in_progress_state`, or `tracker.no_change_state`;
- the `escalation_label` of each configured reaction, including the default label of a reaction that does not write one. A `ci_failure` block without a `provider` does not count;
- the [parking label](parks.md).

The check reads only the configuration being validated and asks no tracker. Most reaction settings take effect after a restart. Until then, a running Sortie still applies the old label while the check compares the new one.

## Which stage an issue runs

Stage labels are checked before the rules without `stage`, so an earlier rule or a catch-all cannot take the issue. Sortie selects in this order:

1. **The target of the last hop**, while the issue carries the label that hop added and a rule of that name exists. Sortie recorded where it sent the issue, so an old label that could not be removed does not matter.
2. **The stage label of the issue.** If it carries the labels of several stages, the one furthest along `next` is selected: a rule from which `next` leads to another of these stages is set aside. Of the rules that remain, the first in the list is selected.
3. **The rules without `stage`**, if the issue carries no stage label. See [How a rule is selected](dispatch-rules.md#how-a-rule-is-selected).

An issue with the labels of several stages draws the warning `several stage labels found`. It names these labels in the order of the list and the selected rule. It is logged each time Sortie selects a rule for the issue: on a poll tick, and for a retry that is routed again.

For example, with a catch-all rule `everything` first, and then `plan` with the stage `Stage-Plan` and `implement` with `stage-implement`, without `next`:

| Labels of the issue | Rule | Warning |
| --- | --- | --- |
| `bug` | `everything` | no |
| `stage-plan` | `plan` | no |
| `stage-implement`, `bug` | `implement` | no |
| `stage-plan`, `stage-implement` | `plan` | yes |
| `stage-review` | `everything` | no |

With `next: implement` on `plan`, the issue with both labels runs `implement`.

Moving a stage label on an issue that Sortie has claimed changes nothing until the claim is released. See [What a claim keeps](dispatch-rules.md#what-a-claim-keeps-freeze-at-dispatch).

## When a hop is due

A hop takes the place of the handoff. It is due when the run would otherwise move the issue to the handoff state and the run's rule has `next` in the configuration in force at the exit. The conditions of that move are in [Handoff](handoff.md). In particular, no hop follows:

- a run that failed, timed out, stalled, or was cancelled;
- a run that the agent ended as `blocked`;
- a run whose handoff the evidence policy withholds;
- a label command;
- an issue that is terminal or no longer active. Where terminal states are configured, Sortie reads the state once more just before the hop.

A run that ends with `no-change-needed` hops like any other success, and the next stage sees the outcome `no_change`. `tracker.no_change_state` then applies only if the hop is not made.

With [`hold_handoff`](handoff-hold.md), a hop that is due is tried before the wait for checks. So only the last stage of a chain waits, or a stage whose hop is not made.

## What a hop does

1. Sortie checks the [hop ceiling](#the-hop-ceiling).
2. It adds the stage label of the next rule.
3. It stores the hop record: the new count, both rules, the label, the outcome, and the chain. The same transaction deletes the stored retry of the issue.
4. It releases what the finished stage left: the queued retry, pending reactions and their counters, standing escalations, a held handoff, and the claim. Nothing of the old stage can then run beside the next one.
5. It removes the other configured stage labels that the issue carried when the run was dispatched. A stage label that someone added during the run stays, and the hop record routes past it.
6. It stores the result on the run and sends the [stage event](../observability/notifications.md#event-catalog).

A hop writes no tracker state, sets up no reactions, and does not count as a handoff transition in the metrics. The issue stays active. Only a poll tick starts the next stage: with a new claim, a new session, and the usual move to `tracker.in_progress_state`.

### Result of a hop

| Result | Meaning | Log record | What follows |
| --- | --- | --- | --- |
| `advanced` | The label was added, and the old ones are gone | `stage hop made` | The next stage |
| `partial` | The label was added, and an old one could not be removed | `stage hop made, stage labels left on the issue` | The next stage |
| `failed` | The label could not be added | `stage hop not made`, `reason=add_failed` | The handoff |
| `ceiling` | The count has reached the ceiling | `stage hop not made`, `reason=ceiling` | The handoff |

`advanced` and `partial` send `stage.advanced`. The other two send `stage.not_advanced` before the handoff. Only `stage hop made` is logged at `info`; the other records are warnings.

A label that is left over stays until the next hop removes it or a person does.

### When the hop is not made

The run then ends as if its rule had no `next`: the issue moves to the handoff state, or to `tracker.no_change_state` after a `no-change-needed` run, and waits for a person. A failed hop is not tried again, because that would repeat a whole agent run for one label.

After a failed add, Sortie reads the issue once if it carried a stage label at dispatch. The warning names the labels that are now missing as `missing_stage_labels`. This matters where stage labels form a group that allows one label at a time: the tracker can drop the old label and then refuse the new one. Sortie does not restore a lost label.

If a reload removed the rule, its `next`, the rule that `next` named, or that rule's `stage`, no hop is due. The handoff follows, without a warning, a result, or an event.

## Waiting for the target label

A candidate list can trail the label write and still show the old stage. Without a check, the old stage would run again. After a hop, Sortie therefore starts the issue only when a read has shown the added label, or has shown that it is gone.

If the candidate list shows the label, the wait is over. If not, the dispatch pass reads the issue directly, once per tick:

| The direct read shows | What happens |
| --- | --- |
| The label, on an active issue | The next stage starts. |
| An active issue without the label | The wait ends, and the issue is routed by the labels of this read. It logs `stage hop target label absent, hold released`. This frees an issue whose label a person or an automation removed. |
| A terminal state, or a named state that is not active | The hop count is reset, and nothing starts. |
| No state | The issue is held for this tick. A label edit can show an issue without a state label for a moment. |
| An error | The issue is held for this tick, with the warning `stage hop target read failed, holding issue`. |

A held issue has the [hold reason](polling-and-selection.md#the-dispatch-pass) `stage_hop_unconfirmed`. An issue that the candidate list does not contain is not read here. [Reconciliation](reconciliation.md) reads it.

Once a read has ended the wait, it stays ended after a restart. Retries need no such wait, because a hop leaves none behind.

## The hop ceiling

The ceiling stops a loop, for example when a label automation keeps sending an issue back to an earlier stage. Sortie counts the hops of each issue in a row and stores the count. When the count has reached `dispatch.max_consecutive_hops`, the next hop is not made.

A reset deletes the hop record with its count and logs `stage hop count reset` with a `trigger`:

| `trigger` | The count is reset when |
| --- | --- |
| `handoff` | The issue reaches the handoff state, or `tracker.no_change_state`, by Sortie's write at an exit or after a [held handoff](handoff-hold.md), or by a person's move that Sortie takes as the handoff |
| `terminal` | The issue is seen in a terminal state |
| `not_active` | The issue is seen in another state that is not active |
| `parked` | The issue is parked |
| `unparked` | A park of the issue is released |

Worker exits, reconciliation, retries, and the [wait for the target label](#waiting-for-the-target-label) can all see such a state. Reconciliation reads every issue that has a hop record on each tick, also when it is not running. A reading without any state resets the count only at the second such reading in a row by reconciliation.

These do not reset the count: a stage label that moves while the issue stays active, a failed handoff write, a withheld handoff, a reload, and reaching the ceiling itself. A moved label cannot be told apart from an automation that builds a loop.

## Passes and the chain identifier

A chain identifier ties the runs of one pass together.

- A run that no hop led to starts a pass, with a new random identifier. It differs from session and dispatch identifiers, so a public comment can show it.
- A run of the hop's target rule continues the pass of the run that made the hop, as long as the hop record exists. Retries and reaction runs that keep their rule continue the pass of the run before them, also after a restart.
- A retry that is routed to another rule continues the pass only if that rule is the target of the last hop. Otherwise it starts a new one.
- A stored run or retry from a version without chain identifiers has none. A retry without one gets a new identifier when it starts.

The start of the first run dates the pass, and every later run, retry, park, and pending reaction of the pass keeps that time. It is unknown for a row that an upgrade could not date, a hop record without a pass time, a budget hold without a dispatch context, and a park that records no run.

Each run also carries the previous stage and its outcome, `succeeded` or `no_change`, for the `stage` object of [prompt templates](../configuration/prompt-templates.md). A retry keeps these values as long as it keeps its rule. [Run statistics](../observability/run-statistics.md#chain-funnels) count passes by stage.

## Where an issue is on its chain

The API and the dashboard show the position of an issue on a chain. The position belongs to the rule of its run, retry, park, or pending reaction, and between two stages to the target of the hop.

- If several chains contain the rule, the first one that has the previous rule directly before it is used. Between two stages, the previous rule is the one whose run made the hop. If no chain has it there, or there is no previous rule, the first chain that contains the rule is used.
- The chain and the ceiling follow the configuration as of the last poll tick. The rule and the previous rule stay as they were at dispatch. After a reload removed the rule from every chain, the issue has no position.
- An issue on the first stage has a position before any hop was made.

### Between two stages

From the hop until the next run starts, the issue is listed as between stages. It leaves the list when a run is dispatched or its hop count is reset. It is never listed as running or waiting for a retry at the same time, but a budget can hold it meanwhile.

- The agent kind and model shown are those that the target rule resolves to. They are set at startup, and each poll tick refreshes them. They are unknown while no rule with a stage label has that name.
- The labels shown are those of the dispatch read, without the stage labels that the hop removes and with the one it adds. They are recorded before the removals, so a label that could not be removed is missing from them.
- A restart restores the issue's type, labels, and state with the hop. A hop record from a version that did not store them shows none until the next stage starts.

## Failures and restarts

If the hop record cannot be stored, Sortie logs `failed to persist stage hop` and goes on with the record in memory, so the wait and the count work until a restart. It treats a failed write of the end of the wait, of the start of the next run, or of a reset in the same way. If the result cannot be stored on the run, or the run itself could not be stored in run history, the run shows no result. The decision still stands, and the event is sent.

At startup, Sortie loads the hop records before the first tick. If they cannot be loaded, it starts without them, and every count begins at zero.

What a crash during a hop leaves depends on the step it interrupted:

- **Before the label is added.** There is no record, and the old stage runs again.
- **After the label, before the record.** The issue has both labels and no record. If the candidate list shows the new label, the next stage runs as a new pass, without a previous stage, and the hop is not counted. If the list still trails, the old stage runs again, and its hop adds the label a second time without effect.
- **After the record, before the old labels are removed.** The count and the wait are restored, and the next stage runs in the same pass once a read shows its label. An old label stays until the next hop or a person removes it.
- **After the old labels are removed.** The hop is complete.

In the last two cases, the result can be missing on the run, and the stage event is not sent. The claim, the pending reactions, and the retry of the old stage do not come back, because storing the record deleted the stored retry. Reactions are restored only for issues in the handoff state or with a held handoff.

## Errors

These faults fail the load, and the last good configuration stays in force. The service reports them as `config: <field>: <message>`, and `sortie validate` prints `config.<field>: <message>`. `<shape>` is what YAML read, such as `a number` or `a list`.

| Field | Message | Cause |
| --- | --- | --- |
| `dispatch.rules[<i>].stage` | `expected a label, got <shape>` | The value is not text. |
| `dispatch.rules[<i>].stage` | `needs a label with a character other than white space` | The value is null, empty, or blank. |
| `dispatch.rules[<i>]` | `a rule with a stage label is selected by that label and cannot also carry match` | The rule also has `match`, even an empty map. |
| `dispatch.rules[<i>]` | `a rule that carries a stage label must have a name` | The rule has no name. |
| `dispatch.rules[<j>].stage` | `duplicate stage label "<label>" (first at index <i>)` | An earlier rule has the same label. |
| `dispatch.rules[<i>].next` | `expected a rule name, got <shape>` | The value is not text. |
| `dispatch.rules[<i>].next` | `needs a rule name` | The value is null, empty, or blank. |
| `dispatch.rules[<i>]` | `a rule that carries next must have a name` | The rule has no name. |
| `dispatch.rules[<i>].next` | `next "<value>" names no dispatch rule` | No rule has that name. |
| `dispatch.rules[<i>].next` | `next names the rule that carries it` | The rule names itself. |
| `dispatch.rules[<i>].next` | `next "<value>" names a rule without a stage label; the rule a next names must carry stage` | The named rule has no `stage`. |
| `dispatch.rules[<i>].next` | `next links form a cycle: <a> -> <b> -> <a>` | The links form a loop. The path starts at its first rule in the list. |
| `dispatch.rules[<i>].next` | `next requires tracker.handoff_state, the state a stage ends on when a hop is not made` | `tracker.handoff_state` is not set. |
| `dispatch.max_consecutive_hops` | `invalid integer value: <value>` | The value is not an integer. |
| `dispatch.max_consecutive_hops` | `must be greater than 0` | The value is zero or negative. |
| `dispatch.max_consecutive_hops` | `must be at least <n>, the number of hops in the longest stage chain (<path>)` | The longest chain needs more hops. |

The advisory `dispatch.next.max_sessions` warns when `agent.max_sessions` is above `0` and below the number of runs that the longest chain needs. An issue on that chain uses up its session budget before the chain ends.
