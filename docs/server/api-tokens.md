# API tokens of service accounts and users

An API token is the credential of a program: a script, a CI job, or a metrics scraper. A token belongs to a service account or to a user. Tokens of a service account do not depend on a person, so automation goes on when somebody leaves. A personal token acts in the name of its user and ends with that user's account.

A client sends its token in a header, on any route, the event stream and `/metrics` included. Sortie accepts no credential in a query string:

```bash
curl -H "Authorization: Bearer $TOKEN" http://127.0.0.1:7678/api/v1/state
```

From another machine the client needs HTTPS or another [transport on which Sortie accepts a credential](http-server.md#when-a-credential-is-accepted). How Sortie recognizes a token in the header, and how it answers a wrong one, is described in [authentication.md](authentication.md#the-authorization-header). Tokens declared in the workflow file have additional rules in [declarative-access.md](declarative-access.md).

## Service accounts

A service account has a name and a role, and no password. It follows the rules of a user for names, roles, and disabling. It may have the name of a user, but not of another service account.

An administrator manages service accounts and their tokens in the dashboard or through the API. Whoever controls the host does so with [`sortie admin`](admin-commands.md#service-accounts-and-their-tokens), also while authentication is off or Sortie is stopped.

Disabling a service account ends its tokens and keeps its name taken. Only an [`access` block](declarative-access.md) that names the account enables it again, and the old tokens stay ended.

### Issue a token for a program

Create the account, then issue a token for it:

```bash
sortie admin service-account create --role viewer prometheus
sortie admin token create --name scrape prometheus
```

The second command prints the token alone on standard output. Put it in the secret store of the client at once, because Sortie never shows it again.

## Personal tokens

Every user, with any role or none, creates, lists, and revokes their own tokens under `/api/v1/auth/tokens`. These routes [need a session](authentication.md#roles), and an API token is refused there. The owner of the new token comes from the session, never from the request.

The audit trail and `caller.user_name` in `GET /api/v1/state` name the user for a request with a personal token.

### Create one through the API

Sign in, create the token, and sign out:

```bash
curl -i -c cookies.txt -H 'Content-Type: application/json' \
  -d '{"name":"ada","password":"<password>"}' \
  http://127.0.0.1:7678/api/v1/auth/sign-in

curl -i -b cookies.txt -H 'Origin: http://127.0.0.1:7678' -H 'Content-Type: application/json' \
  -d '{"name":"laptop","role":"viewer"}' \
  http://127.0.0.1:7678/api/v1/auth/tokens

curl -i -X POST -b cookies.txt -H 'Origin: http://127.0.0.1:7678' \
  http://127.0.0.1:7678/api/v1/auth/sign-out

rm cookies.txt
```

The session cookie authenticates the last two requests, and both change something. So each needs an `Origin` header with the scheme, host, and port that you call, or it gets [`origin_required`](authentication.md#origin_required). The token is in the member `token` of the second answer.

### A session that ends meanwhile

A token that a user asks for in a session MUST be stored only while that session exists, which the storing transaction checks. So a reset, a disable, or a sign-out that commits while the request runs leaves no new token behind.

When the session is what is missing, the answer is `401` `authentication_required` and keeps the cookie. In the browser that used a reset link, that cookie already belongs to the new session.

### Create one on the host

Whoever controls the host manages the tokens of any user:

```bash
sortie admin personal-token create --name laptop ada
```

The token shows in the user's own list. The audit trail records its creation under `host`.

## Form of a token

| Part | Service account | User |
| --- | --- | --- |
| Type prefix and separator | `sortie_sa_` | `sortie_pat_` |
| Random part | 40 lowercase hexadecimal digits (20 random bytes) | the same |
| Checksum | 8 lowercase hexadecimal digits | the same |
| Length | 58 characters | 59 characters |
| Pattern for a secret scanner | `sortie_sa_[0-9a-f]{48}` | `sortie_pat_[0-9a-f]{48}` |

The checksum is the CRC-32 (IEEE, as in gzip) of the ASCII characters before it, the type prefix included. It is written with the most significant digit first and padded with zeros. With this layout, a tool outside Sortie can check and make a token. Examples:

| Token without checksum | Checksum |
| --- | --- |
| `sortie_sa_0123456789abcdef0123456789abcdef01234567` | `dce7f282` |
| `sortie_pat_0123456789abcdef0123456789abcdef01234567` | `ce061f0f` |

A value that starts with a type prefix and `_`, but has another length, another character, or a wrong checksum, is malformed. Sortie refuses it without a read of the store.

One list of type prefixes MUST serve recognition in a request and masking in log records. Otherwise Sortie could recognize a prefix and leave it unmasked. A new kind of owner gets a type prefix of its own.

### What the store keeps

The store keeps the SHA-256 hash of the whole token and a public identifier that is not derived from the token. The identifier is what the lists show, and what revoking takes. Sortie shows the token once, in the answer that creates it. If that answer does not reach you, the token can still exist: find it in the list and revoke it.

The lists hold revoked and expired tokens too, so you can see why a client gets `401`.

## Name, role cap, and expiry

- **Name.** Required. It follows the name rule of accounts. Several tokens of one owner may share a name, so a replacement can carry the name of the token it replaces.
- **Role cap** (`--role`, or `role` in the API). Optional. It limits what the token may do.
- **Expiry** (`--expires-at`, or `expires_at`). Optional: an RFC 3339 time later than now and before the year 10000 in UTC, such as `2027-06-30T00:00:00Z`. For a new token the dashboard proposes 90 days. Its list of service accounts marks an enabled account whose next token expires within 7 days or whose last working token has expired.

An owner may have several tokens. Leave a flag or member out for no cap or no expiry. An empty value is refused, so an unset variable in a script does not issue a token with more rights or a longer life than you meant.

### What a token may do

On every request a token grants the lower of its role cap and the current role of its owner. Without a cap it grants the role of the owner. So a changed role applies to the next request: a lower one narrows every token of the owner, and a role that is raised again restores the grant up to the cap.

The kinds of owner differ when a token is created:

- **Service account:** a cap above the role of the account is accepted and raises nothing.
- **User:** a cap above the current role of the user MUST be refused with `400` `invalid_role`, whoever creates the token. A user without a role gets only a token without a cap, which grants nothing until the user has a role.

A role set by an `access` block never raises what a token issued by hand grants, see [accounts made by hand](declarative-access.md#accounts-made-by-hand).

A token that grants `admin` can issue service account tokens without a cap or an expiry. So its own expiry does not bound what its holder can do.

## Last use

Every request on which Sortie reads a valid token is a use. That includes:

- a request refused for its role,
- a request that opens the event stream, and each [check of the open stream](event-stream.md#access-while-the-stream-is-open),
- a scrape of `/metrics` while authentication is off.

These are no use, because Sortie does not look the token up to decide them: a request refused with `insecure_transport` or `cross_origin_request_rejected`, a scrape that `server.metrics_anonymous` serves, and a request to another [anonymous path](authentication.md#anonymous-paths). The header `Sortie-Automatic` plays no part.

Sortie writes the last use of a token only when the stored one is 1 minute old or older. The write belongs to the decision about the request, which has [a limit of 1 second](authentication.md#when-the-store-cannot-be-read). When it fails, Sortie logs the warning `failed to record API token use` and serves the request.

The last use of a service account is the latest one over all its tokens, revoked and expired ones included. So it survives the replacement of a token.

## What ends a token

The next request on which Sortie reads an ended token gets `401`. A token ends when:

- somebody revokes it,
- its expiry passes,
- its owner is disabled,
- for a personal token, [a link replaces the password](sessions-and-passwords.md#using-a-link) of the user,
- for a declared token, the [`access` block stops carrying its value](declarative-access.md#what-ends-a-declared-token).

Issuing a link, signing out, and the end of a session end no token.

Revoking a revoked token succeeds and leaves no audit event. Revoking an identifier that the account does not have gets `404` `token_not_found`, also when it belongs to another owner, so that a mistyped identifier cannot pass for a revocation.

Revoking takes the identifier, never the token, because a proxy in front of Sortie can keep the path of a request.

## Check clients before you turn authentication on

Give each script its token while Sortie still serves callers without a credential. Then run `sortie admin token list NAME`. A time under `LAST USED` shows that the client sends its token, and `never` shows that Sortie has recorded no use. A client that sends its token over a transport Sortie does not accept is refused, and stays at `never`.

A client with a valid token and a high enough role sees no difference when authentication turns on. For a scraper that `server.metrics_anonymous` serves, `LAST USED` says nothing, because Sortie does not read its token.

## Replace or retire a token

1. Issue a second token for the same account. In the dashboard, Replace on the first token fills in its name, its role cap but no more than the present role of the account, and its length of validity. A length that the form does not offer becomes a last day, which counts to its end.
2. Deploy it to the client.
3. Wait until its `LAST USED` shows a time.
4. Revoke the first token.

To retire a program, disable its service account. Change a [declared account](declarative-access.md#change-the-block-or-a-secret) in the `access` block instead.

A scraper that `server.metrics_anonymous` serves needs no token. Remove the token from its configuration, and revoke it when no other client uses it.

## When a token leaks

Revoke it at once. Revoking is enough for a token that has never granted `admin`.

The holder of a token that granted `admin` can have gained access that outlives it, whether it is a personal token or one of a service account:

- **Accounts.** The holder can add users, service accounts, and service account tokens, and can change roles.
- **Links.** The holder can issue an invite or reset link for any enabled user. Whoever opens it signs in as that user and can create personal tokens. An unused link works for 24 hours. It belongs to the user it is for, so it survives the end of the token and of the account that issued it.

Run the steps below with [`sortie admin`](admin-commands.md) on the host, because your own account can be among those taken over:

1. Revoke the token.
2. Let only trusted addresses reach Sortie until the last step is done, for example at the proxy or the firewall. Until then the holder can use a stolen session of an administrator to regain access.
3. Disable every user and service account that you do not recognize.
4. Check the role of every other user and service account, and restore each one that you did not set.
5. Revoke every service account token that you do not recognize. Compare the time under `CREATED`, because the holder can give a token the name of an existing one.
6. Issue a new reset link for every enabled user, the administrators and yourself included. This ends the unused link of each user at once. Skip nobody: no list shows who has an unused link.
7. Have every user open the new link and set a password, the administrators first. Until then the user's sessions and personal tokens go on, also those of the holder. If a new link is refused, the holder may have replaced it: start again at step 6. Disable a user who no longer needs access.
8. List users, service accounts, and tokens again, and repeat the steps if something has changed that you did not do.

Issue a new token to the client, and let users create their personal tokens again.
