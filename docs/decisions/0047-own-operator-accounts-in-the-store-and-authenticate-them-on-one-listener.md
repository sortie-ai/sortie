---
status: accepted
date: 2026-12-28
decision-makers: Serghei Iakovlev
---

# Own Operator Accounts in the Store and Authenticate Them on One Listener

## Context and Problem Statement

The embedded HTTP server had no authentication. It refused a state-changing request that a browser sent from a page on another origin, and it did nothing else: any client that reached the port could run a retry early, acknowledge an attention item, trigger a reaction check, read the agent events of every retained run, and scrape `/metrics`. DNS rebinding was outside the cross-origin protection, so a web page open in a browser on the same machine could reach the server on a loopback bind. The documentation told operators who exposed the server to put an authenticating reverse proxy or a VPN in front of it. The shipped container image bound `0.0.0.0`, and the documented container run kept no store, so every start looked like a new installation.

A deployment is one coordinator over one store, and a team deployment is reached over a network by several people and by machines such as CI, aggregators, and scrapers. Operator authentication has to give those parties identities, roles on the scope tree, and an audit trail, and it has to leave every client that works today working until its operator acts. The routes `/livez` and `/readyz` and every `/api/v1/` route are stable contracts that admit only compatible changes, so authentication cannot start refusing a client that is served today unless its operator opts in. The decision also has to leave room for single sign-on through an organization's identity provider, and for execution-host principals and a hub, without re-cutting the model.

## Decision Drivers

1. **Compatibility first.** No client of a store that already exists sees a change without an action by its operator. The solo developer on one machine keeps zero steps.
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
- Identity delegated to an edge proxy. Sortie never runs a sign-in. It verifies identity that the organization's proxy asserts on each request, authenticates only the machines it issues tokens to, and owns authorization and audit.

## Decision Outcome

Chosen option: **Sortie-owned accounts with one listener**, because it is the only option that serves a team with no identity provider, a solo user, and an organization with single sign-on from one model, it keeps identity in the store as the deployment model requires, and it carries the strongest field precedent among self-hosted team products, which ship local accounts and later add an identity provider.

### Principals, roles, and scopes

A caller is a **principal**. A principal is a `user`, a `service`, or one of the well-known principals that hold no stored credential: `local`, a credential-free caller on the loopback interface, `host`, a caller on the host socket, and `network`, a caller that does not match `local` and that legacy trust serves. Workers and a hub are service-shaped principals when they exist.

Three roles are nested. `viewer` may read every `GET` route, the change stream and `/metrics` included. `operator` holds `viewer` and may call every state-changing route. `admin` holds `operator` and manages principals, credentials, and bindings. A **binding** grants a role to a principal on a scope of the scope tree, and the check is `can(principal, action, scope)`. Every binding written before team and workflow scopes exist names the root deployment scope, and the schema change that introduces identity creates the root scope row when it does not exist. A binding subject may later be a group asserted by an identity provider.

Identity rows live in the deployment's store and nowhere else: principals, password and token credentials, sessions, invites, bindings, the root scope row, the authentication state, the failed-login counters, and the audit trail.

### Audit trail

Every action by which a caller changes an identity record, an acknowledgement, or the schedule of an issue appends one **audit event** to the store: the time, the acting principal, the action, and what it acted on. A sign-in and a sign-out are such actions. The event commits in the same transaction as the stored change, so neither exists without the other. A reconciliation of an `access` declaration appends events with no acting principal, because it has no caller. A refused request, a last-use time, and a failed-login counter leave no event, so a stranger cannot fill the store. The attention acknowledgement also names its actor, and a nullable on-behalf-of subject is reserved on both records for a hub and for aggregators that act for another party.

Sortie only appends events and never changes or deletes one, so a removed binding and a cleared acknowledgement keep their history. An event names principals by identifier and holds neither a secret nor a person's name. Removing a principal ends its access and keeps its row, so the store can always name the author. An administrator reads every event, and any other principal reads only the events it caused. The events of `network` belong to no single person, so only an administrator reads them.

