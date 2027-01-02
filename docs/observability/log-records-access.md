# Log records of access: refused callers, setup, and accounts

These log records tell who was refused and why, and what is wrong with the setup, the host socket, or the declared accounts. Access itself is described in [Authentication](../server/authentication.md).

"Level" is D, I, W, or E for `debug`, `info`, `warn`, or `error`. Which records are listed, and which fields the tables leave out, is in [Logging](logging.md#which-records-are-documented).

## Refused requests and failed checks

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `http server serves callers beyond loopback without a credential; ...` | W | At a start, when the server is open to others. | `legacy_trust`, `trust_network` |
| `request host is outside the allowlist` | W | Once per host name. | `host`, `served`, `remedy` |
| `request refused` | D | A request got `401` or `403`. | `method`, `path`, `status`, `code`, `remote_addr` |
| `credential refused over insecure transport` | W | A credential came over plain HTTP. | see [below](#credential-refused-over-insecure-transport) |
| `failed to read authentication state` | E | The store could not be read for a request or an open stream. | `method`, `path`, `error` |
| `failed to serve identity request` | E | A sign-in, or a change of accounts or tokens, failed on the server's side. | `method`, `path`, `error` |
| `failed to record session use`, `failed to record API token use` | W | The last use was not saved. The request is served. | `error` |

- `served` tells whether the request was answered anyway, and `remedy` is the configuration line that lists the host. A host that cannot be parsed counts as the empty name and has no `remedy`. The server records at most 100 names.
- `failed to read authentication state` does not always mean a refusal: a request for an anonymous path whose session cookie cannot be checked is served.
- While Sortie decides from the state that it read at the start, only the first failed read writes `failed to read authentication state`, until a read succeeds. A start that cannot read the state writes it with `error` alone and ends with code 1.

No `info` record repeats a sign-in, a sign-out, or a change of accounts and tokens: the [audit trail](../server/audit-trail.md) is their record.

No record holds a password, a token, a session identifier, or a user name. The name of a service account or a token can appear only where a client wrote it into the path of a request. A token in a path is masked.

## Credential refused over insecure transport

| Attribute | Value |
| --- | --- |
| `peer` | Address that connected to Sortie |
| `listed` | Whether `server.trusted_proxies` holds it |
| `x_forwarded_proto`, `forwarded` | What the header reported: `https`, `http`, `none`, or `other`, for an unlisted peer too |
| `credential` | `api_token`, `session_cookie`, `password`, or `single_use_token` |
| `token_id` | The ID that `sortie admin token list NAME` or `sortie admin personal-token list NAME` prints. Only when the request had exactly one Sortie token and it is valid |
| `remedy` | What to change |

The record is written after the answer, at most once a second. A refusal with the same facts and the same credential as the last record writes none for a minute. `request refused` has what this limit drops. The record holds no text of a credential or a header, and no digest.

The lookup of `token_id` counts as no use of the token and takes at most 1 second. If it fails, the attribute is missing.

`remedy` is for the case that the request came from your own proxy:

- **The peer is not listed.** Add its network to `server.trusted_proxies` and restart Sortie. For a loopback or private peer on a network of the host, the text holds the range. For a peer that is not loopback it adds that in Kubernetes the pod range of the cluster goes there. Without a range, it says that a single address stops matching when the proxy moves. If the peer reported nothing, the proxy also has to send `X-Forwarded-Proto: https`. If it reported something else, credentials have to go to the HTTPS address of the proxy.
- **The peer is listed and reports nothing.** Let the proxy send `X-Forwarded-Proto: https` with each request it got over HTTPS. Any other client has to use HTTPS.
- **The peer is listed and reports something else.** Send credentials to the HTTPS address of the proxy, and let it pass on the scheme that the client used.

Add a range only when the peer is your proxy: see [HTTP server](../server/http-server.md). Sortie does not revoke the refused token, which may have crossed the network in clear text.

## Setup and the host socket

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `no administrator exists; ...` | I | The setup file was written. | `setup_file`, `setup_page` |
| `SORTIE_SETUP_TOKEN has no effect here, because the store predates authentication`, `SORTIE_SETUP_TOKEN has no effect here, because Sortie serves no HTTP port` | W | The variable is not used. | none |
| `SORTIE_SETUP_TOKEN was used before; generated another setup token` | W | The value was spent at an earlier start. | none |
| `failed to write the setup file; ...` | W | Sortie goes on without the file. | `setup_file`, `error` |
| `failed to remove the setup file` | W | The file stays. | `setup_file`, `error` |
| `failed to prepare setup` | E | The start ends with code 1. | `error` |
| `host socket listening` | I | `sortie admin` can reach this Sortie. | `socket` |
| `host socket is unavailable; ...` | W | The socket could not be opened. Not written on Windows. | `socket`, `error` |
| `host socket refused a caller` | W | Another account connected. | `uid` or `error` |

`setup_page` ends before the `#`, so the record holds no token. Without a host socket, as on Windows, the messages do not mention `sortie admin setup-link`. The setup link that a start shows on a terminal goes to standard error and is not a record.

## The `access` declaration

Each start compares the [`access` block](../server/declarative-access.md) with the store. `setting` is the key path of the entry. None of these records holds the name of a service account or token, a token, or a hash.

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `access declaration applied` | I | Something changed. | `revision`, and a count under the name of each audit action |
| `access declaration is older than the applied one and was not applied; ...` | W | `access.revision` is lower than the applied one. | `revision`, `applied_revision` |
| `declared token value was refused because its token has ended; ...` | W | Per refused value, at each start that applies the block. | `setting`, `token_id`, `ended_at`, `kept_token_ids` |
| `declared service account has tokens that were issued by hand; ...` | W | Per account, while such a token is live. | `setting`, `principal_id`, `token_ids` |
| `configuration has no access block, and declared service accounts stay enabled; ...` | W | The block is gone, but an account from it is enabled. | `principal_ids` |
| `no administrator remains and authentication stays on; ...` | E | At each start without an administrator while authentication is on. | `error` |
| `failed to apply the access declaration` | E | The start ends with code 1. | `error` |

`kept_token_ids` holds the tokens that stay because the value was refused. When a secret cannot be used, `error` names the key path of each faulty entry with its variable or file, and no value.
