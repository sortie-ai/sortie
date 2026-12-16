## 15. Security and Operational Safety

### 15.1 Trust Boundary Assumption

Each deployment defines its own trust boundary.

Operational safety requirements:

- Deployments should state clearly whether they are intended for trusted environments, more restrictive environments, or both.
- Deployments should state clearly whether they rely on auto-approved actions, operator approvals, stricter sandboxing, or some combination of those controls.
- Workspace isolation and path validation are important baseline controls, but they are not a substitute for whatever approval and sandbox policy a deployment chooses.
- The HTTP server has no authentication. A page served from another origin cannot change state through it: the server refuses such a state-changing request. DNS rebinding is outside this protection. Any other client that reaches the port can change state, so a deployment others can reach sits behind an authenticating reverse proxy or a VPN.

### 15.2 Filesystem Safety Requirements

Mandatory:

- Workspace path must remain under configured workspace root.
- Coding-agent cwd must be the per-issue workspace path for the current run.
- Workspace directory names must use sanitized identifiers.

Recommended additional hardening:

- Run under a dedicated OS user.
- Restrict workspace root permissions.
- Mount workspace root on a dedicated volume if possible.

### 15.3 Secret Handling

- Support `$VAR` indirection in workflow config.
- Validate presence of secrets without printing them.
- Every log record and every runtime-derived text Sortie stores or shows an operator has each secret value it holds replaced by a fixed marker. The values are those Sortie holds under a name that marks a credential (its environment variables and environment file, configuration keys, and the environment entries and headers of the tool servers it hands a runtime), the tracker API key, the credentials in a URL's userinfo, and notification endpoint URLs, which grant access to whoever holds them. A value too short to mask is named in a warning, never shown. Matching is exact, and every bound that cuts such text applies after masking. The one exception is the agent's stop statement, which Sortie reads only up to a byte bound before it can mask anything; there masking also removes a trailing fragment that is a prefix of a held value, so the cut cannot leave the start of one behind. A value Sortie never held, one it holds under a name no convention marks as a credential, or one its producer transforms before printing it, is outside what masking recognizes.
- The workflow shape the state API serves is an allowlist of settings that hold no credential. It carries no endpoint, key, command, hook or triage script, settings block, reaction extra key, or notification destination, and its configuration strings are served unmasked.
- A pending reaction row of the state API carries CI check names and outcome counts, never a log excerpt or a check's details link, because a log excerpt is not safe to expose through an unauthenticated API. Every runtime-derived string of the row (the issue's title, link, type, labels, and state, the repository, the pull request link, the head branch, the head commits, and each failing check name) is masked as above, in the snapshot rather than in the state it is copied from.
- The prices route serves a price-table address as its scheme, host, and path only, serves `price_table.replace_file` as the setting value (after `$VAR` resolution, before `~` expansion and path joining), and masks every error as the Health workflow check's error is masked, so it serves no credential and no path Sortie resolved.

### 15.4 Hook Script Safety

Workspace hooks are arbitrary shell scripts from `WORKFLOW.md`.

Implications:

- Hooks are fully trusted configuration.
- Hooks run inside the workspace directory.
- Hook output should be truncated in logs.
- Hook timeouts are required to avoid hanging the orchestrator.

### 15.5 Harness Hardening Guidance

Running coding agents against repositories, issue trackers, and other inputs that may contain sensitive data or externally-controlled content can be dangerous. A permissive deployment can lead to data leaks, destructive mutations, or full machine compromise if the agent is induced to execute harmful commands or use overly-powerful integrations.

Deployments should explicitly evaluate their own risk profile and harden the execution harness where appropriate. Sortie does not mandate a single hardening posture, but deployments should not assume that tracker data, repository contents, prompt inputs, or tool arguments are fully trustworthy just because they originate inside a normal workflow.

Prompt injection risk: issue descriptions, comments, and labels are untrusted input that flows directly into agent prompts. Workflow prompts should include defensive instructions to reduce the risk of injected content manipulating agent behavior.

Possible hardening measures include:

- Tightening agent approval and sandbox settings instead of running with a maximally permissive configuration.
- Adding external isolation layers such as OS/container/VM sandboxing, network restrictions, or separate credentials beyond the built-in agent policy controls.
- Using `tracker.query_filter` to restrict which issues are eligible for dispatch (e.g., by label, component, epic, or other tracker-native criteria) so untrusted or out-of-scope tasks do not automatically reach the agent.
- Scoping the `tracker_api` tool (Section 10.4.5) so it can only read or mutate data inside the intended project scope, rather than exposing general tracker access.
- Reducing the set of registered tools, credentials, filesystem paths, and network destinations available to the agent to the minimum needed for the workflow.
- Bounding what an unattended deployment spends with the per-issue ceilings (`agent.max_sessions`, `agent.max_tokens`, `agent.max_cost_usd`) and the instance-wide ceilings on a UTC calendar day, a UTC week from Monday, and a UTC calendar month (`agent.max_daily_cost_usd`, `agent.max_weekly_cost_usd`, `agent.max_monthly_cost_usd`). An instance ceiling starts no new agent session while its window's estimated spend stands at the ceiling, and it stops no running session, so a window's final spend can pass the ceiling by what running sessions spend. The figure is Sortie's estimate, not the provider's bill.

The correct controls are deployment-specific, but deployments should document them clearly and treat harness hardening as part of the core safety model rather than an optional afterthought.

