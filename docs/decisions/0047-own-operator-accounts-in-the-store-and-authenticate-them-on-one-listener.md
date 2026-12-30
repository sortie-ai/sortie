---
status: accepted
date: 2026-12-28
decision-makers: Serghei Iakovlev
---

# Own Operator Accounts in the Store and Authenticate Them on One Listener

## Context and Problem Statement

The embedded HTTP server had no authentication. It refused a state-changing request that a browser sent from a page on another origin, and it did nothing else: any client that reached the port could run a retry early, acknowledge an attention item, trigger a reaction check, read the agent events of every retained run, and scrape `/metrics`. DNS rebinding was outside the cross-origin protection, so a web page open in a browser on the same machine could reach the server on a loopback bind. The documentation told operators who exposed the server to put an authenticating reverse proxy or a VPN in front of it. The shipped container image bound `0.0.0.0`, and the documented container run kept no store, so every start looked like a new installation.

A deployment is one coordinator over one store, and a team deployment is reached over a network by several people and by machines such as CI, aggregators, and scrapers. Operator authentication has to give those parties identities, roles on the scope tree, and an audit trail, and it has to leave every client that works today working until its operator acts. The routes `/livez` and `/readyz` and every `/api/v1/` route are stable contracts that admit only compatible changes, so authentication cannot start refusing a client of a store that already exists unless its operator opts in. The decision also has to leave room for single sign-on through an organization's identity provider, and for execution-host principals and a hub, without re-cutting the model.

## Decision Drivers

1. **Compatibility first.** No client of a store that already exists sees a change without an action by its operator. On a new store, the solo developer on one machine either completes one setup or writes one configuration line, and needs no external service.
2. **Safe by default where nothing is yet deployed.** A store created after this decision, reachable beyond loopback, does not serve state-changing routes to a stranger who reaches the port first.
3. **Identity lives in the store.** Users, credentials, sessions, and bindings belong to the deployment's store, so a standby coordinator serves them after takeover and a revocation takes effect everywhere at once.
4. **One model for every caller.** People, CI, scrapers, execution hosts, and a hub are principals that the same check decides. Handlers never branch on a mode.
5. **The browser never holds a bearer.** A script in the page cannot read a credential that outlives it, and no credential travels in a URL.
6. **Host access is the root of trust.** Reaching the port first never grants anything. Setup and recovery belong to whoever controls the host.
7. **Growth without a re-cut.** Single sign-on, declarative provisioning, team and workflow scopes, and a proxy assertion arrive as additions to the same tables and the same chain.
8. **No new dependency now.** The first release builds on libraries the module already depends on directly.

## Considered Options

- Sortie-owned accounts with one listener. Sortie stores users, service accounts, and credentials as hashes in the deployment's store, authenticates every request through one ordered chain on the one listener, and adds single sign-on later as one more authenticator.
- Password-free token sign-in on a second authenticated listener. The existing listener stays credential-free on loopback, a second listener is always authenticated, Sortie stores no human secret, and a person signs in by exchanging a token minted for them.
- Sortie-owned accounts that also trust a direct loopback connection. The same model, except that a caller with no credential holds a role while its connection appears to come from the same machine.
- Identity delegated to an edge proxy. Sortie never runs a sign-in. It verifies identity that the organization's proxy asserts on each request, authenticates only the machines it issues tokens to, and owns authorization and audit.

## Decision Outcome

Chosen option: **Sortie-owned accounts with one listener**, because it is the only option that serves a team with no identity provider, a solo user, and an organization with single sign-on from one model, it keeps identity in the store as the deployment model requires, and it carries the strongest field precedent among self-hosted team products, which ship local accounts and later add an identity provider.

### Principals, roles, and scopes

A caller is a **principal**. A principal is a `user`, a `service`, or one of the well-known principals that hold no stored credential: `host`, whoever controls the host and calls through the host socket or runs the command line on the store while no coordinator runs, and `network`, a caller without a credential that legacy trust or an explicit setting serves. Workers and a hub are service-shaped principals when they exist.

