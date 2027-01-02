# Sessions, passwords, and invite and reset links

A person signs in to Sortie with a name and a password, and the browser then holds a session in a cookie. Sortie keeps the sessions in its store, so that it can end one at once, for example when a user is disabled. No route lets an administrator set or read the password of another person. An administrator issues a single-use link, and whoever opens it sets the password.

This page describes the session, its cookie, sign-in, passwords, and the links. Related subjects have their own pages:

- What a caller may do, and how Sortie answers a cookie that is no longer good: [authentication.md](authentication.md)
- Sign-in through an identity provider, which ends in the same kind of session: [external-sign-in.md](external-sign-in.md)
- Credentials of scripts: [api-tokens.md](api-tokens.md)
- The link that creates the first administrator: [admin-commands.md](admin-commands.md)
- What the dashboard does during a session: [dashboard-access.md](dashboard-access.md)

## Browser sessions

A session starts with a sign-in or with the exchange of a setup, invite, or reset link. Each start creates a new random identifier of at least 128 bits, and the store keeps only its SHA-256 hash.

- When the browser already holds a live session, the new session replaces it in the same transaction, also when it belonged to another user.
- The same transaction deletes the sessions of all users that are past their 7 days, so no background job removes them.

### When a session ends

A session ends 12 hours after its last use or 7 days after it started, whichever comes first. It ends earlier when one of these happens:

- The person signs out.
- The user is disabled.
- The user's password is set with an invite or reset link.
- A new session starts in the same browser.

Failed sign-ins and the wait after them end no session. Turning authentication on or off ends none either.

