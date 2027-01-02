## 5. Workflow Specification (Repository Contract)

### 5.1 File Discovery and Path Resolution

Workflow file path precedence:

1. Explicit application/runtime setting (set by CLI startup path).
2. Default: `WORKFLOW.md` in the current process working directory.

Loader behavior:

- If the file cannot be read, return `missing_workflow_file` error.
- The workflow file is expected to be repository-owned and version-controlled.

### 5.2 File Format

`WORKFLOW.md` is a Markdown file with optional YAML front matter.

Design note:

- `WORKFLOW.md` should be self-contained enough to describe and run different workflows (prompt, runtime settings, hooks, and tracker selection/config) without requiring out-of-band service-specific configuration.

Parsing rules:

- If file starts with `---`, parse lines until the next `---` as YAML front matter.
- Remaining lines become the prompt body.
- If front matter is absent, treat the entire file as prompt body and use an empty config map.
- YAML front matter must decode to a map/object; non-map YAML is an error.
- Prompt body is trimmed before use.

Returned workflow object:

- `config`: front matter root object (not nested under a `config` key).
- `prompt_template`: trimmed Markdown body.

### 5.3 Front Matter Schema

Top-level keys:

- `tracker`
- `polling`
- `workspace`
- `hooks`
- `agent`
- `db_path`
- `self_review`
- `reactions`
- `dispatch`
- `notifications`
- `comment_feed`

Unknown keys should be ignored for forward compatibility.

Note:

- The workflow front matter is extensible. Optional extensions may define additional top-level keys (for example `server`) without changing the core schema above.
- Extensions should document their field schema, defaults, validation rules, and whether changes apply dynamically or require restart.
- Common extensions: `server.port` (integer) overrides the default HTTP server port (7678); `server.host` (string, IP address) overrides the default bind address (`127.0.0.1`). Sortie opens the HTTP port unless `server.port` or `--port` is `0`; the host socket does not depend on it. See Section 13.7 for full semantics. The server keys `server.trust_network` (boolean, default `false`), `server.allowed_hosts` (list of host names), `server.trusted_proxies` (list of IP addresses or CIDR ranges), `server.public_url` (URL), `server.tls.cert_file` and `server.tls.key_file` (paths), `server.allow_insecure_transport` (boolean, default `false`), and `server.metrics_anonymous` (boolean, default `false`) configure operator authentication and transport, and `access` (map) declares service accounts, their bindings, and their tokens, with every secret given by reference to an environment variable or a file. All of them require a restart, and Section 15.8 defines them. `token_rates` (map) holds the operator's rates, keyed by agent kind or by model name; `price_table` (object) governs the shared price tables beneath them: `embedded` (boolean, default `true`) keeps the table embedded in the binary in force, `fetch` (boolean, default `true`) governs the runtime download of the shared table from `fetch_url`, and `replace_file` names an operator table that replaces both shared tables, and `replace_url` names one that replaces them once a download of it has passed validation. Both keys reload live and are parsed whether or not the HTTP server is enabled. See Section 13.5 for the layers, their precedence, and how a run is priced.

#### 5.3.1 `tracker` (object)

Fields:

- `kind` (string)
  - Required for dispatch. No default; must be explicitly specified.
  - Supported values: `jira`, `github`, `linear`; additional adapters registered separately.
- `endpoint` (string)
  - Tracker API endpoint. Interpretation is adapter-defined.
- `api_key` (string)
  - May be a literal token or `$VAR_NAME`.
  - If `$VAR_NAME` resolves to an empty string, treat the key as missing.
  - Required for dispatch when the tracker adapter declares it (e.g., Jira requires an API key; a file-based tracker does not).
- `project` (string)
  - Project identifier. Interpretation is adapter-defined (project key for Jira, `owner/repo` for GitHub, team key for Linear). Required for dispatch when the tracker adapter requires project scoping.
- `active_states` (list of strings)
  - No default on any tracker; the workflow's list is the only source of active states. An empty list dispatches no issue and draws a preflight warning. A blank entry (empty or only white space) is a configuration error.
- `terminal_states` (list of strings)
  - No default on any tracker. A tracker that derives issue state from labels requires a non-empty list, because a closed issue reads as the first entry; an empty list is a configuration error there. A blank entry (empty or only white space) is a configuration error on every tracker.
- `query_filter` (string, optional)
  - Adapter-defined query fragment that narrows the base candidate and terminal-state queries.
  - The orchestrator passes this value to the tracker adapter without interpretation.
  - The adapter is responsible for safe integration into its native query language. The Jira adapter appends the fragment to its JQL string; the Linear adapter parses it as an `IssueFilter` JSON object and merges it into the GraphQL filter (Section 11.6.1).
  - Default: empty string (no additional filtering).
- `issue_types` (list of strings, optional)
  - GitLab only: the work item types the adapter serves, from `issue`, `incident`, `test_case`, and `task`. Unset or empty serves `issue` only. An unknown value is a configuration error. Other tracker kinds ignore it.
- `handoff_state` (string, optional)
  - Target tracker state for orchestrator-initiated handoff transitions after a successful worker run (see ADR-0007). With `reactions.ci_failure.hold_handoff` on, the write waits for the checks of the pull request (Section 7.3, Handoff hold), and a handoff hold writes the state configured when it ends.
  - Supports `$VAR` environment indirection.
  - When absent, no handoff transition is performed; the orchestrator uses continuation retry as before.
  - Required when any dispatch rule carries `next` (Section 5.3.9): every path on which a hop is not made lands on the handoff transition, and without a handoff state it would degrade to a continuation retry that re-runs the same stage.
  - Required when `reactions.ci_failure.hold_handoff` is `true`.
  - A successful run of a rule that carries `next` takes this transition only when the hop to the next stage is not made (Section 5.3.9, Stage chains); when the hop is made, no transition is written and the issue stays in its active state.
  - Empty values, including `$VAR` references that resolve to empty, are treated as configuration errors.
  - Must not appear in `active_states` (would cause immediate re-dispatch after handoff).
  - Must not appear in `terminal_states` (handoff is not terminal; the issue may return to active).
  - Changes take effect for future worker exits, not in-flight sessions.
- `no_change_state` (string, optional)
  - Target tracker state for a worker run whose agent declared, through `.sortie/status`, that the requested outcome already held and nothing needed changing (see ADR-0028).
  - Supports `$VAR` environment indirection.
  - Supports the `SORTIE_TRACKER_NO_CHANGE_STATE` environment override.
  - When absent, a declared run targets `handoff_state` instead; a deployment that does not set this field sees no change in where its issues land.
  - Empty values, including `$VAR` references that resolve to empty, are treated as configuration errors.
  - Requires `handoff_state` to be non-empty: a declared run performs no transition where no handoff path applies.
  - While `reactions.ci_failure.hold_handoff` is on, a declared run of a held issue does not move it to this state: the handoff hold decides where the issue goes (Section 7.3, Handoff hold).
  - A declared run of a rule that carries `next` hops like any other successful run and selects this state only when the hop is not made.
  - Must equal `handoff_state` (case-insensitive) or name a member of `terminal_states` exactly as written in front matter (case-insensitive); no other value is permitted, and the list is read as written.
  - Changes take effect for future worker exits, not in-flight sessions.