The log is not the audit trail, because log files rotate and their copies leave the access control of the deployment. A log line about a request carries the identifier of the principal and the authentication method. No log line and no metric carries the name of a user or the subject of an external identity.

### The authenticator chain

One ordered chain authenticates every request. Each authenticator answers one of three things: not mine, mine and valid, or mine and invalid. The first valid answer stops the chain with a principal, and an invalid answer stops it with `401`. A stale session cookie is the exception on the anonymous paths. It is ignored there and cleared, so a browser that holds one can still load the dashboard and sign in again. Bearer tokens route to their authenticator by their type prefix. The anonymous authenticator is last and matches only the anonymous paths: the probes, `GET /`, the dashboard document and its static assets, the credential-exchange routes, and `/metrics` where the rules below allow it. The credential-exchange routes are `POST /api/v1/auth/sign-in` for a password and `POST /api/v1/auth/exchange` for the single-use token of an invite, a reset, or setup. Each validates the credential it receives and starts a session, and every other route under `/api/v1/auth/` acts on the caller's own session and needs an authenticated principal of any role. The principal travels in the request context. Handlers and the authorizer see a principal and never test the authentication mode.

### Modes and the legacy-trust default

An **administrator** is any principal that holds `admin` on the root scope, a person or a service account, and a service account that an `access` declaration binds to `admin` counts. The mode is stored state, and a deployment starts in mode `off`. Mode `on` begins in the same transaction that creates the first administrator, or that reconciles a declared one, and it persists when no administrator remains. The API refuses to disable, delete, or demote the last administrator, and a reconciliation that leaves none keeps mode `on`, logs an error, and leaves recovery to the host socket. No configuration key turns authentication off. Only the host socket returns the deployment to `off`, and it refuses while the declaration binds a service account to `admin`.

The `local` principal exists only in mode `off` and holds `admin`. It matches only when the peer address of the connection is loopback (`127.0.0.0/8` or `::1`, after unmapping an IPv4-mapped address), the `Host` header names loopback, and the request carries no `Forwarded`, `X-Forwarded-For`, or `X-Real-IP` header. The peer address comes from the kernel and a remote party cannot forge it, while a `Host` header alone is client-controlled: a neighbouring container on a bridge network could send `Host: 127.0.0.1` and, under a `Host` test alone, arrive as an administrator. Same-host scripts and the solo user keep working with no step. A same-host proxy that rewrites `Host` to a loopback name and adds no forwarding header also matches, so creating the first administrator needs a setup token, the host socket, or an `access` declaration and never `local` alone.

A caller in mode `off` that does not match `local` is treated by the history of the store. It is a non-loopback peer, or a loopback peer such as a same-host proxy that passes a public `Host` or a forwarding header:

- A store that existed before this decision keeps today's behavior. The schema change records that fact as a legacy-trust marker, and such callers are served as the well-known `network` principal, which holds `operator` on the root scope: every read and every state-changing action that works today. Sortie logs a warning at every start, and the dashboard shows a banner, while the server is reachable beyond loopback without authentication.
- A store created by this release or later requires setup. Such a caller reaches only the anonymous paths, and every other route answers `401` with a message that names the remedy. A container that keeps no store across starts creates such a store at every start, so its network clients receive `401` after the upgrade. The operator restores them either by persisting the store, completing setup, and giving each client a credential, or by setting `server.trust_network: true`. A persisted store alone does not restore them, because a store created after this decision carries no legacy marker.
- `server.trust_network: true` is the explicit, warned opt-in to the same `network` treatment for any store.

`network` never holds `admin`. A `network` caller can therefore never create the first administrator or manage credentials, so reaching the port first grants nothing that setup or recovery needs.

A client of a store that existed before this decision therefore sees no change until its operator acts, and the stable-route contract of the JSON API holds for it without an acknowledged break. The container that keeps no store is the exception named above, and the remedies named there restore its clients.

