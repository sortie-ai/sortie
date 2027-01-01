## 15. Security and Operational Safety

### 15.1 Trust Boundary Assumption

Each deployment defines its own trust boundary.

Operational safety requirements:

- Deployments should state clearly whether they are intended for trusted environments, more restrictive environments, or both.
- Deployments should state clearly whether they rely on auto-approved actions, operator approvals, stricter sandboxing, or some combination of those controls.
- Workspace isolation and path validation are important baseline controls, but they are not a substitute for whatever approval and sandbox policy a deployment chooses.
- The HTTP server authenticates every caller through the chain of Section 15.8. A deployment is a multi-user application: people and machines are principals holding roles on scopes, and a deployment that has no administrator yet keeps the compatibility behavior that Section 15.8 states.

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
- Every log record and every runtime-derived text Sortie stores or shows an operator has each secret value it holds replaced by a fixed marker. The values are those Sortie holds under a name that marks a credential (its environment variables and environment file, configuration keys, and the environment entries and headers of the tool servers it hands a runtime), the tracker API key, the credentials in a URL's userinfo, and notification endpoint URLs, which grant access to whoever holds them. A value too short to mask is named in a warning, never shown. In a log record, text in the form of a Sortie API token (Section 15.8) is replaced by the marker too, although Sortie does not hold it. The form is the type prefix `sortie_sa_` followed by at least one letter, digit, or underscore, and the marker replaces the prefix with every such character after it. That rule goes by the form, so it covers a mistyped or shortened token, and it applies to log records alone, not to the text Sortie stores or shows. Apart from this form, matching is exact. Every bound that cuts masked text applies after masking. The one exception to that order is the agent's stop statement, which Sortie reads only up to a byte bound before it can mask anything; there masking also removes a trailing fragment that is a prefix of a held value, so the cut cannot leave the start of one behind. A value Sortie never held, one it holds under a name no convention marks as a credential, or one its producer transforms before printing it, is outside what masking recognizes, except text in the form of a Sortie API token in a log record.
- The workflow shape the state API serves is an allowlist of settings that hold no credential. It carries no endpoint, key, command, hook or triage script, settings block, reaction extra key, or notification destination, and its configuration strings are served unmasked.
- A pending reaction row of the state API carries CI check names and outcome counts, never a log excerpt or a check's details link, because a log excerpt is not safe to expose through the state API, which every viewer reads. Every runtime-derived string of the row (the issue's title, link, type, labels, and state, the repository, the pull request link, the head branch, the head commits, and each failing check name) is masked as above, in the snapshot rather than in the state it is copied from.
- The prices route serves a price-table address as its scheme, host, and path only, serves `price_table.replace_file` as the setting value (after `$VAR` resolution, before `~` expansion and path joining), and masks every error as the Health workflow check's error is masked, so it serves no credential and no path Sortie resolved.
- A new SQLite database holds the identity records and the audit trail, so on Linux and macOS Sortie creates its file with mode `0600` before the database driver opens it, and the journal files beside it take the same mode. Sortie does not change the mode of an existing database: on Linux and macOS, each start logs a warning while the database or one of its journal files is readable by every local account (Section 13.1). On Windows the mode has no effect, and the files take the access list of their directory.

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

### 15.8 Operator authentication

The HTTP server serves one network listener whose trust is configured, and a host socket for whoever controls the host. Every request resolves to a principal through one ordered authenticator chain, and the authorizer decides the request from that principal alone. The model is recorded in ADR-0047. The server keys named here belong to the process-level configuration, or to the front matter of the single workflow when there is no process-level file, except `server.data_dir`, which belongs to the process-level configuration only. Every one of them requires a restart. A renewed certificate behind an unchanged path is not a changed key, and the server picks it up while it runs.

#### Principals, roles, and bindings

- A principal is a `user`, a `service`, or a well-known principal without a stored credential: `host`, whoever controls the host, who calls through the host socket or runs the administration command on the store while no coordinator runs, and `network`, a caller without a credential that legacy trust or `server.trust_network` serves. Execution-host principals and a hub are service-shaped principals.
- Roles are nested. `viewer` MAY call every `GET` route, the change stream and `/metrics` included, except those that manage principals, credentials, and bindings or export the audit trail. `operator` holds `viewer` and MAY call every state-changing route, with the same exception. `admin` holds `operator` and MAY manage principals, credentials, and bindings, so every route that manages them, a `GET` route included, requires `admin`. An export of the audit trail requires `admin` too.
- A binding grants one role to one principal on one scope of the scope tree. The authorizer evaluates `can(principal, action, scope)`. A binding written before team and workflow scopes exist MUST name the root deployment scope, and the schema change that introduces identity creates the root scope row when it is absent. A binding subject MAY be a group asserted by an identity provider.
- An administrator is any principal that holds `admin` on the root scope, a person or a service account.
- Users, credentials, sessions, invites, bindings, the authentication state, and the audit trail live in the store and nowhere else (Section 19.4).
- Disabling a user ends that user's sessions and personal tokens on the next request, and disabling a service account ends its tokens the same way.

#### Audit trail