Three roles are nested. `viewer` may read every `GET` route, the change stream and `/metrics` included. `operator` holds `viewer` and may call every state-changing route. `admin` holds `operator` and manages principals, credentials, and bindings. The routes that manage them, `GET` routes included, are the exception to the first two roles and need `admin`. A **binding** grants a role to a principal on a scope of the scope tree, and the check is `can(principal, action, scope)`. Every binding written before team and workflow scopes exist names the root deployment scope, and the schema change that introduces identity creates the root scope row when it does not exist. A binding subject may later be a group asserted by an identity provider.

Identity rows live in the deployment's store and nowhere else: principals, password and token credentials, sessions, invites, bindings, the root scope row, the authentication state, the failed-login counters, and the audit trail.

### Audit trail

Every action by which a caller changes an identity record, an acknowledgement, or the schedule of an issue appends one **audit event** to the store: the time, the acting principal, the action, and what it acted on. A sign-in and a sign-out are such actions. The event commits in the same transaction as the stored change, so neither exists without the other. A reconciliation of an `access` declaration appends events with no acting principal, because it has no caller. A refused request, a last-use time, and a failed-login counter leave no event, so a stranger cannot fill the store. The attention acknowledgement also names its actor, and a nullable on-behalf-of subject is reserved on both records for a hub and for aggregators that act for another party.

Sortie only appends events and never changes or deletes one, so a removed binding and a cleared acknowledgement keep their history. An event names principals by identifier and holds neither a secret nor a person's name. Removing a principal ends its access and keeps its row, so the store can always name the author. An administrator reads every event, and any other principal reads only the events it caused. The events of `network` belong to no single person, so only an administrator reads them.

The log is not the audit trail, because log files rotate and their copies leave the access control of the deployment. A log line about a request carries the identifier of the principal and the authentication method. No log line and no metric carries the name of a user or the subject of an external identity.

### The authenticator chain

One ordered chain authenticates every request. Each authenticator answers one of three things: not mine, mine and valid, or mine and invalid. The first valid answer stops the chain with a principal, and an invalid answer stops it with `401`. A stale session cookie is the exception on the anonymous paths. It is ignored there and cleared, so a browser that holds one can still load the dashboard and sign in again. Bearer tokens route to their authenticator by their type prefix. The anonymous authenticator is last and matches only the anonymous paths: the probes, `GET /`, the dashboard document and its static assets, the credential-exchange routes, and `/metrics` where the rules below allow it. The credential-exchange routes are `POST /api/v1/auth/sign-in` for a password and `POST /api/v1/auth/exchange` for the single-use token of an invite, a reset, or setup. Each validates the credential it receives and starts a session, and every other route under `/api/v1/auth/` acts on the caller's own session and needs an authenticated principal of any role. The principal travels in the request context. Handlers and the authorizer see a principal and never test the authentication mode. The cross-origin refusal comes first, then the transport rule, and only then the credential with its back-off counter and its hash, so a request that either rule refuses never touches a counter.

### Modes and the legacy-trust default

An **administrator** is any principal that holds `admin` on the root scope, a person or a service account, and a service account that an `access` declaration binds to `admin` counts. The mode is stored state, and a deployment starts in mode `off`. Mode `on` begins in the same transaction that creates the first administrator, or that reconciles a declared one, and it persists when no administrator remains. The API refuses to disable, delete, or demote the last administrator, and a reconciliation that leaves none keeps mode `on`, logs an error, and leaves recovery to the host. No configuration key turns authentication off. Only `host` returns the deployment to `off`: through the host socket on Linux and macOS, and on Windows, which has no host socket, through the command line with the coordinator stopped. It is refused while the declaration binds a service account to `admin`.

**A role comes from a valid credential, or from the `network` principal, and from nothing else.** No peer address, no `Host` value, and no absent header grants a role, on the loopback interface either. A loopback peer address proves only that the last hop was opened on the same host. A same-host reverse proxy, a port forward, and a service mesh sidecar all deliver remote callers from loopback, many of them add no forwarding header, and the remote caller chooses the `Host` that such a proxy passes on.

A caller without a credential in mode `off` is treated by the history of the store:

