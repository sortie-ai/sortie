# Order of waiting issues: `dispatch.candidate_order`

When more issues are ready than slots are free, the order decides which one starts first. By default Sortie follows the tracker's own priority and then the age of the issue. With `dispatch.candidate_order` the workflow puts groups of issues first or last: the entry an issue meets then counts before priority and age, and an issue that meets none comes last unless an entry `rest` places it.

```yaml
dispatch:
  candidate_order:
    - rule: incident                 # meets the conditions of this rule
    - priority: [Urgent, High]       # the tracker's own names
    - state: Ready to Deploy
    - rest                           # every issue no other entry takes
    - labels: ["priority/low", "chore/*"]
  rules:
    - name: incident
      match:
        labels: ["incident"]
      template: ./prompts/incident.md
```

This is an excerpt of a `WORKFLOW.md` front matter.

## The setting

| Key | Type | Default | Values | Environment variable | When a change applies | Effect |
| --- | --- | --- | --- | --- | --- | --- |
| `dispatch.candidate_order` | list | absent; null counts as absent | A non-empty list of entries | none | The next poll tick | Orders the candidates of a poll. |

An entry is the word `rest` or a map with one or more of these conditions:

| Condition | Compared with | Patterns | Letter case |
| --- | --- | --- | --- |
| `labels` | The labels of the issue | Glob, as in [`match`](dispatch-rules.md#match-keys) | Ignored |
| `state` | The state of the issue as Sortie reads it | None | Ignored |
| `priority` | The tracker's name for the priority, or its number through an [operator](dispatch-rules.md#priority) | None | Names: ignored |
| `rule` | The conditions of the named dispatch rule: its `match` block or its stage label | None | Exact |

- All conditions of one entry must hold. The names within one condition are alternatives. A single name needs no list.
- `rule` uses the conditions of the named rule and does not ask which rule will run the issue. An incident that an earlier rule routes still takes the place of the `incident` entry. A rule without a stage label and without a `match` key takes every issue.

## How issues are sorted

Sortie compares two candidates by these keys, in order:

1. **Entry.** An issue belongs to the first entry it meets. An issue that meets none belongs to `rest`, which comes last when it is not written. An entry after `rest` is how a workflow says "do last".
2. **Priority rank.** The place of the priority in the tracker's own order. An issue without a rank comes after those that have one.
3. **Creation time.** The oldest first, and an issue without a creation time last.
4. **Identifier.** Compared as text.

Without the setting, all issues are in `rest`, so the order starts with the priority rank. The priority number that a rule can compare orders nothing by itself.

### Where the priority rank comes from

| `tracker.kind` | Priority rank |
| --- | --- |
| `jira` | The order in which Jira returns the priorities in the candidate query |
| `linear` | The level: 1 to 4, and no rank without a priority |
| `file` | The number in the file |
| `github` | The position that the definition of the `Priority` issue field gives the option |
| `gitlab`, `gitea` | None, so issues start by age |

On GitHub, issues start by age until the field's definition has been read once. How Sortie finds and reads the field, and what it does when a read fails, is in the [GitHub adapter notes](../github-adapter-notes.md#fields-of-an-issue).

Within one entry, an issue with any ranked priority starts before one without, also when its priority is the lowest. To put the lowest option behind the issues without a priority, name it after `rest`:

```yaml
dispatch:
  candidate_order:
    - priority: [Urgent, High, Medium]
    - rest
    - priority: Low
```

## What the order does not change

- It stops no running session.
- It does not order retries. An issue that has started keeps its turn: its next session or a retry comes before the waiting issues, and has a [slot kept for it](polling-and-selection.md#slots-kept-for-retries) when it is about to fire. A retry that waits out a backoff holds no slot meanwhile.
- It selects no dispatch rule. See [Dispatch rules](dispatch-rules.md).

An issue between two [stages](stages.md), or released from a [park](parks.md), waits again and takes its place in the order.

An earlier place does not guarantee an earlier start. A candidate that is [held back](polling-and-selection.md#the-dispatch-pass) lets the ones behind it pass, except when [its blockers were left unread](blockers.md#the-read-budget-of-a-pass).

## See the order in the log

`sortie --dry-run` logs one `dry-run: candidate` record for each candidate, in order. That record and `issue dispatched` carry these attributes for this purpose:

- `order_entry`, when the workflow sets the list: the index and the conditions of the entry, as in `[1] priority: Urgent, High`. It reads `rest` for an issue that no entry takes when `rest` is not written.
- `priority_name`, when the tracker gives the priority a name.

The record `retried issue dispatched` carries neither, because the list does not order retries.

## Errors

These errors fail the load. The service reports them as `config: <field>: <message>`, and `sortie validate` prints `config.<field>: <message>`. A single name has index 0.

| Field | Message | Cause |
| --- | --- | --- |
| `dispatch.candidate_order` | `expected a non-empty list` | The value is not a list, or is empty. |
| `dispatch.candidate_order[<i>]` | `expected labels, state, priority or rule, or the word rest` | The entry is neither a map nor `rest`, or is an empty map. |
| `dispatch.candidate_order[<i>].<key>` | `unknown condition; expected labels, state, priority or rule` | The entry has another key. |
| `dispatch.candidate_order[<i>].<condition>` | `needs at least one name` | The condition is null or an empty list. |
| `dispatch.candidate_order[<i>].<condition>[<j>]` | `a name needs a character other than white space` | A name is blank. |
| `dispatch.candidate_order[<i>].labels[<j>]` | `invalid glob pattern: <cause>` | The pattern is malformed. |
| `dispatch.candidate_order[<i>].rule[<j>]` | `"<name>" names no dispatch rule` | No rule has that name. |
| `dispatch.candidate_order[<i>]` | `no issue reaches this entry, because entry <k> takes them all` | An earlier entry covers this one. |

A malformed `priority` condition fails with the messages for `.priority` in [Errors of a match block](dispatch-rules.md#errors-of-a-match-block).

### When an entry can never be reached

An earlier entry covers a later one when each condition it writes is also in the later entry and allows every name written there. `rest` covers only a second `rest`. The check compares written names:

- Names compare as they do for an issue, so the case of a label, state, or priority name does not matter.
- A condition on a priority number equals only the same condition.
- A `rule` condition that names a rule without a stage label and without a `match` key restricts nothing.
- A label pattern that covers another pattern or name is not detected.

## Warnings

`sortie validate` prints these warnings without a request to the tracker. The running service does not log them.

- `dispatch.candidate_order.inactive_state`: a `state` is not in `tracker.active_states`, so no waiting issue is in it.
- `dispatch.condition.never_matches`: the tracker cannot fill what a condition compares. See [Warnings about dispatch rules](dispatch-rules.md#warnings).

The running service asks some trackers whether the written names exist. It logs each missing name once, and again after the written names change:

| Warning | Trackers | What is checked |
| --- | --- | --- |
| `candidate order label missing from tracker labels` | GitHub, GitLab, Gitea | Label names in the list, without the patterns |
| `priority name missing from tracker priorities` | Linear, GitHub | Priority names in the list and in dispatch rules |

When the label check runs again, and what a failed read does, is in [The check for missing labels](../trackers/label-states.md#the-check-for-missing-labels).

For priority names, GitHub compares with the last field definition it read, and waits with the check until it has read one.