- Every action by which a caller changes an identity record, an acknowledgement, or the schedule of an issue MUST append one audit event: the time, the acting principal, the action, and what it acted on. A sign-in, a sign-out, a retry run on request, and a reaction check on request are such actions. A request that changes nothing, such as a repeated acknowledgement, leaves no event.
- An event MUST commit in the same transaction as the stored change it describes. An event for a change that no row holds, such as a reaction check or a retry of a reaction on request, MUST commit alone and before the change. A request whose event does not commit MUST be refused with nothing changed.
- A reconciliation of the `access` declaration appends events with no acting principal, because it has no caller.
- A setup token that a start generates has no caller and leaves no event. One that `host` requests is an event by `host`, and so is a change of the authentication mode by `host`, with the new mode. The exchange of a setup token is one event by the new administrator, although it also turns the mode on.
- A refused request, a write of a last-use time, and a change of a failed-login counter leave no event, so a stranger cannot fill the store.
- Events are append-only. No operation of Sortie changes or deletes one.
- An event names principals by identifier. It MUST NOT hold a secret, a hash of a secret, the name of a user, or the subject of an external identity. Removing a principal keeps its row, so its identifier resolves to a name inside the store.
- `GET /api/v1/audit` serves the events. An administrator reads every event, and any other principal reads only the events it caused. The events of `network` belong to no single person, so only an administrator reads them.
- Only an administrator, a person or a service account whose token carries `admin`, or `host` exports the trail. Any other caller MUST be refused and MUST NOT get a partial export of its own events. An export MUST append one audit event, which commits before the first byte is sent, and an export whose event does not commit MUST be refused.
- The attention acknowledgement also names its acting principal. A nullable on-behalf-of subject is reserved on it and on the audit event for a hub.
- The log is not the audit trail. A log line about a request MUST carry the identifier of the principal and the authentication method. No log line and no metric carries the name of a user or the subject of an external identity.

#### The authenticator chain

- Each authenticator answers that the request is not its own, that it is its own and valid, or that it is its own and invalid. The first valid answer stops the chain with a principal, and an invalid answer stops it with `401`.
- The order of the chain is `host`, the bearer token, the session cookie, `network`, and anonymous.
- `host` owns a request that arrived over the host socket, or that the administration command hands to the same routes inside its own process, and resolves it to the `host` principal with `admin` on the root scope. No header, `Host`, peer address, or missing value can mark a request that way. A cookie or a bearer token on such a request is neither read nor cleared. The store refuses a stored principal with the identifier of `host`.
- The routes that issue a setup link and that change the authentication mode admit `host` alone, and any other principal answers `403` `insufficient_role`. They connect the command and a coordinator of one release, lie outside the JSON API, and carry no promise of stability. The command reaches every other route it needs as `host` too, so it meets the same rules, messages, and audit events as any administrator, the protection of the last administrator included.
- A bearer token goes before the cookie because a client sends the header on purpose, while a browser adds the cookie by itself. A bearer token routes to its authenticator by its type prefix.
- A value of `Authorization` is a token of Sortie when its scheme is `Bearer` in any letter case, one or more spaces follow, and the rest starts with a type prefix of Sortie, such as `sortie_sa_`. Every `Authorization` header of the request counts. Any other value is foreign, such as another scheme, `Bearer` alone, or a bearer token without the type prefix.
- A foreign value MUST NOT change an answer, so a store that serves callers without a credential goes on serving its sender as `network`, and the dashboard works behind a proxy that passes on a token of its own.
- On an anonymous path other than `/metrics` the server does not read a token, so an ended token in the headers of a probe cannot fail it. The same holds for `/metrics` when `server.metrics_anonymous` serves the request.
- A token decides alone who the caller is. Resolving it neither reads nor clears a session cookie beside it. A token of Sortie that is not valid answers `401` on a store that serves callers without a credential too, because its client sends it on purpose.
- A request that carries more than one token of Sortie is refused, because Sortie cannot tell which one is meant.
- `host` and the token are decided before the authentication state is read, because neither depends on the mode. The form of a token is checked before any read, that of the mode included, so a malformed token and a request with more than one token read nothing from the store.
- A session cookie is stale when its session is unknown, revoked, idle, expired, or of a method the server does not know, and when a request carries more than one cookie of the expected name, because Sortie sets one and cannot tell which is its own. A stale cookie is ignored on the anonymous paths, and the response clears it, so a browser holding one still loads the dashboard and signs in again. On every other route it answers `401` `authentication_required` and the response clears it, on a store with the legacy-trust marker too, where the client is served again once the cookie is gone. On a store that needs setup (Modes) that `401` is the setup one, as for a request without a credential, so the first request after a stale cookie leads to the first screen, as in a tab left open while a container without a volume is replaced.
- The server reads the store for a session only when the request carries a cookie of the expected name. When that read fails on an anonymous path other than `/metrics`, the server logs the failure, serves the path, and leaves the cookie. On every other route a failed read answers `503` `authentication_unavailable`. A read of the authentication state waits at most 1 second. When it fails, the state that the start read decides instead, provided that the store is SQLite, that state said `off`, and no write that can turn authentication on has begun since. The server MUST forget that state before it begins such a write, whatever the outcome, and nothing sets it again before the next start. It logs the first failed read until one succeeds.
- The server reads the role of a session's principal on every request, so a changed role applies on the next one. A principal without a binding, or with an unknown role, holds no role.
- The anonymous authenticator is last and matches only the listed paths: the probes, `GET /`, the dashboard document and its static assets, the credential-exchange routes, and, under the rules below, `/metrics`. These are the anonymous paths.
- A path that no route takes, and a method that no route of a path takes, are resolved as on a route that requires `viewer`. A caller that no rule admits therefore answers `401` there, a principal without the role answers `403`, and an admitted caller gets `404` or `405`. A wrong method on a route of the JSON API keeps the access of that route, so the server answers `401`, then `403`, then `405`.
- The credential-exchange routes are `POST /api/v1/auth/sign-in`, which takes a user name and a password, and `POST /api/v1/auth/exchange`, which takes the single-use token of an invite, a reset, or setup. The setup route is the exchange of a setup token. Each validates the credential it receives, answers `401` on a wrong one, and starts a session on success. The exchange of a setup token also takes the name of the new administrator, and the exchange of an invite or a reset refuses one. A sign-in is under the back-off of the account. An exchange is not, because a token of at least 128 random bits cannot be guessed and an unknown token names no account.
- A refused password of a valid unused invite or reset answers `400` `invalid_password_length` with the name of the link's user in `error.user_name`. A page therefore learns whose link it holds by sending the exchange with an empty password, before a person types one, and that request spends nothing, hashes nothing, and records no audit event. The exchange looks the token up first, so a `401` names nobody, and a setup token has no user to name. Every `2xx` answer of the route still starts a session, and no path, method, or request form joins the anonymous set. The answer passes the checks of the route in their order (the cross-origin refusal, the plain HTTP rule before the body is read, then `application/json` alone), so no name leaves over a transport that Sortie refuses or reaches a page of another origin. No log record carries the name, and a failed read of it answers `503` `authentication_unavailable`.
- Every other route under `/api/v1/auth/`, such as `POST /api/v1/auth/sign-out`, acts on the caller's own session or credentials and requires a principal that presented a credential, of any role, so a principal without a role can still sign out. `network` presents no credential and has no session, so a `network` caller answers `401` `authentication_required` there.
- Handlers and the authorizer MUST NOT branch on the authentication mode. The principal travels in the request context.
- The checks of a request run in this order: the cross-origin refusal of Section 13.7, the plain HTTP rule, then the credential itself with its back-off counter and its hash. The `origin_required` refusal follows the credential and precedes the role. A request that either rule refuses MUST NOT touch a counter.