The `Host` allowlist closes DNS rebinding. It admits loopback names, IP literals, the host of the configured public URL, and the names in `server.allowed_hosts`. In mode `off`, when the caller is `network` under the legacy-trust marker or `server.trust_network`, a `Host` outside the list is logged once and shown in the banner but served. It is refused in mode `on` and for every other caller.

### Browsers, machines, and the stream

A browser holds an opaque server-side session of at least 128 bits, stored hashed, with a fresh identifier on every login, a 12 hour idle timeout, and a 7 day absolute timeout. The cookie is `__Host-sortie_session_<port>` with `Secure; HttpOnly; SameSite=Strict; Path=/` in a secure context. On a loopback `Host` over plain HTTP, or under the explicit insecure opt-out, the cookie is `sortie_session_<port>` without `Secure`. The dashboard holds no bearer, and its same-origin `EventSource` authenticates by the cookie.

A machine sends `Authorization: Bearer` on every route, the change stream and `/metrics` included. No credential is accepted in a query string anywhere. The server sets no CORS headers.

The cross-origin protection stays. In addition, the server refuses a state-changing request that is authenticated by a cookie and carries neither `Sec-Fetch-Site` nor `Origin`. A bearer request is unaffected, and no `GET` changes state. An open event stream checks its credential again every 60 seconds and closes when the check fails.

The probes `/livez` and `/readyz` stay anonymous in every mode with unchanged bodies. `/metrics` is anonymous in mode `off` and needs `viewer` in mode `on`, with an explicit opt-out for scrapers that cannot send a header.

### Transport

A credential is accepted only when one of these holds: the peer address is loopback and the `Host` names loopback, the connection is native TLS, the peer is in `server.trusted_proxies` and reports `https` through `X-Forwarded-Proto` or `Forwarded: proto=https`, or the operator set the explicit insecure opt-out. Any other request that presents a credential answers `403` with the code `insecure_transport` and the reason, and never redirects. The test runs on each request and never on the bind address, so a loopback bind reached through a tunnel and a container bind behind a terminating proxy follow the same rule. Native TLS is configured from a certificate and key file.

### Passwords, invites, and tokens

A person signs in with a password. Passwords are hashed with argon2id at or above the OWASP floor, with a minimum length of 15 characters, per-account back-off counters in the store, and a cap on concurrent hashing. An administrator never chooses another person's password. An administrator issues a single-use invite link whose token sits in the URL fragment, so it reaches no log, and the person sets their own password when they exchange it once. A reset is a new link from an administrator or recovery through the host socket. No recovery goes through e-mail.

An API token is a type prefix, `_`, at least 128 random bits, and a CRC32 checksum, so a secret scanner and a cheap pre-check can recognize it. It is stored as a SHA-256 hash, shown once, and addressed by a public token identifier. Its `last_used_at` is written at most once a minute, it has an optional expiry with a finite default in the dashboard, and a principal may hold several. The effective grant of a token is the lesser of the token's role cap and the current bindings of its owner. Service accounts own automation tokens and outlive the people who created them. A person's personal tokens follow their owner: disabling the user ends the user's sessions and tokens on the next request.

### Bootstrap and recovery

While no administrator exists and the store has no legacy marker, the coordinator generates a setup token at start. Only its hash goes to the store. The plaintext goes to a file in the data directory with mode `0600` and never to the log. The token is single-use, valid only while no administrator exists, and replaced on every start. On a store that has the legacy marker, no file is written. On every store the first administrator is created only through a setup token, the host socket, or an `access` declaration that binds a service account to `admin`, which only the operator who controls the configuration can supply, and `sortie admin setup-link` generates a token on demand on any store that has no administrator, through the host socket or with the coordinator stopped. The command prints the URL from the configured public URL or from `--base-url`, and `SORTIE_SETUP_TOKEN` lets automation choose the value. The setup file is a bootstrap capability that expires with the first administrator, not a place where identity is kept.