The first request after the end gets `401`, and the answer clears the cookie. An [anonymous path](authentication.md#anonymous-paths) is served, and its answer clears the cookie too. See [a session cookie that is no longer good](authentication.md#a-session-cookie-that-is-no-longer-good).

### What extends a session

Only actions of a person extend a session, so a dashboard that is merely left open signs the person out. Every request with a live session is a use, one that is refused for its role included, except these:

- A request that carries the header `Sortie-Automatic`, with any value, an empty or repeated one included.
- A request to `GET /api/v1/events`, because the browser opens the stream again by itself and cannot send the header there. A [check of an open stream](event-stream.md#access-while-the-stream-is-open) is no use either.
- A request refused with `origin_required`, `cross_origin_request_rejected`, or `insecure_transport`.
- A request that also carries a Sortie API token, because the token decides and Sortie does not read the cookie.
- A request to an [anonymous path](authentication.md#anonymous-paths), `/metrics` included while it is anonymous.

A person who only watches for 12 hours therefore signs in again. Which requests the dashboard marks is described in [dashboard-access.md](dashboard-access.md#requests-that-no-person-caused).

`Sortie-Automatic` MUST NOT grant anything or change an answer. Sortie reads it only to decide whether to record the use of a live session. Without a session cookie it has no effect, so a request with an API token counts as a use of that token with or without the header.

### How a use is recorded

Sortie writes the last use only when the stored one is 5 minutes old or older. A session can therefore end up to 5 minutes early and never late, and it costs at most 12 writes an hour.

The write belongs to the decision about the request, whose store calls share [a limit of 1 second](authentication.md#when-the-store-cannot-be-read). When only this write fails, Sortie logs the warning `failed to record session use` and serves the request.

## The session cookie

The connection of the browser decides the form of the cookie:

| Connection | Name | `Secure` |
| --- | --- | --- |
| HTTPS: a listed proxy reports `https`, or the request came over Sortie's own TLS and no listed proxy reports another scheme | `__Host-sortie_session_<port>` | yes |
| Any other connection on which Sortie [accepts a credential](http-server.md#when-a-credential-is-accepted): plain HTTP with a loopback `Host`, or `server.allow_insecure_transport` | `sortie_session_<port>` | no |

Both forms have `Path=/`, `HttpOnly`, and `SameSite=Strict`, and no `Domain`. They carry no expiry, so a browser drops the cookie when it closes. To clear the cookie, Sortie sends the same name and attributes with an empty value and `Max-Age=0`.

`<port>` is the port in the `Host` header. Without a number up to 65535 there, it is `443` for the `Secure` form and `80` for the other. It is the port in the browser's address, not the port Sortie listens on. A browser sends the cookies of a host to every port of that host, so several Sorties on one machine need distinct names. Containers published on different ports can all listen on the same port inside.

Sortie neither reads nor clears a cookie of another form or port. On a connection where it accepts no credential, it sets and clears no session cookie.

## Sign-in

`POST /api/v1/auth/sign-in` takes `name` and `password`. Letter case does not distinguish names.

Every refused sign-in gets `401` `sign_in_refused` with the same body and headers, so the answer does not show whether an account exists. The possible reasons are a malformed or unknown name, a wrong password, a disabled user, a user without a password, and an account that has to wait. Sortie never answers `429`, and this `401` has no `Retry-After`, because either would show that the account exists.

Each sign-in that Sortie checks computes exactly one password hash. Without an account, or while the account waits, the hash is compared with a fixed value that no password matches. Only an account that is not waiting also costs a write, which counts the try.

A session MUST start only while the user is enabled and the checked password is still the stored one. The transaction that stores the session checks both. So a sign-in that overlaps a reset or a disable gets `401` `sign_in_refused`, and nobody gets a session with the old password that outlives the reset.

### The wait after failed sign-ins

Failed sign-ins in a row make the account wait:

| Failures in a row | Wait after the last one |
| --- | --- |
| 1 or 2 | none |
| 3 | 1 second |
| 4 to 11 | twice the wait before, up to 256 seconds |
| 12 or more | 5 minutes |

- During a wait Sortie refuses the right password too. A try during a wait is not counted and does not extend it.
- A try is counted before its password is checked, so guesses sent at the same time cannot share one count.
- A successful sign-in clears the count, and so does setting the password with a link.
- When the clock steps back, so that the last failure lies in the future, the account does not wait.

Failures never disable an account. NIST SP 800-63B-4 asks for that after at most 100 failures, but then a stranger could disable any account whose name they know. A stranger can still keep an account waiting. The way out is a reset link, which works during a wait.

Sortie counts failures for accounts only. Counters for unknown names would let a stranger fill the store.

### When too many hashes run

A password hash takes 19 MiB of memory, so at most 2 run at once in the process, for sign-ins and exchanges together. A request waits for its turn up to 5 seconds, or until its client leaves. After that it gets `503` `sign_in_busy` with `Retry-After: 5`, no failure is counted, and a link stays usable. No store transaction is open while a hash runs.

### Sign-out

`POST /api/v1/auth/sign-out` ends the session of the cookie on the request, records the caller in the [audit trail](audit-trail.md), and clears the cookie. When Sortie cannot end the session, it answers `503` `authentication_unavailable` and keeps the cookie, because the session still works.

A sign-out with an API token ends the session of a cookie in the same request and changes nothing else. The token keeps working.

## Passwords

A new password MUST have 15 to 256 characters, counted as Unicode code points after NFC normalization. Sortie trims and cuts nothing, and has no rule about which characters a password needs. The length is checked only when a password is set, so a later change of the limits locks nobody out.

Sortie normalizes a password to NFC when it is set and when it is checked. The same password typed on two keyboards can differ in bytes, and matches this way.

### How a password is stored

A password MUST be hashed with argon2id, at or above the current minimum that OWASP recommends:

| Parameter | Value |
| --- | --- |
| Memory | 19456 KiB |
| Passes | 2 |
| Lanes | 1 |
| Salt | 16 random bytes |
| Tag | 32 bytes |

The stored form is `$argon2id$v=19$m=19456,t=2,p=1$<salt>$<tag>`, with salt and tag in standard base64 without padding. Sortie reads only this exact form. Any other value is an error, not a wrong password: it never reaches the hash function, and the sign-in gets `503` `authentication_unavailable`. A release that raises the parameters has to keep reading this form, or its users cannot sign in. Tags are compared in constant time.

## Invite and reset links

An administrator issues a link for one user in the dashboard or with `POST /api/v1/users/{id}/invite` or `/reset`. On the host, [`sortie admin user invite` and `user reset`](admin-commands.md#users) do the same. An invite is meant for a user who has no password yet, and a reset for one who lost it. Both do the same when they are used, and the audit trail records which one it was.

- **Life.** A link works once and for 24 hours. A new link of either kind replaces the unused one of that user.
- **Issuing changes nothing else.** The old password, the sessions, and the tokens last until the link is used.
- **Sortie does not send the link**, and no recovery goes through email. Give it to the person over a channel you trust, because whoever holds it can set the password.
- **A disabled user** gets no link, and the unused link of a user ends when the user is disabled.

### The address of a link

A link is `/ui/invite#<token>` or `/ui/reset#<token>`. The part after `#` is the token and nothing else. A browser does not send that part, so no request line and no log holds it.

With [`server.public_url`](http-server.md#public-url) set, the scheme and host of that URL, port included, stand before the path. Without the key the link is the path alone. The dashboard puts the address it was opened at in front of it, and with a link from the API or `sortie admin` you put the address people use there. The server never builds a link from the `Host` header, because the address an administrator uses can be useless to the invited person, so set the key when you open the dashboard under such an address.

### Using a link

In a browser the link shows the user's name and asks for a new password. A program sends `token` and `password` to `POST /api/v1/auth/exchange`, without `name`. In one transaction a successful exchange:

1. spends the link,
2. sets the password and clears the count of failed sign-ins,
3. ends the sessions of the user,
4. revokes every [personal API token](api-tokens.md#what-ends-a-token) of the user, if the link replaced a password.

Whoever knew the old password may have created a token, so an invite to a user who already has a password revokes them too. A link that sets the first password revokes none: nobody could sign in as that user before, so only the host can have created a token.

After the transaction Sortie starts a session. A program reads from the answer whether the link still works:

| Answer to an invite or reset link | Password | Link |
| --- | --- | --- |
| `204` | Set, and a session started | Spent |
| `400` `invalid_body`, for example because `name` was sent | Unchanged | Still works |
| `400` `invalid_password_length` | Unchanged | Still works |
| `401` `link_not_valid` | Unchanged | Used, replaced, expired, or unknown |
| `503` `sign_in_busy` | Unchanged | Still works |
| `503` `authentication_unavailable` | May be set | May be spent. Send the exchange again: it sets the password or answers `401` |
| `500` `session_not_started` | Set | Spent. Sign in with the new password |

Of several exchanges of one link at the same time, one succeeds and the others get `401`. The wait after failed sign-ins does not apply to an exchange, because a token of at least 128 random bits cannot be guessed. Sortie looks the token up first, so an unknown one costs a single read and no hash.

The same route takes a setup link, which also needs `name`. See [the setup link](admin-commands.md#the-setup-link).

### Whose link it is

A page finds out whose link it holds before the person types anything. It sends the exchange with an empty `password`. For an unused invite or reset link the answer is `400` `invalid_password_length` with the user's name in `error.user_name`. That request spends nothing, computes no hash, and leaves no audit event.

The name reaches only a caller that holds a valid token. An unknown token gets `401` and no name. A setup link has no user to name. The checks of origin, transport, and content type come first, so no name goes over a transport that Sortie refuses or to a page of another origin. No log record carries the name. When the name cannot be read, the answer is `503` `authentication_unavailable`.