- A store that existed before this decision keeps today's behavior. The schema change records that fact as a legacy-trust marker, and such callers are served as the well-known `network` principal, which holds `operator` on the root scope: every read and every state-changing action that works today. Sortie logs a warning at every start, and the dashboard shows a banner, while the server is reachable beyond loopback without authentication.
- A store created by this release or later requires setup. Such a caller reaches only the anonymous paths, and every other route answers `401` with a message that names both remedies: complete setup and give each client a credential, or set `server.trust_network: true`. The dashboard's first screen shows both, with the configuration line ready to copy.
- `server.trust_network: true` is the explicit, warned opt-in to the same `network` treatment for any store.

`network` never holds `admin`. A `network` caller can therefore never create the first administrator or manage credentials, so reaching the port first grants nothing that setup or recovery needs.

A client of a store that existed before this decision therefore sees no change until its operator acts, and the stable-route contract of the JSON API holds for it without an acknowledged break. The exceptions are clients that are pointed at a store created afterward, and the remedies above restore them. A container that keeps no store across starts creates a new store at every start, so its clients receive `401` after the upgrade. Persisting the store is not enough on its own, because a store created after this decision carries no legacy marker. A client on the same host that sends no credential receives `401` when its operator adds an instance, deletes the database, or changes `db_path`.

The `Host` allowlist closes DNS rebinding where a credential does not. It admits loopback names, IP literals, the host of the configured public URL, and the names in `server.allowed_hosts`. Whatever Sortie serves without a credential needs a listed `Host`, except the probes, `GET /`, the dashboard document with its assets, and the credential-exchange routes. A request with a valid credential over a transport that the rule under Transport accepts is served under any `Host`, because a rebinding page cannot supply one, so enabling authentication does not break a proxy or a scraper that uses an unlisted name over such a transport. A refusal answers `403` with the code `host_not_allowed` and names `server.allowed_hosts`. A request with no `Host` passes, because every browser sends one, and it never counts as loopback. A store with the legacy marker in mode `off` serves any `Host` until its operator sets `server.allowed_hosts`. Until then the log and the banner name each unlisted `Host` once, with the line that ends the exposure.

### Browsers, machines, and the stream

A browser holds an opaque server-side session of at least 128 bits, stored hashed, with a fresh identifier on every login, a 12 hour idle timeout, and a 7 day absolute timeout. The cookie is `__Host-sortie_session_<port>` with `Secure; HttpOnly; SameSite=Strict; Path=/` in a secure context. On a loopback `Host` over plain HTTP, or under the explicit insecure opt-out, the cookie is `sortie_session_<port>` without `Secure`. The dashboard holds no bearer, and its same-origin `EventSource` authenticates by the cookie.

A machine sends `Authorization: Bearer` on every route, the change stream and `/metrics` included. No credential is accepted in a query string anywhere. The server sets no CORS headers.

The cross-origin protection stays. In addition, the server refuses a state-changing request that is authenticated by a cookie and carries neither `Sec-Fetch-Site` nor `Origin`. A bearer request is unaffected, and no `GET` changes state. An open event stream checks its credential again every 60 seconds and closes when the check fails.

The probes `/livez` and `/readyz` stay anonymous in every mode with unchanged bodies. `/metrics` is anonymous in mode `off` and needs `viewer` in mode `on`, with an explicit opt-out for scrapers that cannot send a header. The `Host` allowlist applies while it is anonymous.

### Transport

A credential is accepted only when one of these holds: the `Host` names loopback, the connection is native TLS, the peer is in `server.trusted_proxies` and reports `https` through `X-Forwarded-Proto` or `Forwarded: proto=https`, or the operator set the explicit insecure opt-out. Unless the opt-out is set, a peer in `server.trusted_proxies` that reports a scheme other than `https` makes the request insecure, over native TLS and with a loopback `Host` too. Any other request that presents a credential answers `403` with the code `insecure_transport` and the reason, and never redirects. The anonymous paths other than the credential-exchange routes and `/metrics` answer such a request as if it carried no credential. The rule protects the sender from eavesdropping, and `Host` states where the sender connected, so the peer address adds nothing: a container published on the host's loopback sees the bridge gateway as its peer. The test runs on each request and never on the bind address, so a loopback bind reached through a tunnel and a container bind behind a terminating proxy follow the same rule. Native TLS is configured from a certificate and key file.

### Passwords, invites, and tokens

