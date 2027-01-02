# Loading and reload of the configuration

Sortie builds its configuration from `WORKFLOW.md`, from `SORTIE_*` environment variables, and from an optional `.env` file. This page says which source wins, how `$VAR` and values of a wrong type are treated, and what happens when the file changes while Sortie runs.

When a change of one setting applies is stated in the table of that setting. The table of [top-level keys](workflow-file.md#top-level-keys) names the document.

## Which source wins

For one setting, the first of these sources that has a value wins:

1. A `SORTIE_*` variable in the process environment.
2. The same variable in the `.env` file.
3. The value in the front matter, after its `$VAR` reference is resolved.
4. The built-in default.

An override replaces the value in the front matter before `$VAR` is resolved. With `api_key: $MY_TOKEN` in the file and `SORTIE_TRACKER_API_KEY` set, Sortie never reads `MY_TOKEN`. All checks and defaults apply in the same way, whatever the source.

A command-line flag for the same setting, such as `--port` or `--log-level`, wins over the front matter. Those settings have no `SORTIE_*` override.

Each load also converts a removed agent kind onto its replacement, in memory only. Sortie never writes `WORKFLOW.md`. See [Retired agent kinds](retired-agent-kinds.md).

## Environment overrides: `SORTIE_*`

An override variable sets exactly one setting. Its name is `SORTIE_`, the block, and the key, as in `SORTIE_AGENT_MAX_TURNS`; `SORTIE_DB_PATH` has no block. The table of each block names the variable of each key that has one.

| Block | Settings with an override |
| --- | --- |
| [`tracker`](tracker-settings.md) | All keys except `api_version`, `handoff_evidence`, and `issue_types` |
| [`agent`](agent-settings.md) | All keys except `max_concurrent_agents_by_state` |
| [`polling`](../orchestration/polling-and-selection.md) | `interval_ms` |
| [`workspace`](../orchestration/workspaces.md) | `root`, `retention_days` |
| [`price_table`](../observability/pricing.md) | `fetch` |
| [`db_path`](../storage/stores-and-migrations.md) | the key itself |

No other setting has one. Verification commands of `self_review` MUST come from the version-controlled file, because they are privileged. The other blocks hold lists, maps, or scripts that do not fit into one variable, or belong to an optional module.

An empty variable counts as unset. An override whose block is not a mapping in the file, such as `tracker: jira`, replaces the block and draws the advisory `env_override.section_replaced`. Each applied override is logged at debug level as `env override applied`, with the name of the variable and without its value.

These variables control Sortie and are not overrides:

- `SORTIE_ENV_FILE` is the path of the `.env` file.
- `SORTIE_SETUP_TOKEN` sets the setup token of the first administrator. See [Admin commands](../server/admin-commands.md).

### Types of override values

| Type | Accepted text | On other text |
| --- | --- | --- |
| string | Any, taken as it is | |
| integer | A whole number; white space around it is removed | `invalid integer value: <text>` |
| number | An integer or a decimal; white space around it is removed | `invalid number value: <text>` |
| boolean | `true`, `1`, `false`, `0`, in any letter case | `invalid boolean value: <text> (expected true/false/1/0)` |
| list | Names separated by commas | |

The error names both the setting and the variable, as in `config: agent.max_turns: invalid integer value: x (from SORTIE_AGENT_MAX_TURNS)`. An integer outside the supported range is refused with the text in [Integers](#integers).

Only `tracker.active_states` and `tracker.terminal_states` take a list. Sortie removes white space around each name and drops empty names, and it keeps the letter case. `SORTIE_TRACKER_ACTIVE_STATES="To Do,In Progress"` sets two states. An empty variable leaves the list of the file in force, but a value of commas alone, such as `,`, sets an empty list.

An override is never expanded: a token `tok$5abc` stays as it is. Without this rule, the part after `$` would be lost. For `workspace.root` and `db_path`, a leading `~` in the variable still becomes the home directory.

## The `.env` file

Sortie reads a `.env` file only when told to, and never looks for one on its own. Set `SORTIE_ENV_FILE` to its path, or start Sortie with `--env-file`. The flag wins. `sortie validate` has no such flag, so it reads the file only through `SORTIE_ENV_FILE`.

```
# Lines that begin with # are comments.
SORTIE_TRACKER_API_KEY="tok_abc123"
SORTIE_POLLING_INTERVAL_MS=60000
```

- Each line is `KEY=VALUE`. Empty lines are ignored, and white space around key and value is removed.
- A key MUST match `[A-Za-z_][A-Za-z0-9_]*`, also one that Sortie then ignores.
- One pair of single or double quotes around a value is removed. Escapes and references to other variables are not processed.
- Keys without the prefix `SORTIE_` are ignored.

The file supplies overrides only. It does not feed `$VAR` in the front matter: `api_key: $SORTIE_MY_KEY` stays empty when only the `.env` file holds `SORTIE_MY_KEY`. It also supplies neither `SORTIE_SETUP_TOKEN` nor a secret of the [`access` block](../server/declarative-access.md). Those come from the process environment.

A missing file draws the advisory `env_file.missing`, and Sortie goes on without it. [`sortie admin`](../server/admin-commands.md) refuses the command instead when `--env-file` names a missing file. A file that cannot be read or parsed fails the load, with a message such as `config: dotenv <path>:<line>: missing '=' in line` or `config: dotenv <path>:<line>: invalid key "<key>"`.

## `$VAR` in the front matter

`$VAR` and `${VAR}` are replaced with the value from the process environment. An unset variable gives an empty text. Which settings accept a reference, and where in the value, differs:

| Setting | Where a reference works |
| --- | --- |
| `tracker.api_key` | Anywhere in the value |
| `workspace.root`, `db_path` | Anywhere in the value, after a leading `~` became the home directory |
| `tracker.endpoint`, `project`, `query_filter`, `handoff_state`, `no_change_state`, `in_progress_state`, `api_version` | Only when the value begins with `$`; then every reference in it is replaced, as in `$HOST/api/rest` |
| Blocks of agent kinds and trackers, also inside a dispatch rule, and `server`, `worker`, `logging`, `token_rates`, `price_table` | Anywhere in every text value, except `args` and `env` of `agent-client-protocol` |
| `notifications` | See [Notification delivery](../observability/notification-delivery.md) |
| `access` | See [Declarative access](../server/declarative-access.md) |
| Everything else, such as `tracker.kind`, the state lists, `agent.command`, `polling`, and `reactions` | Nowhere |

The second group of `tracker` keys is strict so that a URL with a `$` inside it is not damaged. The shell expands variables in `hooks` when it runs the script.

An unset variable in the block of an agent kind or tracker, in a rule's settings block, or in the other blocks of that row draws the warning `unresolved_extension_var` in `sortie validate`.

## Values of another type

For most settings, `null` means the same as an absent key: the default applies. These are exceptions:

- `server.port`, `server.host`, the block of one reaction, and some keys of a dispatch rule, such as `stage`, refuse `null`.
- In the settings block of a rule, `null` [removes the inherited value](../orchestration/dispatch-rules.md#settings-block-of-a-rule).

### Texts

A text setting of `tracker` or `agent`, `db_path`, `comment_feed.authors`, the `kind` of a notification entry, and the common texts of a reaction (`provider`, `escalation`, `escalation_label`) refuse another type with `expected string, got <type>`. A date without quotes is such a case: YAML reads `2026-01-01` as a timestamp, so it needs quotes. `tracker.api_version` also accepts a whole number.

`workspace.root` and the scripts of `hooks` do not refuse another type. The value reads as empty, so the default applies, and only the warning `type_mismatch` of `sortie validate` shows it. The same holds for a state list that is not a list.

### Blocks that are not a mapping

| Block | Result of a value such as `agent: claude-code` |
| --- | --- |
| `tracker`, `agent`, `polling`, `workspace`, `hooks`, `self_review`, `reactions` | Reads as an empty block, with the warning `type_mismatch` of `sortie validate` |
| `dispatch`, `comment_feed`, `price_table`, `access`, `tracker.comments`, the block of one reaction, and `notifications` when it is not a list | The load fails |
| `token_rates` | Ignored, with the advisory `token_rates` |
| `server`, `worker`, `logging` | Ignored without a warning |

### Integers

Most integer settings accept a whole number, also one in quotes or written as `1.0`. A fraction or other text fails with `invalid integer value: <value>`. A number that does not fit fails with `value is outside the range an integer setting accepts, -9223372036854775808 to 9223372036854775807`, on a 64-bit build. This error comes before the limits of the setting itself.

- `hooks.timeout_ms` is an exception: a value that is no integer gives the default, and only a number out of range fails.
- `server.port` and the integers of a reaction other than those in the next item refuse a number in quotes. They are checked at startup and in `sortie validate`, not on a reload. For `server.port`, a number out of range fails with `must be between 0 and 65535`.
- A wrong `max_retries` or `triage.timeout_ms` of any reaction, a wrong integer of `ci_failure`, and a wrong `label_commands.poll_interval_ms` fail a reload too.

### Numbers

The money settings of `agent` accept an integer, a decimal, or either in quotes. They refuse other text with `invalid number value: <value>`, a NaN or an infinity with `must be a finite number`, and a negative number with `must be non-negative`.

## Reload while Sortie runs

Sortie applies a changed `WORKFLOW.md` without a restart. It reads the file again in two situations:

- **A file event.** Sortie watches the directory of the file, so that an editor that replaces the file by renaming is noticed too. It waits 50 ms for further events before it reads.
- **Every poll tick.** The [dispatch preflight](validation.md#dispatch-preflight) begins with a read. This catches events that were missed, such as the symbolic link swap of a Kubernetes ConfigMap.

Each load reads everything again: the front matter, the prompt, the override variables, the `.env` file, rule templates and partials, and the file of `price_table.replace_file`. But only `WORKFLOW.md` is watched. A change in one of the other files applies at the next poll tick, or at once when `WORKFLOW.md` is touched.

The process environment cannot change from outside, so a new value of a real variable needs a restart. To change an override without a restart, put it in the `.env` file. A setting that needs a restart needs it in this case too.

### What a reload changes

A new configuration applies to later decisions: dispatch, retries, reconciliation, hooks, and agent launches. A running agent session is not restarted, and it keeps the agent settings it began with. Some ceilings and limits reach a running session, as the tables say.

- **Needs a restart:** the `tracker` keys that the adapter is built with, all reactions except most of `ci_failure`, `db_path`, `server`, `access`, and `logging`.
- **Settings block of an agent kind:** read at the start of each run attempt, so a change reaches the next attempt of an issue that Sortie already holds.
- **Prompt template:** applies to later run attempts, not to the later turns of a running one.

### A reload that fails

A reload either applies as a whole or changes nothing. When the file cannot be read, a value is refused, a template does not parse, or a notification destination cannot be built, the last good configuration, prompt, templates, and prices stay in force. Sortie MUST NOT exit because of a bad `WORKFLOW.md` while it runs.

Until the file is fixed, each poll tick still reconciles running issues and sweeps workspaces with the last good configuration, but dispatches no new issue. Retries that are due still run.

The failure is visible here:

- In the log, as an error: `workflow reload failed` or `workflow reload rejected by validation` after a file event, and `dispatch preflight failed` at each tick. A successful reload after a file event logs `workflow reloaded`.
- In the `health` block of `GET /api/v1/state`, beside the time of the last successful load. [Health checks](../observability/health-checks.md) describes it.

At startup there is no last good configuration, so the same mistake ends Sortie with exit status 1.