Every route other than an anonymous path answers the `Authorization` header as follows. `/metrics` does so in both modes, except for a request that `server.metrics_anonymous` serves.

| `Authorization` | Answer |
| --- | --- |
| Absent, or foreign values alone | As if the header were absent, so the cookie, `network`, or anonymous decides |
| One valid token over a transport that the rule under Plain HTTP accepts | Served as the owner of the token under any `Host`, or `403` `insufficient_role` when the role the token grants is too low |
| One well-formed token that is unknown, revoked, or expired, or whose owner is disabled | `401` `authentication_required` |
| A malformed token, or more than one token | `401` `authentication_required` |
| One well-formed token while the store cannot be read | `503` `authentication_unavailable` |

`POST /api/v1/auth/sign-out` admits a token of any role. It ends the session of a cookie in the same request and otherwise changes nothing.

#### Modes

- The mode is stored state, and a deployment starts in mode `off`. Mode `on` begins in the same transaction that creates the first administrator, or that reconciles a declared service account bound to `admin`, and that transaction ends the validity of the setup token. No start writes the mode.
- Mode `on` persists when no administrator remains. The API MUST refuse to disable, delete, or demote the last administrator. A reconciliation that leaves no administrator keeps mode `on` and logs an error, and recovery belongs to `host`. No configuration key turns authentication off.
- Only `host` changes the mode on request. Turning authentication on is refused with `409` `setup_required` while no administrator exists, because nobody could then let a client in. Turning it off is refused with `409` `declared_administrator` while the declaration binds a service account to `admin`. A change commits with its audit event, a request for the stored mode succeeds without a change or an event, and the chain reads the mode on every request whose answer depends on it, which excludes a request of `host` and one that a token decides, so a change needs no restart, and sessions and tokens go on.
- On Linux and macOS authentication is turned off only through the host socket, so the command refuses when nothing answers there, and the mode stays `on` while the socket is unavailable. Windows has no host socket, so the command turns authentication off there with Sortie stopped. Turning it on works with Sortie stopped on every platform, and recovery never needs it off.
- A request gets a role only as `host`, through a valid credential, or as `network`. A peer address, a `Host` value, or the absence of a header MUST NOT grant a role, on the loopback interface either. A same-host proxy, a port forward, and a service mesh sidecar deliver remote callers from loopback, and the caller chooses the `Host` that such a proxy passes on.
- A caller without a credential in mode `off` is served by the history of the store. A store that existed before authentication shipped carries a legacy-trust marker, recorded by the schema change that introduces identity, and serves such a caller as the `network` principal. A store without the marker answers such a caller on the anonymous paths only, and every other route answers `401`, with a message that names both remedies while no administrator exists. Once one exists, as after authentication is turned off, the message asks for a valid credential and names no setup, because a setup link is refused then. `server.trust_network: true` serves such a caller as `network` on any store.
- `network` holds `operator` on the root scope, which covers every read and every state-changing action that a client performs without credentials today, and it never holds `admin`. A `network` caller can neither create the first administrator nor manage credentials.
- While a deployment is reachable beyond loopback in mode `off` and serves `network`, Sortie MUST log a warning at every start, and the dashboard MUST show a banner on every screen it draws for an admitted caller, until a person dismisses it. A deployment is reachable beyond loopback when its listener is not on a loopback address, when `server.allowed_hosts` or `server.public_url` names a host that is neither `localhost` nor an IP address, because Sortie cannot see a proxy in front of a loopback listener, or once Sortie has served a request without a credential under a `Host` outside the allowlist since it started. No name has been served at a start, so the first two conditions alone decide the log warning. One function decides for the warning and for the banner.
- The banner comes from `GET /api/v1/state` (Section 13.7.2), which every admitted caller reads, a signed-in person while the mode is `off` included. A route under `/api/v1/auth/` could not serve it, because a `network` caller answers `401` there. It names `Host` values that were served and never a refused one. It says how to turn authentication on by the `sign_in_remedy` of that answer, which follows the host socket, the existence of an administrator, and the legacy-trust marker, and does not depend on whether a banner is due. When it names hosts, it also gives the `server.allowed_hosts` lines for them and says to leave out any name the operator does not know.
- A person MAY dismiss the banner in their own browser, which changes nothing on the server. The browser keeps the names dismissed, adding those shown to those dismissed before. The banner stays away on every screen and in every tab while each served name is among them, and returns with the first name that is not. An empty list counts as dismissed once a person has dismissed the banner. Where the browser refuses storage, the dismissal lasts until the page is loaded again.
- The remedies that the setup `401` names are to complete setup on the host, with the link that `sortie admin setup-link` prints or on Windows with the token in the setup file, and give each client a credential, or to set `server.trust_network: true`. The dashboard's first screen on such a store shows both, with the configuration line ready to copy. Where the store does not persist across starts, setup survives only once a volume holds the store, and a persisted store created after authentication shipped still needs setup or `server.trust_network: true`.
- A store needs setup while the mode is `off`, no administrator exists, it carries no legacy-trust marker, and `server.trust_network` is not set. It serves nobody as `network`, so its first screen carries no banner and is the same from the same machine and from a network. The `401` `authentication_required` of such a store carries `error.setup`, `command` while the host socket listens and `file` otherwise, by which the first screen says how to get the setup link. The body holds `code`, `message`, and `setup` and nothing else, so no host name, exposure, or account reaches a caller that is not admitted.