A person signs in with a password. Passwords are hashed with argon2id at or above the OWASP floor, with a minimum length of 15 characters, per-account back-off counters in the store, and a cap on concurrent hashing. An administrator never chooses another person's password. An administrator issues a single-use invite link whose token sits in the URL fragment, so it reaches no log, and the person sets their own password when they exchange it once. A reset is a new link from an administrator or recovery through the host socket. No recovery goes through e-mail.

An API token is a type prefix, `_`, at least 128 random bits, and a CRC32 checksum, so a secret scanner and a cheap pre-check can recognize it. It is stored as a SHA-256 hash, shown once, and addressed by a public token identifier. Its `last_used_at` is written at most once a minute, it has an optional expiry with a finite default in the dashboard, and a principal may hold several. The effective grant of a token is the lesser of the token's role cap and the current bindings of its owner. Service accounts own automation tokens and outlive the people who created them. A person's personal tokens follow their owner: disabling the user ends the user's sessions and tokens on the next request.

### Bootstrap and recovery

While no administrator exists and the store has no legacy marker, a coordinator that serves its HTTP port generates a setup token at start. Without a port nobody could open the link, so it generates none. Only its hash goes to the store. The plaintext goes to a file with mode `0600` and never to the log. When standard error is a terminal, Sortie also prints the setup link there, and it never prints the link to a file, a pipe, or a service journal. The token is single-use, valid only while no administrator exists, and replaced on every start that serves the port, so a restart ends a link that reached the wrong person. A value that automation chose and that is still unused stays. On a store that has the legacy marker, no file is written and no link is printed, and because no start replaces a token there, a requested one expires after 24 hours. On every store the first administrator is created only through a setup token, the host socket, or an `access` declaration that binds a service account to `admin`, which only the operator who controls the configuration can supply, and `sortie admin setup-link` generates a token on demand on any store that has no administrator, through the host socket or with the coordinator stopped. On a store without the legacy marker it refuses while Sortie has no HTTP port, unless automation chose a value that is still unused, because nothing would serve the link and the start that brings a port would replace its token. The command prints the URL from `--base-url`, from the configured public URL, or else from the address on which Sortie listens, and `SORTIE_SETUP_TOKEN` lets automation choose the value. The setup file is a bootstrap capability that expires with the first administrator, not a place where identity is kept.

The data directory is `server.data_dir`. It defaults to the directory of the SQLite store, and with a PostgreSQL store to the directory of the workflow file or of the process-level configuration file. The setup file and the host socket live in a `.sortie/` directory with mode `0700` inside the data directory, which ignores its own content for Git because the store often sits in a repository. Each file name starts with the name of the store, so instances that share a data directory do not collide. The host socket is a Unix socket with mode `0600` and a peer-UID check on Linux and macOS. It yields the `host` principal with `admin` on the root scope and serves the command line for setup, enabling authentication, and recovery while the coordinator runs. It is off on Windows, where the fallback is the command line run with the coordinator stopped, holding the writer lock. Reaching the port first never grants anything.

### Declarative access

An `access` declaration in the process-level configuration names service accounts, their role bindings, and their tokens, and it names every secret by a `$VAR` reference only. The coordinator reconciles the declaration into hashed store rows at every start: a changed secret replaces the stored hash, a removed entry is disabled, and the API treats declared rows as read-only. The declaration carries a `revision` that the operator raises with every change, a new value of a referenced variable included. The store keeps the revision it last applied and a digest of the resolved declaration. A coordinator whose declaration carries a lower revision, or the same revision with a different digest, refuses to start, so a standby that starts with an older declaration or a stale secret cannot restore a rotated or removed token. The coordinator removes every variable the declaration names from the environment of agents and hooks, so a declared token never reaches an agent.

This refines the rule of the earlier decision to run one coordinator over one store per trust boundary, which keeps users, tokens, sessions, and role bindings in the store and never in process memory or local files. The store stays the only place where identity is kept and checked. A `$VAR` reference that is reconciled into a hashed store row is a way to deliver a secret into the store. It is not a credential kept in a local file, because the stored row is what the coordinator verifies, a standby coordinator verifies the same row after takeover, and the reference carries no verifier of its own.

### Growth to single sign-on

