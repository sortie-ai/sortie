# Validation: `sortie validate`, the dispatch preflight, and advisories

Sortie checks its configuration in stages, so that a mistake is found before an agent spends money. A wrong value fails the load of `WORKFLOW.md`. The dispatch preflight then decides whether the loaded configuration can start work. Warnings and advisories report settings that are valid but probably not what was meant.

`sortie validate` runs all of this without starting Sortie. This page describes the command, the preflight, and the checks by name. The allowed values of one setting are in the document that the table of [top-level keys](workflow-file.md#top-level-keys) names.

## `sortie validate`

```
sortie validate [--format text|json] [--render EVENT[:CASE]] [workflow-path]
```

| Argument | Default | Effect |
| --- | --- | --- |
| `workflow-path` | `WORKFLOW.md` in the working directory | The file to check |
| `--format` | `text` | `text` writes one line per finding to standard error; `json` writes one object to standard output |
| `--render` | none | Prints what each notification template sends for an event. See [Notification template rules](../observability/notification-template-rules.md) |

The exit status is `1` when there is at least one error, and otherwise `0`. Warnings never change it. A valid file without warnings prints nothing in the text format.

A text line is `<severity>: <check>: <message>`:

```
error: config.agent.max_turns: invalid integer value: 1.5
warning: tracker.active_states.empty: tracker.active_states is empty, so no issue is dispatched
```

The JSON object holds `valid`, `errors`, and `warnings`. Each finding has `severity`, `check`, and `message`. `renders` is present only with `--render`. Wrong arguments are reported under the check `args`, except for an unknown `--format`, which prints plain text to standard error.

A `.env` file is read only through `SORTIE_ENV_FILE`, because the command has no `--env-file`.

### What it does not find

The command makes no network request. It therefore cannot tell whether a credential is accepted, whether a state, label, or project exists in the tracker, or whether a runtime offers a model or knows a switch.

- It does not build the tracker adapter. With `tracker.kind: file` and no `path` in the `file` block, it exits `0`, and the start of Sortie then fails.
- A notification entry that receives only `agent.message` is checked when the tool server of a session starts.
- Problems in the `worker` block are only logged, by the running service and by a dry run.

It does touch the disk: the check of `workspace.root` creates a missing directory and leaves it there.

## Order of the checks

1. **Load.** The file is read and decoded, and each setting is checked. The first error ends the validation, so the next run can show another one. Warnings about the front matter are still printed if the error came after the settings were read.
2. **Templates.** Every prompt template is analyzed: the Markdown body, the default template, and the template of each rule.
3. **Dispatch preflight.** All its errors are reported together.
4. **Reactions and server.** `sortie validate` also checks the settings of the reactions, the forge they name, `server.port`, and `server.host`. A start of Sortie makes the same checks when it builds these parts. They are not part of the preflight, so a poll tick does not repeat them.

The errors of the last stage have these checks: `reactions.<kind>` for the settings of a reaction, `scm_adapter` and `ci_provider` for an unknown forge, `reactions.scm_provider_conflict` for reactions that name different forges, and `config.server.port` and `config.server.host`.

## Dispatch preflight

The preflight checks what Sortie needs to poll the tracker and start agents. It is not a full audit. It runs at two moments:

- **At startup**, before the first poll. A failure logs `dispatch preflight failed`, and Sortie exits with status 1.
- **At the beginning of each poll tick**, after the file was read again. A failure logs the same message as an error, and the tick dispatches no new issue. Reconciliation goes on.

The logged error joins the messages of all failed checks with `; `. When the file cannot be loaded, the preflight reports only that, because the other checks would judge an older configuration.

| Check | Error when |
| --- | --- |
| `workflow_load` | The file cannot be loaded. The message begins with `workflow file cannot be loaded:`. |
| `tracker.kind` | The setting is missing. |
| `tracker_adapter` | No tracker of that kind exists. The message lists the known kinds. |
| `tracker.api_key`, `tracker.project` | The tracker needs the setting, and it is empty after `$VAR` was resolved. |
| `agent_adapter` | No agent of the kind in `agent.kind` exists. |
| `agent.command` | A reachable agent kind has neither a command nor a default command. See [Agent settings](agent-settings.md#command). |
| `agent.kind.session_resume` | A setting of a reachable kind stops it from resuming a session. See [Agent kind settings](agent-kind-settings.md). |
| `dispatch.agent.missing_block` | A kind that `dispatch` selects has no settings block. See [Dispatch rules](../orchestration/dispatch-rules.md). |
| `dispatch.stage.collision` | A stage label equals a state or a label that Sortie applies. See [Stages](../orchestration/stages.md). |
| `workspace.root_writable` | The directory cannot be created, or a probe file cannot be written in it. |
| Checks of the adapter, such as `tracker.endpoint.invalid` | The tracker or agent adapter refuses a setting. Its adapter notes name them. |

A kind is reachable when `agent.kind`, `dispatch.default.agent`, or the `agent` of a rule names it. The preflight does not report faults in the block of any other kind, because no run reads them.

Retries do not pass the preflight. Each run therefore checks its own agent settings again when it starts, as [Dispatch rules](../orchestration/dispatch-rules.md) describes.

Ceilings such as `agent.max_tokens` are no preflight checks. Their values are checked at the load, and [Spend ceilings](../orchestration/spend-ceilings.md) says when Sortie compares them with the spend.

## Form of configuration errors

A refused value names the setting by its key path. Sortie prints it at a failed start as `sortie: config: <setting>: <message>`, and a failed reload logs it after `config: `. `sortie validate` uses `config.<setting>` as the check:

| Source | Text |
| --- | --- |
| Start | `sortie: config: tracker.handoff_state: must not be empty` |
| `sortie validate` | `error: config.tracker.handoff_state: must not be empty` |

Some errors of a load have another check:

| Check | Error |
| --- | --- |
| `workflow_load` | The file is missing or is no valid YAML; the `.env` file cannot be read; `tracker.active_states` and `tracker.terminal_states` are both empty |
| `workflow_front_matter` | The front matter is not a mapping |
| `template_parse` | A prompt template, rule template, or partial is wrong |
| `price_table.*` | The price tables. See [Pricing](../observability/pricing.md) |

Errors of an override name the variable too, as [Types of override values](loading-and-reload.md#types-of-override-values) shows.

### Template errors

A fault that can be seen in the template text, such as a syntax error or a call of an undefined block, fails the load. A fault that appears only with the data of an issue, such as an unknown variable, fails that run and no other. Both messages name the file and line:

```
template parse error in /srv/wf/WORKFLOW.md (line 47): template: prompt:4:15: ...
template render error in /srv/wf/partials/shared.md (line 3): template: ...
```

For the body of `WORKFLOW.md` the line counts from the top of that file, front matter included. What causes each error is in [Prompt templates](prompt-templates.md).

## Warnings of `sortie validate`

Only `sortie validate` prints these warnings. The running service does not log them, neither at startup nor after a reload, and a dry run does not either.

### Front matter

| Check | Warning when |
| --- | --- |
| `unknown_key` | A top-level key is unknown. See [Unknown keys](workflow-file.md#unknown-keys). |
| `unknown_sub_key` | A key directly in `tracker`, `agent`, `polling`, `workspace`, `hooks`, `self_review`, `comment_feed`, or `dispatch` is unknown. |
| `type_mismatch` | A value has the wrong type, or is a number that Sortie ignores. The default applies, unless an error says otherwise. |
| `unresolved_extension_var` | A `$VAR` reference in a block that [resolves every text](loading-and-reload.md#var-in-the-front-matter) names an unset or empty variable. |
| `ineffective_setting` | `agent.token_warning_percent` is set while `agent.max_tokens` is `0`. |

An unknown key fails the load in the [`access` block](../server/declarative-access.md) and in a `tracker_comment` entry. It also fails the load inside a dispatch rule, its `match`, `dispatch.default`, and an entry of `dispatch.candidate_order`, because a typing error there would change which issues a rule takes without a sign.

No unknown key is reported in `reactions`, `server`, `worker`, `logging`, `price_table`, or the block of `claude-code`, `codex`, or `agent-client-protocol`. Nor is one reported in the block of a tracker. A misspelled key there has no effect.

### Prompt templates

| Check | Warning when |
| --- | --- |
| `unknown_var` | A top-level variable does not exist. |
| `unknown_field` | A variable such as `.issue` has no such field. |
| `dot_context` | A top-level variable is used inside `range` or `with` without `$`. |
| `unused_partial` | No prompt template calls a `define` block of a partial. |

The message begins with `<file> (line <n>): `. The analysis follows a call into a partial when the call passes the root data, and then names the partial. Without a successful load there are no template warnings.

### Preflight warnings

| Check | Warning when |
| --- | --- |
| `tracker.active_states.empty` | The list is empty, so no issue is dispatched. |
| `agent.kind.no_tool_channel` | A reachable kind cannot call Sortie's tools. |
| `agent.mcp_config` | `mcp_config` is set for a kind that reads no MCP configuration. |
| `agent.kind.no_usage_reporting` | `agent.max_tokens` is set, and a reachable kind reports no tokens. |
| `agent.kind.no_cost_estimate` | `token_rates` prices a reachable kind that reports no tokens. |
| `<setting>.no_usage_reporting` | The money ceiling is above `0`, and a reachable kind reports no tokens. |
| `<setting>.no_rate_source` | The money ceiling is above `0`, and no source of prices is configured. |
| `dispatch.candidate_order.inactive_state` | An entry names a state that is not active. |
| `dispatch.condition.never_matches` | The tracker never fills the field that a condition compares. |
| Checks of the adapter, such as `tracker.states.overlap` | The tracker or agent adapter doubts a setting. |

`<setting>` is `agent.max_cost_usd`, `agent.max_daily_cost_usd`, `agent.max_weekly_cost_usd`, or `agent.max_monthly_cost_usd`. `no_rate_source` means that `price_table.embedded` and `price_table.fetch` are off, and that neither `token_rates` nor an operator price table is set. A model that no table prices draws no warning here.

## Advisories

An advisory is a warning that the running service also logs. It is found when the configuration is loaded, and it never stops dispatch.

| Command | What it does with an advisory |
| --- | --- |
| `sortie validate` | Prints it as a warning |
| The running service | Logs it once, at the first tick whose configuration draws it, and again only after a tick without it |
| `sortie --dry-run` | Logs it once, before it reads the issues |
| `sortie admin` | Reports only `env_file.missing` |
| `sortie mcp-server`, `sortie stats` | Nothing |

| Check | Advisory when | Document |
| --- | --- | --- |
| `env_file.missing` | The `.env` file does not exist | [Loading and reload](loading-and-reload.md#the-env-file) |
| `env_override.section_replaced` | An override replaced a block that is not a mapping | [Loading and reload](loading-and-reload.md#environment-overrides-sortie_) |
| `agent.kind.deprecated` | A reachable agent kind is deprecated | [Agent settings](agent-settings.md#kind) |
| `agent.kind.retired` | A removed agent kind was converted | [Retired agent kinds](retired-agent-kinds.md) |
| `agent.effort.not_forwarded`, `agent.effort.inherited` | `effort` has no effect, or a rule changes `model` and inherits `effort` | [Agent kind settings](agent-kind-settings.md) |
| `dispatch.next.max_sessions` | `agent.max_sessions` is smaller than the longest stage chain needs | [Stages](../orchestration/stages.md) |
| `reactions.label_commands.poll_interval_ms.clamped` | The interval was raised to the minimum | [Label commands](../reactions/label-commands.md) |
| `ineffective_setting` | A handoff hold setting of `ci_failure` has no effect | [Handoff hold](../orchestration/handoff-hold.md) |
| `token_rates`, `token_rates.per_kind`, `token_rates.model_incomplete` | A price entry is wrong, too general, or incomplete | [Pricing](../observability/pricing.md) |
| `tracker.comments.<key>.deprecated`, `reactions.<kind>.escalation.deprecated`, `notifications.tracker_comment.implicit_*`, `notifications[<i>].events.missing` | A deprecated notification form is in use | [Notifications](../observability/notifications.md) |
| `<field>.agent_text` | A notification template leaves out the agent's statement | [Notification template rules](../observability/notification-template-rules.md) |

The log record has a wording of its own, which [Log records of the service](../observability/log-records-service.md#configuration-advisories) lists.