#### Host allowlist

The allowlist closes DNS rebinding. It holds `localhost` as its only loopback name, IP literals, the host of `server.public_url`, and the names in `server.allowed_hosts`. An address MUST be parsed and never compared as text.

- Whatever the server serves without a credential requires a listed `Host`, except the probes, `GET /`, the dashboard document and its static assets, and the credential-exchange routes. The rule therefore covers a `network` caller and `/metrics` while it is anonymous.
- A request with a valid credential over a transport that the rule under Plain HTTP accepts is served under any `Host`, because a rebinding page cannot supply one.
- A caller that no rule admits answers `401`, whatever its `Host`.
- A request whose `Host` is outside the list, where the rule applies, answers `403` with the error code `host_not_allowed` and a message that names `server.allowed_hosts`.
- A request with no `Host` passes, because every browser sends one. It never counts as a loopback `Host`.
- A store with the legacy-trust marker in mode `off` serves any `Host` until `server.allowed_hosts` is set, and an empty list counts as set. Until then the server logs each unlisted `Host` once, for at most 100 names, and the banner names those that were served, with the configuration lines that end the exposure. A name that was refused first and served later counts as served. A `Host` that does not parse is neither listed nor evidence of exposure, because no configuration line could name it. `server.trust_network` on a store without the marker has no such waiver.

#### Browser sessions

- A session is an opaque server-side identifier of at least 128 bits, stored hashed and regenerated at every login. A sign-in and the exchange of a link each start one, and either one from a browser that holds a live session ends that session in the same transaction. Each new session also deletes every session past its absolute timeout, so their removal needs no background job.
- A session ends 12 hours after its last use or 7 days after it started, whichever comes first.
- The session cookie is `__Host-sortie_session_<port>` with `Secure; HttpOnly; SameSite=Strict; Path=/`. On a loopback `Host` over plain HTTP, or under `server.allow_insecure_transport` on a plain connection, it is `sortie_session_<port>` without `Secure`. An empty or malformed `Host` does not name loopback. The cookie has no `Domain`, `Max-Age`, or `Expires`, so a browser drops it when it closes, and clearing it sends the same name and attributes with an empty value and `Max-Age=0`.
- `<port>` is the port in the request's `Host` when that is a number up to 65535, else 443 for the `Secure` form and 80 for the other. It is the port of the address in the browser and not the port Sortie listens on: a browser sends the cookies of a host to every port of it, so instances that a person opens on one host need distinct names, which the listen port does not give to containers published on different ports. A cookie of another form or port is neither read nor cleared.
- The dashboard holds no bearer. Its same-origin `EventSource` authenticates by the cookie.
- A request that a session cookie authenticates, with a method other than `GET`, `HEAD`, or `OPTIONS`, MUST answer `403` `origin_required` with nothing changed when it carries neither `Sec-Fetch-Site` nor `Origin`, in addition to the cross-origin refusal of Section 13.7. An empty value counts as absent, and `Origin: null` does not. Sign-out is covered. Sign-in and the exchange of a link are not, because they authenticate by their body, and they MUST accept `application/json` alone. A request that a token authenticates is unaffected, no `GET` changes state, and the server sends no CORS headers.
- A sign-out deletes the session of the cookie, records the caller as the actor, and clears the cookie. When the delete fails, the cookie stays, because the session does.

Only the actions of a person extend a session. Every request of a live session is a use, except a request of an anonymous path, an automatic request, and one refused with `origin_required`. A person who only watches for 12 hours therefore signs in again.

- A request is automatic when it carries the header `Sortie-Automatic`, with any value, an empty or repeated one included. Every request to `GET /api/v1/events` is automatic too, because `EventSource` takes no header from the page and reopens the stream by itself. A re-check of an open stream is no use of a session.
- The server reads that mark only for a session it has found live, to decide whether to record the use. The header MUST NOT grant anything or change an answer, and it means nothing without a session cookie. A request without it is a use.
- The server writes the last use at the first use that comes 5 minutes or more after the stored one, so a session ends up to 5 minutes early and never late, and costs at most 12 synced writes an hour. The write waits at most 1 second for the writing connection, and when it fails the server logs that and serves the request. An anonymous path never writes the last use of a session.
- On every route but the anonymous paths, the first request after the end of a session answers `401` `authentication_required` and clears the cookie, automatic or not. Later requests carry no cookie and get the same answer, unless the server serves them as `network`.

