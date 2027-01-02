# Audit trail: who changed what

The audit trail records which principal changed an account, a credential, the authentication mode, or the schedule of an issue. It lives in the store, so it is under the same access control as the accounts, and it outlasts the objects it describes. Who a principal is, is described in [authentication.md](authentication.md#principals).

The columns of an event, and what they hold for each action, are described in [the persistence schema](../storage/tables-identity.md#audit_events).

## What leaves an event

Each action by which a caller changes an identity record, an acknowledgement, or the schedule of an issue MUST append one audit event. The event holds the time, the acting principal, the action, and what it acted on.

| `action` | When | Actor |
| --- | --- | --- |
| `principal_created` | A user or service account is created | The caller, or the new user when a first sign-in through an identity provider creates it |
| `principal_disabled` | A user or service account is disabled | The caller |
| `principal_enabled` | The `access` block enables a service account again | `system` |
| `role_binding_saved` | The role of an existing principal is given or changed | The caller |
| `role_binding_deleted` | A role is removed | The caller |
| `single_use_token_issued` | A setup, invite, or reset link is requested | The caller |
| `single_use_token_exchanged` | Such a link is used | The user of the link, the first administrator included |
| `signed_in` | A session starts, by a password, through an identity provider, or after a link | The user |
| `signed_out` | A session ends by sign-out | The caller |
| `api_token_created`, `api_token_revoked` | An API token is created or revoked | The caller |
| `api_token_changed` | The `access` block changes the owner or the role cap of a token | `system` |
| `auth_mode_changed` | `host` turns authentication on or off, or a declared administrator turns it on | `host` or `system` |
| `access_revision_changed` | A start applies a higher `access.revision` | `system` |
| `attention_acknowledged` | An attention item is acknowledged | The caller |
| `retry_run_requested` | A scheduled retry is made due | The caller |
| `reaction_check_requested` | The next check of a reaction is made due | The caller |

The caller can be `host` or `network`. `system` is a reserved actor for changes that a start makes from the [`access` block](declarative-access.md), because nobody called for them. They use the same actions as a caller's, and each stored change leaves one event. `role_binding_saved` by `system` also records that the block took over an existing account, whether or not its role changed.

### One action, one event

An action leaves one event whatever else it ends or replaces:

- Creating a principal with a role leaves `principal_created` alone, which holds the role. So a search for role changes has to read both actions.
- Disabling a principal leaves `principal_disabled` alone, although it ends sessions and tokens.
- A sign-in that replaces a live session of the same browser leaves `signed_in` alone.
- The exchange of a setup link leaves `single_use_token_exchanged` by the new administrator, although it also creates the account and turns authentication on.

The exchange of an invite or reset link that revokes API tokens is the exception. It leaves its own event and one `api_token_revoked` for each token, with the user of the link as the actor of all of them. When it revokes no token, it leaves its own event alone. The sign-in that follows an exchange is a transaction of its own and leaves its own event.

### What leaves no event

- A request that is refused or fails.
- A request that changes nothing, such as a repeated acknowledgement, disable, or revocation, an unchanged role, a retry or check that is already due, or a request for the stored mode.
- `POST /api/v1/refresh`, which changes no record and no schedule of an issue.
- The setup token that a start generates, because nobody asked for it.
- The last use of a session or a token, and the count of failed sign-ins. Without this rule, a stranger could fill the store.

## What the trail guarantees

- **No change without its event.** An event MUST commit in the same transaction as the stored change it describes. Some changes have no row of their own: a reaction check, and a requested retry of a reaction. Their event MUST commit alone, before the change.
- **No event, no action.** A request whose event does not commit MUST be refused with nothing changed. For the operator actions this is a `500`, see [api-rules.md](api-rules.md#retry-check-and-acknowledge).
- **Events are never changed or deleted** by Sortie. The trail therefore grows for the life of the store. Somebody who can write to the database file can still change it, because events carry no signature.
- **Events hold no secret**, no hash of a secret, no name of a principal, and no issuer or subject of an external identity. The error text of a failed change to an identity record holds none of these either. Events name a principal by its ID. A disabled or removed principal keeps its row, so the ID still leads to a name inside the store.

An acknowledgement also stores its actor in its own row. Events and acknowledgements have a field for the party that the actor acts for. It is reserved for a hub.

## Reading the events

`GET /api/v1/audit` serves the events, the newest first. An administrator reads every event. Any other principal reads only the events it caused. The events of `network` belong to no single person, so only an administrator reads them.

Events are ordered by `id` and not by time. The rules for paging, and what a reader has to mind with PostgreSQL, are in [order and paging](../storage/tables-identity.md#order-and-paging).

## Export

Only an administrator and `host` may export the trail. The administrator can be a person or a service account whose token carries `admin`. Any other caller MUST be refused and MUST NOT get a partial export of its own events, because a scheduled job with a lower role would take that file for the whole trail.

An export MUST append one audit event, which commits before the first byte is sent. An export whose event does not commit MUST be refused.

## The log is not the audit trail

Log files rotate, and their copies leave the access control of the deployment. So a question about who did something is answered from the trail. Log records name a caller by `principal_id` and `auth_method`, see [authentication.md](authentication.md#refusals).