The data directory is `server.data_dir`. It defaults to the directory of the SQLite store, and with a PostgreSQL store to the directory of the workflow file or of the process-level configuration file. The host socket is a Unix socket in the data directory with mode `0600` and a peer-UID check on Linux and macOS. It yields the `host` principal with `admin` on the root scope and serves the command line for setup, enabling authentication, and recovery while the coordinator runs. It is off on Windows, where the fallback is the command line run with the coordinator stopped, holding the writer lock. Reaching the port first never grants anything.

### Declarative access

An `access` declaration in the process-level configuration names service accounts, their role bindings, and their tokens, and it names every secret by a `$VAR` reference only. The coordinator reconciles the declaration into hashed store rows at every start: a changed secret replaces the stored hash, a removed entry is disabled, and the API treats declared rows as read-only. The declaration carries a `revision` that the operator raises with every change, a new value of a referenced variable included. The store keeps the revision it last applied and a digest of the resolved declaration. A coordinator whose declaration carries a lower revision, or the same revision with a different digest, refuses to start, so a standby that starts with an older declaration or a stale secret cannot restore a rotated or removed token. The coordinator removes every variable the declaration names from the environment of agents and hooks, so a declared token never reaches an agent.

This refines the rule of the earlier decision to run one coordinator over one store per trust boundary, which keeps users, tokens, sessions, and role bindings in the store and never in process memory or local files. The store stays the only place where identity is kept and checked. A `$VAR` reference that is reconciled into a hashed store row is a way to deliver a secret into the store. It is not a credential kept in a local file, because the stored row is what the coordinator verifies, a standby coordinator verifies the same row after takeover, and the reference carries no verifier of its own.

### Growth to single sign-on

OIDC sign-in uses the authorization code flow with PKCE at the server and ends in the same session row. An external identity is linked by the pair of issuer and subject and never by e-mail. Users are provisioned on first sign-in, and groups of the identity provider map to bindings whose subject is a group. A strict switch refuses a sign-in that maps to no role, and groups are read again at session refresh. Local administrators remain as break-glass, and `admins_only` local login applies once single sign-on works. SAML is reached only through an OIDC broker. The cookie that spans the redirect to the identity provider is `SameSite=Lax`.

A proxy-assertion authenticator may precede native OIDC. It verifies a signed JWT against the proxy's keys, checking audience and issuer, first. It accepts plain identity headers only from `server.trusted_proxies`, which is empty by default, and it links into the same identity table. Without SCIM, the personal tokens of a deprovisioned single sign-on user stop after a period with no sign-in, which the single sign-on work decides.

### Configuration

The process-level configuration, or the front matter of the single workflow in the shortcut form, carries `server.trust_network`, `server.allowed_hosts`, `server.trusted_proxies`, `server.public_url`, `server.tls.cert_file`, `server.tls.key_file`, `server.allow_insecure_transport`, `server.metrics_anonymous`, and `access`. `server.data_dir` belongs to the process-level configuration only and is not accepted in workflow front matter. All of these keys require a restart.

### Considered Options in Detail

**Password-free token sign-in on a second authenticated listener.** This option keeps the loopback listener credential-free and adds a second, always-authenticated listener, with no human secret in the store. It was rejected for two reasons. First, its credential-free door granted `admin` on a `Host` match, and the container image binds that door to `0.0.0.0`. A second container that sent `Host: 127.0.0.1` with no forwarding headers arrived as an administrator, so its claim that the network door is always authenticated was false in the form most teams run. The fix that closes this, a loopback peer test, removes most of what a second door gains. Second, no multi-user, team-oriented product that teams use at scale makes humans sign in only by pasting a token. The password-free products that were cited delegate people to an identity provider, which supports the later single sign-on rung and says nothing for a team with none. A second door also forces every future surface, such as signed inbound webhooks, the worker channel, and the hub, to pick a door, and a signed webhook route breaks the rule that the network door has no anonymous path. This option survives in two parts: the single-use fragment link as the mechanism behind invites and setup, and the host socket as the break-glass channel.