The dashboard holds the other half of the rule:

- It MUST send `Sortie-Automatic: 1` with each request that no action of a person caused, from a visible and from a hidden tab, except one that goes out within 5 seconds of an action, as stated below. Such requests include a refetch after a change signal or at a passed `quiet_at`, one made when the tab becomes visible or the network returns, a retry, a later page of a list, and a request whose key moves by itself, such as at midnight.
- What a screen reads when a person opens it is not automatic. A tab that becomes visible is no action, because a covering window that moves away causes it too.
- The dashboard decides the header where it sends a request, so no caller can forget it: it marks every request unless a person acted in that tab within the last 5 seconds, which marks every request of a tab left alone. An action is a trusted `pointerdown`, `keydown`, or `click`, a `popstate`, because the back button lies outside the page, and the load of the page. A visible tab, a focused window, a returned network, a timer, a message of the stream, and an event that a script made are not actions. The age of an action comes from the wall clock, and a negative age counts as old, because a monotonic clock can stand still while the computer sleeps. An automatic request within those 5 seconds goes unmarked and moves the end of the session by at most that long. Setting the header only where a change signal is handled misses most of the requests above.
- A closed stream carries no status, so when the change stream fails or stays silent past its idle timeout (Section 13.7.2), a dashboard that shows its data MUST send `GET /api/v1/state`, also from a hidden or paused tab, one at a time and without a retry. A `401` tells it that the session has ended: it shows the sign-in screen, stops its stream, and opens none until a person signs in or a page is served. After a sign-in it starts a new stream. A `503` or no answer says that the server could not check, so the dashboard keeps the page and asks for no sign-in, and the stream goes on reopening.
- The state route decides which screen a caller sees, by status, code, and member and never by message text. A served answer opens the dashboard. A `401` `authentication_required` with `setup` opens the first screen, and one without it the sign-in screen, which says that the session ended when this tab's session did. A `403` `host_not_allowed` says that the address is not allowed, and any other `403` shows the sign-in screen with the reason. The dashboard draws no screen before the first answer, and a first read that ends in a `503`, another status, or no answer opens the dashboard frame, which says that Sortie is not answering.
- After a session ends or a person signs out, the dashboard shows the sign-in screen, also on a server that serves the same browser as `network`, and keeps it until a person signs in or reloads the page. The other tabs of the browser follow, with the notice that the session ended. Leaving the dashboard drops the data it holds, and a state served for another user loads the page again.

#### Machine access

- A machine sends `Authorization: Bearer` on every route, the change stream and `/metrics` included. No credential is accepted in a query string.
- An open change stream MUST check the mode, its credential and its role again with every heartbeat, every 15 seconds, before it writes one, and at once after an identity request that may have changed a record or the mode. A check waits at most 1 second. When the answer is no, or none comes, the stream MUST write no further frame and MUST close.
- `/livez` and `/readyz` are anonymous in every mode with unchanged bodies. `/metrics` is anonymous in mode `off` and requires `viewer` in mode `on`, unless `server.metrics_anonymous` is `true`. While it is anonymous, the `Host` allowlist applies. When `server.metrics_anonymous` is `true`, a request with a listed `Host` or without one is served in both modes, and the server neither reads nor refuses nor logs a credential of it, clears no cookie, and does not read the store. Any other request is decided as without the key, except that one without a credential answers `403` `host_not_allowed`, unless a store with the legacy-trust marker in mode `off` still serves any `Host`.

#### Plain HTTP

The server accepts a credential only when at least one of these holds for the request: the `Host` names loopback, the connection is native TLS, the peer address is in `server.trusted_proxies` and the request reports `https` through `X-Forwarded-Proto` or `Forwarded: proto=https`, or `server.allow_insecure_transport` is `true`. Any other request that presents a credential MUST answer `403` with the error code `insecure_transport` and the reason, and MUST NOT redirect. A `Host` names loopback when it is `localhost`, an address in `127.0.0.0/8`, or `::1`, an IPv4-mapped address unmapped first. The test runs per request and never from the bind address. The rule protects the sender, and `Host` states where the sender connected, so the peer address is not tested: a container published on the host's loopback sees the bridge gateway as its peer. The server cannot recognize a proxy that rewrites `Host` to a loopback name, so such a proxy MUST pass `Host` on and terminate TLS.

