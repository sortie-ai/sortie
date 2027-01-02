# The workflow file: `WORKFLOW.md`

`WORKFLOW.md` is the one file that tells Sortie what to do: the YAML front matter holds the configuration, and the Markdown body is the prompt template for the agent. It belongs to the repository it works on and is kept under version control. The file SHOULD describe a complete workflow (prompt, settings, hooks, and tracker), so that no service needs configuration of its own elsewhere.

Environment variables can override many settings and supply secrets, as [Loading and reload](loading-and-reload.md) describes. To check a file without starting Sortie, run [`sortie validate`](validation.md).

## Minimal example

```markdown
---
tracker:
  kind: jira
  endpoint: https://mycompany.atlassian.net
  api_key: $SORTIE_JIRA_API_KEY
  project: PROJ
  active_states: [To Do]
---

Fix {{ .issue.identifier }}: {{ .issue.title }}
```

Every other setting takes its default: the agent is Claude Code, and the workspaces are in the system's temporary directory. `SORTIE_JIRA_API_KEY` holds `email:token`, the form that Jira Cloud requires.

A file without front matter parses, but it loads only if [environment overrides](loading-and-reload.md#environment-overrides-sortie_) supply the states. Sortie refuses a configuration that names no active and no terminal state, because it could neither start nor finish an issue.

## Where Sortie looks for the file

1. The path given as the argument, as in `sortie path/to/WORKFLOW.md`.
2. Without an argument, `WORKFLOW.md` in the current working directory.

The same order holds for `sortie validate`. A second argument is an error.

## How the file is parsed

1. A leading UTF-8 byte order mark is removed, and each `\r\n` becomes `\n`.
2. If the first line is `---`, the front matter begins. Spaces and tabs after the dashes are allowed. Otherwise the configuration is empty and the whole file is the prompt template.
3. The front matter ends at the next line that is `---`, again with optional spaces and tabs after it.
4. The front matter is decoded as YAML. It MUST be a mapping. Front matter that is empty or holds only comments is an empty configuration.
5. The text after the closing line is the prompt template, without leading and trailing white space.

The settings are the top level of the front matter. They are not nested under a `config` key.

**Missing closing line.** If the second `---` is missing, all text after the first one counts as front matter, and the prompt is empty. This is not an error in itself, but the prompt text is then read as YAML and usually fails there. The message of a YAML error therefore asks `did you forget the closing '---' delimiter?`.

**A file that is only `---`.** Without a line break after it, this line does not open front matter. It is the prompt.

**Line numbers.** Sortie counts the lines of the front matter, so that an error in the prompt template names the line in `WORKFLOW.md`, not the line in the template.

## Errors of the file

| Cause | Check in `sortie validate` | Message begins with |
| --- | --- | --- |
| The file cannot be read | `workflow_load` | `workflow file not found: <path>` |
| The YAML is invalid, or a mapping holds a key twice | `workflow_load` | `failed to parse YAML front matter in <path>` |
| The front matter is a list or a single value | `workflow_front_matter` | `workflow front matter in <path> must be a YAML map` |

"Not found" also covers a file that exists but cannot be read, and the cause follows the path. At startup each of these errors ends Sortie with exit status 1. While Sortie runs, the [last good configuration](loading-and-reload.md#a-reload-that-fails) stays in force.

## Top-level keys

Each block is described in one document, which holds the table of its keys.

| Key | Purpose | Document |
| --- | --- | --- |
| `tracker` | The issue tracker, its states, and the states Sortie writes | [Tracker settings](tracker-settings.md) |
| `agent` | The coding agent, its time limits, concurrency, and ceilings | [Agent settings](agent-settings.md) |
| `polling` | The time between two polls | [Polling and selection](../orchestration/polling-and-selection.md) |
| `workspace` | The directory of the workspaces and how long they stay | [Workspaces](../orchestration/workspaces.md) |
| `hooks` | Shell scripts around a workspace and a run | [Hooks](hooks.md) |
| `db_path` | The database file | [Stores and migrations](../storage/stores-and-migrations.md) |
| `self_review` | Review turns of the agent before a run ends | [Self-review](../orchestration/self-review.md) |
| `comment_feed` | Issue comments that reach the agent | [Comment feed](../orchestration/comment-feed.md) |
| `notifications` | Messages to people and comments on the issue | [Notifications](../observability/notifications.md) |
| `dispatch` | Rules that choose agent, template, and settings for an issue | [Dispatch rules](../orchestration/dispatch-rules.md) |
| `reactions` | Work on a pull request after a run | [Keys of `reactions`](#keys-of-reactions) |
| `server` | The HTTP server | [HTTP server](../server/http-server.md) |
| `access` | Declared service accounts and API tokens | [Declarative access](../server/declarative-access.md) |
| `worker` | SSH hosts that run the agents | [SSH workers](../agents/ssh-workers.md) |
| `logging` | Level and format of the log | [Logging](../observability/logging.md) |
| `token_rates`, `price_table` | Prices for the cost estimate | [Pricing](../observability/pricing.md) |
| `claude-code`, `codex`, `agent-client-protocol` | Settings of one agent kind | [Agent kind settings](agent-kind-settings.md), [`agent-client-protocol`](agent-client-protocol-settings.md); a removed kind is in [Retired agent kinds](retired-agent-kinds.md) |
| `jira`, `github`, `gitea`, `gitlab`, `linear`, `file` | Settings of one tracker or forge | Adapter notes of [Jira](../jira-adapter-notes.md), [GitHub](../github-adapter-notes.md), [Gitea](../gitea-adapter-notes.md), [GitLab](../gitlab-adapter-notes.md), and [Linear](../linear-adapter-notes.md); [File tracker](../trackers/file-tracker.md) |

Some keys of `dispatch` have a document of their own: `candidate_order` is in [Candidate order](../orchestration/candidate-order.md), `next`, `stage`, and `max_consecutive_hops` are in [Stages](../orchestration/stages.md), and `partials` is in [Prompt templates](prompt-templates.md).

### Keys of `reactions`

| Key | Document |
| --- | --- |
| Settings that several kinds share | [Reaction watch](../reactions/watch.md) |
| `ci_failure` | [CI feedback](../reactions/ci-feedback.md); `hold_handoff` is in [Handoff hold](../orchestration/handoff-hold.md) |
| `review_comments` | [Review comments](../reactions/review-comments.md) |
| `bot_review` | [Bot review](../reactions/bot-review.md) |
| `merge_conflicts` | [Merge conflict](../reactions/merge-conflict.md) |
| `auto_merge` | [Auto-merge](../reactions/auto-merge.md) |
| `label_commands` | [Label commands](../reactions/label-commands.md) |
| `merge_completion` | [Merge completion](../reactions/merge-completion.md) |

### Unknown keys

An unknown top-level key does not fail the load, so that a file written for another version of Sortie still loads. `sortie validate` reports it as the warning `unknown_key`. It recognizes the keys of the table above, but the block of a tracker or an agent kind only when the configuration uses that kind: through `tracker.kind`, `agent.kind`, `dispatch.default.agent`, or the `agent` of a rule.

A forge that only a reaction names is not in that list. With `tracker.kind: jira` and `reactions.ci_failure.provider: github`, the `github` block is read and works, and `sortie validate` still warns `unknown top-level key "github"`.

The block of a tracker or an agent kind MUST stand at the top level. Sortie does not read a block such as `tracker.github` or `agent.claude-code`. For the configured kind, `sortie validate` gives no warning about that place.

## Complete example

The example takes issues from GitHub, runs Claude Code, and reacts to failed checks. The states are labels on the issue.

```markdown
---
tracker:
  kind: github
  api_key: $SORTIE_GITHUB_TOKEN
  project: myorg/myrepo
  query_filter: "label:agent-ready"
  active_states: [todo, in-progress]
  terminal_states: [done, wontfix]
  in_progress_state: in-progress
  handoff_state: review

polling:
  interval_ms: 60000

workspace:
  root: ~/workspace/sortie

hooks:
  after_create: |
    git clone --depth 1 git@github.com:myorg/myrepo.git .
  before_run: |
    git fetch origin main
    git checkout -B "sortie/${SORTIE_ISSUE_IDENTIFIER}" origin/main
  after_run: |
    git add -A
    git diff --cached --quiet || git commit -m "sortie(${SORTIE_ISSUE_IDENTIFIER}): automated changes"
  before_remove: |
    git push origin --delete "sortie/${SORTIE_ISSUE_IDENTIFIER}" 2>/dev/null || true
  timeout_ms: 120000

agent:
  kind: claude-code
  max_turns: 5
  max_sessions: 3
  max_concurrent_agents: 4
  max_concurrent_agents_by_state:
    in-progress: 3
    todo: 1
  turn_timeout_ms: 1800000

claude-code:
  permission_mode: bypassPermissions

reactions:
  ci_failure:
    provider: github
    max_retries: 2
    escalation: label
    escalation_label: needs-human

notifications:
  - kind: tracker_comment
    events: [session.failed, budget.held]

server:
  port: 8642

db_path: .sortie.db
---

You are a senior engineer. Sortie, an automated orchestrator, gave you this issue.

## Task

**{{ .issue.identifier }}**: {{ .issue.title }}
{{ if .issue.description }}
{{ .issue.description }}
{{ end }}
{{ if .issue.labels }}
**Labels:** {{ .issue.labels | join ", " }}
{{ end }}
{{ if .issue.url }}
**Issue:** {{ .issue.url }}
{{ end }}

## Guidelines

1. Read the relevant documentation before you write code.
2. Make the smallest change that solves the task, and test it.
3. If you are blocked, write `blocked` to `.sortie/status` and stop.
{{ if .run.is_continuation }}

## Continuation, turn {{ .run.turn_number }} of {{ .run.max_turns }}

Do not start again. Review the state of the workspace and go on from there.
{{ else if .attempt }}

## Retry {{ .attempt }}

An earlier try failed. Find the cause before you change anything.
{{ end }}
{{ if .issue.blocked_by }}

## Blockers

{{ range .issue.blocked_by }}- **{{ .identifier }}**{{ if .state }} ({{ .state }}){{ end }}
{{ end }}
{{ end }}
{{ if .issue.parent }}
**Parent issue:** {{ .issue.parent.identifier }}
{{ end }}
```

- `after_create` clones into an empty directory, because it runs only when Sortie has created the workspace, and a failed one leaves no directory behind. A run for a review label [executes no hook](hooks.md#a-review-run-executes-no-hook).
- A hook sees only part of the environment. The clone over SSH finds its key through `SSH_AUTH_SOCK` or `~/.ssh`, not through a variable such as `GIT_SSH_COMMAND`. The rules are in [Hooks](hooks.md).
- The `ci_failure` reaction needs no `github` block here, because the forge is also the tracker and its `api_key`, `project`, and `endpoint` are used.
- The variables and functions of the prompt are in [Prompt templates](prompt-templates.md).
