# Prompt templates: variables, functions, and partials

A prompt template is the text Sortie sends to the agent at the start of each turn, with the facts of the issue filled in. The Markdown body of `WORKFLOW.md` is the template of every issue, unless [dispatch rules](../orchestration/dispatch-rules.md) select a template file: `dispatch.default.template`, or the `template` of a rule. The review and fix turns of [self-review](../orchestration/self-review.md) use text of Sortie's own instead.

Templates use Go [`text/template`](https://pkg.go.dev/text/template). All its actions and functions work.

```text
{{ if not .run.is_continuation }}
Resolve {{ .issue.identifier }}: {{ .issue.title }}

{{ if .issue.description }}{{ .issue.description }}{{ end }}
{{ else }}
You are in turn {{ .run.turn_number }} of {{ .run.max_turns }}. Check what remains and continue.
{{ end }}
```

Evaluation is strict. A variable or field that does not exist fails the render instead of printing an empty string, and a function that does not exist fails the load. A key that exists with the value nil is no error: `{{ if .park }}` is false.

## Variables

Every render, on every turn and in every template, has these top-level keys:

| Key | Type | Holds |
| --- | --- | --- |
| `.issue` | object | The [issue](#issue) |
| `.attempt` | integer | The [number of the attempt](#attempt) |
| `.run` | object | The [turn](#run) |
| `.stage` | object | The position in a [stage chain](#stage) |
| `.park` | object or nil | The [released park](#park) |
| `.comment_feed` | object | The [issue comments](#comment_feed) the agent has not seen |

`.ci_failure`, `.review_comments`, `.bot_review_comments`, `.merge_conflict`, `.label_review`, and `.label_fix` exist on every render as well. They are nil unless the run has something for them; see [Reaction prompts](reaction-prompts.md).

### `issue`

The fields are the same for every tracker. What a tracker cannot supply is empty.

| Field | Type | Value |
| --- | --- | --- |
| `.issue.id` | string | The tracker's internal id |
| `.issue.identifier` | string | The readable key, for example `PROJ-123` |
| `.issue.title` | string | Title |
| `.issue.description` | string | Body; may be empty |
| `.issue.priority` | integer or nil | The tracker's own number, which `match.priority` of a dispatch rule compares |
| `.issue.priority_name` | string | The tracker's own word; may be empty |
| `.issue.state` | string | Tracker state; on later turns, as read after the turn before, except on runs that a command label starts |
| `.issue.branch_name` | string | Branch named by the tracker; may be empty |
| `.issue.url` | string | Web address; may be empty |
| `.issue.labels` | list of strings | Labels in lowercase; empty list when there are none |
| `.issue.assignee` | string | Assignee; may be empty |
| `.issue.issue_type` | string | Type, for example `Bug`; may be empty |
| `.issue.parent` | object or nil | Parent issue: `.id`, `.identifier` |
| `.issue.comments` | list or nil | [Comments](#issuecomments) |
| `.issue.blocked_by` | list or nil | [Blockers](#issueblocked_by) |
| `.issue.created_at` | string | ISO 8601 time; may be empty |
| `.issue.updated_at` | string | ISO 8601 time; may be empty |

The number in `.issue.priority` does not order the work: see [Candidate order](../orchestration/candidate-order.md). The rank that does is not a template field.

#### `issue.comments`

Each element has `.id`, `.author`, `.body`, and `.created_at`, oldest first. `.created_at` is the tracker's own text: RFC 3339, or the same with an offset such as `+0200`.

The list is filled on runs that a retry timer starts and on the first run after a person releases a park. It is nil on every other run that a poll tick starts, which means that the comments were not read. An empty list means that the issue has none.

To give the agent comments on every run, enable the [comment feed](../orchestration/comment-feed.md).

#### `issue.blocked_by`

Each element has `.id`, `.identifier`, `.state`, and `.display_id`. `.display_id` is the qualified form when the identifier alone is ambiguous (`owner/repo#5` for the identifier `5`), and otherwise empty.

Nil means that the blockers were not resolved. An empty list means that there are none.

### `attempt`

`.attempt` is always an integer and never nil. It grows with each further run that Sortie queues for the issue, whatever the reason.

| Value | Run |
| --- | --- |
| `0` | Started by a poll tick: a first run, a stage run after a hop, or the first run after a released park |
| `1` or more | Started by a retry timer: after a failure, after a run that ended with the issue still active, or by a reaction |

`{{ if .attempt }}` is therefore true on reaction runs and on continuations of a successful run too. It does not prove that something failed. The value stays the same on all turns of a run.

### `run`

| Field | Type | Value |
| --- | --- | --- |
| `.run.turn_number` | integer | Turn of this run, from `1` |
| `.run.max_turns` | integer | The turn limit, `agent.max_turns` |
| `.run.is_continuation` | boolean | True on turn 2 and later |

`is_continuation` describes the turn, not the session. Turn 1 of a retry has `false`, also when the agent resumes an earlier session.

### `stage`

The object and its fields exist on every render, also in a workflow without stages. Each field is a string, empty when it does not apply.

| Field | Value |
| --- | --- |
| `.stage.current` | Name of the rule this run was dispatched under, when that rule has a `stage` label |
| `.stage.previous` | Name of the rule whose hop led to this run |
| `.stage.previous_outcome` | `succeeded`, or `no_change` when the previous stage declared that nothing had to change |

`current` is computed at each dispatch from the configuration in force. It is empty for a rule without `stage`, for `dispatch.default`, and when no rule applies.

`previous` is filled when the dispatch selects the target of the issue's latest hop and the hop count has not been reset since. `previous_outcome` is empty whenever `previous` is.

A retry or a reaction run that keeps its rule renders the `previous` pair its first dispatch had, also after a restart of Sortie. A retry that is routed to another rule computes the pair as a poll tick does. See [Stages](../orchestration/stages.md).

```text
{{ if .stage.previous }}The {{ .stage.previous }} stage finished first ({{ .stage.previous_outcome }}). Read its output in the workspace before you start.{{ end }}
```

### `park`

`.park` is filled only on turn 1 of the first run after a person releases a [parked issue](../orchestration/parks.md). It is nil on later turns of that run, on every other run, and after a release that observed evidence of work.

| Field | Value |
| --- | --- |
| `.park.reason` | `agent_blocked`, `handoff_absence`, `turn_token_limit`, `agent_refused`, `input_required`, or `outcome_unknown` |
| `.park.statement` | What the agent wrote as its reason for stopping; empty when there is none |
| `.park.parked_at` | Time of the park, RFC 3339 in UTC, whole seconds; empty when the stored time cannot be read |
| `.park.released_at` | Time of the release, in the same form |
| `.park.gesture` | `label_removed` or `state_changed` |
| `.park.comments` | List of comments, never nil, with the elements of [`issue.comments`](#issuecomments), oldest first |

`statement` is filled for two reasons only. For `agent_blocked` it is the text after `blocked`, and for `handoff_absence` the statement that came with the handoff Sortie withheld.

Which comments the list holds depends on the comment feed: [The `park` template variable](../orchestration/parks.md#the-park-template-variable).

```text
{{ if .park }}A person released this issue ({{ .park.gesture }}).{{ if .park.statement }} You stopped earlier: {{ .park.statement }}{{ end }}
{{ range .park.comments }}{{ .author }}: {{ .body }}
{{ end }}{{ end }}
```

### `comment_feed`

`.comment_feed.new` and `.comment_feed.earlier` are lists and never nil, so a template needs no guard. Both are empty while the feed is off and on a turn without pending comments.

| Field | Comments, oldest first |
| --- | --- |
| `.comment_feed.new` | Those no session on the issue was given, and edits to comments that this session holds |
| `.comment_feed.earlier` | Those an earlier session was given, in their current text; filled only in a session that does not carry that history |

Each element has the fields of `issue.comments` and a boolean `.replacing`. It is true when the comment replaces a version this session holds, and always false in `earlier`.

Comments that a template does not place are appended; see [Comment feed](../orchestration/comment-feed.md).

## Functions

Sortie adds these functions:

| Function | Result | Example | Output |
| --- | --- | --- | --- |
| `toJSON` | The value as compact JSON | `{{ .issue.labels \| toJSON }}` | `["bug","urgent"]` |
| `join` | A list joined with a separator | `{{ .issue.labels \| join ", " }}` | `bug, urgent` |
| `lower` | A string in lowercase | `{{ .issue.state \| lower }}` | `in progress` |

The separator of `join` comes first because a pipeline passes its value as the last argument. `join` fails the render on anything but a list of values, and `.issue.comments` and `.issue.blocked_by` do not qualify. Use `toJSON` for them: `{{ .issue.blocked_by | toJSON }}`.

The function names are permanent: Sortie removes or renames none.

## Turns of a run

Sortie renders the whole template again on every turn and sends the result. A template that does not test `.run.is_continuation` sends the same instructions each time.

| Turn | `.attempt` | `.run.is_continuation` | What the text usually says |
| --- | --- | --- | --- |
| First turn of a first run | `0` | false | The full task |
| Later turn of any run | as on turn 1 | true | Check the state of the work and go on |
| First turn of a retry or continuation | `1` or more | false | Look at what the earlier run left |
| First turn after a released park | `0` | false | `.park` is set: read the person's answer |

```text
{{ if .run.is_continuation }}
You are in turn {{ .run.turn_number }} of {{ .run.max_turns }}. Review the current state and continue.
{{ else }}
{{ if .attempt }}An earlier run worked on this issue and did not finish it. Check its changes in the workspace first.{{ end }}

Resolve {{ .issue.identifier }}: {{ .issue.title }}
{{ end }}
```

On a reaction run this layout needs one more rule, because a turn test outside the reaction's branch hides the branch on later turns. See [Later turns of a reaction run](reaction-prompts.md#later-turns-of-a-reaction-run).

### What Sortie adds to the rendered text

- On turn 1, the description of Sortie's [tools](../agents/tools.md), when the agent can call them, and then the [instructions for reporting a status](../agents/status-file.md#instructions-sortie-gives-the-agent).
- On any turn, pending comments of the comment feed that the template did not place.

### Empty prompt

| Run | Turn | Rendered text is blank |
| --- | --- | --- |
| No reaction | First | Sortie sends the blank text, with only the additions above |
| No reaction | Later | Sortie sends a built-in text that asks the agent to continue and to verify its work |
| Reaction | Any | Sortie sends the [built-in prompt](reaction-prompts.md#your-branch-or-the-built-in-prompt) of the reaction |

An empty body of `WORKFLOW.md` therefore starts the agent without a task. A file that cannot be read or parsed is an error and never leads to a built-in text.

## Shared text: define blocks and partials

A define block is a named piece of template text. A call runs it with the value it passes:

```text
{{ define "context" }}Resolve {{ .issue.identifier }}: {{ .issue.title }}{{ end }}
{{ template "context" . }}
```

A partial is a file of define blocks that every prompt template of the workflow can call. Without partials, each template file compiles alone, so shared text has to be copied into every file.

| Key | Type | Default | Values | Applies from | Effect |
| --- | --- | --- | --- | --- | --- |
| `dispatch.partials` | list of strings | none | Paths or glob patterns, relative to `WORKFLOW.md` | next attempt | Loads the files as partials. |

It works without `dispatch.rules` and without `dispatch.default`, and has no environment override. Sortie reads the partials again at every load of the workflow but does not watch the files. An edit to a partial alone is therefore picked up at the next poll tick; see [Loading and reload](loading-and-reload.md).

```yaml
dispatch:
  partials:
    - ./partials/*.md
  rules:
    - name: bug-fix
      match:
        issue_type: ["Bug"]
      template: ./prompts/bug.md
    - name: feature
      match:
        issue_type: ["Feature"]
      template: ./prompts/feature.md
```

The file `partials/shared.md`:

```text
{{ define "context" -}}
Resolve {{ .issue.identifier }}: {{ .issue.title }}
{{- end }}
{{ define "layout" -}}
{{ template "context" . }}
{{ template "first_run_steps" . }}
{{- end }}
```

The file `prompts/bug.md`, and `prompts/feature.md` likewise with its own steps:

```text
{{ define "first_run_steps" }}Reproduce the bug first.{{ end }}
{{- template "layout" . }}
```

Here the shared `layout` calls `first_run_steps`, which each template defines for itself. The body of `WORKFLOW.md` is a prompt template too. It loads only if it does not call `layout`, or defines `first_run_steps` as well.

For a shared default, define it in the partial under another name, such as `default_first_run_steps`. A template that wants the default forwards to it:

```text
{{ define "first_run_steps" }}{{ template "default_first_run_steps" . }}{{ end }}
```

### What a call passes

Inside a define block, both `.` and `$` are the value the call passed, not the root data.

- `{{ template "context" . }}` outside every `range` and `with` passes all variables.
- Inside a `range` or `with`, `.` is the current element. Pass `$` to hand over the root data: `{{ template "context" $ }}`.
- `{{ template "context" }}` passes nothing, and any field in the block then fails the render.

The name in a call is a literal string and cannot be computed. A file cannot be called by its name. Trim blank lines around a block with `{{-` and `-}}`.

A block has the strict rules and the functions of its caller.

### Which files an entry selects

- An absent key, `null`, and an empty list select nothing. A value that is not a list, and an entry that is not a string or is only white space, fail the load.
- An entry is relative to the directory of `WORKFLOW.md`. Sortie resolves no `$VAR` and no `~` in it. An absolute path, a leading `~`, and a path that leaves the directory tree fail the load.
- An entry with `*`, `?`, or `[` is a pattern. `*` and `?` do not match `/`, and `**` is not recursive. Only the entry is matched, so a `[` in the path of the workflow directory does no harm.
- Write `/` between path elements on every system. On Windows `\` also separates elements; elsewhere it escapes the next character. `[[]` matches a literal `[` everywhere.
- A pattern skips files whose name starts with `.`, such as the lock file of an editor, unless its last element starts with `.` too.
- A malformed pattern, and a pattern that matches no file, fail the load. So does a missing file.
- A selected file must be a readable regular file inside the tree after links are resolved. One that is not fails the load and is never skipped. The message names the path inside the tree, never the target of the link.
- Files load in the order of the list, and within an entry in lexical order. A file selected twice loads once, at its first position.

Keep partials in a directory of their own. A pattern that also selects a prompt template or `WORKFLOW.md` fails the load, because their text stands outside a define block or begins with front matter.

### What a partial may hold

- Only define blocks. White space and comments may stand between them. Other text would be lost without notice, because nothing can call it, so it fails the load.
- No front matter. A UTF-8 byte-order mark at the start is ignored.

### Names and calls

- Within one prompt template, a name has one source: one partial, or the template itself. Two sources fail the load. This includes an empty block and `{{ block "name" . }}`, which defines its name as `define` does and runs it in place. `block` is no way to override a partial.
- Two prompt templates may define the same name, since each compiles on its own. Neither sees the blocks of the other.
- No partial may define the name `prompt`, which stands for the prompt template itself.
- A call to a name that nothing defines fails the load, also in a workflow without partials and also in a branch that no issue takes. Sortie follows the calls that start in a prompt template, so a wrong call in a block that no template reaches is not found.
- Blocks that call each other in a circle load. An endless circle fails at render, at the depth limit of the engine.

## Common mistakes

**A root variable inside `range`.** There `.` is the current element, so `{{ .issue.identifier }}` fails. Write `$`:

```text
{{ range .issue.labels }}
- {{ . }} (issue {{ $.issue.identifier }})
{{ end }}
```

**A heading above an empty field.** An empty string counts as false, so a guard removes the heading too:

```text
{{ if .issue.description }}
### Description
{{ .issue.description }}
{{ end }}
```

**A list that may be nil.** `if` and `range` treat nil and an empty list alike:

```text
{{ if .issue.blocked_by }}
## Blockers
{{ range .issue.blocked_by }}- {{ .identifier }}{{ if .state }} ({{ .state }}){{ end }}
{{ end }}{{ end }}
```

**A variable that does not exist.** There is no `.issue_body`, for example; the text of the issue is `.issue.description`. The workflow loads, and each run fails at its first render.

## Template errors

| Phase | Typical cause | Effect | Where it shows |
| --- | --- | --- | --- |
| Load | Syntax, unknown function, undefined call, name defined twice, text outside a block | The workflow does not load | `sortie validate`, as the error `template_parse`; the log |
| Render | Unknown variable or field, wrong type for a function, call without data | The attempt fails, and the [retry rules](../orchestration/retry-and-backoff.md) apply | The log record `worker run failed, scheduling retry`, with `prompt render (turn <n>)` in `error` |

What a failed load does to a running Sortie is in [Loading and reload](loading-and-reload.md).

`sortie validate` renders nothing, so it cannot find every render error. It warns about what it can see in the text, without failing:

| Check | Meaning |
| --- | --- |
| `unknown_var` | A top-level variable that does not exist |
| `unknown_field` | A field that a known variable does not have |
| `dot_context` | A root variable used inside `range` or `with` without `$` |
| `unused_partial` | A define block of a partial that no template calls |

The messages of the load checks for blocks:

| Message | Remedy |
| --- | --- |
| `calls template "<name>", which is not defined`, followed by `, reached from <file>` when the call stands in a partial | Define the block, or correct the name |
| `template "<name>" is already defined in <file>` | Keep one definition; to vary a block per template, define it in each template and call it from the partial |
| `template name "prompt" is reserved for the prompt template` | Rename the block |
| `only define blocks, white space, and comments may appear outside a define block` | Move the text into a block, or narrow the pattern |
| `partials must not carry front matter`, `per-rule templates must not carry front matter` | Remove the front matter |

### The line in an error

Each error names the file that holds the fault and the line in that file. This holds for a partial too, not the template that called it. For the body of `WORKFLOW.md`, the line counts from the top of the file, front matter included:

```text
template parse error in /srv/wf/WORKFLOW.md (line 47): template: prompt:4: ...
template render error in /srv/wf/WORKFLOW.md (line 52): template: prompt:9:12: ...
template parse error in /srv/wf/partials/shared.md (line 3): template: ./partials/shared.md:3: ...
```

The number in parentheses is the line to open. The text after it comes from the template engine, which counts from the first line of the template.