- The rule runs after the cross-origin refusal and before the server looks a credential up. On sign-in and on the exchange of a link it runs before the body is read. A valid and an invalid credential MUST get the same answer.
- The anonymous paths other than the credential-exchange routes and `/metrics` answer an insecure request as if it carried no credential, a session cookie included. So does `/metrics` for a request that `server.metrics_anonymous` serves.
- A forwarded report counts as `https` only when every value of `X-Forwarded-Proto` and every `proto` parameter of `Forwarded` says so. Unless `server.allow_insecure_transport` is `true`, a peer in `server.trusted_proxies` that reports anything else makes the request insecure, over native TLS and with a loopback `Host` too. When such a peer reports nothing, native TLS and the `Host` decide. The reports of any other peer are ignored.
- The answer names the reason and the remedy and points to the log. It MUST NOT carry the peer address.
- The log record of a refusal carries the peer address of the connection, whether the peer is listed, what each header reported, the kind of credential, and the public identifier of a valid token. It MUST NOT carry the text of a forwarded header or a credential. Its remedy is conditional on the sender being the operator's proxy and offers the address range of the proxy's network, because a single address stops matching when the proxy moves. Repeated records are limited.
- The server looks up the token to name after the answer is sent, so neither the answer nor its timing depends on it. It does not revoke the token, because it cannot tell clear text from a TLS proxy that is not listed yet.
- A refusal comes after the secret has crossed the network. Before the dashboard sends a password or a link token from a page opened over plain HTTP at a `Host` that does not name loopback, it MUST therefore send an exchange with an empty token. It sends the secret only when Sortie answers that request with `401` `link_not_valid`, which follows the plain HTTP rule and so shows that the rule let the request pass. Any other answer, or none, stops it. This keeps the secret from somebody who only listens, and not from somebody who can change the traffic.

#### Native TLS

Native TLS is configured by `server.tls.cert_file` and `server.tls.key_file`. One key without the other is a configuration error. The server states the transport in force in the log at every start.

- The server reads both files once a minute, compares their content with the pair it serves, and serves a new pair to new connections once it parses and the key matches. Open connections are unaffected.
- When the files are missing, unreadable, or do not match, the server keeps the pair it has and logs each distinct error once. It MUST NOT fall back to plain HTTP.
- A start without a usable pair goes on. The port opens, every handshake fails, and the pair is served once the files are repaired. A certificate problem MUST NOT stop dispatch or change `/readyz`. An expired certificate is served and reported.
- Each load is logged with the serial number, the fingerprint, and the end date of the certificate.
- An attention item is raised when new files cannot be loaded, and for the served certificate from the later of 80 percent of its lifetime and 30 days before its end. The item names a mount that hides the renewed file as a possible cause.

#### Passwords, invites, and tokens

- A password is normalized to Unicode NFC before it is counted or hashed, both when it is set and when it is checked, so one password typed on two keyboards matches.
- A new password MUST have 15 to 256 code points of the normalized text. Nothing is trimmed or cut, and no composition rule applies. A sign-in applies no length rule, so a later change of a bound locks nobody out.
- A password MUST be hashed with argon2id at or above the current OWASP minimum parameters: 19456 KiB of memory, 2 passes, and 1 lane, with a random salt of 16 bytes and a tag of 32 bytes. The stored form is `$argon2id$v=19$m=19456,t=2,p=1$<salt>$<tag>`, with both values in standard base64 without padding. Only that exact form is read: anything else is an error and not a mismatch, and never reaches the hash function. Tags are compared in constant time.
- At most 2 hashes run at once in the process, for sign-ins and exchanges together. A request waits up to 5 seconds for a slot, or until its client leaves, and then answers `503` `sign_in_busy` with `Retry-After: 5`, with nothing counted and nothing spent. No store transaction is open while a hash runs.
- Every refused sign-in answers `401` `sign_in_refused` with the same body and headers: a malformed or unknown name, a wrong password, a disabled user, a user without a password, and an account in back-off. No answer is `429`, and none carries `Retry-After`. Counters exist only for accounts, so a distinct answer would name them, and counters for unknown names would let a stranger fill the store.
- Every sign-in that gets a slot computes exactly one hash with the same parameters, against a fixed decoy that no password matches when there is no account. Only an account also costs the write that counts the try.
- Each try has to win its own count before its password is checked, so guesses sent at once cannot share one. A success clears the count.

The wait after the last failure grows with the failures in a row:

| Failures in a row | Wait after the last one |
| --- | --- |
| 1 or 2 | none |
| 3 | 1 second |
| 4 to 11 | twice the wait before, up to 256 seconds |
| 12 or more | 5 minutes |