OIDC sign-in uses the authorization code flow with PKCE at the server and ends in the same session row. An external identity is linked by the pair of issuer and subject and never by e-mail. Users are provisioned on first sign-in, and groups of the identity provider map to bindings whose subject is a group. A strict switch refuses a sign-in that maps to no role, and groups are read again at session refresh. Local administrators remain as break-glass, and `admins_only` local login applies once single sign-on works. SAML is reached only through an OIDC broker. The cookie that spans the redirect to the identity provider is `SameSite=Lax`.

A proxy-assertion authenticator may precede native OIDC. It verifies a signed JWT against the proxy's keys, checking audience and issuer, first. It accepts plain identity headers only from peers in a list of its own, which is separate from `server.trusted_proxies` and empty by default, because a peer that may report `https` is not thereby trusted to name a person, and it links into the same identity table. Without SCIM, the personal tokens of a deprovisioned single sign-on user stop after a period with no sign-in, which the single sign-on work decides.

### Configuration

The process-level configuration, or the front matter of the single workflow in the shortcut form, carries `server.trust_network`, `server.allowed_hosts`, `server.trusted_proxies`, `server.public_url`, `server.tls.cert_file`, `server.tls.key_file`, `server.allow_insecure_transport`, `server.metrics_anonymous`, and `access`. `server.data_dir` belongs to the process-level configuration only and is not accepted in workflow front matter. All of these keys require a restart.

### Considered Options in Detail

**Password-free token sign-in on a second authenticated listener.** This option keeps the loopback listener credential-free and adds a second, always-authenticated listener, with no human secret in the store. It was rejected for two reasons. First, its credential-free door granted `admin` on a `Host` match, and the container image binds that door to `0.0.0.0`. A second container that sent `Host: 127.0.0.1` with no forwarding headers arrived as an administrator, so its claim that the network door is always authenticated was false in the form most teams run. The fix that closes this, a loopback peer test, removes most of what a second door gains. Second, no multi-user, team-oriented product that teams use at scale makes humans sign in only by pasting a token. The password-free products that were cited delegate people to an identity provider, which supports the later single sign-on rung and says nothing for a team with none. A second door also forces every future surface, such as signed inbound webhooks, the worker channel, and the hub, to pick a door, and a signed webhook route breaks the rule that the network door has no anonymous path. This option survives in two parts: the single-use fragment link as the mechanism behind invites and setup, and the host socket as the break-glass channel.

**Sortie-owned accounts that also trust a direct loopback connection.** This option adds a principal for a caller whose peer address is loopback, whose `Host` names loopback, and whose request carries no forwarding header. It keeps zero steps for a solo user on a laptop and every same-host script. It was rejected because the test admits strangers in ordinary deployments. In a reproduction, a default nginx on the same host delivered any remote script as such a caller. An nginx that passes `Host` unchanged, as Sortie's documentation asks, did the same for a script that sent `Host: localhost`. Checks of `Referer` and `Origin` stop only honest browsers. The failure is silent, because every such request looks local. The test also misses people it was meant for: a solo user of a published container port arrives from the bridge gateway, while an agent inside the container arrives from loopback. OpenClaw shipped this test, required a credential on loopback days later, and restored an open mode only as an explicit choice. A role granted by address would also need an exception for each later same-host caller, such as an execution host, a hub, or a proxy whose assertion is missing. Loosening the rule later breaks nobody, while tightening it later would leave a second generation of stores to exempt.

**Identity delegated to an edge proxy.** This option gives the smallest Sortie code and works with an organization's single sign-on on the first day through any OIDC-capable proxy. It was rejected as the model for three reasons. A team with no identity provider and no proxy cannot give teammates the dashboard with attribution, and must first run a proxy or tunnel. Plain identity headers fail open when the port is reachable directly, so the model's safety rests on a network layout that Sortie cannot see. The model has no user rows and no human sessions, so it contradicts the rule of the earlier deployment decision that users and sessions live in the store, and a native sign-in added later would be a change of vision, not an addition. Its useful part is kept as the later proxy-assertion authenticator, which links into the same identity table.

## Consequences

### Positive