**Identity delegated to an edge proxy.** This option gives the smallest Sortie code and works with an organization's single sign-on on the first day through any OIDC-capable proxy. It was rejected as the model for three reasons. A team with no identity provider and no proxy cannot give teammates the dashboard with attribution, and must first run a proxy or tunnel. Plain identity headers fail open when the port is reachable directly, so the model's safety rests on a network layout that Sortie cannot see. The model has no user rows and no human sessions, so it contradicts the rule of the earlier deployment decision that users and sessions live in the store, and a native sign-in added later would be a change of vision, not an addition. Its useful part is kept as the later proxy-assertion authenticator, which links into the same identity table.

## Consequences

### Positive

- Every client of a store that already exists is served the same way until its operator acts, so the stable routes of the JSON API need no acknowledged break for it.
- A new store that is reachable beyond loopback requires setup before it serves a state-changing route, and the first caller to reach the port gains nothing.
- One chain and one principal model serve people, CI, scrapers, execution hosts, and a hub, and handlers never branch on a mode.
- Single sign-on, declarative provisioning, team and workflow scopes, and a proxy assertion arrive as additions to the same rows and the same chain.
- Every change a caller makes stays attributable after the changed record is gone, and people's names stay out of logs and metrics.
- The first release needs no new dependency, because argon2id and peer credentials come from libraries the module already depends on directly.

### Negative

- Sortie holds a password stack and its liability: hashing cost, back-off, resets through an administrator, and a cap on concurrent hashing.
- A store that existed before this decision and is reachable beyond loopback keeps serving every network peer as `operator` until its operator enables authentication. Sortie warns at every start and shows a banner, and nothing more.
- A default nginx that rewrites `Host` to a loopback name without `X-Forwarded-For` still matches `local` in mode `off`, which is today's exposure. Mode `on` closes it, and the documentation says so.
- The container example that runs with no persistent store looks like a new installation at every start, so its users meet the setup step until the example persists the store or sets `server.trust_network`.
- The audit trail grows for the life of the store, because Sortie never deletes an event.
- Windows has no host socket. Recovery there runs the command line with the coordinator stopped.
- Native OIDC will need dependencies that the module does not carry, which the single sign-on work adds under the project's rule on dependencies.

## Confirmation

The decision holds while all of the following are true:

1. In mode `off`, a request from a non-loopback peer with `Host: 127.0.0.1` and no forwarding header never resolves to `local`.
2. A store created after this decision, reached in mode `off` by a caller that does not match `local`, answers every route except the anonymous paths with `401` that names the remedy, and serves the dashboard document and the credential-exchange routes.
3. A store that carries the legacy marker serves a non-loopback peer in mode `off` as `network` with `operator`, never `admin`, and logs a warning at every start. A `network` caller cannot create an administrator.
4. No credential is accepted in a query string, and a credential presented over plain HTTP to a non-loopback `Host`, with no trusted proxy and no opt-out, answers `403` with `insecure_transport`.
5. A cookie-authenticated state-changing request with neither `Sec-Fetch-Site` nor `Origin` is refused.
6. Disabling a user ends that user's sessions and personal tokens on the next request, and an open event stream closes within its re-check interval after its credential fails.
7. Creating the first administrator, or reconciling a declared service account bound to `admin`, enters mode `on` in the same transaction, and the setup token stops working in that transaction. The API refuses to remove the last administrator, and only the host socket returns the deployment to mode `off`. Creating the first administrator without a setup token, the host socket, or an `access` declaration is refused, `local` included.
8. The identity rows exist only in the store, a declared `access` entry reconciles into hashed rows at every start, and a declaration whose revision is lower than the applied one, or equal with a different resolved digest, stops the coordinator from starting. No agent or hook environment carries a variable the declaration names.
9. Each action that the audit trail covers commits with exactly one event, and the event survives the removal of the record it describes. A principal without `admin` reads only the events it caused. No log line and no metric carries the name of a user.