- A try during a wait is not counted and does not extend it, and the wait never passes 5 minutes. A last failure in the future means that the clock stepped back, and the account then admits a try.
- No count disables an account, although NIST SP 800-63B-4 asks for that after at most 100 failures, because such a stop would let a stranger disable any account whose name they know. A stranger can still keep an account in back-off. A reset link is the way past that: its exchange is under no back-off, clears the count, and starts a session. Back-off ends no open session.
- An administrator issues a single-use invite or reset link whose token sits in the URL fragment and is exchanged once, and the person sets their own password. An administrator never sets another person's password. A reset is such a link or recovery through the host socket. No recovery goes through e-mail.
- The link is `/ui/invite#<token>` or `/ui/reset#<token>`. The fragment is the token and nothing else, so no request and no log carries it. With `server.public_url` set, the link is the scheme and host of that URL, port included, followed by that path. Without the key it is the path alone, which a client resolves against the address people use. Sortie never builds a link from `Host`, because the address an administrator uses can be useless to the invited person.
- An invite and a reset live 24 hours, and a new link replaces the unused one of that user. Both set the password and end the sessions of the user when they are used, not when they are issued. The purpose only labels the audit events.
- An exchange looks the token up before anything else, so a made-up one costs one indexed read, no hash, and no slot. A refused password leaves the link unspent, and of simultaneous exchanges of one link one succeeds while the others get `401`. A `400` or `409` answer leaves the link usable, and so does `503` `sign_in_busy`, which comes before any write, while a `401` does not, so a setup exchange under a malformed name (`400` `invalid_user_name`) or a taken one (`409` `user_name_taken`) can be sent again. A `503` `authentication_unavailable` covers a failed read and a failed transaction. A commit that fails may still have stored the password and spent the link, so sending the exchange again either sets the password or answers `401`. After `500` `session_not_started` the password is set and the person signs in with it.
- An API token is a type prefix, `_`, at least 128 random bits, and a CRC32 checksum. The type prefix names the product and the kind of owner, and each kind of owner has its own. A service account token is 58 characters that match `sortie_sa_[0-9a-f]{48}`.
- A token is well formed when it has that length, starts with its type prefix and `_`, and ends in the checksum of the rest. Any other value that starts with the type prefix and `_` is malformed. The documented layout lets a tool outside Sortie check and generate a token.
- The store keeps the SHA-256 hash of the whole token, the type prefix included, and a public token identifier that is not derived from the token. The plaintext is shown once.
- A token requires a name, which follows the name rule of Section 19.4. Two tokens of an account may share a name, so a replacement can carry the name of the token it replaces.
- A token has an optional role cap and an optional expiry, and the dashboard proposes a finite expiry. A request that leaves either out sets none, and an empty value for either is refused. A principal MAY hold several tokens.
- The effective grant of a token is the lesser of its role cap and the current bindings of its owner, so a changed role applies on the next request. A cap above the role of the owner is accepted and raises nothing.
- Every request with a valid token is a use, one that is refused for its role included, a `/metrics` request in mode `off` included unless `server.metrics_anonymous` serves it, and each re-check of an open stream included. The `Sortie-Automatic` mark plays no part.
- `last_used_at` is written at the first use that comes 1 minute or more after the stored one. The write waits at most 1 second for the writing connection, and when it fails the server logs that and serves the request.
- The last use of a service account is the latest over all its tokens, revoked and expired ones included, so replacing a token does not reset it.
- Revoking a token that the account does not have is refused (`404` `token_not_found`), so a mistyped identifier cannot pass for a revocation. Revoking a revoked token succeeds and leaves no event.
- Service accounts own automation tokens and outlive their creators. Personal tokens follow their owner.

| Part of a service account token | Content |
| --- | --- |
| Type prefix and separator | `sortie_sa_` |
| Random part | 20 bytes from a cryptographically secure source as 40 lowercase hexadecimal digits |
| Checksum | CRC-32 (IEEE, the one of gzip) over the ASCII bytes of everything before it, as 8 lowercase hexadecimal digits, most significant first, padded with zeros |

#### Bootstrap and recovery

- While no administrator exists and the store carries no legacy-trust marker, a coordinator that serves its HTTP port generates a setup token at start. It stores only the hash, writes the plaintext to a setup file with mode `0600`, and never logs it. When standard error is a terminal, it also prints the setup link there, outside the log, and it MUST NOT print the link to a file, a pipe, or a service journal. A port that the operator chose and that is taken ends the start before a link is printed.
- A setup token works once and only while no administrator exists. On a store without the legacy-trust marker, every start that serves the port replaces it, one that `setup-link` issued included, so a restart ends a link that reached the wrong person. A value that `SORTIE_SETUP_TOKEN` chooses and that is still unused stays when the start reads the same value.
- A start without an HTTP port, whether the port is `0` or the default port is taken, generates no token, prints no link, and leaves the stored token as it is, because nothing would serve the link, or another instance would. For a store with the marker no start generates a token, writes a setup file, or prints a link.
- Every start removes the setup file of an earlier one before it opens the store, and the hash commits before the file is written, so a file beside a running coordinator holds a token that the coordinator accepts. A failure to write or remove the file is a warning, and the start goes on.
- The first administrator comes only from the exchange of a setup token or from an `access` declaration that binds a service account to `admin`, on every store. The declaration counts because only the operator controls the process-level configuration and its environment. `host` creates one by issuing a setup token: while no administrator exists, the routes that create a user or a service account, or change a role, refuse `admin` to every actor, `host` included, with `409` `setup_required`, so one transaction owns the check, the creation, and the change of the mode.
- On any store without an administrator, `sortie admin setup-link` issues a setup token on demand, through the host socket or with the coordinator stopped, and removes the setup file. With an administrator it is refused (`409` `setup_complete`). The link is `/ui/setup#<token>` on the first of these that is set: `--base-url`, `server.public_url`, and the address of the listener, with `localhost` for an unspecified address and with `https://` under native TLS or `http://` without it. Where none is set, the request is refused (`409` `no_link_address`). On a store without the marker the token lasts until the next start that serves the port, and without an HTTP port, and so with the coordinator stopped, the command is refused unless `SORTIE_SETUP_TOKEN` holds an unused value, because the start that brings a port would replace a random one. On a store with the marker no start replaces the token, so it expires after 24 hours.
- The environment variable `SORTIE_SETUP_TOKEN` chooses the value of a setup token and changes nothing else. It MUST have 32 to 256 characters from `A-Z`, `a-z`, `0-9`, and `-._+/=`, and a start that would use a value outside that form ends with an error that does not show the value. An empty variable counts as unset, and a value that was already used is replaced by a generated one with a warning. A start and `setup-link` take it from their own environment and not from the `.env` file, and Sortie removes it from its environment before it runs a hook or an agent.
- Recovery where no enabled administrator remains is `setup-link` followed by a new administrator under a name that no user holds. No operation enables a disabled user again. A user who is an administrator and cannot sign in needs a reset link, which no start ends.
- A service account with `admin` counts as an administrator with or without a token, so the last user who is one can be disabled while such an account remains. `setup-link` is then refused (`409` `setup_complete`), and the way back is `sortie admin user create --role admin NAME` followed by `sortie admin user invite NAME`, which the refusal names.
- The setup file and the host socket live in a `.sortie/` directory inside the data directory. The directory has mode `0700`, holds a `.gitignore` of `*`, and is refused when it is a link. On Windows the directory keeps the access list of its parent, and the setup file is created with one of its own that inherits nothing: only the system, the administrators, the account that runs Sortie, and the owner of the database have access. Where root creates it, it goes to the account that owns the store. Each file name starts with the file name of the SQLite store, or with a PostgreSQL store with the name of the workflow file or of the process-level configuration file, so instances that share a data directory do not collide.
- The host socket is a Unix socket with mode `0600`. It admits a peer whose effective user is that of the coordinator or root, and closes any other with a warning. It opens early in a start, so a command that connects meanwhile waits for its answer, and it exists without an HTTP port too, because a command has no other way to a store that a coordinator owns. Where it cannot be opened, as with a path over the limit of the platform, the coordinator runs without it and logs a warning that names the reason. It is unavailable on Windows.
- A command reaches a running coordinator through the host socket. When nothing listens there, and on Windows, it takes the single-writer guard (Section 19.4) and answers its own requests from the same routes on the store, except that on Linux and macOS it refuses to turn authentication off that way. Any other failure to connect refuses the command, because nothing says whether Sortie runs. A command on the store changes no schema and refuses a missing database or a schema of another release, and a command refused the guard changes nothing. A command refuses a `--env-file` whose value is empty or names a file that does not exist before it reaches the database, so nothing changes. A missing file that `SORTIE_ENV_FILE` names only draws a warning, and the command goes on. A command that reaches the database names its file on standard error, with whether a running coordinator uses it. After an interrupt or a broken connection with a request sent, the command says that the change may have happened. Repeating the command is safe, except for `token create`, which issues another token each time, so its message names `token list`, which shows whether the first one was issued.
- Reaching the port first MUST NOT grant any principal or any role.
- Agents and hooks run as Sortie's own user, so they can read the setup file and open the host socket. Neither is a boundary against them. Only another user or another host is.
- The data directory is `server.data_dir`. It defaults to the directory of the SQLite store, and with a PostgreSQL store to the directory of the workflow file or of the process-level configuration file.