- Every client of a store that already exists is served the same way until its operator acts, so the stable routes of the JSON API need no acknowledged break for it.
- A new store requires setup or an explicit opt-in before it serves the JSON API, whatever proxy, tunnel, or mesh stands in front of it, and the first caller to reach the port gains nothing.
- One chain and one principal model serve people, CI, scrapers, execution hosts, and a hub, no caller is judged by its address, and handlers never branch on a mode.
- Single sign-on, declarative provisioning, team and workflow scopes, and a proxy assertion arrive as additions to the same rows and the same chain.
- Every change a caller makes stays attributable after the changed record is gone, and people's names stay out of logs and metrics.
- The first release needs no new dependency, because argon2id and peer credentials come from libraries the module already depends on directly.

### Negative

- Sortie holds a password stack and its liability: hashing cost, back-off, resets through an administrator, and a cap on concurrent hashing.
- A store that existed before this decision and is reachable beyond loopback keeps serving every network peer as `operator` until its operator enables authentication. Sortie warns at every start and shows a banner, and nothing more.
- A solo user of a new store creates one account or writes one configuration line before the first use, and each script then needs a token or that line. A new instance beside existing ones needs the same.
- The container example that runs with no persistent store looks like a new installation at every start, so its users meet the setup step until the example persists the store.
- Outside the paths that a caller reaches without a credential, the `Host` check is no second layer. The access requirement that every route states is the only guard there.
- A script that sends a credential over plain HTTP to a proxy that rewrites `Host` to a loopback name is not refused, because its request looks the same as one from the host. The documentation tells operators to pass `Host` on and to terminate TLS at the proxy.
- A terminal session that is recorded, such as a container started with a pseudo-terminal, keeps the printed setup link in its log. The link works once and dies at setup or at the next start, unless automation chose its token.
- Agents and hooks run as Sortie's own user, so they can read the setup file and open the host socket. No rule here is a boundary against them. Only another user or another host is.
- The audit trail grows for the life of the store, because Sortie never deletes an event.
- Windows has no host socket. Recovery and turning authentication off run the command line there with the coordinator stopped. On a store without the legacy marker and without an administrator, the setup file that the next start writes is the way in.
- Native OIDC will need dependencies that the module does not carry, which the single sign-on work adds under the project's rule on dependencies.

## Confirmation

The decision holds while all of the following are true:

1. No peer address, `Host` value, or absent header resolves a request to a principal. On a new store in mode `off` without `server.trust_network`, a request without a credential from a loopback peer with `Host: 127.0.0.1` and no forwarding header answers `401` on every route except the anonymous paths.
2. That `401` names both remedies, and the store still serves the probes, the dashboard document, and the credential-exchange routes.
3. A store that carries the legacy marker serves a caller without a credential in mode `off` as `network` with `operator`, never `admin`, and logs a warning at every start while the server is reachable beyond loopback. A `network` caller cannot create an administrator.
4. No credential is accepted in a query string, and a credential presented over plain HTTP to a non-loopback `Host`, on a route that reads credentials, with no trusted proxy and no opt-out, answers `403` with `insecure_transport`.
5. A cookie-authenticated state-changing request with neither `Sec-Fetch-Site` nor `Origin` is refused.
6. Disabling a user ends that user's sessions and personal tokens on the next request, and an open event stream closes within its re-check interval after its credential fails.
7. Creating the first administrator, or reconciling a declared service account bound to `admin`, enters mode `on` in the same transaction, and the setup token stops working in that transaction. The API refuses to remove the last administrator, and only `host` returns the deployment to mode `off`, through the host socket or, on Windows alone, with the coordinator stopped. Creating the first administrator without a setup token, the host socket, or an `access` declaration is refused.
8. The identity rows exist only in the store, a declared `access` entry reconciles into hashed rows at every start, and a declaration whose revision is lower than the applied one, or equal with a different resolved digest, stops the coordinator from starting. No agent or hook environment carries a variable the declaration names.
9. Each action that the audit trail covers commits with exactly one event, and the event survives the removal of the record it describes. A principal without `admin` reads only the events it caused. No log line and no metric carries the name of a user.
10. A request without a credential and with an unlisted `Host` answers `403` with `host_not_allowed` on `/metrics` and to a caller that `server.trust_network` would serve. The probes and a request with a valid credential are served under any `Host`. A store with the legacy marker in mode `off` serves any `Host` until `server.allowed_hosts` is set.
