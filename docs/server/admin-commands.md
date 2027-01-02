# First administrator, recovery, and the `sortie admin` commands

Whoever controls the host that runs Sortie also controls who may sign in. `sortie admin` is the command for that person: it prints the link that creates the first administrator, manages users, service accounts, and tokens, and lets an administrator who lost access back in. Being the first to reach the HTTP port MUST NOT grant a principal or a role.

While Sortie runs on Linux or macOS, the command talks to it over the [host socket](#the-host-socket). While Sortie is stopped, the command works on the database itself. Windows has no host socket, so stop Sortie there before you run a command.

Roles and the authentication mode are described in [authentication.md](authentication.md).

## Create the first administrator

The first administrator comes from a setup token, or from an [`access` block](declarative-access.md#declared-administrators) that declares a service account with the role `admin`. Using a setup token creates the user and turns authentication on in one transaction.

- **Sortie in a terminal.** The start of a new store prints the setup link to standard error. Open it, and choose a name and a password. You are then signed in.
- **Sortie as a service or in a container.** The start logs `no administrator exists` at the level `info`, with the file that holds the token as `setup_file` and the address as `setup_page`. Open that page and put the token after the `#`, or run `sortie admin setup-link`.
- **An installation older than authentication.** A store with the [legacy-trust marker](authentication.md#callers-without-a-credential) serves its clients as before, until somebody uses a link from `sortie admin setup-link` or a start applies a declared administrator.
- **Windows, new store.** No command is needed: use the setup file.

In a container, run the command inside it:

```bash
docker exec sortie sortie admin setup-link
kubectl exec deploy/sortie -- sortie admin setup-link /home/sortie/config/WORKFLOW.md
```

## Recovery

Recovery needs access to the host, and never needs authentication to be off.

| Situation | What to do |
| --- | --- |
| A user forgot the password | `sortie admin user reset NAME`, and give the link to the user |
| No enabled administrator remains | `sortie admin setup-link`, and create one under a name that no user has |
| Only a service account is an administrator | `sortie admin user create --role admin NAME`, then `sortie admin user invite NAME` |
| Only an invited user is an administrator | `sortie admin user invite NAME`, and give the link to the user |
| Somebody else uses the account of the only administrator | `sortie admin user reset NAME`, and open the link yourself: the new password ends every session and personal token of the account. Then follow [When a token leaks](api-tokens.md#when-a-token-leaks) |

No operation enables a disabled user again. `setup-link` is refused while anybody [counts as an administrator](authentication.md#administrators), and `sortie admin user list` shows who is only invited.

## The setup token

A setup token works once, and only while no administrator exists. The store keeps only its hash.

On a **new store** (one without the legacy-trust marker) that has no administrator, each start that serves the HTTP port makes a setup token. It replaces the one before, also one that `setup-link` issued, so a restart ends a link that reached the wrong person. The one exception is a value of [`SORTIE_SETUP_TOKEN`](#choose-the-token-sortie_setup_token) that is still unused.

On a store **with the legacy-trust marker**, a start makes no setup token, writes no setup file, and prints no link. There a link from `setup-link` expires after 24 hours, and no start replaces it.

A start without an HTTP port makes no token, prints no link, and leaves the stored token as it is, because it could not serve the link. That is a start with port `0`, or one that found the default port taken.

### The setup file

The start writes the token and a newline to the [setup file](#files-in-sortie), with mode `0600`. The hash is committed before the file is written, and each start removes the file of an earlier one before it opens the store. So a file beside a running Sortie holds a token that this Sortie accepts. A completed setup and a successful `setup-link` also remove the file.

When the file cannot be written or removed, the start logs a warning and goes on. Then run `setup-link`. Where there is no host socket, start Sortie with `SORTIE_SETUP_TOKEN`.

### Where the link is printed

A start prints the link only when standard error is a terminal. It MUST NOT print it to a file, a pipe, or a service journal. A recorded terminal, such as a container with a pseudo-terminal, keeps the printed link. When a port that you chose is taken, the start ends before it prints a link.

No log record about setup or the host socket carries a token, a link with a token, or a user name.

### The setup link

The link is `/ui/setup#<token>` on the first of these addresses that is set:

1. `--base-url` of the command
2. [`server.public_url`](http-server.md#public-url)
3. The address and port Sortie listens on, with `https://` under `server.tls` and `http://` otherwise. An unspecified address such as `0.0.0.0` becomes `localhost`.

Sortie uses only the scheme, host, and port of the first two. Under `server.tls`, set `server.public_url` to a name that the certificate holds.

In a browser the link opens the setup page. A program sends `token`, `name`, and `password` to `POST /api/v1/auth/exchange`. The answers are those of [an invite or reset link](sessions-and-passwords.md#using-a-link), with these differences: `name` is required, a wrong name gets `400` `invalid_user_name`, and a taken one `409` `user_name_taken`. The link still works after both.

### Choose the token: `SORTIE_SETUP_TOKEN`

The environment variable `SORTIE_SETUP_TOKEN` chooses the value of the setup token, for example for automation. It changes nothing else.

- **Form.** 32 to 256 characters from `A-Z`, `a-z`, `0-9`, and `-._+/=`, such as the output of `openssl rand -hex 16`. An empty value counts as unset.
- **Who reads it.** A start, and `sortie admin setup-link`, each from its own environment and never from a `.env` file. A start removes it from its environment, so hooks, agents, and `<workspace>/.sortie/mcp.json` do not get it.
- **An unused value** stays the setup token when a start reads it again, and its link keeps working.
- **A used value** is replaced: the start generates another token and logs a warning.
- **A wrong form** ends a start that would use the value with status `1`. The error names the variable and the rule, not the value.
- **No effect.** The start logs a warning on a store with the legacy-trust marker and no administrator, and on a start without an HTTP port. With an administrator and an HTTP port, the start ignores the value without a word.

## Use of the commands

```text
sortie admin <command> [flags] [NAME] [TOKEN-ID] [workflow-path]
```

Flags come after the command words and before `NAME`. The workflow path is `./WORKFLOW.md` by default, and it decides which database the command uses. A workflow file that does not load fails the command, except when only the shape of the `access` block is wrong. `-h` at any depth prints one help page for all commands.

- **`NAME`** is matched without regard to letter case. An unknown name is an error, and nothing changes.
- **`ROLE`** is `viewer`, `operator`, or `admin`.
- **`TIME`** is an RFC 3339 time. The commands print times in that form, in UTC.
- **`TOKEN-ID`** is the `ID` from `token list` or `personal-token list`, never the token. A value that starts with `sortie_sa_` or `sortie_pat_` is refused before anything is sent.
- **`--env-file PATH`** names a `.env` file. A command that reaches a database refuses an empty value or a missing file, because the command could otherwise change accounts in another database. A missing file in `SORTIE_ENV_FILE` only draws a warning.

### First administrator and mode

| Command | Effect |
| --- | --- |
| `setup-link [--base-url URL]` | Issues a [setup link](#the-setup-link) in place of the one before |
| `auth on` | Turns authentication on |
| `auth off` | Turns authentication off |

On a new store, `setup-link` needs a running Sortie with an HTTP port, or a `SORTIE_SETUP_TOKEN` that is still unused. Otherwise the start that brings the port would replace the token. The refused command exits with `1`, prints no link, and leaves the stored token, the audit trail, and an earlier setup file unchanged. On a store with the legacy-trust marker it also works with Sortie stopped.

With Sortie stopped and no other address set, `setup-link` takes the address from `server.host` and `server.port` in the workflow file. It cannot know the flags `--host` and `--port` of the next start, so pass `--base-url` when they differ.

On Linux and macOS, `auth on` works through the host socket or with Sortie stopped. `auth off` works only through the host socket, so it is refused when Sortie is stopped or has no socket. On Windows both need Sortie stopped. Either change applies to the next request, see [Modes](authentication.md#modes).

### Users

| Command | Effect |
| --- | --- |
| `user list` | Lists `NAME`, `ROLE`, and `STATE` |
| `user create --role ROLE NAME` | Adds a user without a password |
| `user set-role --role ROLE NAME` | Changes the role |
| `user disable NAME` | Disables the user for good, and ends their sessions, links, and personal tokens |
| `user invite NAME` | Prints an [invite link](sessions-and-passwords.md#invite-and-reset-links) |
| `user reset NAME` | Prints a reset link |
| `personal-token list NAME` | Lists the user's [personal tokens](api-tokens.md#personal-tokens) |
| `personal-token create --name TOKEN-NAME [--role ROLE] [--expires-at TIME] NAME` | Issues a personal token and prints it |
| `personal-token revoke NAME TOKEN-ID` | Revokes a personal token |

### Service accounts and their tokens

| Command | Effect |
| --- | --- |
| `service-account list` | Lists `NAME`, `ROLE`, `STATE`, `LAST USED`, and `ID`, by which log records name the account |
| `service-account create --role ROLE NAME` | Adds a service account |
| `service-account set-role --role ROLE NAME` | Changes the role |
| `service-account disable NAME` | Disables the account and ends its tokens |
| `token list NAME` | Lists the tokens of the account |
| `token create --name TOKEN-NAME [--role ROLE] [--expires-at TIME] NAME` | Issues a token and prints it |
| `token revoke NAME TOKEN-ID` | Revokes a token |
| `token generate` | Prints a token for a secret of the [`access` block](declarative-access.md#secrets) |

`token generate` takes no argument, reads no workflow file, opens no database, and does not contact Sortie.

### Columns of the lists

| Column | Values |
| --- | --- |
| `ROLE` | The role, or `none` |
| `STATE` of a user | `disabled`, else `invited` until the user has had a way to sign in, else `enabled` |
| `STATE` of a service account | `enabled`, `disabled` |
| `STATE` of a token | `revoked`, else `expired`, else `active` |
| `ROLE CAP` | The role cap, or `none` |
| `EXPIRES`, `LAST USED` | A time, or `never` |
| `CREATED` | A time, or `unknown` when Sortie has no record of it |

## Output and exit status

The exit status is `0` for success, a repeat that changes nothing included, and `1` for every refusal or failure. A missing or unknown command prints the help page to standard error and exits with `1`.

A link or a token stands alone on standard output, so that a script can capture it. Notes go to standard error: how long a link works, the identifier and expiry of a token, and the database. Every command that reaches a database names it there, lists included:

```text
Database: /var/lib/sortie/.sortie.db (a running Sortie uses it)
```

With Sortie stopped, the text in parentheses is `no Sortie is running on it`.

An error is one message that starts with `sortie admin:`. When the output cannot be written, as on a full disk, the command exits with `1` although its change has happened. For a token the message then gives the identifier, so that you can revoke it.

A link works only while Sortie serves its HTTP port. A link that is a path alone needs the address people use in front of it, or `server.public_url`.

Sortie records each change that a command makes in the [audit trail](audit-trail.md) under `host`.

## Refusals

A command meets the same rules as an administrator who uses the API. It prints the message of the API error, without the code. The codes of users, accounts, and tokens are in [api-rules.md](api-rules.md#codes-of-the-identity-routes). These concern the host:

| Code | Cause | What to do |
| --- | --- | --- |
| `setup_required` | No administrator exists, and you run `auth on` or ask for `--role admin` for a user or service account | Create the first administrator with `setup-link` |
| `setup_complete` | `setup-link` while an administrator exists | See [Recovery](#recovery) |
| `invalid_setup_token` | `SORTIE_SETUP_TOKEN` has a wrong form | Correct the value |
| `no_link_address` | Nobody could open the setup link | Start Sortie on a free port first |
| `declared_administrator` | `auth off` while a declared service account is an administrator | See below |

**`setup_required`** holds for every caller, `host` included, so that the check, the first administrator, and the change of the mode always share one transaction.

**`no_link_address`** has these causes:

- On a new store, no HTTP port is served, which is always so with Sortie stopped. `--base-url` does not help, and the stored token stays as it is. Only an unused `SORTIE_SETUP_TOKEN` together with an address does.
- On a store with the legacy-trust marker, neither `--base-url` nor `server.public_url` is set, and there is no port to take the address from.

**`declared_administrator`**: give the account another role or remove its entry, raise `revision`, and restart Sortie. If the file has no `access` block any more, first [declare an empty list](declarative-access.md#removing-an-account) with a `revision` not below the applied one, and restart.

### Refusals about the database

These refusals change nothing:

- **No database at the path.** The message names the path. The command creates none.
- **Another schema.** A command never migrates. If the database is not ready for this release, start this release of Sortie once. If a newer release used it last, run the command of that release.
- **No permission to read the database or to reach the socket.** For the database, the message names the file that cannot be read, which can be a `-wal` or `-shm` file beside it. Run the command as the account that runs Sortie, or as root.
- **Another Sortie uses the database and does not answer commands.** The message names the database and, when it is known, the process. Try again if that Sortie is starting or stopping. Otherwise stop it, run the command, and start it again. When `setup-link` finds a setup file there, the message says to use that instead.
- **The database cannot be locked.** Run the command as the account that runs Sortie, and check that `.sortie/` is a real directory on a disk that supports file locks.
- **Sortie may be running, but the socket gives another error.** The command does not fall back to the database, because it cannot tell whether Sortie runs.

With Sortie stopped, a command takes the [store lock](../storage/stores-and-migrations.md#one-sortie-per-database) while it works.

### A command that does not answer, or is interrupted

A command that talks to a running Sortie has no time limit, because a start can run hooks and call the tracker for minutes before it answers. After 2 seconds it says on standard error that it is still waiting. You can interrupt it.

After an interrupt or a broken connection, a change that was already sent may have happened or may still happen, and the message says so. Repeating the command is safe: it ends in the same state, replaces a link, or is refused. If a repeated `create` of a user or service account says that the name is taken, the first try may have worked. Check with the list command.

`token create` and `personal-token create` are the exceptions, because each repeat issues another token. List the tokens first, and revoke one that you did not receive.

## The host socket

The host socket is a Unix socket on which Sortie serves `sortie admin`, on Linux and macOS. It has mode `0600`. Sortie admits a peer whose effective user is its own or root, and closes any other connection with the warning `host socket refused a caller`.

- It opens early in a start, so a command that connects meanwhile waits for its answer.
- It listens also without an HTTP port, because a command has no other way to a store that a running Sortie holds.
- It never speaks TLS, and the [transport rule](http-server.md#when-a-credential-is-accepted) refuses nothing on it.
- One shutdown ends the socket and the HTTP port, and removes the socket file.

A start replaces a leftover socket file. When the socket cannot be opened, Sortie runs without it and logs `host socket is unavailable` with the reason. `sortie admin` then cannot reach that Sortie until you fix the error and restart. Common causes are:

- Something that is not a socket lies at its path.
- The path is longer than 107 bytes on Linux or 103 bytes on macOS. Move the database to a shorter path. Until then `auth off` is not possible on that store.

Agents and hooks run as the same operating system user as Sortie, so neither the setup file nor the host socket is a boundary against them ([what a local agent can reach](../security.md#a-local-agent)).

### Routes of the host

A request on the socket is made by the principal `host`. It may use the routes of the HTTP port, except the [personal token routes of a signed-in user](authentication.md#roles), and the routes below. When `sortie admin` works on the store itself, the same code answers it, but only for the routes of accounts, tokens, and the host. They connect a command and a Sortie of one release, so they carry no promise of stability, and `openapi.json` omits them. Over the HTTP port any other caller is refused.

| Route | Body | Success | Refusals |
| --- | --- | --- | --- |
| `POST /host/setup-link` | JSON object with optional `token` and `base_url` | `201` with `link`, and with `expires_at` on a store with the legacy-trust marker | `409` `setup_complete`, `400` `invalid_setup_token`, `409` `no_link_address` |
| `POST /host/authentication/on` | none | `204` | `409` `setup_required` |
| `POST /host/authentication/off` | none | `204` | `409` `declared_administrator` |
| `GET /host/users/{id}/tokens` | none | As `GET /api/v1/auth/tokens` | `404` `user_not_found` |
| `POST /host/users/{id}/tokens` | As `POST /api/v1/auth/tokens` | As there | As there, and `404` `user_not_found`, `409` `user_disabled` |
| `POST /host/users/{id}/tokens/{token_id}/revoke` | none | `204` | `404` `user_not_found`, `404` `token_not_found` |

The token routes give no refusal about a session. The identifier of a service account gets `user_not_found`. Listing and revoking work for a disabled user too.

## Files in `.sortie/`

The setup file and the host socket lie in the directory `.sortie/` inside the data directory, which [`server.data_dir`](http-server.md#settings-of-the-server-block) sets. By default that is beside the SQLite database.

| File | Name |
| --- | --- |
| Setup file | `<store name>.setup-token` |
| Host socket | `<store name>.sock` |

`<store name>` is the file name of the SQLite database. With a PostgreSQL store it is the name of the workflow file or of the process-level configuration file. So several Sorties that share a data directory do not collide.

The directory has mode `0700`, holds a `.gitignore` with `*`, and is refused when it is a link. When root creates it for a database of another account, it goes to that account. The access list of the setup file on Windows, and the lock file in the same directory, are described in [stores-and-migrations.md](../storage/stores-and-migrations.md#files-beside-the-database).
