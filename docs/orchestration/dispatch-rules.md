# Dispatch rules: the `dispatch` block

The `dispatch` block decides which agent kind, prompt template, and agent settings an issue runs with. Without it, every issue runs on `agent.kind` with the Markdown body of `WORKFLOW.md` as its prompt. With rules, bugs can go to one agent and documentation to another, or hard issues to a stronger model.

```yaml
dispatch:
  rules:
    - name: bug-fix
      match:
        labels: ["bug", "bug/*"]
        priority: { lte: 2 }
      agent: claude-code
      template: ./prompts/bug.md
    - name: docs-update
      match:
        issue_type: ["Documentation", "Docs"]
      agent: codex
      template: ./prompts/docs.md
  default:
    agent: claude-code
    template: ./prompts/default.md
```

This is an excerpt of a front matter. A kind other than `agent.kind` also needs [a settings block](#a-kind-that-needs-a-settings-block).

## Settings of the block

No key has an environment variable. A reload applies a change without a restart, at the time the table gives.

| Key | Type | Default | Values | When a change applies | Effect |
| --- | --- | --- | --- | --- | --- |
| `dispatch.rules` | list of maps | none | See [Keys of a rule](#keys-of-a-rule) | Future claims; settings blocks reach the next run | The rules that select agent, template, and settings. |
| `dispatch.default.agent` | string | `agent.kind` | A registered agent kind | Future claims | Agent kind when no rule gives one. |
| `dispatch.default.template` | path | the Markdown body | See [Template paths](#template-paths) | Future claims | Prompt template when no rule gives one. |

The other keys have pages of their own: [`candidate_order`](candidate-order.md), [`max_consecutive_hops`](stages.md#settings), and [`partials`](../configuration/prompt-templates.md).

### Keys of a rule

| Key | Type | Values | Effect |
| --- | --- | --- | --- |
| `name` | string | `^[a-z][a-z0-9_-]*$`, unique | Identifies the rule in logs, metrics, run history, hooks, and after a reload. |
| `match` | map | See [Match keys](#match-keys) | The conditions an issue must meet. |
| `stage` | string | See [Stages](stages.md#settings) | Selects the rule by a label instead of `match`. |
| `next` | string | The name of a rule with `stage` | The stage that follows a successful run. |
| `agent` | string | A registered agent kind | Agent kind for the issues of this rule. |
| `template` | path | See [Template paths](#template-paths) | Prompt template for the issues of this rule. |
| `<kind>` | map | See [Settings block of a rule](#settings-block-of-a-rule) | Agent settings for the issues of this rule. |

- A rule needs at least one of `match`, `stage`, `agent`, `template`, or a settings block. `next` alone is not enough.
- A rule with a settings block, `stage`, or `next` must have a name.
- A rule with a settings block cannot be named `default`. Run history and statistics use that name for the `dispatch.default` selection.
- Metrics show a rule without a name as `<none>`. Hooks and `triage` commands receive the name as `SORTIE_RULE_NAME`, see [Hooks](../configuration/hooks.md).

## How a rule is selected

Sortie selects once for each new claim, with the first of these steps that yields a result:

1. **The target of the last stage hop**, while the issue carries the label that the hop added.
2. **A stage label** on the issue, wherever its rule is in the list. Both steps are described in [Which stage an issue runs](stages.md#which-stage-an-issue-runs).
3. **The rules without `stage`**, in the order of the list. The first one whose `match` holds is selected, and later rules are not looked at.
4. **`dispatch.default`**, if it sets `agent` or `template`.
5. **The workflow-wide settings**: `agent.kind` and the Markdown body.

A rule without `stage` and without any condition is a **catch-all**: it matches every issue. Only the last rule without `stage` may be a catch-all, because no rule after it could be reached. Rules with `stage` may follow it, since their label is checked first.

### Values a rule leaves out

`agent` and `template` are resolved separately. For each, the first value found is used: the rule, then `dispatch.default`, then the workflow-wide setting.

The **default kind** is `dispatch.default.agent` when it is set, and `agent.kind` otherwise. It is the only kind that launches `agent.command` as written. A rule that selects another kind launches the default command of that kind. See [Agent kind settings](../configuration/agent-kind-settings.md).

### What the log shows

`issue dispatched` names the agent kind, the rule, the model, and the effort. `rule_name` is `default` for the `dispatch.default` selection, and empty for the workflow-wide settings and for a rule without a name. `tick completed` counts the starts by rule, by default, and by workflow-wide settings.

## Match keys

Every key written in `match` must hold. Within one key, one matching entry of its list is enough. The string keys take one string or a list of strings.

| Key | Matches when | Letter case |
| --- | --- | --- |
| `labels` | At least one label of the issue matches one of the glob patterns | Ignored |
| `issue_type` | The issue type equals an entry | Ignored |
| `priority` | The priority meets the condition, see [Priority](#priority) | Ignored for names |
| `identifier` | The identifier matches one of the glob patterns | As the adapter writes it |
| `assignee` | The assignee equals an entry | Ignored |
| `title` | One of the phrases is in the title as whole words, see [Title phrases](#title-phrases) | Ignored |

- Glob patterns use `*`, `?`, and `[...]`, such as `bug/*` or `*-urgent`. `*` and `?` do not match a `/`.
- An issue without a type, an assignee, or the priority that a condition compares does not match that condition.
- A `labels`, `issue_type`, `identifier`, or `assignee` key that is null or an empty list is left out of the match, and so is a null `priority`. If no other key remains, the rule is a catch-all. An empty `title` is an error instead.

## Priority

`priority` takes either the tracker's own names or one comparison of its number. [`dispatch.candidate_order`](candidate-order.md) takes the same values.

- **Names**: `priority: High` or `priority: [Urgent, High]`, without patterns.
- **Number**: a map with exactly one operator, as in `priority: { lte: 2 }`. `eq`, `lt`, `lte`, `gt`, and `gte` take an integer. `in` takes a list of integers.

Which form can match depends on the tracker:

| `tracker.kind` | Number | Name |
| --- | --- | --- |
| `jira` | The ID of the priority | The name of the priority |
| `linear` | The level, 1 to 4 | `Urgent`, `High`, `Medium`, `Low` for 1 to 4 |
| `file` | The number in the file | none |
| `github` | none | The option of the `Priority` issue field |
| `gitlab`, `gitea` | none | none |

On Jira, write names, because the IDs do not have to follow the order that Jira shows. Where the tracker gives no priority of its own, match a label.

## Title phrases

A phrase matches where it stands in the title as whole words. There are no wildcards: `*`, `?`, and brackets match themselves, unlike in `labels` and `identifier`.

- **Words.** A word is a run of letters, digits, and combining marks. Every other character separates words, including the hyphen and the underscore. `fix` matches `Fix login redirect`, but neither `Add prefix to logs` nor `Fixes typo in docs`.
- **Punctuation.** A phrase that starts or ends with a character outside words, such as `[docs]` or `wip:`, has no word boundary on that side. The punctuation must be in the title: `[infra]` matches `[INFRA] rotate keys` but not `Improve infra docs`, and `infra` matches both.
- **Case.** All case forms of a letter are equal, so σ, ς, and Σ match each other. `ß` and `ss` stay different.
- **White space.** Each run of white space counts as one space, and white space at either end is ignored.
- **Accents.** They are compared as written: `cafe` does not match `Café opening hours`. Different Unicode forms of one character are not unified.
- **Emoji.** The invisible variation selectors U+FE0E and U+FE0F are ignored in the phrase and in the title.
- **Scripts without spaces.** In Han, Hiragana, Katakana, Thai, Lao, Khmer, and Myanmar text, each character is a word of its own, so `设计` matches inside `缓存设计文档`.
- **Combining marks.** In every script, a combining mark belongs to the character before it, so `เก` does not match `เก่ง`. This also holds after a phrase that ends with punctuation.
- **Korean.** Words are separated by spaces, and particles are part of the word. `버그` does not match `버그를`.

An issue with an empty title never matches.

### Quote phrases in YAML

YAML reads an unquoted `[infra]` as a list, a phrase with `: ` as a map, and a bare number or date as another type. Write such phrases in quotes, as in `title: ["[infra]", "WIP:"]`.

Sortie names the quoting that fixes most of these mistakes, but not for these forms:

- `title: [infra]` is a valid list with the word `infra`. It loads, and matches the bare word.
- `title: fix: typo` is not valid YAML, so the whole file fails to parse.

### Titles and trust

Whoever can edit the title of an issue can change which rule it matches. On many trackers this includes the author of the issue, who may not be allowed to set labels. If not every author should reach the settings or the template of a rule, combine `title` with `labels` or `assignee`.

## Settings block of a rule

A rule can hold agent settings in a block named for the agent kind it runs. The block accepts the keys of that kind's top-level block, so two rules can use one kind with different models:

```yaml
agent:
  kind: agent-client-protocol
  command: opencode acp

agent-client-protocol:
  model: provider/strong-model
  effort: high

dispatch:
  rules:
    - name: low-cost
      match:
        labels: ["model:low-cost"]
      agent-client-protocol:
        model: provider/cheap-model
        effort: null                    # send no level; this model may not have one
        args: ["--log-level", "warn"]   # replaces an inherited list whole
    - name: hard
      match:
        labels: ["model:strong"]
      agent-client-protocol:
        effort: max                     # the model is inherited
```

This is an excerpt. The settings of a run are the top-level block of the kind with the block of the rule laid over it, one level deep:

- A key in the rule replaces the inherited value whole. Maps are not merged and lists are not appended, so a rule that changes one entry of `args` repeats the entries it keeps.
- A key that is `null` in the rule removes the inherited key, and the adapter uses its own default.
- Every other key is inherited. If the kind has no top-level block, the block of the rule is the whole block.

Adapter defaults are applied after this step. So a `null` for `model` or `effort` gives the runtime's own default, with an exception for continued sessions of some kinds. What each key does and how `$VAR` is read is in [Agent kind settings](../configuration/agent-kind-settings.md). How the block of a removed kind is converted is in [Retired agent kinds](../configuration/retired-agent-kinds.md#blocks-in-dispatch-rules).

### What the block cannot hold

- The block must be named for the kind that the rule runs: its `agent`, else the default kind. So a change of `agent.kind` or `dispatch.default.agent` fails while a rule without its own `agent` still has a block for the old kind.
- It cannot write `kind`, `command`, `turn_timeout_ms`, `read_timeout_ms`, `stall_timeout_ms`, or `stop_grace_ms`. These come from the `agent` section and apply to the whole workflow. In a rule they would look like an override and do nothing.
- It must be a map. Write `{}` for an empty block.
- `dispatch.default` takes no settings block. The top-level block of each kind holds the default settings.

### A kind that needs a settings block

Each kind other than `agent.kind` that `dispatch.default.agent` or a rule's `agent` names must have a settings block. Without one, the preflight error `dispatch.agent.missing_block` names the first place that selects the kind without a block, and the block it expects.

- A top-level block satisfies this, also when it is empty or a bare key. A value that is not a map does not, even if every rule has a block.
- A block in a rule satisfies it for that rule only. When every place that selects the kind is a rule with such a block, no top-level block is needed.
- `agent.kind` itself needs no block.
- A block gives the kind no command. A kind without a default command, such as `agent-client-protocol` beside another default kind, still fails the check [`agent.command`](../configuration/agent-settings.md#command).

In this excerpt, `codex` runs without a top-level block:

```yaml
agent:
  kind: claude-code

dispatch:
  rules:
    - name: specify
      match:
        labels: ["specify"]
      template: ./prompts/specify.md
      claude-code:
        effort: max
    - name: implement
      match:
        labels: ["implement"]
      agent: codex
      template: ./prompts/implement.md
      codex:
        model: provider/coding-model
        effort: high
```

### Checks of the resolved settings

The preflight checks the top-level block of each reachable kind, and then the resolved block of each rule that has one. A message about a rule starts with `dispatch rule "<name>" (dispatch.rules[<i>].<kind>): `. A fault that a rule inherits is reported for the top-level block and again for the rule. A top-level block that no run uses alone, because only rules with their own block select its kind, is not checked alone.

## Template paths

A template path in a rule or in `dispatch.default` is relative to the directory of `WORKFLOW.md`. An empty value counts as not written.

The load fails for an absolute path, a path that starts with `~`, and a file that is outside the workflow directory after symbolic links are resolved. It also fails for a file that is missing or is not a regular file.

Each load reads every template again. Sortie does not watch the template files, so an edit applies with the next load, which each [poll tick](polling-and-selection.md#the-poll-tick-in-order) forces. A fault in one template fails the whole load, and the last good configuration stays in force. See [Loading and reload](../configuration/loading-and-reload.md).

## What a claim keeps: freeze at dispatch

The selection of agent kind, template, and rule is fixed when Sortie claims an issue, and holds until the claim is released. Retries and continuations after a reaction reuse it. Changing a label or the title of a claimed issue therefore re-routes nothing. The next claim is routed by what the issue then carries. A [stage hop](stages.md) releases the claim, so the next stage starts on a new one.

The selection is fixed, but what it points to is not. Each run reads these from the configuration in force when it starts:

- the agent settings, from the top-level block and from the rule;
- the text of the template;
- the stage label that hooks receive and the `stage.current` value of the prompt;
- the timeouts of the `agent` section.

So a reload reaches the next run of a claimed issue, and a running session keeps the settings it started with. A change of settings such as `model` or `effort` does not end the session that a retry resumes.

If the rule no longer exists, or no longer has a block for the kind, the run uses the top-level block. A retry logs this once as `rule settings no longer present, attempt runs on the kind's top-level settings`. After a restart, the first run of a restored claim does not log it.

### When a retry leaves its selection

A retry keeps its selection even if the rule no longer matches the issue, but it is routed again when the configuration in force can no longer launch it. The conditions, and what happens to the session, are in [Retry and backoff](retry-and-backoff.md).

### When the settings of a run are refused

A reload can bring in a settings block that the preflight refuses. Retries do not pass the preflight, so each run checks its resolved block again when it starts. If the block fails a check with the severity `error`, no session starts:

- At a first dispatch, Sortie logs `agent settings refused` and skips the issue for this tick.
- A retry logs `retry agent settings refused` and is put back with backoff. It keeps its claim, its continuation context, and the session to resume.

## Errors

These faults fail the load, and the last good configuration stays in force. The service reports them as `config: <field>: <message>`, and `sortie validate` prints `config.<field>: <message>`. Only the first fault is reported. Errors about `stage`, `next`, and `max_consecutive_hops` are in [Stages](stages.md#errors).

In the tables, `<shape>` is what YAML read, such as `a number`, `a list`, `a map`, or `no value`. `<type>` is the same in the terms of the Go language, such as `string` or `[]interface {}` for a list.

### Errors of a rule

| Field | Message | Cause |
| --- | --- | --- |
| `dispatch`, `dispatch.default`, `dispatch.rules[<i>]`, `dispatch.rules[<i>].match` | `expected map, got <type>` | The value is not a map. |
| `dispatch.rules` | `expected sequence, got <type>` | The value is not a list. |
| `dispatch.rules[<i>]` | `rule must specify at least one of match, stage, agent, template, or a settings block` | The rule has none of them. |
| `dispatch.rules[<i>].<key>` | `unknown key` | The key is neither a rule key nor an agent kind. |
| `dispatch.rules[<i>].name` | `must match ^[a-z][a-z0-9_-]*$, got "<name>"` | The name has another form. |
| `dispatch.rules[<i>]` | `duplicate rule name "<name>" (first at index <j>)` | Two rules share a name. |
| `dispatch.rules[<i>]` | `unreachable_rules: catch-all rule at index <i> precedes rule at index <j>` | A rule without `stage` follows a catch-all. |
| `dispatch.rules[<i>].agent`, `dispatch.default.agent` | `unknown agent kind "<kind>"` | The kind is not registered. |
| `dispatch.default.<key>` | `unknown key` | The key is not `agent` or `template`. |
| template field | `template path must be relative to WORKFLOW.md` | The path is absolute or starts with `~`. |
| template field | `template path escapes workflow directory tree` | The file is outside the directory. |
| template field | `template path must be a regular file` | The path names a directory or a special file. |
| template field | `cannot read template: <cause>` | The file is missing or unreadable. |

### Errors of a match block

All fields start with `dispatch.rules[<i>].match`.

| Field | Message | Cause |
| --- | --- | --- |
| `.<key>` | `unknown match key` | The key is not in [Match keys](#match-keys). |
| `.<key>` | `expected string or sequence of strings, got <type>` | A string key has another type. |
| `.labels[<j>]`, `.identifier[<j>]` | `invalid glob pattern: <cause>` | The pattern is malformed. |
| `.priority` | `expected a priority name, a list of names, or one of eq, in, lt, lte, gt, gte` | The value has another form. |
| `.priority` | `expected exactly one of eq, in, lt, lte, gt, gte` | The map has no operator or several. |
| `.priority` | `unknown operator "<key>"; expected one of eq, in, lt, lte, gt, gte` | The map has another key. |
| `.priority` | `needs at least one name` | The list of names is empty. |
| `.priority[<j>]` | `a name needs a character other than white space` | A name is blank. |
| `.title` | `needs at least one phrase; remove the key to leave the title out of the match` | The key is null, bare, or an empty list. |
| `.title` | `expected a phrase or a list of phrases, got <shape>` | The value is neither. |
| `.title[<j>]` | `expected a phrase, got <shape>` | An element is not text. |
| `.title[<j>]` | `a phrase needs a character other than white space` | A phrase is blank. A single phrase has index 0. |

The messages with `<shape>` end with advice on quoting, except for `no value`.

### Errors of a settings block

| Field | Message | Cause |
| --- | --- | --- |
| `dispatch.rules[<i>].<key>` | `settings block for agent kind "<key>", but this rule runs agent kind "<kind>"` | The block is named for another kind. The message adds `taken from dispatch.default.agent` or `taken from agent.kind` when the rule has no `agent`. |
| `dispatch.rules[<i>].<kind>` | `a rule's settings block must hold the kind's settings as keys, got <shape>; write {} for an empty block` | The block is not a map. |
| `dispatch.rules[<i>].<kind>.kind` | `a rule chooses its agent kind with its agent key` | The block writes `kind`. |
| `dispatch.rules[<i>].<kind>.command` | `agent.command belongs to the default agent kind; a dispatch rule cannot set a command` | The block writes `command`. |
| `dispatch.rules[<i>].<kind>.<key>` | `agent.<key> is workflow-wide; a dispatch rule cannot override it` | The block writes a timeout of the `agent` section. |
| `dispatch.rules[<i>]` | `a rule that carries a settings block must have a name` | The rule has no name. |
| `dispatch.rules[<i>].name` | `"default" is the name run history and statistics give the dispatch.default selection; a rule that carries a settings block must use another name` | The rule is named `default`. |
| `dispatch.default.<kind>` | `dispatch.default carries no settings block; the top-level <kind> block holds the default settings` | The key names an agent kind. |

## Warnings

These do not stop Sortie. Only `sortie validate` prints them, and the running service does not log them:

- `unknown_sub_key`: an unknown key directly under `dispatch`. A key that is unknown inside a rule, a `match` block, `dispatch.default`, or an entry of `candidate_order` is an error, because a typing mistake there would silently change which issues a rule takes.
- `dispatch.condition.never_matches`: the tracker never fills what a `priority` or `issue_type` condition compares, such as a priority on Gitea. The check makes no request to the tracker.
- `agent.effort.inherited`: a rule writes `model`, does not write `effort`, and inherits a level. Level names depend on the model, so write `effort` in the rule, or `effort: null` to send none.

All checks are in [Validation](../configuration/validation.md). On Linear and GitHub the running service also checks [whether a written priority name exists](candidate-order.md#warnings).
