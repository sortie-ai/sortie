# Authentication: who may call the server

Sortie decides for each HTTP request who sent it and what that caller may do. People sign in on the dashboard with a password, and machines send an API token. A deployment starts with authentication off, so that an update does not lock out the clients of an existing installation. Authentication turns on when the first administrator exists. [ADR-0047](../decisions/0047-own-operator-accounts-in-the-store-and-authenticate-them-on-one-listener.md) gives the reasons for this model.

This page describes roles, the two modes, the order in which a request is checked, and the refusals. Related subjects have their own pages:

- [Sign-in, sessions, the cookie, passwords, and links](sessions-and-passwords.md)
- [OIDC single sign-on and proxy assertions](external-sign-in.md)
- [API tokens of people and service accounts](api-tokens.md)
- [Service accounts declared in the workflow file](declarative-access.md)
- [First administrator, recovery, and `sortie admin`](admin-commands.md)
- [The transport that a credential needs](http-server.md#when-a-credential-is-accepted), and the settings of the `server` block

## Principals

A principal is the caller that Sortie has identified:

- **A user** is a person with a name and a password.
- **A service account** is a machine with API tokens. Execution hosts and a hub are principals of this kind.
- **`host`** is whoever controls the machine that runs Sortie. It calls through the host socket, or runs `sortie admin` on the store while Sortie is stopped. It holds `admin`.
- **`network`** is a caller without a credential that Sortie serves while authentication is off. It holds `operator` and never `admin`.

`host` and `network` have no stored credential.

Users, service accounts, credentials, sessions, links, role bindings, the mode, and the [audit trail](audit-trail.md) live in the store and nowhere else. The one copy outside it is the mode that a start [keeps in memory](#when-the-store-cannot-be-read).

## Roles

| Role | May do |
| --- | --- |
| `viewer` | Call every `GET` route, the event stream and `/metrics` included, except the routes that need `admin` |
| `operator` | What `viewer` may do, and every route that changes something, with the same exception |
| `admin` | What `operator` may do, and manage users, service accounts, their tokens, and their roles, and export the audit trail |

Every route under `/api/v1/users` and `/api/v1/service-accounts` needs `admin`, `GET` included. Other exceptions:

- **The caller's own personal tokens**, under `/api/v1/auth/tokens`, need a signed-in person, with any role or none. An API token and `host` get `403` `session_required` there, so no token creates a personal token directly.
- **Sign-out** needs a caller that presented a credential, with any role or none.
- **The routes under `/host/`** admit `host` alone, and any other principal gets `403` `insufficient_role`. They are described with the [admin commands](admin-commands.md).

The rule for personal tokens does not contain a leaked token that grants `admin`. Such a token can issue a reset link for any enabled user, and whoever exchanges that link gets a session, which can create personal tokens.

### Role bindings and scopes

A binding gives one principal one role on one scope of the [scope tree](../overview.md#deployment-one-store-and-one-coordinator). The check is `can(principal, action, scope)`. Until team and workflow scopes exist, a binding MUST name the root scope. A binding subject MAY be a [group that an identity provider asserts](external-sign-in.md#group-to-role-mapping).

Sortie reads the role of a session or token on every request, so a changed role applies to the next one. A principal without a binding, or with a role that Sortie does not know, has no role.

Disabling a user ends that person's sessions and personal tokens with the next request. Disabling a service account ends its tokens in the same way.

### Administrators

An administrator is an enabled user or service account that holds `admin` on the root scope. An invited administrator who never set a password counts too.

The API and `sortie admin` MUST refuse to disable, delete, or demote:

- **The last administrator**, with `409` `last_administrator`.
- **The last administrator with a password**, with `409` `last_administrator_with_password`. An administrator without a password is no substitute: an invited user cannot sign in yet, and the token of a service account can expire.

The second refusal has one exception. A request with a token of a [declared administrator](declarative-access.md#declared-administrators) passes, because the request proves that this account can act, and the configuration keeps the account.

Administrators may otherwise change their own role or disable themselves. An [`access` block](declarative-access.md) can remove the last administrator, see [Modes](#modes).

## Modes

The mode is stored in the database: `off` or `on`.

**It turns on** in the same transaction that creates the first administrator, either by the exchange of a setup link or by a declared service account with the role `admin`. That transaction also ends the setup token. A start turns the mode on only through such a declaration, and no start turns it off.

**It stays on** when no administrator remains. An `access` block that leaves none logs the error `no administrator remains and authentication stays on`, and recovery is up to `host`. No setting turns authentication off.

**Only `host` changes the mode on request**, with `sortie admin auth on` and `sortie admin auth off`:

- Turning it on is refused with `409` `setup_required` while no administrator exists, because nobody could then let a client in.
- Turning it off is refused with `409` `declared_administrator` while a declaration makes an enabled service account an administrator. This holds also when the workflow file no longer has the `access` block.
- Asking for the stored mode succeeds, changes nothing, and leaves no audit event.

A change needs no restart. Sessions and tokens keep working. Which platform needs the host socket for these commands is described in [admin-commands.md](admin-commands.md).

Handlers and the role check MUST NOT depend on the mode. They see only the principal of the request.

## Callers without a credential

With authentication on, a caller without a credential reaches only the [anonymous paths](#anonymous-paths). With authentication off, the history of the store decides:

| Store | A caller without a credential |
| --- | --- |
| Created by a release without authentication | Is served as `network` |
| Created later | Reaches only the anonymous paths; other routes answer `401` |
| Any, with `server.trust_network: true` | Is served as `network` |

A store from a release without authentication carries a legacy-trust marker, which the migration that introduced accounts has recorded.

`network` can do what such a client could do before authentication existed. It can neither create the first administrator nor manage accounts and tokens. It has no session, so sign-out and the personal token routes answer `401` to it.

A request gets a role only as `host`, through a valid credential, or as `network`. A peer address, a `Host` value, or a missing header MUST NOT give a role, on the loopback interface either. A proxy, a port forward, or a sidecar on the same machine delivers remote callers from loopback.

On a machine that only one person uses, with the default `server.host`, `server.trust_network: true` replaces setup.

### A store that needs setup

A store needs setup while all of this holds: the mode is `off`, no administrator exists, the store has no legacy-trust marker, and `server.trust_network` is not set.

Its `401` `authentication_required` names both remedies. One is to complete setup and give each client a credential, and the other is to set `server.trust_network: true`. Its error object carries `setup`: `command` while the host socket listens, and `file` otherwise. It holds nothing else beside `code` and `message`, so a stranger learns no host name or account. The dashboard shows both on its first screen.

A store that does not persist, such as one in a container without a volume, is a new store at every start. A volume alone is not enough, because a new store needs setup once.

Once an administrator exists and the mode is `off` again, the `401` asks for a valid credential and no longer for setup, because a setup link is refused then.

### Exposure warning and banner

While the mode is `off` and callers are served as `network`, Sortie warns when it can be reached from beyond the machine. That is the case when at least one of these holds:

- The listener is not on a loopback address.
- `server.allowed_hosts` or `server.public_url` names a host other than `localhost` or an IP address. Such a name shows a proxy in front of a loopback listener, which Sortie cannot see otherwise.
- Since the start, Sortie has served a request without a credential under a `Host` outside the allowlist.

Each start logs the warning `http server serves callers beyond loopback without a credential; complete setup to require one`. At that moment no request has been served, so only the listener and the configured names decide it.

`GET /api/v1/state` carries the same finding in `exposure`, because every admitted caller reads that route, `network` included. `exposure.unlisted_hosts` holds the names that were served, never one that was only refused. The dashboard shows a banner from it, which a person may dismiss ([dashboard](dashboard-access.md#exposure-banner)).

### How to turn authentication on: `sign_in_remedy`

While the mode is `off`, every state answer says in `sign_in_remedy` how the host turns authentication on, whether or not a warning is due. While the mode is `on`, it is `null`.

| `sign_in_remedy` | Host socket listens | Administrator exists | Legacy-trust marker | What to do |
| --- | --- | --- | --- | --- |
| `setup_link` | yes | no | any | Run `sortie admin setup-link` |
| `auth_on` | yes | yes | any | Run `sortie admin auth on` |
| `setup_file` | no | no | no | Use the token in the setup file |
| `stopped_setup_link` | no | no | yes | Stop Sortie and run `sortie admin setup-link` |
| `stopped_auth_on` | no | yes | any | Stop Sortie and run `sortie admin auth on` |

## The order of checks

Sortie checks a request in this order, and the first refusal ends it:

1. **Origin**: a request that changes something and comes from [another origin](#requests-from-other-origins) gets `403` `cross_origin_request_rejected`.
2. **Transport**: a credential over a transport that Sortie does not accept gets `403` [`insecure_transport`](http-server.md#when-a-credential-is-accepted). Requests of `host` and scrapes that `server.metrics_anonymous` serves skip this check.
3. **Caller**: the authenticators below find the principal. No valid credential and no rule that serves the caller without one gives `401` `authentication_required`. The refusals [`host_not_allowed`](#host-allowlist) and [`origin_required`](#origin_required) belong to this step too.
4. **Role**: a principal without the role of the route gets `403` `insufficient_role`.
5. **Route**: only then can the route answer `404`, `405`, `400`, `413`, or `415`.

A path or a method that no route takes is treated as a route that needs `viewer`. So only an admitted caller learns which paths exist. A wrong method on a route of the JSON API needs the role of that route before it answers `405`.

### The order of authenticators

Each authenticator says that the credential is not its own, that it is valid, or that it is its own and invalid. A valid one decides the caller, and an invalid one ends the request with a refusal.

1. **`host`**: the request came over the host socket, or `sortie admin` handed it over inside its own process. No header, `Host`, or address can mark a request that way. A cookie or token on such a request is neither read nor cleared.
2. **`/metrics` without a credential**, when `server.metrics_anonymous` serves the request.
3. **API token.** It comes before the cookie, because a client sends the header on purpose, while a browser adds the cookie by itself.
4. **Session cookie.**
5. **`network`.**
6. **Anonymous**, for the anonymous paths.

The first three do not depend on the mode, so Sortie decides them before it reads the mode. A valid token alone decides the caller, and a session cookie beside it is neither read nor cleared.

### The `Authorization` header

A value is a Sortie token when its scheme is `Bearer` in any letter case and the rest starts with `sortie_sa_` or `sortie_pat_`. Any other value is foreign: another scheme, `Bearer` alone, or another bearer token. A foreign value MUST NOT change an answer, so the dashboard works behind a proxy that passes on a token of its own.

| `Authorization` | Answer outside the anonymous paths |
| --- | --- |
| Absent, or only foreign values | As without the header |
| One valid token | Served as its owner under any `Host`, if the role it grants is high enough |
| One token that is unknown, revoked, or expired, or whose owner is disabled | `401` `authentication_required` |
| A malformed token, or more than one token | `401` `authentication_required`, without a read of the store |
| One well-formed token while the store cannot be read | `503` `authentication_unavailable` |

`/metrics` follows this table in both modes, except for a scrape that `server.metrics_anonymous` serves. A Sortie token that is not valid gets `401` also where callers without a credential are served, because its client sent it on purpose. Every `Authorization` header of a request counts.

A credential in the query string is never read.

### A session cookie that is no longer good

A cookie is stale when its session is unknown, has ended, or has a sign-in method that Sortie does not know. It is stale too when the request carries more than one cookie of the expected name, because Sortie sets only one.

On the anonymous paths a stale cookie is ignored. On every other route it gives `401` `authentication_required`, also where callers without a credential are served. On a store that needs setup, this is the `401` with `setup`. In all these cases the answer clears the cookie, so the next request is decided without it.

Which cookie name Sortie expects, and when a session ends, is described in [sessions-and-passwords.md](sessions-and-passwords.md).

## Anonymous paths

These paths answer without a credential in both modes:

- the health probes `/livez` and `/readyz`, with the same body for everybody,
- `/`, which redirects to the dashboard, and `/favicon.ico`,
- the dashboard document and its files under `/ui/`, because the page has to load to show its sign-in screen. All data reaches it through other routes,
- `POST /api/v1/auth/sign-in` and `POST /api/v1/auth/exchange`, which check the credential in their own body. Another method there answers `405` to everybody, except that a session cookie over a refused transport still gets `403` `insecure_transport`.

`/metrics` is anonymous under the conditions of the next section. Except for sign-in and exchange, only `GET` and `HEAD` are anonymous. Another method on such a path needs `viewer` before it answers `405`.

Without a session cookie, a request for an anonymous path other than `/metrics` is authenticated without a read of the store. A token there is not read, so an ended token in the headers of a probe cannot fail it. With a session cookie Sortie looks the session up. If that read fails, it logs the failure, serves the path, and keeps the cookie.

### Access to `/metrics`

| Mode | `server.metrics_anonymous` | Who can scrape |
| --- | --- | --- |
| `off` | `false` | A caller without a credential under a listed `Host`, or a valid token or session with `viewer` under any `Host` |
| `on` | `false` | A caller with the role `viewer` |
| any | `true` | Everybody under a listed `Host`, or a valid token or session with `viewer` under any `Host` |

A request without a `Host` header counts as listed. On a store with the legacy-trust marker, the [waiver](#host-allowlist) for unlisted names holds here too while the mode is `off`.

With `server.metrics_anonymous: true`, Sortie reads no credential of a scrape under a listed `Host` and records no use of it. Leave the token out: over plain HTTP anyone on the network path can read it, and it stays valid on the other routes. It serves that scrape also while it cannot read its store. Without the key, a scrape of `http://sortie:7678` with a token gets `403` `insecure_transport`, because the name is not loopback and the connection is not TLS. With the key and `sortie` in `server.allowed_hosts`, the same scrape gets `200`.

Whoever reaches the port then reads the metrics, which hold model names and the first 64 characters of each self-review verification command.

## `Host` allowlist

The allowlist closes DNS rebinding, where a web page makes a browser send requests to Sortie under a name that the attacker owns. It applies to requests that Sortie would serve without a credential: those of `network`, and those for `/metrics`. The other anonymous paths are served under any `Host`.

The list holds `localhost`, every IP address, the host of `server.public_url`, and the names in `server.allowed_hosts`. Letter case, the port, and a trailing dot do not matter. An address MUST be parsed, never compared as text.

- **Not on the list**: `403` `host_not_allowed`. The message names `server.allowed_hosts`.
- **No `Host` header**: the request passes, because every browser sends one.
- **A valid credential** is served under any `Host`, because a rebinding page cannot supply one.
- **A caller that no rule admits** gets `401`, whatever its `Host`. The exception is `/metrics` with `server.metrics_anonymous: true` and the mode `on`: a request without a credential under an unlisted `Host` gets `403`.

**Waiver for older stores.** A store with the legacy-trust marker serves any `Host` while the mode is `off` and `server.allowed_hosts` is not set. An empty list ends the waiver. `server.trust_network` on a store without the marker has no waiver.

Sortie logs the warning `request host is outside the allowlist` once for each unlisted name since the start, with the configuration line that would list it. It remembers at most 100 names, and later ones appear neither in the log nor in the banner. A `Host` that does not parse is logged once without a name and never listed in the banner.

## Requests from other origins

A page on another site can make a browser send a request to Sortie. Sortie refuses such a request when its method is not `GET`, `HEAD`, or `OPTIONS`. The refusal covers every path, the probes included, comes before routing, and changes nothing. No `GET` route changes what Sortie does for an issue or an account, and Sortie sends no CORS headers.

| `Sec-Fetch-Site` | `Origin` | Result |
| --- | --- | --- |
| `same-origin` or `none` | any | Passes |
| Any other value | any | `403` `cross_origin_request_rejected` |
| Absent | Host and port equal the `Host` header | Passes |
| Absent | Another value | `403` `cross_origin_request_rejected` |
| Absent | Absent | Passes this check, as for `curl`, scripts, and Prometheus |

The refusal logs the warning `cross-origin request rejected` with both headers and the `Host`. A reverse proxy that changes `Host` causes it for browsers that send no `Sec-Fetch-Site`, see [http-server.md](http-server.md#https-from-a-reverse-proxy).

### `origin_required`

The last row is not safe for a session cookie, which the browser adds by itself. So a request that changes something, carries neither header, and is authenticated by a live session cookie gets `403` `origin_required`. Sortie changes nothing, keeps the cookie, and does not count the request as a use of the session.

- An empty header counts as absent. `Origin: null` does not.
- The rule holds in both modes and on every path, with an unknown path, a wrong method, and sign-out included.
- It does not hold for sign-in and the link exchange, which authenticate by their body. These MUST accept `application/json` alone.
- It does not hold for a request that an API token authenticates, with or without a cookie beside it.
- It comes after the `401` of a stale cookie and before `insufficient_role`.

## Refusals

Every `401` carries `WWW-Authenticate: Bearer realm="sortie"`. The form of an error is described in [api-rules.md](api-rules.md#errors).

| Status | Code | Cause |
| --- | --- | --- |
| `403` | `cross_origin_request_rejected` | A page on another origin sent the request |
| `403` | `insecure_transport` | A credential over a transport that Sortie does not accept |
| `401` | `authentication_required` | No valid credential, and no rule serves the caller without one |
| `403` | `host_not_allowed` | Sortie would serve the caller without a credential, but not under this `Host` |
| `403` | `origin_required` | A session cookie on a changing request without `Sec-Fetch-Site` and `Origin` |
| `403` | `insufficient_role` | The role of the caller is too low, or the route is for `host` alone |
| `403` | `session_required` | A token or `host` on the routes of a person's own tokens |
| `503` | `authentication_unavailable` | The mode, the session, the role, or the token could not be read |

The codes of sign-in, links, accounts, and tokens are listed in [api-rules.md](api-rules.md#codes-of-the-identity-routes).

Most of these refusals log `request refused` at the level `debug`. A cross-origin refusal and a failed read have records of their own ([log records of access](../observability/log-records-access.md#refused-requests-and-failed-checks)).

A log record about the request of an identified caller names the caller by `principal_id` and the way it authenticated by `auth_method`: `host`, `api_token`, `password`, `network_trust`, or `anonymous`. No log record and no metric carries the name of a user or the subject of an external identity.

## When the store cannot be read

All reads that decide about one request share a limit of 1 second. When one fails, the request gets `503` `authentication_unavailable`, and Sortie logs `failed to read authentication state`.

Without authentication, a broken database must not lock out clients that were served before. A start that opens the HTTP port and cannot read the mode logs `failed to read authentication state` and exits `1`. With SQLite, a start that reads the mode `off` keeps what it read. When a later read of the mode fails, this kept state decides the request: `network` callers are still served, and `/metrics` is too. Sortie logs the first failed read, and the next one only after a read has succeeded.

- A token or a session cookie still needs the store, and the request gets `503` when that read fails.
- `GET /api/v1/state` also reads the name of a user, and answers `503` when that fails. For `network` it reads no name.
- An operator action that has to be saved first still fails with `500`, see [api-rules.md](api-rules.md#retry-check-and-acknowledge).

Sortie MUST forget the kept state before it begins a write that can turn authentication on, whatever becomes of that write. Otherwise it could go on serving callers after authentication was turned on. Such writes are the exchange of a valid setup token and `sortie admin auth on`. A request that is refused before it writes, such as one with an invalid link, does not count. From then until the next start, a failed read of the mode gives `503`.