#### Declarative access

An `access` key of the process-level configuration declares service accounts, their bindings, and their tokens. Every token secret is a `$VAR` reference and never a literal.

```yaml
access:
  revision: 1
  service_accounts:
    - name: ci
      bindings:
        - role: operator
      tokens:
        - name: ci-main
          secret: $SORTIE_CI_TOKEN
          role: viewer
```

- `bindings[].scope` is optional and names the root deployment scope when absent. `tokens[].role` is optional and caps the token below the account's bindings.
- The coordinator reconciles the declaration into hashed store rows at every start: a changed secret replaces the stored hash, an entry removed from the declaration is disabled, and the API serves declared rows as read-only. `revision` is an integer the operator raises with every change to the declaration, a change of a resolved `$VAR` value included. The store keeps the revision it last applied and a digest of the resolved declaration, its secrets and bindings. A coordinator MUST refuse to start when its declaration carries a lower revision, or the same revision with a different digest, so a standby that starts with an older declaration or a stale secret cannot restore a rotated or removed token.
- The coordinator MUST remove every variable an `access` declaration names from the environment it passes to agents and hooks, so a declared token never reaches an agent. A `$VAR` reference reconciled into a hashed store row is not a credential kept in a local file.

#### Server keys

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `server.trust_network` | boolean | `false` | Serves callers without a credential in mode `off` as `network` with `operator`, for any store. Requires a listed `Host` on a store without the legacy-trust marker. |
| `server.data_dir` | path | the directory of the SQLite store, else of the workflow or process-level configuration file | Holds the `.sortie/` directory with the setup file and the host socket. Process-level configuration only. |
| `server.allowed_hosts` | list of strings | not set | Host names added to the `Host` allowlist. Setting it, to an empty list too, ends the waiver of a store with the legacy-trust marker. |
| `server.trusted_proxies` | list of IP addresses or CIDR ranges | empty | Peers whose `X-Forwarded-Proto` and `Forwarded` are believed. The list vouches for the scheme and never for a person. |
| `server.public_url` | string (URL) | none | The address operators and invitees use. Its host joins the allowlist. Setup, invite, and reset links use only its scheme and host. |
| `server.tls.cert_file`, `server.tls.key_file` | path | none | Certificate and key for native TLS. Both or neither. |
| `server.allow_insecure_transport` | boolean | `false` | Accepts credentials over plain HTTP from any `Host`. |
| `server.metrics_anonymous` | boolean | `false` | Serves `/metrics` without a credential in both modes, also while the store cannot be read. Requires a listed `Host`. A token in the scrape is not read. |

#### Growth to single sign-on

OIDC sign-in uses the authorization code flow with PKCE at the server and ends in the same session row. An external identity links by the pair of issuer and subject and never by e-mail. Users are provisioned on first sign-in. Groups of the identity provider map to bindings whose subject is a group, a strict switch refuses a sign-in that maps to no role, and groups are read again at session refresh. Local administrators remain as break-glass. The cookie that spans the redirect to the identity provider is `SameSite=Lax`. SAML is reached only through an OIDC broker.

A proxy-assertion authenticator MAY precede native OIDC. It verifies a signed JWT against the proxy's keys, checking audience and issuer, and accepts plain identity headers only from peers in a list of its own, separate from `server.trusted_proxies` and empty by default. It links into the same identity table. Without SCIM, the personal tokens of a deprovisioned single sign-on user stop after a period with no sign-in.