- `in_progress_state` (string, optional)
  - Target tracker state for dispatch-time transitions. When configured, the worker calls `TransitionIssue` as the first step of each attempt, before workspace preparation.
  - Supports `$VAR` environment indirection.
  - When absent, no dispatch-time transition is performed. This is the default.
  - Empty values, including `$VAR` references that resolve to empty, are treated as configuration errors.
  - MUST appear in `active_states` (otherwise reconciliation would immediately cancel the worker after the transition changes the issue's tracker state).
  - MUST NOT appear in `terminal_states` (a terminal state would trigger workspace cleanup on the next reconciliation tick).
  - MUST NOT collide with `handoff_state` (the two transitions represent different lifecycle phases: dispatch vs. exit).
  - Transition failure is non-fatal: the worker logs a warning and continues to workspace preparation.
  - If the issue is already in the target state (case-insensitive comparison), the `TransitionIssue` call is skipped and a debug-level message is logged.
  - Changes take effect for future dispatches, not in-flight sessions.
- `comments` (object, optional; deprecated)
  - Toggles for the comments the orchestrator posts at session lifecycle points. Keys: `on_dispatch`, `on_completion`, `on_failure`. Each is a boolean defaulting to `false`; a non-boolean value is rejected with a configuration error. The `SORTIE_TRACKER_COMMENTS_ON_DISPATCH`, `SORTIE_TRACKER_COMMENTS_ON_COMPLETION`, and `SORTIE_TRACKER_COMMENTS_ON_FAILURE` environment overrides set the three keys before the mapping below applies.
  - Each key that resolves to `true` subscribes the built-in `tracker_comment` destination (Section 5.3.10) to a set of events: `on_dispatch` to `session.started`; `on_completion` to `session.completed` and `session.stopped`; `on_failure` to `session.failed`. The mapping unions with the `events` of an explicit `tracker_comment` entry, so holding both forms never posts a comment twice.
  - The settings keep working. A resolved `true` value draws a deprecation advisory (Section 5.3.10) that names the events to list in a `tracker_comment` entry before the key is removed. Sortie never rewrites `WORKFLOW.md`, and no removal date is set.
  - Changes take effect for future dispatches and worker exits, not in-flight sessions.

#### 5.3.2 `polling` (object)

Fields:

- `interval_ms` (integer or string integer)
  - Default: `30000`
  - Changes should be re-applied at runtime and affect future tick scheduling without restart.

#### 5.3.3 `workspace` (object)

Fields:

- `root` (path string or `$VAR`)
  - Default: `<system-temp>/sortie_workspaces`
  - `~` and strings containing path separators are expanded.
  - Bare strings without path separators are preserved as-is (relative roots are allowed but discouraged).
- `retention_days` (integer or string integer, optional)
  - Default: `0` (disables the bound).
  - A value from `1` to `29` and any negative value are rejected when the configuration is parsed.
  - The window is evaluated by the periodic workspace sweep.
  - The same value bounds how long a reaction watch stays on hold (Section 5.3.8).

#### 5.3.4 `hooks` (object)

Fields:

- `after_create` (multiline shell script string, optional)
  - Runs only when a workspace directory is newly created.
  - Failure aborts workspace creation.
- `before_run` (multiline shell script string, optional)
  - Runs before each agent attempt after workspace preparation and before launching the coding agent.
  - Failure aborts the current attempt.
- `after_run` (multiline shell script string, optional)
  - Runs after each agent attempt (success, failure, timeout, or cancellation) once the workspace exists.
  - Failure is logged but ignored.
- `before_remove` (multiline shell script string, optional)
  - Runs before workspace deletion if the directory exists.
  - Failure is logged but ignored; cleanup still proceeds.
- `timeout_ms` (integer, optional)
  - Default: `60000`
  - Applies to all workspace hooks.
  - A value outside the range an integer setting accepts, positive or negative, is rejected when the configuration is parsed; other non-positive values should be treated as invalid and fall back to the default.
  - Changes should be re-applied at runtime for future hook executions.

Hook environment variables (minimum set available to all hooks):

- `SORTIE_ISSUE_ID`
- `SORTIE_ISSUE_IDENTIFIER`
- `SORTIE_WORKSPACE`
- `SORTIE_ATTEMPT`

These allow hooks to make decisions without parsing orchestrator internals.

`after_create`, `before_run`, and `after_run` also receive `SORTIE_RULE_NAME` and `SORTIE_STAGE` on the terms of Section 9.4.

#### 5.3.5 `agent` (object)

Fields:

- `kind` (string)
  - Specifies which agent adapter to use. Default: `claude-code`.
  - Other supported values: `codex`, `mock`, and `agent-client-protocol`.
  - Other kinds (for example, HTTP-based adapters) are available only if you register them separately.
  - Parallels `tracker.kind`.
  - This is the default agent kind used when no `dispatch.rules` entry overrides it; see §5.3.9 for the override mechanism.
  - A retired kind has no adapter, and its registry declaration names a replacement kind. A configuration that names a retired kind in `agent.kind`, `dispatch.default.agent`, or a `dispatch.rules` entry's `agent` is converted at load onto the replacement kind, together with the settings block the retired kind read. The conversion runs on startup, on reload, and in `sortie validate`, rewrites the configuration in memory only, and leaves the workflow file untouched. Each conversion emits one `agent.kind.retired` advisory, and a setting whose value the conversion refuses fails the load as a configuration error (§6.1, §6.3). A kind that is registered as a live adapter is never converted, even when the registry also declares it retired.
- `command` (string or list of strings)
  - The command the default agent kind's adapter uses to launch the agent process. The default kind is `dispatch.default.agent` when set, and `agent.kind` otherwise. Adapter-defined default.
  - String form: a local subprocess adapter splits the string on whitespace into an argument vector; an SSH worker passes it to the remote shell unsplit.
  - List form: element zero names the executable and each later element is one argument. A local launch resolves element zero whole, whitespace included, and passes the other elements verbatim, without splitting. An SSH worker quotes every element as one word for the remote shell, so the remote shell does not expand or split any of them. The list form is how a path or argument that holds whitespace reaches the agent process.
  - A list MUST NOT be empty, every element MUST be a non-empty string, and element zero MUST hold a non-whitespace character. A violation is rejected when the configuration is parsed, and the failing check names the element (`agent.command[0]`). `SORTIE_AGENT_COMMAND` sets the string form and replaces a list the file holds.
  - Command governance: a session launches only a command written for its own kind. `agent.command`, in either form, is the default kind's command. A kind that replaces a converted retired kind launches the converted command. Every other kind launches its adapter's default command, so `agent.command` MAY be omitted for a kind that has one.
  - Preflight reports `agent.command` for each kind a selection can reach (`agent.kind`, `dispatch.default.agent`, and every `dispatch.rules` entry's `agent`) that launches a command and has neither a command written for it nor a default command. A kind other than the default kind draws a message naming the selector that reaches it.
  - HTTP-based agent adapters do not launch a command.
- `turn_timeout_ms` (integer)
  - Default: `3600000` (1 hour)
  - Must be positive. A non-positive value is rejected when the configuration is parsed.
  - Unlike `stall_timeout_ms` below, this bound cannot be disabled: it is the last wall-clock stop on an unattended turn, so no non-positive value switches it off.
- `read_timeout_ms` (integer)
  - Default: `5000`
- `stall_timeout_ms` (integer)
  - Default: `300000` (5 minutes)
  - If `<= 0`, stall detection is disabled.
- `max_concurrent_agents` (integer or string integer)
  - Default: `10`
  - Changes should be re-applied at runtime and affect subsequent dispatch decisions.
- `max_retry_backoff_ms` (integer or string integer)
  - Default: `300000` (5 minutes)
  - Changes should be re-applied at runtime and affect future retry scheduling.
  - Caps the exponential backoff of a retry after an error. A refusal by a provider usage limit that reports a reset time in the future is the exception: the retry waits for the reset, past this cap, up to 7 days.
- `max_concurrent_agents_by_state` (map `state_name -> positive integer`)
  - Default: empty map.
  - State keys are normalized (`lowercase`) for lookup.
  - An entry outside the range an integer setting accepts, positive or negative, is rejected when the configuration is parsed; other invalid entries (non-positive or non-numeric) are ignored.
- `max_sessions` (integer)
  - Default: `0` (unlimited; no effort budget enforced).
  - Maximum number of completed worker sessions for a single issue before the orchestrator stops re-dispatching it. Counted from `run_history` entries, except a `usage_limited` entry. A run is recorded `usage_limited` when a provider usage limit refused it with a future reset time and nothing shows that a turn of it reached the model: no turn reported spend that no figure accounts for, the run recorded no output token, and either its token figure is measured or its runtime is known to show every model request it makes in a turn. Every other refused run counts, including one with no future reset time and one with no token figure on a runtime not known to show every model request.
  - When the count reaches `max_sessions`, a warning is logged. The retry handler releases the claim it holds; the poll tick's own rebuild of the exhausted-issue set writes the candidate into that set instead, because a held candidate never held a claim to release.
  - `0` disables the budget (unlimited retries).
  - Changes are re-applied at runtime and affect future retry timer evaluations.
  - The separate `max_consecutive_absences` governs the consecutive-absence ceiling.
  - Reaching the ceiling also posts one comment on the issue naming the session budget and `agent.max_sessions` as the setting that raises it.
- `max_tokens` (integer)
  - Default: `0` (unlimited; no token budget enforced).
  - Cumulative per-issue token ceiling, counted in uncached tokens: a run's `total_tokens` less its `cache_read_tokens`, floored at zero, with cache writes counted (Section 13.5). Prompt-cache reads never count toward the ceiling. The orchestrator sums the uncached tokens of the issue's completed `run_history` entries, adds the running session's own uncached tokens, and stops re-dispatching once the sum reaches `max_tokens`.
  - Reaching the ceiling also stops a run already in flight, on the event loop, as soon as a usage figure carries the sum to the ceiling, not only at the next dispatch decision.
  - When the sum reaches `max_tokens`, a warning is logged, on the same two dispatch lanes and for the same reason `max_sessions` states above. A failed token query fails open, but not the same way on both lanes: the retry handler's check is skipped and dispatch proceeds for that issue, while the rebuild folds the prior set's entries for the failing axis forward unchanged and keeps the other axis fresh.
  - A run whose coding agent reported no token usage is recorded unmeasured and contributes nothing to the sum. A sum below `max_tokens` that includes at least one unmeasured run allows the dispatch and logs a warning naming the issue, the sum, the ceiling, and the unmeasured count.
  - Overridable through `SORTIE_AGENT_MAX_TOKENS`. `0` disables the budget.
  - Changes are re-applied at runtime: a lowered ceiling reaches a run already in flight from the next poll tick onward, and it affects future retry timer evaluations.
  - Reaching the ceiling also posts one comment on the issue naming the token budget and `agent.max_tokens` as the setting that raises it, stating whether a session was stopped in flight.
  - `token_warning_percent`, below, warns before this ceiling stops a run.
- `max_cost_usd` (number)
  - Default: `0` (unlimited; no money ceiling enforced).
  - Per-issue ceiling in US dollars on the issue's estimated cost: the recorded `estimated_cost_usd` of the issue's completed `run_history` entries plus the running session's live estimate (Section 13.5). A recorded cost never changes after its row is written, so a `token_rates` edit moves only the live estimate and the runs written afterward. The figure is Sortie's estimate under the layered price rates, not the provider's bill, and can differ from a cost the agent's runtime reports.
  - Accepts a YAML integer, a YAML float, or a string a decimal parse accepts. A value that is not a number, a NaN, an infinity, or a negative number is a configuration error at parse time; a failed reload keeps the previous configuration. `0` or an absent key disables the ceiling.
  - The ceiling is enforced on the three lanes `max_tokens` uses: the retry handler and the poll tick's rebuild block a re-dispatch, and the event loop stops a run already in flight as soon as a usage figure carries the issue's cost to the ceiling. The dispatch lanes read the issue's usage once and evaluate both the token and the money axis from that read (Section 8.4). Money is compared in whole micro-dollars, so a float sum that equals the ceiling reaches it.
  - The figure is complete only when every run that spent tokens is priced in full. A run recorded `unpriced` or `unmeasured` contributes nothing, a run recorded `partial` contributes what was priced, and the figure is then a lower bound that every surface marks as incomplete. A figure below the ceiling that is incomplete allows the dispatch and logs a warning naming the issue, the figure, the ceiling, and the counts of unmeasured, partial, and unpriced runs. A failed usage query fails open on both dispatch lanes, as the token axis does.
  - When one evaluation finds more than one ceiling reached, the reported and recorded reason follows the order `money_budget`, `token_budget`, `session_budget`. The block itself is identical whichever ceiling triggered it.
  - A stop lands at the next usage figure the agent reports: about one usage event for an agent kind that reports usage incrementally, and a whole turn for a kind that reports at turn end. The run can therefore pass the ceiling by what the agent spends before that report, and operators leave headroom. A run recorded `budget_stopped` carries the error `money ceiling reached: used <amount> of <ceiling>`.
  - Two preflight warnings apply while the ceiling is above `0`, and neither blocks dispatch: `agent.max_cost_usd.no_usage_reporting` when an agent kind the configuration reaches reports no token usage, so the ceiling cannot be reached for it, and `agent.max_cost_usd.no_rate_source` when no price source is configured, so no run can be priced (Section 6.3). The service keeps dispatching under either configuration, including after a live reload; the ceiling holds no issue whose figure stays unmeasured or unpriced.
  - Overridable through `SORTIE_AGENT_MAX_COST_USD`. `0` disables the ceiling.
  - Changes are re-applied at runtime: a lowered ceiling reaches a run already in flight from its next usage figure onward, and it affects future retry timer evaluations and poll tick rebuilds.
  - Reaching the ceiling also posts one comment on the issue naming the money budget and `agent.max_cost_usd` as the setting that raises it, stating the issue's estimated cost against the ceiling (prefixed `at least` when the figure is a lower bound) and whether a session was stopped in flight.
  - There is no money counterpart of `token_warning_percent`; that threshold applies to `max_tokens` only.
- `max_daily_cost_usd` (number)
  - Default: `0` (unlimited; no daily spend ceiling enforced).
  - Instance-wide ceiling in US dollars on the estimated cost of the current UTC calendar day, which runs from 00:00 UTC to the next 00:00 UTC. The window's spend is the recorded `estimated_cost_usd` of every `run_history` entry that completed in the window, whichever day the run started, plus the live estimate of the sessions running now (Section 13.5). It is the figure the per-issue money ceiling folds, taken over the window's runs instead of one issue's. A recorded cost never changes after its row is written, so a `token_rates` edit, a reload, a restart, or a price table download leaves the recorded part of a window unchanged and moves only the live estimate of the sessions running. The figure is Sortie's estimate under the layered price rates, not the provider's bill.
  - Accepts what `max_cost_usd` accepts, and a bad value is a configuration error at parse time under the same rules. `0` or an absent key disables the ceiling. It is independent of `max_cost_usd`, `max_weekly_cost_usd`, and `max_monthly_cost_usd`: each can be set without the others.
  - While the window's spend has reached the ceiling, Sortie starts no new agent session for any issue: every poll tick holds each candidate that would otherwise dispatch, and every retry timer fire, a pull request reaction continuation included, is re-armed instead of starting a worker. A held retry keeps its attempt count, error, claim, and persisted entry, and fires again one `polling.interval_ms` later (Section 8.4). Sessions already running, their later turns, and their continuations finish, so the window's final spend can pass the ceiling by what they spend. Polling, reconciliation, reaction checks, and the per-issue ceilings keep running.
  - Money is compared in whole micro-dollars, so a float sum that equals the ceiling reaches it.
  - The figure is complete only when every run that spent tokens and every session running is priced in full. A run recorded `unpriced` or `unmeasured` contributes nothing, a run recorded `partial` contributes what was priced, a running session whose agent reports no usage figure contributes nothing, and the figure is then a lower bound that every surface marks as incomplete. A lower bound below the ceiling allows dispatch and logs one warning per window start. A running session that has reported nothing yet adds nothing and keeps the figure complete. A failed read of the window keeps the window's last result.
  - The evaluation runs on the poll tick and on every retry timer fire, so a change applies at the next of them. The hold lifts without operator action when the UTC day ends, and when a reload raises the ceiling above the spend or sets it to `0`.
  - Reaching the ceiling logs one warning, raises one `critical` attention item for the window (Section 13.7.2), and appears on the state API as `spend_ceiling`. The hold posts no tracker comment and emits no `budget.held` event.
  - The preflight warns while the ceiling is above `0`, and neither warning blocks dispatch: `agent.max_daily_cost_usd.no_usage_reporting` when an agent kind the configuration reaches reports no token usage, so the ceiling counts none of its spend, and `agent.max_daily_cost_usd.no_rate_source` when no price source is configured, so no run can be priced (Section 6.3).
  - Overridable through `SORTIE_AGENT_MAX_DAILY_COST_USD`. `0` disables the ceiling.
  - Changes are re-applied at runtime from the next poll tick or retry timer fire.
- `max_weekly_cost_usd` (number)
  - Default: `0` (unlimited; no weekly spend ceiling enforced).
  - Instance-wide ceiling in US dollars on the estimated cost of the current UTC week, which runs from 00:00 UTC on Monday to 00:00 UTC on the next Monday. The spend, the completeness rules, the hold, and what the hold does not stop are those of `max_daily_cost_usd`, over the week's runs. A run counts in the week that holds its completion time, so a run that crosses Monday 00:00 UTC counts in full in the new week.
  - The preflight warns while the ceiling is above `0`, and neither warning blocks dispatch: `agent.max_weekly_cost_usd.no_usage_reporting` and `agent.max_weekly_cost_usd.no_rate_source`, on the conditions of the daily ceiling (Section 6.3).
  - Overridable through `SORTIE_AGENT_MAX_WEEKLY_COST_USD`. `0` disables the ceiling.
  - Changes are re-applied at runtime from the next poll tick or retry timer fire.
- `max_monthly_cost_usd` (number)
  - Default: `0` (unlimited; no monthly spend ceiling enforced).
  - Instance-wide ceiling in US dollars on the estimated cost of the current UTC calendar month, which runs from 00:00 UTC on the 1st to 00:00 UTC on the 1st of the next month. The spend, the completeness rules, the hold, and what the hold does not stop are those of `max_daily_cost_usd`, over the month's runs.
  - While more than one window holds, the reason is that of the holding window whose reset is latest, because dispatch resumes only once every holding window clears; on equal resets it is that of the longer window, monthly before weekly before daily.
  - The preflight warns while the ceiling is above `0`, and neither warning blocks dispatch: `agent.max_monthly_cost_usd.no_usage_reporting` and `agent.max_monthly_cost_usd.no_rate_source`, on the conditions of the daily ceiling (Section 6.3).
  - Overridable through `SORTIE_AGENT_MAX_MONTHLY_COST_USD`. `0` disables the ceiling.
  - Changes are re-applied at runtime from the next poll tick or retry timer fire.
- `token_warning_percent` (integer)
  - Default: `0` (off).
  - Must be between `0` and `99`; rejected as a configuration error at parse time otherwise. It is never validated against `agent.max_tokens`, so lowering the ceiling can never make this field reject a reload.
  - The warning threshold, in tokens, is this percentage of `agent.max_tokens`, rounded up to the nearest whole token. It has no effect while `agent.max_tokens` is `0`.
  - Evaluated on the event loop, against the same live per-issue figure the ceiling reads, ahead of the ceiling's own evaluation. Once a run's figure reaches the threshold, one warning is logged for that run and the running session's `cost_budget` tool result reports the condition, so the agent can wrap up or hand off before the ceiling stops the run.
  - Overridable through `SORTIE_AGENT_TOKEN_WARNING_PERCENT`.
  - Changes are re-applied at runtime: a run already in flight that has not yet reached the previous threshold is evaluated against the new one from its next usage figure, and a run dispatched after the reload is evaluated against the new value from dispatch.
- `max_consecutive_absences` (integer)
  - Default: `3`.
  - Bounds how many runs in a row may be observed to have produced no evidence of work before the issue is parked. Any run that produces evidence of work resets the count to zero.
  - `0` and negative values are rejected as a configuration error at parse time, so startup, `sortie validate`, and the reload fail-safe path all reject them.
  - Overridable through `SORTIE_AGENT_MAX_CONSECUTIVE_ABSENCES`.
  - Changes are re-applied at runtime and affect every lane that evaluates the ceiling: future worker exits, retry timer evaluations, and the poll tick's park sweep.
  - The separate `max_sessions` governs the total per-issue session budget.
- `stop_grace_ms` (integer)
  - Default: `5000`.
  - The period an adapter waits, after sending a catchable termination signal, for the agent to exit on its own before it force-terminates the process group.
  - `0`, a negative value, and a value above the largest millisecond count whose conversion to a duration stays positive are rejected as a configuration error at parse time, so startup, `sortie validate`, and the reload fail-safe path all reject them.
  - Overridable through `SORTIE_AGENT_STOP_GRACE_MS`.
  - Takes effect for future worker attempts, not an in-flight session.
  - In `claude-code`, the same value also bounds a cancelled turn's escalation to a force kill.

Adapter-specific pass-through config:

Each adapter may define its own configuration fields in a sub-object named after its `kind` value. These are pass-through values interpreted by the adapter and not by the orchestrator core. For example, a Codex adapter may accept `codex.approval_policy` and `codex.thread_sandbox`; a Claude Code adapter may accept `claude-code.permission_mode`; an Agent Client Protocol adapter may accept `agent-client-protocol.args`. The orchestrator resolves the sub-object for each attempt and hands it to the adapter as a session input (§10.1); an adapter holds none of it between sessions. The keys `model` and `effort` mean the same in the block of every kind that reads them (§10.1): a string handed to the runtime as written, where an absent key, a null, and an empty string all leave the runtime's own default in charge. For `model` and `effort` the same holds except on a continued session of a kind that sets the value through the runtime's session configuration, which runs with the value its runtime holds for that session, and the kind logs that value when the session opens. The orchestrator reads only those two keys, for validation advisories and for recording, and never interprets their values. A change to a block applies from the next attempt without a restart, while a running session keeps the block it started with (§5.3.9). An adapter may declare a validator that preflight runs over its own sub-object, and an adapter may declare metadata that a core preflight rule reads to refuse, or to warn about, a value of that sub-object.

#### 5.3.6 `db_path` (string, optional)

Filesystem path for the SQLite database file.

- Supports `$VAR` environment indirection and `~` home directory expansion.
- Absolute paths are used as-is.
- Relative paths are resolved against the directory containing `WORKFLOW.md`.
- Default: `.sortie.db` in the same directory as `WORKFLOW.md`.
- An explicit empty string (`db_path: ""`) is equivalent to omitting the field; the default path is used.
- Non-string values are rejected with a configuration error.
- If the value resolves to an empty string after environment expansion (e.g., an unset `$VAR`), startup fails with a configuration error.
- Changes to `db_path` during dynamic reload update the in-memory config but have no effect on the already-open database connection; a restart is required.

#### 5.3.7 `self_review` (object, optional)

Self-review loop configuration. When `enabled` is true and `verification_commands` is non-empty, the orchestrator runs a bounded review-fix cycle after the coding turn loop completes. Each iteration executes verification commands, generates a workspace diff, and presents both to the agent for a structured verdict. Disabled by default; zero overhead when disabled.

Fields:

- `enabled` (boolean)
  - Activates the self-review loop. Default: `false`.
  - When `true`, `verification_commands` must be non-empty or a configuration error is raised.
- `max_iterations` (integer)
  - Hard cap on review iterations. Default: `3`. Range: [1, 10].
  - Each iteration consists of a review turn and (if the verdict is `iterate`) a fix turn. `max_iterations: N` means up to `2N − 1` additional agent turns.
- `verification_commands` (list of strings)
  - Shell commands executed during each review iteration. Required when `enabled` is true.
  - Each command runs in its own subprocess with the workspace as `cwd` and a per-command timeout. Its process group, its Job Object on Windows, is terminated when it exits, times out, or is cancelled, resending that termination until no process of the group or job is still alive or a 2-second bound elapses, and its exit status decides whether it passed. A Windows command running without a Job Object, because one could not be created or assigned, has only its direct process reached by that termination. A termination that cannot confirm that no process of the group or job is still alive once the bound elapses is reported as a warning.
- `verification_timeout_ms` (integer)
  - Per-command timeout in milliseconds. Default: `120000` (2 minutes).
- `max_diff_bytes` (integer)
  - Maximum bytes of workspace diff included in the review prompt. Default: `102400` (100 KB). Diffs exceeding this limit are truncated with a marker.
- `reviewer` (string)
  - Which agent performs the review. Default: `"same"`. Only `"same"` (reuse the current session) is supported in v1.

#### 5.3.8 `reactions` (object, optional)

Reaction configuration. Each key under `reactions` identifies a reaction kind (e.g. `ci_failure`, `review_comments`). The orchestrator creates pending reaction entries on normal worker exit and processes them during the reconcile tick. Reaction kinds are extensible: unknown kind keys are parsed into a generic `ReactionConfig` and made available to future consumers.

A *fix* is a continuation run that `ci_failure`, `review_comments`, `bot_review`, or `merge_conflicts` schedules, and the pending entry of such a kind is its *watch*. The watch is away only while its own fix is queued or running. It comes back when that fix ends, whatever the exit kind, or leaves the retry slot, unless the issue is gone, terminal, or handed to its next stage, or a person moved a held issue to an inactive state. The restored watch takes its pull request from `.sortie/scm.json`, or else from the pull request the fix was dispatched to continue. A due watch that finds work starts nothing while it is on hold, and the state API serves the hold as `wait`: `parked` under any park, `budget` while a per-issue ceiling holds the issue, and `issue_state` while the issue reads outside `tracker.handoff_state` and Sortie does not drive it, as it drives a held issue. With a handoff state configured, no fix is queued while a run of the issue is active (Section 7.5). While an issue has a handoff hold, the watch windows of its `review_comments`, `bot_review`, and `merge_conflicts` watches do not run out, and are measured from the handoff afterwards. A hold restarts the watch window, while a parked or budget-held issue whose watch finds nothing to act on lets the window run. A hold that lasts longer than `workspace.retention_days`, when set, ends the watch. Section 7.3 (Reaction watch) states the full rules.

**Common fields per reaction kind:**

Each reaction kind sub-object shares a common field schema:

- `provider` (string)
  - Identifies the external system adapter for this reaction kind (e.g. `github`). Empty string or absent means the reaction kind is disabled.
- `max_retries` (integer)
  - Maximum fix continuation dispatches per issue before escalation. Default: `2`, except `merge_conflicts`, which defaults to `1`.
  - MUST be non-negative; negative values are rejected with a configuration error.
  - `review_comments` and `bot_review` do not consume this field. Each bounds its dispatches with its own `max_continuation_turns` instead, and a value set here has no effect on those two kinds.
- `escalation` (string)
  - Action taken when the kind stops dispatching continuations and hands the subject to a person. These conditions reach it: the kind's dispatch budget is exhausted, whether that budget is `max_retries` or `max_continuation_turns`; a `triage` command answers `escalate`; the forge refuses the merge call of `auto_merge`, or the tracker refuses the issue move of `merge_completion`, with an authentication or payload error, which escalates at once; and, for `merge_completion`, a merged pull request that the forge reports without a merge commit after the fixed grace period. For `ci_failure`, the end of a handoff hold that needs a person reaches it too (Section 11A.10). For `review_comments` and `bot_review`, an exhausted budget reaches the escalation only when a comment arrives that no earlier run of the issue was given, and for `bot_review` only an inline comment counts. Valid values: `label` (default), `comment` (deprecated), and `none`. Every escalation emits its `escalation.<kind>` event (Section 5.3.10) whatever the value. `label` applies the label, and the event reaches only the destinations subscribed to it. `none` applies no label, and the event reaches only the destinations subscribed to it. `comment` applies no label and subscribes the `tracker_comment` destination to the event, keeps working, and draws a deprecation advisory whose replacement is `escalation: none` plus the event in the `events` of a `tracker_comment` entry. An omitted `escalation` resolves to `label` for every kind, `auto_merge` included, and draws no advisory. An escalation stays in force until its kind's ending fact: while it stands, the kind dispatches nothing and applies its action once for the subject it escalated, and it ends when the pull request merges, closes, or is missing (a close does not end a `ci_failure` escalation whose trigger is `pull_request_closed`, Section 7.3, Reaction watch), when the issue reaches a terminal state, when a person moves the issue out of `tracker.handoff_state` or releases its park so Sortie runs the issue again, or on a fact of the kind itself (Sections 11A.7 to 11G.6). An escalation survives a restart.
- `escalation_label` (string)
  - Label applied when `escalation` is `label`. Default: `needs-human`.
- `triage` (object)
  - Operator-owned command that runs in the issue workspace once the reaction has found a new subject and is about to dispatch an agent continuation. The command answers `handled`, `dispatch-agent`, or `escalate`, so deterministic work is resolved without spending an agent session, a continuation attempt, or a token budget. See Section 9.4 for the execution contract.
  - Recognized under these reaction kinds: `ci_failure`, `review_comments`, `bot_review`, and `merge_conflicts`. Under any other key of `reactions`, including `auto_merge`, `merge_completion`, and `label_commands`, the block is rejected with a configuration error.
  - `triage.script` (string): the shell script body, executed through the same machinery as the workspace hooks. Required when the block is present. MUST be a string and MUST NOT be blank after whitespace trimming.
  - `triage.timeout_ms` (integer): bounds one triage run. Default: `60000`. MUST lie in the closed range `1` to `600000`. The ceiling sits below the smallest default reaction watch window, so a pending entry whose triage run hangs still ages out of that window.
  - Every field of the block is read once when the orchestrator is constructed, so a change takes effect on the next restart rather than on the next configuration reload.

Remaining keys within a kind sub-object are collected into an `Extra` map for kind-specific consumption.

**Reaction kind: `ci_failure`**

See Section 11A for the CI feedback contract. Extra fields:

- `max_log_lines` (integer, via Extra): maximum number of log lines in the CI failure log excerpt (Section 11A.2). Default: `50`.
- `watch_window_ms` (integer, via Extra): bounds a pending CI entry's age, measured from the last recorded head, or from the last restart of the watch (the put-back of a dropped fix, or the next check that a hold set) when that is later. Default: `86400000` (twenty-four hours). MUST be non-negative and MUST NOT exceed `9223372036854`. `0` removes the clock bound. A standing escalation is never aged out. The window does not apply to the watch of a held issue, which `hold_timeout_ms` bounds.
- `hold_handoff` (boolean, via Extra): holds the handoff until the checks of the pull request finish (Section 7.3, Handoff hold). Default: `false`. `true` requires `tracker.handoff_state`, and without it the configuration is rejected with `tracker.handoff_state is required when reactions.ci_failure.hold_handoff is true`.
- `hold_timeout_ms` (integer, via Extra): bounds a handoff hold. Default: `7200000` (two hours). MUST be from `1` through `9223372036854`. `0` is rejected, because every handoff hold ends. A reload applies to existing holds.
- `ignore_checks` (list of strings, via Extra): the checks that CI feedback leaves out, each compared exactly with the check's name or status context. Default: empty. A value that is not a list of strings, or a blank entry, is rejected. It applies with the hold on or off, and does not change what `auto_merge` waits for.

With `hold_handoff` on, only a failed required check starts a fix or an escalation after the handoff, and a label that Sortie set for a handoff hold is removed once the required checks pass, unless a park or another escalation of the issue uses that label (Section 11A).

**Reaction kind: `review_comments`**

PR review comment routing. When configured, the orchestrator polls for human `CHANGES_REQUESTED` review comments on Sortie-created PRs and dispatches continuation turns so the agent can address the feedback. See Section 11B for the full contract.

Extra fields:

- `poll_interval_ms` (integer, via Extra): polling interval for review comments. Default: `120000` (2 minutes). Minimum: `30000`.
- `debounce_ms` (integer, via Extra): debounce window after the last detected comment before dispatching. Default: `60000` (60 seconds). MUST be non-negative.
- `max_continuation_turns` (integer, via Extra): maximum review-fix continuation dispatches per issue before escalation. Default: `3`. MUST be positive.
- `watch_window_ms` (integer, via Extra): bounds a pending review-comments entry's age, measured from the entry's creation, or from the last restart of the watch: a retry-slot deferral, the put-back of a dropped fix, or the next check that a hold set. A pass that defers the entry for the retry slot or a hold restarts the clock. Default: `1800000` (thirty minutes). MUST be non-negative and MUST NOT exceed `9223372036854`. `0` removes the clock bound. A standing escalation is never aged out.

Example:

```yaml
reactions:
  review_comments:
    provider: github
    escalation: label
    escalation_label: needs-human
    poll_interval_ms: 120000
    debounce_ms: 60000
    max_continuation_turns: 3
```

**Reaction kind: `auto_merge`**

Auto-merge applies to Sortie-managed PRs whose preconditions (review decision, CI conclusion, mergeability) are satisfied. See §11C for the full contract. (Runtime kind value: `merge`.)

Extra fields:

- `strategy` (string, via Extra): merge strategy. Default: `squash`. One of `merge`, `squash`, `rebase`.
- `require_ci` (boolean, via Extra): whether merge requires CI success. Default: `true`.
- `delete_branch` (boolean, via Extra): whether to delete the head branch after merge. Default: `true`.
- `poll_interval_ms` (integer, via Extra): polling interval for merge-precondition checks. Default: `60000` (1 minute). Minimum: `30000`.
- `watch_window_ms` (integer, via Extra): bounds a pending auto-merge entry's age, measured from the entry's creation, or from the last restart of the watch: a wait for a run of the issue that can push, or a handoff hold. Default: `1800000` (thirty minutes). MUST be non-negative and MUST NOT exceed `9223372036854`. `0` removes the clock bound. A standing escalation is never aged out.

Example:

```yaml
reactions:
  auto_merge:
    provider: github
    max_retries: 3
    escalation: label
    escalation_label: needs-human
    strategy: squash
    require_ci: true
    delete_branch: true
    poll_interval_ms: 60000
```

**Reaction kind: `bot_review`**

Automated review-bot comment routing. When configured, the orchestrator polls for PR comments authored by automated review tools on Sortie-created PRs and dispatches continuation turns so the agent can address them. This is the complement of `review_comments`, which routes only human `CHANGES_REQUESTED` comments and excludes bot-authored ones. See Section 11D for the full contract. (Runtime kind value: `bot-review`.)

Extra fields:

- `bot_usernames` (list of strings, via Extra): allowlist of bot logins. A comment is bot-authored when the platform reports a bot user type or when its author login matches an entry here, case-insensitively. Default: empty. A value that is not a list, or a list holding a non-string element, is rejected with a configuration error.
- `poll_interval_ms` (integer, via Extra): polling interval for bot comments. Default: `60000` (1 minute). Minimum: `30000`.
- `max_continuation_turns` (integer, via Extra): maximum bot-fix continuation dispatches per issue before escalation. Default: `5`. MUST be positive.
- `watch_window_ms` (integer, via Extra): bounds a pending bot-review entry's age, measured from the entry's creation, or from the last restart of the watch: a retry-slot deferral, the put-back of a dropped fix, or the next check that a hold set. A pass that defers the entry for the retry slot or a hold restarts the clock. Default: `1800000` (thirty minutes). MUST be non-negative and MUST NOT exceed `9223372036854`. `0` removes the clock bound. A standing escalation is never aged out.

The kind reads no `debounce_ms` field: bot comments arrive in bulk on push and dispatch immediately.

**Reaction kind: `merge_conflicts`**

Merge-conflict detection and resolution. When configured, the orchestrator polls mergeability on Sortie-created open PRs each reconcile cycle. Mergeability is evaluated on every due tick, and while a PR remains conflicted the orchestrator dispatches a rebase-and-resolve continuation turn per conflicting head commit, subject to the retry budget. A head that a rebase turn leaves unchanged takes the next try while the budget lasts, and the configured escalation after that (Section 7.3, Reaction watch). A return to no-conflict is not required between attempts. See Section 11E for the full contract. (Runtime kind value: `merge-conflict`.)

`max_retries` defaults to `1` for this kind rather than the common default of `2`, because merge-conflict resolution by a coding agent is less likely to succeed on a second attempt.

Extra fields:

- `poll_interval_ms` (integer, via Extra): polling interval for the conflict-detection state machine. Default: `60000` (1 minute). Minimum: `30000`.
- `watch_window_ms` (integer, via Extra): bounds a pending merge-conflict entry's age, measured from the entry's creation rather than from the last recorded head, or from the last restart of the watch: a retry-slot deferral, the put-back of a dropped fix, or the next check that a hold set. A pass that defers the entry for the retry slot or a hold restarts the clock. Default: `1800000` (thirty minutes). MUST be non-negative and MUST NOT exceed `9223372036854`. `0` removes the clock bound. A standing escalation is never aged out.

**Reaction kind: `merge_completion`**

Merge-completion detection. When configured, the orchestrator observes the merge state of Sortie-managed PRs independently of who performs the merge and transitions the linked issue to a single configured terminal state exactly once. See Section 11G for the full contract. (Runtime kind value: `merge-completion`.)

The kind constrains two `tracker` fields, both checked when its configuration is constructed: `handoff_state` MUST be non-empty, and `terminal_states` MUST be written non-empty in front matter.

Extra fields:

- `target_state` (string, via Extra): the single tracker terminal state the linked issue moves to once its pull request merges. Required, no default. MUST NOT equal `tracker.handoff_state`; MUST NOT be a member of `tracker.active_states`; MUST be a member of `tracker.terminal_states`. Both lists are read exactly as written in configuration. All three comparisons are case-insensitive.
- `poll_interval_ms` (integer, via Extra): polling interval for the merge-observation state machine. Default: `60000` (1 minute). Minimum: `30000`.

The kind carries no `watch_window_ms`: a pull request may remain unmerged for any length of time without starting a failure clock.

**Validation rules:**

- Reaction kind keys MUST match `[a-z][a-z0-9_-]*`.
- Invalid kind keys are rejected with a configuration error.
- Per-kind common fields are validated as follows: `max_retries` MUST be a non-negative integer, `escalation` MUST be `label`, `comment`, or `none`, and `provider`, `escalation`, and `escalation_label` MUST be strings. Each violation is rejected with a configuration error.
- Extra fields are kind-specific; the orchestrator validates them when constructing the kind-specific config (e.g. `BuildReviewReactionConfig`).
- The `ci_failure` hold keys and `ignore_checks` are checked while the configuration is built, so startup, `sortie validate`, and reload report a violation, and a rejected reload keeps the previous configuration. `hold_handoff: true` without `provider`, and `hold_timeout_ms` without `hold_handoff: true`, each draw an `ineffective_setting` warning. A `ci_failure` block without `provider` is otherwise not checked.
- A `triage` block under any reaction key other than `ci_failure`, `review_comments`, `bot_review`, or `merge_conflicts` is rejected with a configuration error, as is a block whose `script` is absent, not a string, or blank, and one whose `timeout_ms` falls outside the closed range `1` to `600000`.

#### 5.3.9 `dispatch` (object, optional)

Routes the initial dispatch to an `(agent_kind, template_id)` selection. A rule that carries a stage label is selected by that label; the other rules are first-match-wins. A rule may name the rule that follows it with `next`, so that a successful run advances the issue to that rule's stage instead of ending on the handoff state. When absent, the orchestrator behaves identically to today: the resolver returns the top-level defaults (`agent.kind` and the Markdown body template).

Fields:

- `rules` (list of `DispatchRule`, optional): list of dispatch rules. Rules without a stage label are evaluated in order and the first match wins; a rule with a stage label is selected by that label before they are evaluated.
- `default` (object, optional): carries `agent` and `template` overrides applied when no rule matches.
- `candidate_order` (list, optional): the order in which waiting issues start (see Candidate order below).
- `max_consecutive_hops` (integer, optional): per-issue ceiling on consecutive automatic hops (see Stage chains below). When absent or null it defaults to the larger of `10` and the number of hops in the longest configured chain. A zero or negative value, a value that is not an integer, and a value below the number of hops in the longest configured chain are configuration errors. Changes take effect for future worker exits, not in-flight sessions.
- `partials` (list of strings, optional): the files whose define blocks every prompt template of the workflow can call (see Partials below). Each entry is a path or a glob pattern relative to the workflow directory. When absent, null, or an empty list, no partial is selected. A value that is not a list is a configuration error.

Each `DispatchRule` has six keys and an optional settings block:

- `name` (optional unless the rule carries a settings block or a stage label): operator-supplied rule identifier used in metrics labels, in run history, in the `SORTIE_RULE_NAME` variable of hooks and reaction `triage` scripts (Section 9.4), and to find the rule again after a reload. When present, the value MUST match the pattern `^[a-z][a-z0-9_-]*$`. When absent or empty, the rule has no operator-visible name and metrics label the rule as the sentinel `<none>`. A rule that carries a settings block MUST have a name, and the name MUST NOT be `default`, which run history and statistics give the `dispatch.default` selection. A rule that carries a stage label or a `next` MUST have a name.
- `stage`: a label that selects the rule. A rule that carries it is selected by that label instead of by a `match` block, so `stage` and `match` are mutually exclusive on one rule.
- `next`: the `name` of the rule that follows this one. A successful run of this rule advances the issue to the named rule instead of taking the handoff write. The named rule MUST exist, MUST NOT be the rule that carries `next`, and MUST carry a stage label. A rule that carries no `next` ends on the handoff state. `next` may sit on a rule without a stage label, so that an entry rule selected by an ordinary `match` can start a chain. Each rule has at most one `next`. `dispatch.default` and `match` do not accept it.
- `match`: a block whose keys define the predicate evaluated against the issue.
- `agent`: optional override of the agent kind for matching issues.
- `template`: optional override of the prompt template path for matching issues.
- `<kind>`: an optional settings block named for the agent kind the rule runs.

A rule MUST carry at least one of `match`, `stage`, `agent`, `template`, or a settings block; `next` does not satisfy this requirement. A rule key that names a registered agent kind, or equals the rule's own `agent` value, is its settings block; any other unrecognized key is a configuration error. `dispatch.default` carries no settings block: a key in it that names an agent kind is a configuration error, because the top-level block of each kind holds the default settings.

**Rule settings blocks**

The rule's kind is its `agent`, else `dispatch.default.agent`, else `agent.kind`. The block MUST be named for that kind, MUST be a mapping (an empty block is written `{}`), and MUST NOT write `kind`, `command`, or any of the four `agent` timeouts, which the orchestrator derives from the `agent` section and which stay workflow-wide. Each violation is a configuration error, so a reload that introduces one keeps the last good configuration, and so does a change of `agent.kind` or `dispatch.default.agent` that leaves a block under a rule now running another kind.

The block an attempt runs with is the top-level block of the rule's kind with the rule's block laid over it, one level deep:

- A key the rule writes replaces the inherited value whole, whatever its type; maps are not merged and lists are not appended.
- A key the rule writes as null removes the inherited key, so the adapter applies its own default.
- Every other key is inherited.
- A kind with no top-level block inherits nothing, and the rule's block is the whole block.
- A block is laid only over the top-level block of its own kind.

No key is defaulted or coerced before the overlay. `$VAR` references in a rule's block resolve as they do in a top-level block. A block for a removed agent kind converts together with the kind. A rule cannot set a command, so the settings of a rule's block that convert into switches become the rule's `model` and `args` on the replacement kind (§6.1).

**Stage labels**

A stage label is taken literally: it has no glob characters and no `$VAR` resolution, and white space around it is part of it. It MUST be a string with at least one character other than white space. Two rules MUST NOT carry stage labels that differ at most in case. A rule that carries a stage label is not a catch-all, because only its label selects it.

Stage labels compare case-insensitively against the label set the tracker adapter reports, which is lowercase. Selection, the duplicate check, and the collision check below all use this one comparison.

A stage label MUST NOT equal, under that comparison, a state name the workflow configures (an active or terminal state, compared as written in front matter, and the handoff, in-progress, and no-change states) or a label the orchestrator applies to issues (a reaction's escalation label or the parking label). The check reads configuration only and makes no tracker call. A reaction block for `ci_failure` that names no provider is disabled and its escalation label is not compared.

An issue that carries the stage labels of several rules is selected by the three-step precedence of the resolution semantics below, and the dispatch logs one warning naming every stage label it found.

**Match-block keys and semantics**

Match keys are evaluated with AND semantics across keys and OR semantics within a single key. String-valued keys accept either a single string or a list of strings; a scalar is treated as a one-element list. Comparisons against `labels`, `issue_type`, priority names, `assignee`, and `title` are case-insensitive:

- `labels` (string or list of glob patterns): matches when the issue carries at least one label matching any pattern; glob syntax (e.g. `bug/*`, `*-urgent`). The letter case of a pattern is ignored.
- `issue_type` (string or list of strings): case-insensitive equality match against the issue type field; matches when the issue type equals any list entry.
- `priority` (string, list of strings, or predicate object): either the tracker's own names for a priority, compared case-insensitively and without globs, or a predicate object that compares the tracker's number for the priority through one of `eq`, `in`, `lt`, `lte`, `gt`, or `gte`. The predicate object MUST have exactly one operator key. An issue without the name or the number that the rule compares never matches.
- `identifier` (string or list of glob patterns): matches against the issue identifier string.
- `assignee` (string or list of strings): case-insensitive equality match against the issue assignee; matches when the assignee equals any list entry.
- `title` (string or list of phrases): matches when any phrase appears in the issue title as whole words. A `title` key that is null, bare, or an empty list is a configuration error, unlike the other list-valued keys, where it leaves the key out of the match, so a rule whose only key is `title` is never a catch-all. A phrase that is empty or only white space is a configuration error. Phrases are kept as written; normalization happens at match time:
  - Every case form of a letter compares equal on both sides, so σ, ς, and Σ match one another, as do s, S, and ſ. This is simple case folding, not full case folding: ß stays distinct from ss. The emoji variation selectors U+FE0E and U+FE0F are dropped on both sides, each run of white space becomes one space, and white space at either end is dropped. Nothing else is folded: no Unicode normalization form, no accent folding, no stemming, and no other variation selector or combining mark is dropped.
  - A word is a run of letters, digits, and combining marks; every other character, underscore and hyphen included, separates words. An occurrence of a phrase in the title matches only where it neither starts nor ends inside a word. A phrase whose first character is not part of a word carries no constraint at its start, and one whose last character is not part of a word is constrained at its end only by a combining mark that follows it in the title. Every occurrence is tried, overlapping ones included.
  - Han, Hiragana, Katakana, Thai, Lao, Khmer, and Myanmar are written without spaces between words, so each character of these scripts is a word of its own. Hangul is not in this set. A combining mark always joins the character before it, in every script, and is never a word boundary.
  - The phrase search is literal: `*`, `?`, and brackets match only themselves, unlike in `labels` and `identifier`. There is no regular expression and no wildcard.
  - An issue with an empty title never matches.

**Resolution semantics and freeze-on-dispatch invariant**

Stage labels are evaluated before the ordered rules. An issue that carries the stage label of a rule is selected by that rule, whatever its position in the list. When it carries several, the selection follows three steps in order:

1. While the issue's hop count has not reset since its latest hop and the issue carries the label that hop added, the issue is selected by the rule that hop targeted, provided a rule of that name still exists. The orchestrator recorded where it sent the issue, so a stage label a failed removal left behind cannot capture it, whether or not that label lies on the target's chain.
2. Otherwise the issue is selected by the rule furthest along the `next` links among the rules whose labels it carries. A rule is furthest along when no other candidate is reached from it by following `next`.
3. Where the candidates do not lie on one chain, the rule listed first among the furthest-along candidates is selected.

The warning above is logged in each case. With no `next` anywhere, no hop record exists and every candidate is furthest along, so the rule listed first is selected. An issue that carries none is routed by the rules without a stage label, and a rule with a stage label never matches it. A catch-all is a rule with neither a stage label nor a `match` key; only the last rule without a stage label may be one, while a rule with a stage label may follow it.

Among the rules without a stage label, first-match wins: evaluation stops at the first rule whose `match` block succeeds. Absent rule fields fall through to `dispatch.default`, then to the top-level `agent.kind` and the Markdown-body template (the pre-dispatch top-level defaults).

The default agent kind is `dispatch.default.agent` when set, and `agent.kind` otherwise. It is the kind every selection without an agent of its own runs, and the only kind that launches `agent.command` as written.

The resolved `(agent_kind, template_id, rule_name)` is recorded on `RunningEntry` at dispatch and propagated through `RetryEntry`. The previous-stage pair rendered as `stage.previous` and `stage.previous_outcome` (Section 5.4) travels with the selection and is frozen with it, so a retry or reaction continuation, also one recovered after a restart, renders the same pair. The stage chain identifier travels with the selection beside that pair and is frozen with it: a dispatch no hop reached starts a chain, a dispatch a hop reached inherits the hop's chain, and a retry or reaction continuation carries the chain of the run it continues. The selection is frozen per claim; the settings are not. Every attempt, whether the first dispatch, a retry, or a reaction continuation, resolves its settings block from the configuration in force when it starts: the top-level block of the frozen kind with the frozen rule's block laid over it. Every attempt also reads the stage label that hooks receive (Section 9.4) from the configuration in force when it starts. A running session never changes settings. When no rule carries the frozen name any longer, or the rule no longer carries a block for the frozen kind, the attempt runs on the top-level block and logs one `Info` record naming the rule. A retry or reaction-driven continuation does not re-evaluate rules while the configuration in force still launches its frozen selection. At each retry timer the orchestrator selects again from the configuration in force:

- The frozen selection stands, with its session identifier, when its kind is still named by `agent.kind`, `dispatch.default.agent`, or a rule, and its template is still held. The kind launches its own command as the configuration now states it.
- A frozen kind that a conversion record retired is replaced by its replacement kind, keeping the frozen template and rule name.
- Otherwise the issue is routed afresh by rule evaluation, stage labels first. This covers a kind the configuration no longer names, a kind this binary does not register, and a template the workflow no longer holds.
- A selection that differs from the frozen one in kind or template starts without a resume session identifier, because session identifiers are adapter-specific. The continuation context, reaction kind, attempt number, and last SSH host carry over.
- When the selected kind's adapter is unavailable because its construction failed at startup, the retry is rescheduled with backoff and keeps its claim and continuation (§8.4).

A change of resolved settings between attempts never clears the session identifier; only a changed kind or template does. A selection the retry changes emits one `Info` record (§13.1).

An attempt whose resolved block fails an error-severity settings check starts no session (§8.4).

**Stage chains**

A rule that carries `next` advances the issue instead of ending on the handoff state. The advance, called a hop, applies where the run would otherwise take the handoff write: the issue is still active, the exit is not a blocked soft stop, the dispatch drives issue state, the frozen `tracker.handoff_evidence` policy permits the write, and the run's rule carries `next` in the configuration in force at the exit. A declaration that the requested outcome already held, once it stands, is a success and hops like any other; it selects `tracker.no_change_state` only when the hop is not made. A blocked, failed, timed-out, stalled, or terminal exit never hops.

A hop is one tracker write in two calls. The orchestrator adds the next rule's stage label, then removes every other configured stage label that the dispatch read showed on the issue. It releases the issue's claim, queued retry, and pending reactions, and seeds no reaction from the exit. It writes no tracker state: the issue stays in its active state, and the next poll tick selects the next rule by its label, takes a fresh claim, freezes a fresh selection, and starts a fresh session without resuming the previous stage's. The next dispatch performs `tracker.in_progress_state` as every dispatch does.

When the hop is not made, the exit takes the disposition it would have taken had the rule carried no `next`, which is the handoff write with its own target selection and failure semantics. That fallback applies when the label add fails, when the hop ceiling is reached, and when a reload removed `next` from the rule. When the add succeeds and a removal fails, the hop stands and the issue routes forward by the precedence above; one warning is logged, and the leftover label is removed by the next hop or by a person.

Until a read observes the label a hop added, the issue is dispatched on no rule other than the hop's target, because a candidate listing can lag a write and would otherwise run the previous stage again. When a candidate listing shows the issue without the target label, the orchestrator reads the issue directly. A read that shows the label dispatches the target. A read that shows neither the label nor a terminal or inactive state releases the hold, and the issue routes by the labels that read shows. A failed read holds the issue for that tick. The hold survives a restart.

Two guards bound a chain. At load, `next` MUST name an existing rule other than its own, the named rule MUST carry a stage label, and the `next` links MUST NOT form a cycle; `next` also requires `tracker.handoff_state`. At runtime, the orchestrator keeps a durable count of consecutive hops per issue, and a hop that would exceed `dispatch.max_consecutive_hops` is not made. The count resets when the issue is observed in a terminal state or in any state outside the active states, when a handoff transition succeeds, when the issue is parked, and when a park on it is released. It does not reset when a stage label changes while the issue stays active, because a label move cannot be told apart from tracker automation that rebuilds a cycle. The load path also emits an advisory when `agent.max_sessions` is positive and smaller than the number of runs the longest chain needs.

Prompt templates see the chain through the `stage` object (Section 5.4).

```yaml
dispatch:
  max_consecutive_hops: 10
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

A successful run of `specify` adds `stage-implement` to the issue and leaves it active; the next tick dispatches `implement`; a successful run of `implement` ends on `tracker.handoff_state`.

**Candidate order**

`candidate_order` is a non-empty list that sets the order in which the candidates of a poll are considered for dispatch. It selects no rule.

```yaml
dispatch:
  candidate_order:
    - rule: incident                 # meets the conditions of this rule
    - priority: [Urgent, High]       # the tracker's own names
    - state: Ready to Deploy
    - rest                           # every issue no other entry takes
    - labels: ["priority/low", "chore/*"]
```

This is the order in which waiting issues start. It does not stop a running session, and an issue that has started keeps its turn: its next session, or a retry, comes before the list. A retry that waits out a backoff holds no slot meanwhile. An issue between two stages, or released from a park, waits again and takes its place in the list.

An entry is the word `rest` or a map of the conditions below. Names within one condition are alternatives, the conditions of one entry must all hold, and a single name may stand without a list.

| Condition | Compared with | Patterns | Letter case |
| --- | --- | --- | --- |
| `labels` | The issue's labels | Yes, as in `match` | Ignored |
| `state` | The issue's state as Sortie reads it | No | Ignored |
| `priority` | The tracker's own name, or its number through `eq`, `in`, `lt`, `lte`, `gt`, or `gte` | No | Ignored |
| `rule` | The conditions of the named rule, which are its `match` or its stage label | No | Exact, as in `next` |

- An issue belongs to the first entry it meets. One that meets none belongs to `rest`, which is last when it is not written. An entry after `rest` is normal and is how "do last" is written.
- Inside an entry, issues are ordered by `priority_rank` (none last), then by creation time (oldest first, empty last), then by identifier.
- With `candidate_order` absent or null, every issue is in `rest`.
- `rule` stands for the conditions of the named rule, not for the rule that runs the issue, so an issue that an earlier rule routes keeps its place. A rule with neither a stage label nor a `match` key takes every issue.
- On a tracker that gives no priority of its own, a `priority` condition matches nothing and draws a warning (Section 6.3).

**Partials**

A partial is a file that `dispatch.partials` selects. It holds define blocks, named templates written `{{ define "name" }}...{{ end }}`, that a prompt template calls with `{{ template "name" . }}`. A prompt template is the Markdown body of `WORKFLOW.md`, the default template, or a rule template. Every prompt template sees every partial, whichever rule it serves, and a workflow MAY set `partials` without `rules` or `default`. Each prompt template compiles in its own template set: the define blocks of every partial plus its own. A define block of one prompt template is never visible to another.

Path rules. Entries are taken literally, with no `$VAR` resolution and no `~` expansion, and are joined and cleaned as a rule template path is. An absolute entry, a `~`-prefixed entry, and an entry that leaves the workflow directory tree are configuration errors, reported before any directory is read. Every selected file MUST lie inside the tree after symlink evaluation and MUST be a regular file. A file that fails either test fails the load and is never skipped. A message names a file by its path inside the tree, never by a symlink's outside target.

Expansion. An entry that holds a glob metacharacter is a pattern, expanded below the workflow directory so that the directory's own path never takes part in the match: a metacharacter in that path cannot make an entry match no file. `/` separates path elements on every OS. On Windows `\` separates elements as well and escapes nothing; elsewhere `\` escapes the next character. The class `[[]` matches a literal `[` on every OS. An entry without a metacharacter is not expanded, and a missing file fails with the cause the filesystem reports. A pattern that is malformed, or that matches no file, is a configuration error. An expansion drops a file whose base name starts with `.`, such as an editor lock file, unless the last element of the entry starts with `.`. Load order is list order, lexical within an entry, and a file that several entries select loads once, at its first position.

Content. A partial MUST NOT carry front matter, and a leading UTF-8 byte-order mark is ignored. A partial holds define blocks only: white space and comments may stand outside them, while text or an action outside a define block fails the load, because the text of a partial is never callable and a call by file name does not exist. Partials are read again on every load, as rule templates are.

Names. A define name comes from one source. Within the template set of a prompt template, a name MUST be defined by at most one of: a single partial, or the prompt template itself. The rule covers two partials, a partial and a prompt template, `{{ block }}` (which defines its name as `define` does), and empty define blocks. A load that breaks it fails and names both files. The name `prompt` is reserved for the prompt template itself and MUST NOT be defined by a partial. Two prompt templates MAY define the same name, since each compiles in its own set. A partial MAY call a name that each prompt template defines, which gives shared text with per-template differences.

Calls. A call to a name the template set does not define fails the load for every prompt template, with or without partials. The check follows calls through partials and covers both branches of every conditional, `range`, and `with`, so a call in a branch no current issue takes still fails the load. A call cycle is not an error.

Fault location. Every parse and load-check fault names the file and the line within that file that hold it. Only the line of the body template carries the front matter offset.

`sortie validate` warns about a define block that no prompt template calls. The warning does not fail the workflow.

**Template lifecycle**

Per-rule template paths and `dispatch.partials` entries are relative to the workflow directory. Absolute paths, `~`-prefixed paths, and symlink escapes outside the workflow directory tree are rejected at load time. A load reads `WORKFLOW.md`, every distinct template file, and every partial, and builds every prompt template of the load from the same partials. Nothing a load builds outlives it, so the next load reads every file again, and a fault in any of them fails the whole load. The `ResolveRule` function and full algorithm details are in §5.3.9's source spec.

Example:

```yaml
dispatch:
  rules:
    - name: bug-fix
      match:
        labels: ["bug", "bug/*"]
      agent: claude-code
      template: templates/bug-fix.md
    - name: docs-update
      match:
        issue_type: documentation
      agent: codex
      template: templates/docs.md
    - name: high-priority
      match:
        priority:
          lte: 2
      agent: claude-code
  default:
    agent: claude-code
    template: templates/default.md
```

#### 5.3.10 `notifications` (list, optional)

The `notifications` list configures every outbound message Sortie sends to a destination other than the issue's own tracker fields: Slack, Telegram, Discord, and webhook backends, and the built-in `tracker_comment` destination that posts comments on the tracker issue. Each entry names the event types it receives. Two producers feed the list: the agent, through the `notify_operator` tool (Section 10.4.5), which produces `agent.message`, and the orchestrator, which produces every other event in the catalog below (Section 10.4.7). The tool is registered only when at least one entry receives `agent.message`, so the agent is never offered a tool it cannot use.

The value is a sequence, not a single object. Each entry is a map carrying a required `kind` discriminator, an `events` list, and that backend's own fields. A second channel is a second list entry.

```yaml
notifications:
  - kind: tracker_comment
    events: [session.completed, session.stopped, session.failed, escalation.ci_failure, auto_merge.merged, budget.held]
  - kind: slack
    webhook_url: $SORTIE_SLACK_WEBHOOK_URL
    events: [agent.message, session.stopped, session.failed]
    max_per_session: 20
  - kind: telegram
    bot_token: $SORTIE_TELEGRAM_BOT_TOKEN
    chat_id: -1001234567890
    events: [agent.message, session.failed]
  - kind: discord
    webhook_url: $SORTIE_DISCORD_WEBHOOK_URL
    events: [agent.message, session.failed]
  - kind: webhook
    url: $SORTIE_OPS_WEBHOOK_URL
    events: [session.started, session.completed, session.stopped, session.failed]
```

Per-entry fields:

- `kind` (string)
  - Required. The registry discriminator, resolved against the notifier registry (Section 10.4.7). v1 backends are `webhook`, `slack`, `telegram`, and `discord`. The reserved value `tracker_comment` selects the built-in destination and is not a registry entry.
- `events` (list of strings)
  - The event types the entry receives, listed explicitly. There is no wildcard and no filter beyond the event type.
  - Optional on a registered kind: an entry that omits it receives `agent.message` only, as every entry did before the key existed, and draws a deprecation advisory that suggests `events: [agent.message]`.
  - Required on `tracker_comment`. An empty list (`[]`) means only the subscriptions synthesized from deprecated settings.
  - Each element MUST be a string naming a type in the catalog, and no type repeats. `agent.message` MUST NOT appear on `tracker_comment`.
- `max_per_session` (integer, optional)
  - The `notify_operator` call cap for the whole agent run, shared by every tool server process of the dispatch (Section 10.4.5). It is not a per-entry default: an omitted, `null`, or `0` value contributes nothing to cap selection, which then falls back to the default of `20` only when every entry that receives `agent.message` is `0` or unset. `0` never means unlimited. A negative value is rejected at config parse time. The value has no effect on an entry that does not receive `agent.message`, and an orchestrator event never counts against it.
- `templates` (map, optional)
  - Operator-authored text for the entry's destination, keyed by event type. A value is a template string, or, for an event whose facts take variant shapes, a map from case name to template string (Section 10.4.8 defines the syntax, the variable catalog, and the cases). An event or case with no template renders the built-in text.
  - Accepted on `slack`, `telegram`, `discord`, and `tracker_comment`. On a `tracker_comment` entry the template replaces the public rendering and sees the public view; on the other kinds it replaces the operator rendering and sees the operator view. A `webhook` entry carries a structured payload and rejects the key.
  - Each key MUST be an event the entry receives, one it lists in `events`, or `agent.message` on an entry that omits `events` and receives it by default, and a map form is accepted only for an event that has cases.
- `locale` (string, optional)
  - A BCP 47 language tag, default `en`. It selects the CLDR plural rules that `plural` applies in this entry's templates and has no other effect. A value that does not parse as a language tag is rejected, and a language whose CLDR rules make no distinction, such as `ja`, selects `other` for every count.
- `allowed_mentions` (map, optional, `discord` only)
  - Optional `users` and `roles` lists of at most 100 Discord ids each, where an id is a string or an integer. When the key is absent, no mention pings. When present, exactly those users and roles can ping and `@everyone` and `@here` never do.
- backend-specific fields
  - Passed through to the backend constructor untyped, with `$VAR` references resolved. The `webhook` backend requires `url`; the `slack` backend requires `webhook_url`; the `telegram` backend requires `bot_token` and `chat_id`, which is an integer or a string; the `discord` backend requires `webhook_url`. A `tracker_comment` entry carries no key other than `kind`, `events`, `templates`, and `locale`.

An entry that words its own messages, one in English with a mention and one in Russian on the issue itself:

```yaml
notifications:
  - kind: slack
    webhook_url: $SORTIE_SLACK_WEBHOOK_URL
    events: [session.failed, session.completed]
    templates:
      session.failed: '<!here> {{ template "sortie.default" $ }}'
      session.completed: '{{ .issue }} done in {{ duration .elapsed_seconds }}, {{ .turns }} {{ plural .turns "one" "turn" "other" "turns" }}'
  - kind: tracker_comment
    events: [session.completed]
    locale: ru
    templates:
      session.completed: 'Готово за {{ duration .elapsed_seconds }}, {{ .turns }} {{ plural .turns "one" "ход" "few" "хода" "many" "ходов" "other" "хода" }}.'
```

**Event catalog.** The catalog is closed and lives in the domain model. Validation accepts exactly these names.

| Event type | Meaning |
|---|---|
| `session.started` | A session was dispatched on an issue whose dispatch drives issue state. A retry that follows a run refused by a provider usage limit publishes none |
| `session.completed` | A worker exited normally |
| `session.stopped` | A worker exited on a soft stop: `blocked`, `needs-human-review`, or `no-change-needed`; it carries the agent's reason when the agent wrote one (Section 21.1) |
| `session.failed` | A worker exited with an error, or its handoff was withheld by the evidence verdict. When a provider usage limit refuses an issue's runs one after another, only the first refusal publishes it |
| `handoff.held` | A handoff hold began: the run is done, and the handoff waits for the checks of its pull request (Section 7.3) |
| `escalation.ci_failure`, `escalation.review_comments`, `escalation.bot_review`, `escalation.merge_conflicts`, `escalation.auto_merge`, `escalation.merge_completion` | The matching reaction (Section 5.3.8) handed its subject to a person, under any `escalation` value. `escalation.ci_failure` is also published when a handoff hold ends for a reason that needs a person, or the tracker refuses its write (Section 11A.10) |
| `auto_merge.merged` | The auto-merge reaction merged a pull request, or its merge call found the pull request already merged |
| `budget.held` | An issue was held out of dispatch by `agent.max_sessions`, `agent.max_tokens`, or `agent.max_cost_usd` |
| `stage.advanced` | A stage hop was made: the issue moved to the next stage, whether or not every old stage label was removed |
| `stage.not_advanced` | A stage hop was due and not made, because the next stage's label could not be added or the hop ceiling was reached; the event carries the reason |
| `agent.message` | The agent called `notify_operator` |

**The `tracker_comment` destination.** The destination posts an event's body as a comment on the event's issue through the tracker adapter, and renders nothing else of the event except the agent's reason on a `session.stopped` event, which it posts after the body, separated by a blank line (Section 10.4.7, Section 21.1). A template on the entry replaces that text for its event, and the template decides where the agent's reason goes. It is available only when `tracker.kind` is configured. At most one entry has this kind. The destination receives the union of three sets: the `events` of its explicit entry, the subscriptions synthesized from `tracker.comments` and from `escalation: comment` (Section 5.3.1, Section 5.3.8), and, while no explicit entry exists, implicit subscriptions to `auto_merge.merged`, `budget.held`, and the `handoff` case of `escalation.ci_failure`, the one a handoff hold publishes. An ordinary CI escalation has no implicit subscription. The union is monotone: writing the new form never withdraws a comment an old key enabled, and one event is delivered at most once to a destination however many subscriptions select it. An operator who keeps `tracker.comments.on_completion: true` and also lists `session.completed` on a `tracker_comment` entry gets one comment per completion.

**An explicit entry is authoritative for the implicit comments.** The auto-merge success comment, the budget-hold comment, and the comment for a handoff hold that needs a person or whose write the tracker refuses (Section 11A.10) post through implicit subscriptions only while no `tracker_comment` entry exists. An entry is the operator's own statement of what the issue receives, so it receives `auto_merge.merged`, `budget.held`, and `escalation.ci_failure` only when it lists them, except that `reactions.ci_failure.escalation: comment` still subscribes `escalation.ci_failure`. With no tracker configured no implicit destination exists.

A front matter fragment written in the old form, with completion and failure comments, a commenting CI reaction, and one Slack channel for the agent:

```yaml
tracker:
  kind: github
  api_key: $SORTIE_GITHUB_TOKEN
  project: acme/billing-api
  comments:
    on_completion: true
    on_failure: true

reactions:
  ci_failure:
    provider: github
    escalation: comment

notifications:
  - kind: slack
    webhook_url: $SORTIE_SLACK_WEBHOOK_URL
```

The same comments and messages in the new form. The formerly ungated events are listed because an explicit entry ends their implicit subscriptions; neither feature is configured here, so they post nothing until it is:

```yaml
tracker:
  kind: github
  api_key: $SORTIE_GITHUB_TOKEN
  project: acme/billing-api

reactions:
  ci_failure:
    provider: github
    escalation: none                 # no label; the comment comes from the subscription below

notifications:
  - kind: tracker_comment
    events: [session.completed, session.stopped, session.failed, escalation.ci_failure, auto_merge.merged, budget.held]
  - kind: slack
    webhook_url: $SORTIE_SLACK_WEBHOOK_URL
    events: [agent.message]
```

**Delivery.** The orchestrator delivers its events to backend destinations from the main process. A destination for orchestrator events is an entry of a registered kind whose `events` hold at least one orchestrator event; the main process builds it with the backend constructor the sidecar uses. A failed delivery to one destination is logged and does not prevent delivery to the others, and nothing is retried (Section 10.4.7). The orchestrator never claims a notification slot, so its events cannot interact with the `notify_operator` cap.

Validation and resolution:

- The list is structurally validated when the config is parsed: a non-sequence value, an entry that is not a map, an entry with an empty `kind`, or a negative `max_per_session` aborts config construction (Section 6.3).
- `events` is validated at the same point. A non-sequence value, a non-string element, a name outside the catalog, a repeated name, `agent.message` on `tracker_comment`, a `tracker_comment` entry without `events`, a second `tracker_comment` entry, a `tracker_comment` entry while `tracker.kind` is empty, and a `tracker_comment` entry carrying any key other than `kind`, `events`, `templates`, and `locale` each abort config construction.
- `templates` and `locale` are checked by the destination check that workflow validation runs, never by config construction, because the `sortie mcp-server` sidecar runs config construction and a template mistake MUST NOT cost an agent its tools. Config construction lets the two keys through on every kind and reads neither, and the destination check rejects them on an entry whose kind sends no text, which is `webhook`. `allowed_mentions` is a backend-specific field of the `discord` kind and is validated by its constructor like that kind's other fields. The destination check covers every entry that carries `templates` or `locale`, including an entry that receives only `agent.message`. It first checks the entry, event, case, and locale rules, then parses and kind-checks every template, renders it against synthetic events, and rejects the load on the first error. A template mistake therefore fails startup, is rejected on reload with the previous configuration kept, and is reported by `sortie validate` under the check `config.notifications[<i>].templates[<event>]`, or `config.notifications[<i>].templates[<event>][<case>]` for a case. An error at a place in the template text carries its line and, except for a syntax error, its column, because the parser reports a syntax error by line alone.
- Workflow validation constructs every destination for orchestrator events, so an unknown `kind` or a required secret that resolves to the empty string on such an entry fails startup and rejects a reload (Section 6.2).
- When more than one entry receives `agent.message`, the effective cap is the maximum non-zero `max_per_session` across those entries, falling back to the default when each is `0` or unset. The cap belongs to the dispatch (Section 10.4.5): a runtime that starts a new tool server process for each turn shares the same count across every turn of the run rather than restarting it.
- A backend secret SHOULD be given as a reference to a `SORTIE_`-prefixed environment variable (`$SORTIE_NAME` or `${SORTIE_NAME}`). The `notify_operator` tool runs in a separate `sortie mcp-server` process whose environment is constructed by the agent's MCP host. The orchestrator guarantees that only its `SORTIE_`-prefixed variables are propagated into that process for `$VAR` resolution; the host MAY additionally inherit other variables from its own environment, so a reference without the prefix is not guaranteed to resolve and MAY resolve to the empty string. References are expanded against the sidecar process environment with no prefix enforcement, so the `SORTIE_` prefix is the way to guarantee a secret resolves regardless of host. When a required secret resolves to the empty string, the backend rejects it, which surfaces as a fatal sidecar startup error rather than a notification posted nowhere. The prefix is mandatory for an entry that receives `agent.message`, because the sidecar builds it; an entry that receives only orchestrator events is built only in the main process.

**Deprecation advisories.** Each deprecated form the loaded configuration relies on produces one configuration advisory that names its replacement. An advisory is logged once per configuration change, appears as a warning in `sortie validate` without changing `valid` or the exit status, and appears in the dry run. Nothing is logged per event. The conditions are:

- `tracker.comments.on_dispatch`, `on_completion`, or `on_failure` resolves to `true`, from the file or from its environment override.
- A reaction with a non-empty `provider` among `ci_failure`, `review_comments`, `bot_review`, `merge_conflicts`, `auto_merge`, and `merge_completion` sets `escalation: comment`.
- `tracker.kind` is configured, no `tracker_comment` entry exists, and `reactions.auto_merge.provider` is non-empty: the auto-merge success comment posts only through the implicit subscription.
- `tracker.kind` is configured, no `tracker_comment` entry exists, and `agent.max_sessions`, `agent.max_tokens`, or `agent.max_cost_usd` is above `0`: the budget-hold comment posts only through the implicit subscription.
- `tracker.kind` is configured, no `tracker_comment` entry exists, `reactions.ci_failure.provider` is set, and `reactions.ci_failure.hold_handoff` is on: the comment for a handoff hold that needs a person or whose write the tracker refuses posts only through the implicit subscription.
- An entry that is not `tracker_comment` omits `events`.

No removal date or removal version is set for any deprecated form.

#### 5.3.11 `comment_feed` (object, optional)

The comment feed hands the agent every comment on its issue that the agent's conversation has not been given. A person steers a running agent by commenting on its issue; with the feed on, that comment reaches the agent at the start of its next turn, whatever started the run. With the feed off, prompts and tracker call volume are unchanged. The default is on, so upgrading turns the feed on for every workflow that does not set `enabled: false`, which changes prompts and adds comment reads. The first boundary of each issue after the feed turns on carries every comment in author scope, because no conversation has been given any. The `tracker.comments` map is deprecated and unrelated: the feed neither reads it nor reuses it.

```yaml
comment_feed:
  enabled: true         # default true
  authors: members      # members (default) or all
  include_authors: []   # author identities delivered without a kind or access check
  exclude_authors: []   # author identities never delivered
```

Fields, all optional:

- `enabled` (boolean)
  - Activates the feed. Default: `true`.
- `authors` (string)
  - Exactly `members` or `all`. Default: `members`.
  - `members` delivers comments from people with write access to the project, plus every author listed in `include_authors`. On a forge (GitHub, Gitea, GitLab) the feed reads the author's access from the forge. On Jira and Linear commenting already requires project or workspace access, so `members` is every identified person there; on the file tracker it is every named author. A comment with no identifiable author is outside `members`.
  - Authors the tracker marks as bots, apps, or external accounts count only when listed in `include_authors`. This covers Jira Service Management customers, Jira app accounts, Linear apps and bot actors, and comments created through integrations.
  - `all` delivers every author, identified or not.
- `include_authors` (list of non-empty strings)
  - Author identities delivered without a kind or access check. Default: empty.
- `exclude_authors` (list of non-empty strings)
  - Author identities never delivered, under both values of `authors`. A name in both lists is excluded. Default: empty.

An entry in either list matches the author identity the tracker reports, exactly and case-sensitively. Each adapter normalizes that identity from its own payload and never uses a display name:

| Tracker | Author identity |
|---|---|
| GitHub | The account login |
| Gitea | The account login |
| GitLab | The account username |
| Jira | The account ID; on Jira Data Center, which reports none, the user name |
| Linear | The ID of the user, or of the external user or bot actor when no user wrote the comment |
| File | The comment's author string |

**Validation.** The block is validated whether or not the feed is enabled, so `sortie validate` checks it offline. A value that is not a map, an `enabled` that is not a boolean, an `authors` other than `members` or `all`, and an author list that is not a list or holds an item that is not a non-empty string each abort config construction with an error on that key. An unknown key under `comment_feed` draws the unknown-field warning. An absent, null, or empty block takes every default.

**Reload.** The worker reads the block from the configuration in force when the attempt starts, self-review turns included. A reload applies to attempts that start after it, and a feed never changes its behavior inside one run.

**Boundaries.** A boundary is the start of every turn the worker runs: the first turn of any run, whatever started it (poll tick, retry timer, park release, reopen, reaction), every continuation turn, and every self-review review and fix turn. At each boundary the feed selects the comments that are in author scope, were not posted by Sortie, and are not held by the conversation with the same content. A boundary never fails a turn: when the read fails, the turn goes out without comments, the failure is logged as a warning, and the next boundary reads again.

**Conversations and the given record.** A conversation is an agent session. A session that carried its predecessor's history (a resume that the runtime honored) is the same conversation. A session that did not, including a resume the runtime replaced with a new session, is a new conversation. A new conversation also receives, as a separate group, the comments earlier conversations on the issue were given, at their current text; its first boundary reads the issue's full comment list, because the record holds no comment text. Sortie keeps one row per issue, conversation, source, and comment, holding a hash of the comment's body, the delivering channel, and the time. The conversation identity is the session identifier the agent runtime reports and the worker accepts; the feed records nothing under an empty identifier. The worker reports the comments each turn delivered once the turn has started with the prompt, whatever the turn's outcome, and only comments that changed the rendered prompt count. The orchestrator is the only writer of the record. A crash between sending and recording re-delivers a comment once and loses none.

**Edits and deletions.** The hash covers the body with line endings normalized to line feeds and surrounding white space removed, so a change in line-ending style or in surrounding white space is not an edit. A comment whose hash differs from the one the conversation holds is delivered once more, in full, marked as replacing the earlier version. A deletion is ignored: a given comment cannot be withdrawn, and a retraction arrives as an edit or a new comment.

**Sortie's own comments.** A comment that Sortie posts through the built-in `tracker_comment` destination is recorded by identity when it is posted and never comes back through the feed. Before a read's comments are filtered, the feed waits for the issue's `tracker_comment` posts still in flight to return, so a comment posted just before a retry cannot reach the agent as a person's. No other filter applies: no time window, text match, or credential identity, because an operator who runs Sortie with a personal token also comments from that account. A comment the agent posts with its own tools is delivered. Under a shared identity that is one repeated message in a continuing conversation and a report of earlier work in a new one; from an account of its own it is delivered until that account is listed in `exclude_authors`.

**Placement.** Every render receives the `comment_feed` template variable (Section 12.1). At a boundary with pending comments the worker renders the prompt twice, once with the feed views empty and once with them filled, and compares the renders (Section 12.1 gives the rule). When the filled render is not blank and differs from the emptied one, or the emptied one fails, the template placed the comments: the prompt is sent unchanged and every pending comment counts as given. Otherwise the feed appends a block to the filled render, after the operator's render (or the built-in reaction prompt) and before the text Sortie appends on the first turn of a run, the tool advertisement and the runtime status suffix. A template that shows part of the feed, such as one view, a count, or a line pointing the agent at its tracker tool, marks every pending comment given. Self-review review and fix prompts have no operator template, so they always receive the block. The block has a group for earlier sessions and a group for new comments, each present only when it holds comments, earlier sessions first. Each body is written as a JSON string between `<issue_comment>` and `</issue_comment>`, the way the built-in review comment prompts quote theirs:

```text
## Issue comments from earlier agent sessions

An earlier agent session on this issue was given these comments; this session has not seen them. Each shows its current text, oldest first. Each comment body is a JSON string.

### {author}, {created_at}

<issue_comment>{body as a JSON string}</issue_comment>

## New issue comments

Comments on this issue you have not been given yet, oldest first. Each comment body is a JSON string.

### {author}, {created_at} (edited: this text replaces the version you were given earlier)

<issue_comment>{body as a JSON string}</issue_comment>
```

The author is the name the tracker reports, or `unknown author` when it reports none; the creation time is shown as read. The parenthesized edit mark appears only on a comment that replaces a version the conversation holds. `.issue.comments` stays the raw comment list and is outside the comparison, so a template that renders it also receives the block and those comments appear twice. With the feed on, `.park.comments` is the release run's pending comments, so a template that renders it places them and receives no block.

**Read cost.** Each boundary makes at most one comment read, one request per page of comments. A first turn whose dispatch already read comments (the retry read, the park-release read, or the stage-hop read) reuses that read and makes none. Every other boundary reads from the point the run's previous read returned; a run's first read is a full read. Each tracker uses its cheapest read: GitHub a conditional request whose not-modified answer costs no rate limit, GitLab notes ordered by update time and read down to the first note older than the previous read, Gitea a server-side `since` filter, Linear a server-side update-time filter, and Jira newest-first pages compared by hash. On Jira an edit to a comment older than every comment a read reaches is not seen. The issue's own updated timestamp is not a change signal and is never consulted. Under `members` a forge author costs one access lookup until granted, a refused comment costs one more lookup for each new comment from the same author, and a grant is remembered for the life of the process, so an author whose access is revoked still counts until Sortie restarts. GitLab also looks up the author kind of a comment that a full read delivered, at most two requests per distinct author for the process. Neither an `include_authors` match nor `authors: all` makes a lookup.

**Access needed by `members`.** The lookup runs with the tracker token Sortie already holds.

- GitHub reads the author's collaborator permission, which needs push access to the repository, the Write role or above. Write and admin permission grant; every other level refuses.
- GitLab needs nothing beyond the documented `api` scope; the lookup reads the author's project membership, developer access or higher.
- Gitea needs repository read, `read:repository` or `write:repository` on a scoped token. The lookup reads the repository's assignee list. On a Gitea organization repository that list also holds members of teams that can read but not write, so `members` covers them too.
- A Jira project that grants comment permission broadly widens `members` to match.

A token that cannot ask the question draws one error log per process that names the tracker kind and the adapter's error, and says that `include_authors` or `authors: all` delivers without the lookup. The run makes no further access lookup, and each later comment that needs one is refused for the rest of the run. Such a comment is not delivered until the token gains the access (effective from the next run), the author is listed in `include_authors`, or `authors: all` is set.

### 5.4 Prompt Template Contract

The Markdown body of `WORKFLOW.md` is the per-issue prompt template.

Sortie uses Go `text/template` for prompt rendering.

Rendering requirements:

- Use a strict template engine that fails on unknown variables.
- Unknown variables must fail rendering.
- Unknown filters must fail rendering.

Template input variables:

- `issue` (object)
  - Includes the normalized issue fields, including labels and blockers. `priority_name` is the tracker's own word for the priority, an empty string when there is none. `priority_rank` is not a template field.
- `attempt` (integer or null)
  - `null`/absent on first attempt.
  - Integer on retry or continuation run.
- `run` (object)
  - `turn_number` (integer): current turn number within the session.
  - `max_turns` (integer): configured maximum turns per session.
  - `is_continuation` (boolean): true when this is a continuation turn in a multi-turn session, as distinct from a retry after an error.
- `stage` (object)
  - Always present, on every render of every turn; its three fields are strings and are empty when they do not apply, so a template that references them never fails.
  - `current` (string): the name of the selected rule when that rule carries a stage label, computed at each dispatch from the configuration in force; otherwise empty.
  - `previous` (string): the name of the rule whose hop led to this dispatch; filled when the dispatch selects the target of the issue's latest hop and the hop count has not reset since; otherwise empty.
  - `previous_outcome` (string): `succeeded`, or `no_change` when the previous stage's run declared that the requested outcome already held; empty when `previous` is empty.
  - `previous` and `previous_outcome` are frozen with the dispatch selection, so a retry or reaction continuation renders the pair its first dispatch rendered, also after a restart.
- `park` (object or null)
  - Always present as a key, so a template that references it never fails; null except on turn 1 of the first run after a person releases a park, which a label removal or a state change does.
  - `reason` (string): `agent_blocked`, `handoff_absence`, `turn_token_limit`, `agent_refused`, `input_required`, or `outcome_unknown`.
  - `statement` (string): the stop statement of the run the park follows; empty when that run declared none.
  - `parked_at` and `released_at` (strings): RFC 3339 times in UTC, whole seconds.
  - `gesture` (string): `label_removed` or `state_changed`.
  - `comments` (list, never null): each with `id`, `author`, `body`, and `created_at`, oldest first.
    - Feed off: the comments created since the parked run's last prompt, less every comment Sortie posted. The window includes the second of that prompt and starts at the park time when the park records no last prompt (Section 17).
    - Feed on: the release run's pending comments, those of `comment_feed.earlier` followed by those of `comment_feed.new`.
- `comment_feed` (object)
  - Always present, on every render; `new` and `earlier` are lists that are never null and are empty unless the render is the filled render of a boundary with pending comments, so a template that references them never fails.
  - Each element of either list has `id`, `author`, `body`, `created_at`, and a boolean `replacing`: true when the comment replaces a version this conversation holds, and always false in `earlier`.
  - `new` holds the comments no conversation on the issue was given and the edits to comments this conversation holds; `earlier` holds the comments an earlier conversation was given, at their current text, and is filled only in a new conversation. Placement follows Section 5.3.11.

Define blocks and calls:

- A prompt template calls the define blocks of every partial (§5.3.9) and its own with the built-in `template` action. The FuncMap gains no entry for it.
- A define block executes with the value its call passes as dot, and `$` inside it is that value; the engine has no dynamic scoping. `{{ template "name" . }}` outside every `range` and `with` body passes the whole input data, `issue`, `attempt`, `run`, `stage`, `park`, `comment_feed`, and every continuation key included. A call without an argument passes nil, and any field reference in the block then fails the render.
- A define block executes under the same strict rules as the template that calls it: an unknown variable or function fails the render.
- An undefined call, a name defined twice, and text outside a define block of a partial are `template_parse_error` at load, never at render. Each is located at the file and line that hold it.

Fallback prompt behavior:

- If the workflow prompt body is empty, the runtime may use a minimal default prompt.
- On a reaction run, a blank render, or one that ignores the run's continuation key, yields the built-in prompt of that key on any turn, and the minimal default prompt applies to other runs only.
- Workflow file read/parse failures are configuration/validation errors and should not silently fall back to a prompt.

### 5.5 Workflow Validation and Error Surface

Error classes:

- `missing_workflow_file`
- `workflow_parse_error`
- `workflow_front_matter_not_a_map`
- `template_parse_error` (at workflow load, in the body template, a rule or default template, or a partial: a syntax error, an undefined call, a name defined twice, or text outside the define blocks of a partial)
- `template_render_error` (unknown variable/filter, invalid interpolation, during prompt rendering)

Dispatch gating behavior:

- Workflow file read/YAML errors block new dispatches until fixed.
- Template parse errors, including every fault in a partial, fail the load and block new dispatches until fixed. A reload that hits one keeps the last known good configuration and templates.
- Template render errors fail only the affected run attempt. A render error inside a define block names the file that holds the block and the line within it.

