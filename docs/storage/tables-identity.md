# Tables of identity: principals, roles, passwords, sessions, tokens, and audit events

These tables hold who may use a deployment and what was done in it. They live in the store and not in process memory or local files, so a standby coordinator serves them after a takeover, and a revocation takes effect everywhere at once. How a request is decided stands under [authentication](../server/authentication.md). Types and constraints stand in the migrations under `internal/storage`.

| Table | One row | Key | Deleted |
| --- | --- | --- | --- |
| [`auth_state`](#auth_state) | The authentication state of the deployment | One row | Never |
| [`scopes`](#scopes) | A scope that roles can name | `id` | Never |
| [`principals`](#principals) | A user or a service account | `id` | Never |
| [`role_bindings`](#role_bindings) | The role of a principal on a scope | `principal_id`, `scope_id` | When the role is removed |
| [`external_identities`](#external_identities) | An identity from outside that stands for a principal | `issuer`, `subject` | Never |
| [`passwords`](#passwords) | The password of a user | `principal_id` | Never |
| [`single_use_tokens`](#single_use_tokens) | A setup token, an invite, or a reset | `token_hash` | While unused, when it is replaced or its user is disabled |
| [`auth_sessions`](#auth_sessions) | A signed-in browser session, not an agent session | `id_hash` | When it ends |
| [`api_tokens`](#api_tokens) | An API token | `id` | Never |
| [`audit_events`](#audit_events) | An action in the audit trail | `id` | Never |

## Rules for all of these tables

**Transactions.** A call that changes an identity record writes everything it changes and its audit event in one transaction. So a failed event leaves every table as it was. Checks and the write they guard are in the same transaction, and two such calls [never overlap](stores-and-migrations.md#the-writing-connection-on-sqlite). The writes that [leave no event](../server/audit-trail.md#what-leaves-no-event) are single statements, apart from the setup token that a start creates.

**Secrets.** No column holds one in plain text. A token and a session ID are stored as the SHA-256 hash in 64 lowercase hexadecimal characters, and a password as an argon2id hash. An environment variable or file that an `access` declaration names only delivers a secret into such a hash.

**Times.** A time is UTC text of fixed width with microseconds, such as `2026-01-31T15:04:05.000000Z`, so text order is time order. An empty time means that the thing has not happened, and an empty `expires_at` means that there is no expiry, except where a table says otherwise.

**Damage.** A time that does not parse, a malformed hash, and a missing `auth_state` row make the read fail, and a credential that needs the read is refused. Callers without a credential can still be served, by the [state kept from a start with mode `off`](../server/authentication.md#when-the-store-cannot-be-read). An unknown role, purpose, or method grants nothing.

**Defaults.** Apart from `created_at` of `api_tokens`, no column has a default. An insert that forgets a column fails instead of storing "no expiry" or "not declared".

**`declared`** is `1` when an [`access` declaration](../server/declarative-access.md) owns the record. Sortie reconciles the declaration at a start, in one transaction, with the actor `system`.

Hashes, issuers, subjects, and name keys compare exactly.

## `auth_state`

| Column | Meaning |
| --- | --- |
| `mode` | `on` or `off` |
| `legacy_trust` | `1` when an earlier release created the store |
| `access_revision` | The highest revision of an `access` declaration that was applied. `0` when none was. No start lowers it |

The migration that introduces identity writes the row, with `mode` `off` and revision `0`. It sets `legacy_trust` when the store already had a recorded migration. Nothing changes this marker, because it records history. What mode and marker mean for a request stands under [modes](../server/authentication.md#modes).

`mode` becomes `on` in the transaction that creates the first administrator: the exchange of a setup token, or a declaration. Otherwise only the `host` principal switches it, with [`sortie admin auth on` or `auth off`](../server/admin-commands.md#first-administrator-and-mode). It stays `on` when no administrator remains.

A [copy to PostgreSQL](stores-and-migrations.md#moving-from-sqlite-to-postgresql) carries the row. The row of a new store has mode `off` and no marker. That would turn authentication off and refuse the clients that a store with the marker serves.

A start on SQLite that reads `off` keeps that state in memory too. It decides only while the store cannot be read.

## `scopes`

One row is a node of the [scope tree](../overview.md#deployment-one-store-and-one-coordinator). `root` is the deployment. The migration that introduces identity writes it, and nothing changes it. Team and workflow scopes stand below it.

## `principals`

One row is a user or a service account. No operation deletes one, so an ID in an audit event always resolves.

| Column | Meaning |
| --- | --- |
| `id` | Random text, never used again |
| `kind` | `user` or `service` |
| `name` | The name as it was given |
| `name_key` | The name in lower case. It is unique within a kind and used for the lookup |
| `disabled_at` | When the principal was disabled. Empty while it is enabled |

**Names.** A name has 1 to 254 characters from `A-Z`, `a-z`, `0-9`, and `._@+-`, and starts with a letter or a digit. It is not `host`, `network`, `sortie`, or `system` in any case. The last two would read as Sortie itself beside an action in the audit trail. A user and a service account may share a name. A disabled principal keeps its name. The characters MUST be checked before the name is lowercased, because lowercasing turns the Kelvin sign into an ASCII `k`.

**Principals without a row.** `host` and `network` are principals of their own, and `system` is the actor of a reconciliation. None has a row, and no stored principal can take one of these IDs, or an empty one. A principal of an unknown kind is refused.

**Creating.** The principal, its external identities, and its role on `root`, if one is given, are stored together or not at all. An identity that is already linked is reported before a name that is taken. So when one person signs in for the first time twice at once, the later call finds the user by the identity.

**Disabling** sets `disabled_at`, deletes the sessions and the unused single-use tokens of the principal, and revokes its API tokens, in one transaction. Enabling it again brings none of them back. The password and the roles stay, but every lookup of a credential or a role needs an enabled principal. Disabling again keeps the first time.

Only a declaration enables a disabled principal, and only a service account that it names.

## `role_bindings`

One row gives a principal a role on a scope. Saving another role for the same pair replaces it. The table has a unique index over the pair instead of a primary key.

`role` is `viewer`, `operator`, or `admin`. The rows of a disabled principal stay, and a lookup of its roles returns none.

An administrator is an enabled principal with `admin` on `root`. Outside a declaration, these checks apply:

- Saving or removing a role and disabling a principal are refused when they would [leave nobody to administer](../server/authentication.md#administrators).
- Giving `admin` is refused while there is no administrator. Only a setup token or a declaration creates the first one.

## `external_identities`

One row links an identity that an identity provider or a trusted proxy vouches for to a principal. `issuer` says who vouches, and `subject` is the name that the issuer uses. Neither is ever empty.

The row is written in the transaction that creates the principal. Sortie never links by email address. A lookup also returns a disabled principal, so a disabled person is refused and not taken for a new one.

## `passwords`

One row holds the password of a user. The exchange of a setup token, an invite, or a reset writes it, and sets the count to `0`.

| Column | Meaning |
| --- | --- |
| `hash` | The argon2id hash, beginning with `$argon2id$`. Any other text is refused |
| `failures` | Failed sign-ins since the last success. They [slow down](../server/sessions-and-passwords.md#the-wait-after-failed-sign-ins) further tries |
| `last_failure_at` | Time of the last one. Empty when `failures` is `0` |

A sign-in counts a failure before it checks the password, and clears the count after a match. It counts only while `failures` still has the value it read, so guesses sent at the same moment cannot share one count.

## `single_use_tokens`

One row is a token that a person exchanges once.

| Column | Meaning |
| --- | --- |
| `purpose` | `setup`, `invite`, or `reset` |
| `principal_id` | The user who sets a password with it. Empty for a setup token |
| `expires_at` | For an invite or a reset, when it expires. Here empty means expired |
| `used_at` | When it was exchanged, or when a declaration ended a setup token. Empty while it is unused |

A setup token has an expiry only in a store with the `legacy_trust` marker: 24 hours after it was requested. Without the marker `expires_at` is empty, which means no limit.

There is at most one unused token per user, and one unused setup token. Issuing another replaces it. A used row stays, so a used value is never accepted again, `SORTIE_SETUP_TOKEN` included.

- A setup token is refused while an administrator exists. A declaration that leaves an administrator marks an unused one as used.
- An invite or a reset is issued to an enabled user only, and exchanged only while the user is enabled and `expires_at` has not passed.

**Exchange.** The transaction spends the token with a conditional write, so of two exchanges only one succeeds.

- A setup token creates the user with its password and `admin` on `root`, and turns `mode` to `on`.
- An invite or a reset sets the password and ends the sessions of the user. When it replaces a password, it also [revokes the API tokens](../server/sessions-and-passwords.md#using-a-link) of the user.

## `auth_sessions`

One row is the session of a signed-in operator in a browser.

| Column | Meaning |
| --- | --- |
| `id_hash` | Hash of the session ID |
| `method` | How the operator signed in. `password` also after a token exchange |
| `created_at` | Start of the session |
| `last_used_at` | Last recorded use, from which the idle timeout counts |
| `expires_at` | End of the session, however much it is used |

**Creating.** A session is stored only for an enabled principal. After a password or a token exchange it is stored only while the password hash that was checked is still the stored one. Otherwise a session could outlive the reset that ended the others. A sign-in through an external identity has no password to compare.

The same transaction deletes the session that the browser held before and every expired session. Neither leaves an audit event of its own.

**Ending.** A sign-out deletes the row. Disabling the user and exchanging an invite or a reset delete all rows of the user. A read returns a session only before `expires_at` and while the principal is enabled.

**Recording a use** moves `last_used_at` forward, never back, and only when the stored time is old enough for the caller. So of several uses at once only the first is written. It updates and never inserts, so it cannot bring back a session that was just deleted. Which requests count as a use, and how often, stands under [how a use is recorded](../server/sessions-and-passwords.md#how-a-use-is-recorded).

## `api_tokens`

One row is a bearer token of a user or a service account. Revoked and expired tokens keep their rows.

| Column | Meaning |
| --- | --- |
| `id` | Public ID. It is not derived from the token |
| `principal_id` | The owner |
| `prefix` | Type prefix of the token |
| `token_hash` | Hash of the whole token. Unique among tokens that are not revoked |
| `role_cap` | The highest role that the token grants. Empty for no cap |
| `expires_at` | Empty when it does not expire |
| `last_used_at` | Empty until the first use |
| `revoked_at` | Empty while it is not revoked |
| `created_at` | Creation time. Empty when Sortie has no record of it |

`created_at` of a token from before the column was taken from its `api_token_created` event, found by the token ID. Without such an event it is empty.

**Creating.** A token is stored only for an enabled owner. When the owner asks for it in a session, the same transaction checks that this session still exists. A token that another principal asks for names no session.

**Lookup.** A lookup by hash returns no token that is revoked, has expired, or belongs to a disabled principal. The list of a principal's tokens holds every one, without hashes, ordered by name without regard to case and then by `id`. An unknown principal has an empty list.

**Revoking** names the owner and the ID. It is an error when that owner has no such token, also when another owner has it. Revoking a revoked token changes nothing and leaves no event. A use is recorded as for a [session](#auth_sessions).

### Tokens under a declaration

A reconciliation inserts the tokens it declares. In stored tokens it can change every column but `id`, `token_hash`, `last_used_at`, and `created_at`:

- A live token whose value the declaration carries gets the owner, the name, and the cap of its entry, loses its expiry, and becomes `declared`. That includes a token that was issued by hand.
- A token issued by hand that the declaration does not carry gets a lower cap when the role of its owner rises. It is revoked when its owner is disabled, or held no role before the takeover. Nothing else in it changes.
- A value that belongs to a revoked or expired token is refused, so no declaration revives a token.

## `audit_events`

One row is one action. Nothing changes or deletes a row, so each has to make sense after the thing it describes is gone. It holds no secret, no hash, no name of a principal, and no subject of an external identity. What is audited, and for whom, stands under [audit trail](../server/audit-trail.md).

| Column | Meaning |
| --- | --- |
| `id` | Order of the events |
| `at` | When the action happened, set by the caller before the transaction |
| `actor` | Principal ID of the caller, which can be `host` or `network`. `system` for a declaration. `NULL` when no caller acted, never empty |
| `on_behalf_of` | Party the actor acts for. `NULL` when it acts for itself. Reserved for hubs and aggregators |
| `action` | What happened |
| `principal_id` | The principal acted on, or the owner of the thing acted on. Empty when there is neither |
| `object_id` | What was acted on, when it is not the principal |
| `detail` | More about the action, as the tables below list |

### Actions on identity records

An empty cell is empty text.

| `action` | `principal_id` | `object_id` | `detail` |
| --- | --- | --- | --- |
| `principal_created` | The principal | `root`, or empty without a role | The role, or empty |
| `principal_disabled`, `principal_enabled` | The principal | | |
| `role_binding_saved`, `role_binding_deleted` | The principal | The scope | The role that was given or removed |
| `single_use_token_issued` | The user, or empty for a setup token | | The purpose |
| `single_use_token_exchanged` | The user | | The purpose |
| `signed_in`, `signed_out` | The principal of the session | | |
| `auth_mode_changed` | | | `on` or `off` |
| `api_token_created`, `api_token_revoked` | The owner | The `id` of the token | |
| `api_token_changed` | The owner it has after the change | The `id` of the token | The cap it has after the change, or empty |
| `access_revision_changed` | | | The revision that is stored after the change |

### Actions requested of the orchestrator

`principal_id` is empty, and `at` is the time at which the event loop took the request. An issue is named by its display identifier when it has one, else by its identifier. Such an event MUST name an actor.

| `action` | `object_id` | `detail` |
| --- | --- | --- |
| `attention_acknowledged` | The issue, or empty for an item about the process | The reaction kind of an escalated reaction, else the kind of the item |
| `retry_run_requested` | The issue | The reaction kind of a reaction's retry, else empty |
| `reaction_check_requested` | The issue | The reaction kind |

An acknowledgement, and a retry that has a row in [`retry_entries`](tables-issues.md#retry_entries), are stored in one transaction with their event. The other requests change no row, so their [event commits alone](../server/audit-trail.md#what-the-trail-guarantees).

### How many events a call leaves

A call that changes something leaves one event, whatever else it ends or replaces. The exceptions, and the calls that leave none, stand under [one action, one event](../server/audit-trail.md#one-action-one-event).

### Order and paging

`id` orders the events, not `at`, which a change of the clock can move back. A page holds the newest events below the lowest `id` of the page before. An `id` never changes and no event goes away, so pages repeat none and miss none that was stored when the first page was read. An index on `actor` and `id` serves the pages of one principal.

On PostgreSQL, an event whose write does not lock the `auth_state` row can commit after one with a higher `id`. A reader MUST NOT ask only for events above the highest `id` it has seen, because it would miss that one.
