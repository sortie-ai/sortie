# Declared service accounts and tokens: the `access` block

The `access` block declares service accounts, their roles, and their [API tokens](api-tokens.md). With it, Helm, Terraform, or a GitOps tool can set up the access of programs without a person. The block names where each secret is delivered and never holds the secret itself.

`access` is a key of the process-level configuration, or of the front matter when a deployment has a single workflow. Each start brings the store in line with the block, also with `server.port: 0` and with `--once`. `sortie --dry-run` does not apply it.

```yaml
access:
  revision: 3
  service_accounts:
    - name: ci
      bindings:
        - role: operator
      tokens:
        - name: ci-main
          secret: $SORTIE_CI_TOKEN
        - name: ci-next
          secret_file: /run/secrets/sortie-ci-next
          role: viewer
```

This is an excerpt of a workflow file.

## Settings of the `access` block

A change of any key applies at the next start. No environment variable overrides a key.

| Key | Type | Default | Values | Effect |
| --- | --- | --- | --- | --- |
| `access.revision` | integer | required | `0` or more | Orders the copies of the block. See [Revision](#revision). |
| `access.allow_empty` | boolean | `false` | | Permits an empty `service_accounts`. |
| `access.service_accounts` | list | required | Not empty, unless `allow_empty` is `true` | The declared accounts. |
| `service_accounts[].name` | string | required | [Name rule](#names) | Names the account. |
| `service_accounts[].bindings` | list | required | Exactly one element | The role of the account. |
| `bindings[].role` | string | required | `viewer`, `operator`, `admin` | Role of the account. |
| `bindings[].scope` | string | `root` | `root` | Scope of the role: the whole deployment. |
| `service_accounts[].tokens` | list | required | Not empty | The tokens of the account. |
| `tokens[].name` | string | required | [Name rule](#names) | Names the token. |
| `tokens[].secret` | string | none | `$NAME` or `${NAME}` | Environment variable that holds the token. |
| `tokens[].secret_file` | path | none | Not empty, no `$` | File that holds the token. |
| `tokens[].role` | string | no cap | `viewer`, `operator`, `admin` | [Role cap](api-tokens.md#what-a-token-may-do) of the token. |

- **One source per token.** An entry has exactly one of `secret` and `secret_file`.
- **`secret`** is the whole reference. `NAME` matches `[A-Za-z_][A-Za-z0-9_]*`. A literal value is refused with an error that does not repeat it.
- **`secret_file`** expands a leading `~`. A relative path starts at the directory of the workflow file.
- **`null`** counts as a missing key. `access: null` is the same as no block.

### Names

Names of accounts and tokens follow the [name rule of principals](../storage/tables-identity.md#principals), reserved names included. An account name is unique in the block, and a token name within its account. Letter case does not distinguish names.

### Errors in the block

An unknown key at any level and a wrong value fail the load. The error names the key:

```text
config.access.service_accounts[0].tokens[0].secret: expected a variable reference written as $NAME or ${NAME}
```

`sortie validate` reports it as an error and exits with `1`, and a start exits with `1`. A running Sortie refuses the edit and keeps its last configuration, but its poll ticks dispatch no issue until the file is repaired. See [a broken edit of the workflow file](../observability/health-checks.md#readyz-after-a-broken-edit-of-the-workflow-file).

`sortie validate` and a load read no secret.

## Secrets

Each secret is a token in the [form of a service account token](api-tokens.md#form-of-a-token). `sortie admin token generate` prints one on any machine, without a workflow file or a store. Put it in your secret store, name the variable or file in the block, and start Sortie.

Sortie reads a `secret` variable from its process environment, never from a `.env` file. White space at either end of a value is ignored.

A start that applies the block fails with status `1` when it cannot use a secret. The causes are:

- a variable that is not set, or a file that cannot be read,
- an empty value,
- a value of another form, a personal token included,
- one value in more than one entry.

The log record is `failed to apply the access declaration`. It names every faulty entry with its variable or file, and holds no value.

### Variables are removed from the environment

A start removes every variable that `access` names from its own environment, also when it does not apply the block because of its revision. So agents, hooks, self-review commands, the tool server, `<workspace>/.sortie/mcp.json`, and remote hosts do not get it, even when `worker.ssh_pass_env` lists it.

No other setting may use such a variable, because the next reload would not find it. The load fails on the key that is wrong:

- **On the other setting**, when it references a variable that `access` names. The blocks `hooks`, `self_review`, and `reactions` are not checked. A script there finds the variable unset.
- **On the secret**, when it names `SORTIE_SETUP_TOKEN`, `SORTIE_ENV_FILE`, or the variable of an environment override, such as `SORTIE_DB_PATH`.

These checks ignore letter case, because Windows does not tell such names apart.

Removing a variable keeps a secret out of environment dumps and workspace files. It is not isolation. An agent runs as the same operating system user as Sortie. It can read every secret file that Sortie can read, and on Linux the original environment of Sortie in `/proc/<pid>/environ`. Only another user or another host is a boundary.

## What a start does with the block

Sortie brings the store in line with the block before it reads the authentication mode. All changes, the mode, and their audit events commit in one transaction. The store keeps only the hash of each value.

A start that changes something logs `access declaration applied`, with the revision and a count for each kind of change. The [audit trail](audit-trail.md) records the changes under `system`. An account that the block disables leaves one event, `principal_disabled`, which covers its tokens too.

### Revision

The store keeps the revision it applied last. `revision` orders the copies of one declaration, so that an older copy cannot undo a newer one:

| `revision` in the block | What the start does |
| --- | --- |
| Lower than the stored one | Starts, reads no secret, changes nothing, and logs the warning `access declaration is older than the applied one and was not applied`, with both numbers |
| The same or higher | Applies the block |

Raise `revision` with every change of the entries. A new value behind the same reference needs no raise.

Under an unchanged revision Sortie cannot tell an older copy from a newer one. The older copy then ends the accounts and tokens that only the newer one names, and their values are refused from then on, also when the newer copy returns.

### What ends a declared token

A token is its value. While the block carries the value of a live token, the token stays valid and takes the account, name, and cap of the entry that carries it. It has no expiry. So moving a value between entries, or renaming an entry, keeps the clients working. A token issued by hand whose value the block carries becomes a declared one in the same way, and loses its expiry.

A new value is a new token. A declared token ends at the next start that applies a block without its value, except in the case of the next section.

### A refused value

The value of an ended service account token is never accepted from a block again. It does not matter whether the token was revoked or expired, and whether it was declared. So a copy with a stale secret cannot bring a revoked token back, under any revision.

A start with such a value goes on and logs the warning `declared token value was refused because its token has ended`, with `setting`, `token_id`, and `ended_at`. Every start that applies the block repeats it until you deliver another value.

A stale secret must not cut off the clients that hold the current one. So while an entry of an account carries a refused value, a live declared token of that account that no entry carries stays valid. It takes the cap of the entry that has its name, and the warning lists it in `kept_token_ids`. It still ends in either of these cases:

- No entry of the account has its name.
- The entry with its name brings a value that is new to the store.

### Removing an account

Removing the entry of an account disables the account at the next start that applies the block. That ends every token of the account whose value no other entry carries, those issued by hand included. Naming the account again enables it, but its clients need new values.

To remove the last account, write an empty list:

```yaml
access:
  revision: 4
  allow_empty: true
  service_accounts: []
```

A configuration without the `access` block changes nothing. Accounts declared before stay enabled and read-only, and each start logs a warning that begins with `configuration has no access block`.

### Read-only accounts

On an enabled declared account, the API and `sortie admin` refuse a role change, a disable, and a new token with `409` `declared_service_account`. Revoking one of its tokens works. A disabled declared account answers as any disabled account does.

### Accounts made by hand

When a declared name belongs to an existing service account, the block takes the account over. The account gets the declared role and becomes read-only. It is enabled if it was disabled, and the tokens that the disable ended stay ended.

Live tokens that the block does not carry keep working and stay issued by hand. Applying a block MUST NOT raise what they grant:

- When the declared role is higher than the role of the account, Sortie caps them at the old role.
- When it is lower, they grant the lower role, and a later raise does not give the old one back.
- When the account had no role, Sortie revokes them, because a missing cap would mean no limit.

Each start that applies the block names these tokens in the warning `declared service account has tokens that were issued by hand`, until you revoke them or declare their values.

### Declared administrators

An account with the role `admin` turns authentication on at the start that applies it, so give every client its token first. That start also ends an unused setup token. The token of such an account can also do what no other caller can: remove [the last administrator with a password](authentication.md#administrators).

Removing that account, or lowering its role, leaves authentication on. When no administrator remains, every start logs the error `no administrator remains and authentication stays on`. Recover with [`sortie admin setup-link`](admin-commands.md#recovery).

## Change the block or a secret

Restart Sortie after a change of the block or of a secret. A new value behind a reference ends the old one at that start.

To replace a token without a gap:

1. Add a second token entry with a new value, raise `revision`, and restart.
2. Move the clients to the new value.
3. Check with `sortie admin token list NAME` that `LAST USED` of the new token shows a time.
4. Remove the first entry, raise `revision`, and restart.

Automation can reach the same overlap without an edit of the block. Keep two entries and change their values in turn. Or keep the entries `current` and `previous`, and move the value of `current` to `previous` when you write a new one.

### When a declared token leaks

Revoke it through the API or with `sortie admin token revoke NAME TOKEN-ID`. The next request with it gets `401`. Then replace the secret, and restart. Until then, each start logs the refused value. For a token that grants `admin`, also follow [When a token leaks](api-tokens.md#when-a-token-leaks).

## Limits

- **Sortie knows only values that a start has stored.** A value that was replaced before any start applied it looks new, and so does one replaced after the backup that you restore was taken. Raise `revision` with such a change, so that a copy with the old value is not applied. After a restore, start with the current block first, and revoke again what you revoked after the backup.
- **A store from another environment** can hold a higher revision than your block. Set `revision` above the number in the warning to apply the block.
- **A rollback brings no token back.** The tokens that the newer block ended stay ended, and the accounts it removed stay disabled while the older block is not applied. Applying the older entries under a raised revision ends every account and token that only the newer block names.
- **A rename together with a stale secret** ends the current token, because the token is kept by the name of its entry within its account. Do not rename an account or a token entry in the start in which a secret changes.
- **While an entry has a refused value**, moving values between the other entries of the account ends no token. A token that you meant to retire that way stays until you replace the refused value or revoke the token.