### 15.6 Workspace Content as Agent Configuration

Some agent runtimes read configuration out of the working directory they are handed, and start helper processes from what they find there. Sortie creates a workspace, checks repository content into it, and gives that directory to the agent as its working directory, so repository content reaches the runtime's configuration loader. Content that arrives with a checkout can therefore shape how the agent runs, and on a runtime that launches processes from configuration it can execute on the host under the account Sortie runs as.

Processes an agent runtime starts on its own behalf are not confined by that agent's sandbox setting. The sandbox governs commands the agent executes; it does not govern the transports and helper processes the runtime launches to serve the session. Nor does it govern whether workspace configuration is read at all. A runtime that gates that reading on a recorded trust decision consults the sandbox only when deciding whether to record trust for a path it has not seen before, so a restrictive sandbox prevents the decision rather than the loading. On a path that has never been trusted it therefore does protect: no decision is recorded, so nothing project scoped is read and no helper declared there is started. A path already carrying that decision keeps loading its configuration, and keeps starting the processes that configuration declares, whatever the sandbox says on the run that reaches it. The approval policy makes no difference to any of this. Tightening the sandbox setting therefore does not close the exposure, which is the limit of the hardening guidance above.

Sortie derives a workspace path from the issue identifier, so runs for the same unit of work share a path. A trust decision recorded against that path outlives both the run and the workspace content that earned it, so the first permissive run for an issue arms every later run at the same path.

The workspace Sortie creates and hands over is the boundary that matters, and two operator-facing controls act on it. Give the agent runtime a configuration home scoped to the run, so whatever it records while running dies with the run instead of accumulating in the operator's own configuration; this is demonstrated workable rather than theoretical. Control what lands in the checkout, because the exposure is bounded by who can place a file in the checked-out tree: a workflow that checks out contributor-supplied refs widens it well beyond one that builds only the default branch.

Sortie launches a local agent with the orchestrator's environment, so any credential present there is readable by an agent running with approvals disabled in a write-capable sandbox. Whether a tracker credential is present depends on how it is supplied. A value named indirectly through an environment variable, or supplied by an environment override, sits in the orchestrator's environment and is inherited. A value written literally into workflow configuration does not, and reaches the tracker client without passing through the environment, although it then sits in the configuration file instead.

Dispatching a run to a remote host bounds this differently. Only the variables the operator names plus the credential variables the agent kind declares, less the variables the operator disallows, cross to the remote host, delivered outside any process argument list, so the remote agent inherits that set rather than the orchestrator's environment, and the exposure is still the size of that set.

The sandbox does not help in either case. It governs filesystem and network reach, not what a process reads from the environment it was started with.

Which runtimes read workspace configuration, which files they key on, and how any of this differs between their releases are adapter concerns and belong in the adapter notes.

### 15.7 Outbound Requests on Sortie's Own Account

Every destination Sortie reaches belongs to an integration or a component the operator configures (the tracker, the forge and CI provider, the notification backends, the agent runtimes, the execution hosts, and a PostgreSQL store when one is selected) except one: the price-table download (Section 13.5). It is on by default: a default install contacts `price_table.fetch_url` at startup and once every 24 hours. A download that fails is tried again after 1 minute, and each further failure doubles the wait up to 1 hour, so a deployment whose network returns has a table within the hour; while tries keep failing, a download sends at most 29 requests in its first 24 hours and 24 a day after. Its default address, the published LiteLLM price file, is the only endpoint literal compiled into the binary that does not belong to a configured integration.

- An operator in an audited or network-restricted environment turns the download of the shared table off with `price_table.fetch: false` in WORKFLOW.md, or with `SORTIE_PRICE_TABLE_FETCH=false` in the process environment, which overrides the workflow file. With it off and no `price_table.replace_url`, Sortie makes no request on its own account, and runs are priced from `token_rates` and the embedded table; a table kept from an earlier download never prices a run while the download is off. The download of the shared table runs whenever `price_table.fetch` is on, whether or not an operator table is configured. A download of an operator table happens only when the operator names one with `price_table.replace_url`, which is that operator's explicit choice of destination and is not gated by `price_table.fetch`.
- The request is a download of a public file, not a reporting feature: it sends no run data, no configuration, and no operator-authored string, in its address, its headers, or anywhere else, beyond the address the operator wrote into `price_table.fetch_url` or `price_table.replace_url`.
- A failed or unanswered download never blocks or fails startup, dispatch, or a workflow reload; it is logged, and a deployment without network access keeps pricing from the last table that passed validation, stored beside the database, or from the embedded table.
- Sortie checks a downloaded table's shape, not its truth: it authenticates the publishing host through HTTPS for an `https` address and does not authenticate the content. A redirect from an `https` address to a target that is not `https` fails the try, so the default address cannot be downgraded; an `http` address is requested as written. A table that parses with false but plausible rates is accepted, and because money ceilings enforce on the recorded estimate, a forged lower rate lets spend pass a ceiling before it holds. An operator who needs reviewed prices points `price_table.fetch_url` at a pinned revision or an internal mirror, names a table of their own with `price_table.replace_file`, or turns the download off.
- A log line about a download carries the address's scheme, host, and path only, never its userinfo or query, and the table kept beside the database records the address as a digest, so a credential the operator writes into an address reaches neither.
- It goes through the standard proxy settings, `HTTPS_PROXY`, `HTTP_PROXY`, and `NO_PROXY`, like every other client Sortie builds.
