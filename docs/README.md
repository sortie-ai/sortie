# Sortie documentation index

These pages are for working on Sortie itself. To install, configure, and run Sortie, read the [user documentation](https://docs.sortie-ai.com).

This is the only index of `docs/`: one line per document, grouped by directory. Find the line that names your subject and open that document. The document wins over its index line.

**Where a setting is described.** Each block of `WORKFLOW.md` has one document, with the key, type, default, environment variable, and reload in a table at its top. [The workflow file](configuration/workflow-file.md#top-level-keys) names the document of every top-level key. Keys of one tracker or agent runtime are also in its adapter notes.

## Start here

- [overview.md](overview.md): purpose, goals, non-goals, components, layers, external dependencies, deployment, webhooks
- [domain-model.md](domain-model.md): issue, run attempt, live session, retry entry: fields, identifiers, who owns runtime state
- [security.md](security.md): trust boundary, secret masking, what an agent can reach, untrusted input, outbound requests

## Configuration

- [workflow-file.md](configuration/workflow-file.md): `WORKFLOW.md`: where it is found, front matter, parsing, top-level keys, unknown keys, examples
- [loading-and-reload.md](configuration/loading-and-reload.md): which source wins, environment overrides, `.env`, `SORTIE_*`, `$VAR`, value types, reload while running
- [validation.md](configuration/validation.md): `sortie validate`, dispatch preflight, warnings, advisories, form of errors
- [tracker-settings.md](configuration/tracker-settings.md): `tracker`: endpoint, key, project, `query_filter`, state lists, handoff and in-progress states, `handoff_evidence`
- [agent-settings.md](configuration/agent-settings.md): `agent`: kind, command, time limits, `max_turns`, concurrency, session, token, and cost ceilings
- [agent-kind-settings.md](configuration/agent-kind-settings.md): `claude-code` and `codex` blocks, `model`, `effort`, `mcp_config`
- [agent-client-protocol-settings.md](configuration/agent-client-protocol-settings.md): `args`, `env`, `permissions`, `config_options`, model not applied
- [retired-agent-kinds.md](configuration/retired-agent-kinds.md): how a retired agent kind is converted to its replacement
- [hooks.md](configuration/hooks.md): `hooks`: when each runs, shell, variables, secrets, timeouts, leftover processes
- [prompt-templates.md](configuration/prompt-templates.md): variables, functions, partials, turns of a run, template errors
- [reaction-prompts.md](configuration/reaction-prompts.md): variables of a reaction run (`ci_failure`, `review_comments`), built-in prompts

## Orchestration

- [polling-and-selection.md](orchestration/polling-and-selection.md): `polling`, poll tick, eligible candidates, slots, concurrency, held issues
- [candidate-order.md](orchestration/candidate-order.md): `dispatch.candidate_order`: how waiting issues are sorted
- [dispatch-rules.md](orchestration/dispatch-rules.md): `dispatch`: rules, match keys, rule settings, what a claim keeps
- [stages.md](orchestration/stages.md): stage labels, `next`, chains, passes, hops and their ceiling, waiting for the target label
- [once-mode.md](orchestration/once-mode.md): `sortie --once`: issues taken, exit status, result file
- [blockers.md](orchestration/blockers.md): when a blocker stops an issue, read budget, failed reads
- [run-lifecycle.md](orchestration/run-lifecycle.md): claim states, steps of a run attempt, turn loop, what each worker exit does
- [retry-and-backoff.md](orchestration/retry-and-backoff.md): retry slot, what starts a retry, backoff delay, put-back reasons, what a retry keeps, retry on request
- [usage-limit-hold.md](orchestration/usage-limit-hold.md): provider usage limit: how a refusal is recognized, reset, hold
- [spend-ceilings.md](orchestration/spend-ceilings.md): session, token, and money budgets per issue, daily, weekly, and monthly ceilings, budget holds
- [reconciliation.md](orchestration/reconciliation.md): stall detection, tracker state refresh, when an active run is stopped
- [parks.md](orchestration/parks.md): issues that wait for a person: reasons, parking label, release
- [handoff.md](orchestration/handoff.md): moving a finished issue to a person: conditions, evidence of work, withheld handoff, absence ceiling, target state, failed write
- [handoff-hold.md](orchestration/handoff-hold.md): `hold_handoff`: waiting for pull request checks before the handoff
- [handoff-hold-checks.md](orchestration/handoff-hold-checks.md): which checks count, verdict, required checks that wait for a person, token rights
- [handoff-hold-end.md](orchestration/handoff-hold-end.md): reasons a hold ends, delayed handoff write, what a person is told
- [self-review.md](orchestration/self-review.md): `self_review`: iterations, verification commands, `review_verdict.json`
- [comment-feed.md](orchestration/comment-feed.md): `comment_feed`: whose issue comments reach the agent, when one counts as given
- [issue-outcome.md](orchestration/issue-outcome.md): record of how the latest work ended, which record wins
- [startup-and-recovery.md](orchestration/startup-and-recovery.md): startup steps in order, runs active at the stop, recovery of pending reactions
- [workspaces.md](orchestration/workspaces.md): `workspace`: path, key, reuse, removal, retention sweep, path containment

## Reactions to pull requests

- [watch.md](reactions/watch.md): rules all reactions share: common settings, start, marks, tries, `watch_window_ms`, ends, restart
- [waits.md](reactions/waits.md): why nothing happens on a pull request: `wait` values, next check
- [escalation.md](reactions/escalation.md): `escalation`, `escalation_label`: triggers, effect, what ends one
- [triage-command.md](reactions/triage-command.md): `triage`: a script that answers before an agent runs
- [ci-feedback.md](reactions/ci-feedback.md): `ci_failure`: head, check status, CI fix run, log excerpt
- [review-comments.md](reactions/review-comments.md): `review_comments`: human reviews, debounce, continuation budget
- [outdated-comments.md](reactions/outdated-comments.md): comments outdated by a push: which still reach a run
- [bot-review.md](reactions/bot-review.md): `bot_review`: who counts as a bot, selection, escalation
- [merge-conflict.md](reactions/merge-conflict.md): `merge_conflicts`: detection, rebase run, conflict episode
- [auto-merge.md](reactions/auto-merge.md): `auto_merge`: preconditions, merge call, token scope check
- [label-commands.md](reactions/label-commands.md): `label_commands`: review and fix runs started by a label
- [merge-completion.md](reactions/merge-completion.md): `merge_completion`: moving the tracker issue after the merge

## Trackers and forges

- [tracker-contract.md](trackers/tracker-contract.md): what a tracker adapter provides: reads, writes, normalization, priority, paging, error kinds
- [tracker-writes.md](trackers/tracker-writes.md): what Sortie writes: transitions, labels, comments
- [label-states.md](trackers/label-states.md): issue state from labels on GitHub, Gitea, and GitLab
- [forge-contract.md](trackers/forge-contract.md): `SCMAdapter`, `CIStatusProvider`: operations, errors, registration
- [forge-adapters.md](trackers/forge-adapters.md): what the GitHub, Gitea, and GitLab adapters share
- [file-tracker.md](trackers/file-tracker.md): issues from a JSON file (`kind: file`): fields, null values, comments, errors

## Agents

- [adapter-contract.md](agents/adapter-contract.md): what an agent adapter provides: operations, declarations, permission requests, sessions, timeouts, error kinds, turn outcome
- [process-lifecycle.md](agents/process-lifecycle.md): agent process: launch, environment, signals and grace, process groups, reaping, streams
- [events.md](agents/events.md): agent event types, fields, messages, `tool_result`
- [usage-accounting.md](agents/usage-accounting.md): token counters, sources, unmeasured runs, completeness, split by model
- [turn-records.md](agents/turn-records.md): tokens, cost, and tool calls recorded per turn
- [usage-windows.md](agents/usage-windows.md): provider quota windows (plan limits) and how Sortie asks for them
- [tools.md](agents/tools.md): Sortie's tools over MCP: `tracker_api`, `sortie_status`, `workspace_history`, `cost_budget`, `notify_operator`
- [status-file.md](agents/status-file.md): `.sortie/status`: `blocked`, `needs-human-review`, `no-change-needed`, format, when it is read and removed
- [workspace-files.md](agents/workspace-files.md): `.sortie/scm.json`, `dispatch.json`, reserved names, links
- [credential-verification.md](agents/credential-verification.md): credential check before the first turn, cache, refusal
- [ssh-workers.md](agents/ssh-workers.md): `worker`: remote hosts, environment, stop, requirements

## Adapter notes: working notes per integration

- [jira-adapter-notes.md](jira-adapter-notes.md): Jira Cloud and Data Center: credentials, JQL, blockers, transitions
- [linear-adapter-notes.md](linear-adapter-notes.md): Linear: team key, GraphQL errors, labels, paging, rate limits
- [github-adapter-notes.md](github-adapter-notes.md): GitHub: fields, checks, label journal, job log, merge, rate limits
- [gitea-adapter-notes.md](gitea-adapter-notes.md): Gitea and Forgejo: token scopes, labels, reviews, statuses
- [gitlab-adapter-notes.md](gitlab-adapter-notes.md): GitLab: project path, labels, mergeability, pipelines, bots
- [agent-client-protocol-adapter-notes.md](agent-client-protocol-adapter-notes.md): shared protocol kind: pinned schema, usage declarations, limits
- [claude-code-adapter-notes.md](claude-code-adapter-notes.md): Claude Code: turn end, journal, usage, resume
- [codex-adapter-notes.md](codex-adapter-notes.md): Codex: app server, approvals, trusted projects, rollout file
- [copilot-adapter-notes.md](copilot-adapter-notes.md): Copilot CLI: token records, quota, trust
- [opencode-adapter-notes.md](opencode-adapter-notes.md): OpenCode: permissions, usage export, limits
- [kiro-adapter-notes.md](kiro-adapter-notes.md): Kiro CLI: credits, usage and token limits
- [gemini-adapter-notes.md](gemini-adapter-notes.md): Gemini CLI: entry points, usage limits, trust

## Observability

- [logging.md](observability/logging.md): `logging`: level, format, record fields, masking
- [log-records-issues.md](observability/log-records-issues.md): log messages on dispatch, runs, handoff, parks, stages, reactions
- [log-records-budgets.md](observability/log-records-budgets.md): log messages on budgets and spend ceilings
- [log-records-service.md](observability/log-records-service.md): log messages on start, stop, configuration, sweep, HTTP server
- [log-records-access.md](observability/log-records-access.md): log messages on refused callers, setup, accounts
- [metrics.md](observability/metrics.md): `GET /metrics`: every Prometheus metric and its labels
- [notifications.md](observability/notifications.md): `notifications`: events, receivers, `tracker_comment`, deprecated keys
- [notification-delivery.md](observability/notification-delivery.md): Slack, Telegram, Discord, webhook body, secrets, failures
- [notification-template-rules.md](observability/notification-template-rules.md): writing a template: syntax, `locale`, escaping, `--render`
- [notification-templates.md](notification-templates.md): generated: values and functions per event; same data in [notification-templates.json](notification-templates.json)
- [attention.md](observability/attention.md): attention list: causes, severity, item identity, acknowledgement
- [status-sentences.md](observability/status-sentences.md): wording of `status_text`, stall and hold texts, `next_outcomes`
- [health-checks.md](observability/health-checks.md): `/livez`, `/readyz`, probes during a stop, Kubernetes values
- [run-statistics.md](observability/run-statistics.md): `sortie stats`, `/api/v1/stats`: ranges, breakdowns, missing figures
- [pricing.md](observability/pricing.md): `token_rates`, `price_table`: rate lookup, cost, download
- [event-retention.md](observability/event-retention.md): stored agent events of a run: limits and pruning

## Server and API

- [http-server.md](server/http-server.md): `server`: port, TLS, reverse proxy, credentials over plain HTTP
- [authentication.md](server/authentication.md): roles, modes, order of checks, `Host` allowlist, cross-origin, refusals
- [sessions-and-passwords.md](server/sessions-and-passwords.md): sign-in, cookie, passwords, invite and reset links
- [external-sign-in.md](server/external-sign-in.md): OIDC single sign-on, group to role mapping, proxy assertion, identity headers
- [api-tokens.md](server/api-tokens.md): service accounts, personal tokens, expiry, replacement, leak
- [declarative-access.md](server/declarative-access.md): `access`: accounts and tokens declared in the workflow file
- [admin-commands.md](server/admin-commands.md): first administrator, setup token, recovery, `sortie admin`, host socket
- [audit-trail.md](server/audit-trail.md): who changed what: recorded events, reading, export
- [dashboard.md](server/dashboard.md): dashboard rules: refetch, pausing, unknown figures, roles, managing access
- [dashboard-access.md](server/dashboard-access.md): sign-in screens, exposure banner, serving `/ui/`
- [api-rules.md](server/api-rules.md): JSON API: parameters, errors, null and zero, paging, operator actions
- [issue-status.md](server/issue-status.md): `status` precedence, order of `active`, `pr_loop`
- [event-stream.md](server/event-stream.md): `GET /api/v1/events`: frames, signals, reset, reconnect
- [openapi.json](openapi.json): generated: every route, parameter, and member. Read it with `jq`, never as a whole

List the operations:

```sh
jq -r '.paths | to_entries[] | .key as $path | .value | to_entries[] | "\(.key) \($path): \(.value.summary)"' docs/openapi.json
```

Show one path with the schemas it names:

```sh
jq --arg path /api/v1/refresh '.components.schemas as $all | .paths[$path] | ., ([.. | objects | ."$ref" // empty | split("/") | last] | unique | map({(.): $all[.]}) | add)' docs/openapi.json
```

A schema can name further schemas. Show one by name:

```sh
jq '.components.schemas.RefreshResponse' docs/openapi.json
```

## Storage

- [stores-and-migrations.md](storage/stores-and-migrations.md): `db_path`, one Sortie per database, store lock, migrations, SQLite, PostgreSQL, standby, leases
- [tables-runs.md](storage/tables-runs.md): `run_history`: columns, status, tokens, recorded cost
- [tables-usage.md](storage/tables-usage.md): usage by model, turns, events, session metadata, totals
- [tables-issues.md](storage/tables-issues.md): retries, parks, holds, hops, outcomes, notices, comments
- [tables-reactions.md](storage/tables-reactions.md): fingerprints, escalations, activity, triage answers
- [tables-identity.md](storage/tables-identity.md): principals, roles, sessions, tokens, `audit_events`

## Contributing

- [testing.md](contributing/testing.md): contract rules, conformance suites, live suites, nightly runs
- [adding-an-agent-adapter.md](contributing/adding-an-agent-adapter.md): steps for a new agent kind or protocol runtime, or to remove a kind
- [runtime-qualification.md](contributing/runtime-qualification.md): `tools/qualify`: cases, grades, verdicts, refresh
- [CONTRIBUTING.md](../CONTRIBUTING.md): setup, code conventions, commits, pull requests
- [RELEASING.md](../RELEASING.md): release checklist

## Decisions

- [decisions/README.md](decisions/README.md): why Sortie is built this way: every decision record with its status
