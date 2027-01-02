# HTTP server: the `server` block, TLS, and reverse proxies

Sortie has an embedded HTTP server. It serves the dashboard under `/ui/`, the JSON API, the health probes, and the Prometheus metrics, all on one port. Orchestration is correct without it: when it does not listen, issues are still dispatched, but probes, metrics, and the dashboard are missing.

This page describes the settings of the `server` block, how the port is opened, and over which transport Sortie accepts a credential. Who may call a route is described in [authentication.md](authentication.md).

## Settings of the `server` block

The keys stand in the front matter of the workflow file. No `SORTIE_*` variable overrides a `server` key. A change of any key applies after a restart.

| Key | Type | Default | Values | Effect |
| --- | --- | --- | --- | --- |
| `server.port` | integer | `7678` | `0` to `65535` | Port of the HTTP listener. `0` opens none. |
| `server.host` | string | `127.0.0.1` | An IP address, no host name | Address the listener binds to. |
| `server.public_url` | string | not set | Absolute `http` or `https` URL with a host | Address people use to reach Sortie. See [Public URL](#public-url). |
| `server.allowed_hosts` | list of strings | not set | Host names without scheme, port, or path | Adds names to the [`Host` allowlist](authentication.md#host-allowlist). |
| `server.trust_network` | boolean | `false` | | While authentication is off, serves [callers without a credential](authentication.md#callers-without-a-credential) as `operator`. |
| `server.trusted_proxies` | list of strings | empty | IP addresses or CIDR ranges, without a zone | Proxies whose report of the scheme is believed. See [Reverse proxies](#https-from-a-reverse-proxy). |
| `server.tls.cert_file` | path | not set | Set together with `key_file` | Certificate for [native TLS](#https-from-sortie). |
| `server.tls.key_file` | path | not set | Set together with `cert_file` | Private key for native TLS. |
| `server.allow_insecure_transport` | boolean | `false` | | Accepts a credential over [every transport](#when-a-credential-is-accepted). |
| `server.metrics_anonymous` | boolean | `false` | | Serves [`/metrics`](authentication.md#access-to-metrics) without a credential. |
| `server.data_dir` | path | directory of the SQLite store | Process-level configuration only | Directory that holds `.sortie/` with the [setup file and the host socket](admin-commands.md). |

With a PostgreSQL store, `server.data_dir` defaults to the directory of the workflow file or of the process-level configuration file. It supports `$VAR` and `~`.

### How the values are read

- **Flags.** `--port` and `--host` win over `server.port` and `server.host`. The other keys have no flag.
- **`null`.** For `server.port` and `server.host`, `null` is an error. For every other key, and for `server.tls` as a whole, it means "not set".
- **`$VAR`.** References are replaced in strings. The result is still a string, so a reference is refused for `server.port` and for the boolean keys.
- **An empty `server.allowed_hosts` list counts as set.** This matters for a store that is [older than authentication](authentication.md#host-allowlist).
- **Proxy ranges.** An address becomes a range of one address, and a range loses its host bits: `10.0.0.5/8` is `10.0.0.0/8`. An IPv4 range in IPv4-mapped form, such as `::ffff:10.42.0.0/112`, counts as the IPv4 range.
- **TLS paths.** A leading `~` is expanded, and a relative path starts at the directory of the workflow file.
- **Unknown keys.** Neither a start nor `sortie validate` reports an unknown key under `server`, or a `server` value that is not a map. A misspelled key has no effect.

### Wrong values

`sortie validate` reports a wrong value as an error on `config.server.<key>` and exits `1`. It checks `server.port` and `server.host` also when a flag would override them at the start. It does not open the TLS files.

| Message | Cause |
| --- | --- |
| `invalid server.port value ...` | Not an integer from `0` to `65535` |
| `invalid server.host value ...` | Not an IP address |
| `server.<key>: expected boolean, got <type>` | A string such as `"true"` or a `$VAR` reference |
| `server.allowed_hosts: expected list, got <type>` | Not a list |
| `server.allowed_hosts[<i>]: expected a host name without scheme, port, or path` | The element is no string, holds a `:`, or is no host name |
| `server.public_url: expected an absolute http or https URL with a host` | Another form, an empty string included |
| `server.trusted_proxies: expected list, got <type>` | Not a list |
| `server.trusted_proxies[<i>]: expected an IP address or a CIDR range without a zone` | A host name, a port, a zone, an empty string, or no string |
| `server.tls: expected map, got <type>` | Not a map |
| `server.tls.<key>: must be set together with server.tls.<other key>` | Only one path is set; the error is on the absent key |
| `server.tls.<key>: expected string, got <type>` | Not a string |
| `server.tls.<key>: expected a file path, got an empty string` | Empty, as from an unset variable |
| `server.data_dir: belongs to the process-level configuration and is not accepted in a workflow file` | The workflow file sets the key |

At a start, a wrong port or host logs `server port configuration error` or `server host configuration error`, and Sortie exits `1`. A flag for that key keeps the wrong value from being read. Every other wrong value fails the load of the workflow file, so the start prints the error and exits `1`.

A reload of a file with a wrong value of these other keys fails, and Sortie keeps the previous configuration. A reload does not check `server.port` and `server.host`, so a wrong value there shows at the next start.

### Public URL

Sortie uses only the scheme and the host of `server.public_url`, port included, and ignores a path. Its host name joins the `Host` allowlist. Setup, invite, and reset links start with it.

How a link reads without the key is described under [the address of a link](sessions-and-passwords.md#the-address-of-a-link) for an invite or reset link, and under [the setup link](admin-commands.md#the-setup-link) for a setup link.

## Opening the port

The server listens on `127.0.0.1:7678` without any setting. A container usually needs `--host 0.0.0.0`, because its loopback interface cannot be reached from outside. Before you bind to another address than loopback, read [who is served without a credential](authentication.md#callers-without-a-credential).

What happens when the port is in use depends on who chose it:

- **Nobody did**: neither `--port` nor `server.port` is set. Sortie logs the warning `http server listen failed; running without HTTP server` and goes on without the port. There are no probes, no metrics, and no dashboard.
- **The operator did**, even with the value `7678`. Sortie logs the error `http server listen failed` and exits `1`.

Sortie never picks another port by itself. Any other failure to bind, such as an address that the machine does not have, is handled the same way.

Port `0` opens no HTTP port. On Linux and macOS Sortie still listens on the [host socket](admin-commands.md) for `sortie admin`. `sortie --dry-run` opens neither.

The start logs `http server listening` with the address, the transport, and the settings that change who is served ([log records](../observability/log-records-service.md#http-server)).

One shutdown ends the port and the host socket. What the probes answer meanwhile, and how long open requests have, is described in [health-checks.md](../observability/health-checks.md#probes-during-a-stop).

### Timeouts

Reading the headers, reading the whole request, and writing the answer may take 10 seconds each. An idle connection is closed after 60 seconds. The write limit does not apply to the [event stream](event-stream.md#slow-clients-and-shutdown), which has a limit for each frame. For the [operator actions](api-rules.md#retry-check-and-acknowledge) that wait for the orchestrator, it starts again when the orchestrator has answered.

## When a credential is accepted

Sortie accepts a credential only over a transport that protects it. A credential here is an API token, a session cookie, the password of a sign-in, or the token of a setup, invite, or reset link. A request without a credential is not affected by this rule.

Sortie decides per request, never from the address it listens on, in this order:

1. The peer is listed in `server.trusted_proxies` and reports `https`: accepted.
2. The peer is listed and reports anything else: refused, also over Sortie's own TLS and with a loopback `Host`. `server.allow_insecure_transport: true` accepts it.
3. The peer is not listed, or reports nothing: accepted when the connection is Sortie's own TLS, when the `Host` names loopback, or when `server.allow_insecure_transport` is `true`. Otherwise refused.

A `Host` names loopback when it is `localhost`, an address in `127.0.0.0/8`, also in IPv4-mapped form such as `[::ffff:127.0.0.1]`, or `::1`. An empty or malformed `Host` does not. Sortie tests the `Host` and not the peer address, because the rule protects the sender and the `Host` says where the sender connected. A container whose port is published on the host's loopback sees the bridge gateway as its peer.

Requests on the host socket are never refused by this rule.

### What a proxy reports

A peer reports `https` when it sends `X-Forwarded-Proto`, `Forwarded` with a `proto` parameter, or both, and every value in them is `https` in any letter case. Values that differ, another scheme, and a malformed `Forwarded` header count as "anything else".

Sortie ignores these headers from a peer that is not listed. The list vouches for the scheme alone. It never gives a role and never names a person. Identities that a proxy states have [a list of their own](external-sign-in.md#proxy-assertion).

### The refusal

A refused request gets `403` with the code `insecure_transport`, and never a redirect. The message says what to change and points to the log. It does not carry the peer address.

- **Valid and invalid credentials get the same answer**, because Sortie looks up neither. A refused sign-in counts no failure, a refused link stays usable, and a session cookie is neither set nor cleared.
- **The body of a refused sign-in or link exchange is not read.** A `POST` there always carries a credential, so it is refused whatever it holds.
- **The probes, `/`, and the dashboard files take no credential.** They are served as if the request had none. So is a scrape of `/metrics` that `server.metrics_anonymous` serves.

The refusal comes after the secret has crossed the network. So before the dashboard sends a password or a link token over plain HTTP from another machine, it tests the transport with an exchange that holds an empty token ([credentials and links](dashboard-access.md#credentials-and-links)). Only an answer of `401` `link_not_valid` shows that the rule let the request pass. This protects against somebody who only listens, not against somebody who can change the traffic.

### Find out why a credential was refused

A refusal logs the warning `credential refused over insecure transport`. It names the address that connected, what the proxy headers reported, the kind of credential, and what to change. Its attributes, and how often it is written, are described with the [log records](../observability/log-records-access.md#credential-refused-over-insecure-transport). With the log level `debug`, each `request refused` record names the connection as `remote_addr`.

Sortie looks up the ID of a refused API token only after the answer is sent, so neither the answer nor its timing tells whether the token is valid.

Add a range only when `peer` is your proxy. Sortie does not revoke a refused token, because it cannot tell clear text from a TLS proxy that is not listed yet. The token may have crossed the network in clear text, so decide whether to [replace it](api-tokens.md). A record without `token_id` does not prove that no valid token was exposed.

## HTTPS from Sortie

With both files set, the HTTP port speaks TLS alone and offers HTTP/2 and HTTP/1.1. Plain HTTP on it reaches no route. The host socket never speaks TLS.

```yaml
server:
  host: "0.0.0.0"
  public_url: https://sortie.example.com:7678
  tls:
    cert_file: /etc/sortie/tls/tls.crt
    key_file: /etc/sortie/tls/tls.key
```

This is an excerpt of the front matter. Set `server.public_url` to a name that the certificate holds.

### Renewal and broken files

Sortie reads both files when the port is open and again once a minute. It serves a changed pair to new connections as soon as it parses and the key matches. Open connections are not affected, and no restart or signal is needed.

- **New files that cannot be loaded**: Sortie goes on serving the pair it loaded before.
- **No usable pair at the start**: Sortie starts, and every TLS handshake fails until both files load. It never falls back to plain HTTP.
- **An expired certificate** is served.

No state of the files ends a start, stops dispatch, or changes the answer of `/readyz`. But a probe over HTTPS fails while there is no certificate to serve.

### Log records and the certificate warning

Each load of a changed pair, each distinct error of a load, and a certificate near or past its end leave a log record. The records are listed with the [log records of the service](../observability/log-records-service.md#tls-certificate).

A failed handshake is logged at the level `debug`, because a TCP health check causes one each time it connects.

Files that do not load and a certificate near its end also raise the attention item `tls_certificate`. Its warning time and its wording are described in [attention.md](../observability/attention.md#tls-certificate).

### Limits

- A container that mounts the two files one by one can keep the old files after a renewal, until it restarts. The attention item names this cause.
- In Kubernetes, native TLS needs `scheme: HTTPS` on every probe. Such a probe fails while no pair is loaded, so the kubelet then restarts the pod.

## HTTPS from a reverse proxy

A proxy that serves HTTPS in front of Sortie has to do the following:

- Pass on the `Host` header that the browser sent, unchanged and with its port. Otherwise Sortie refuses the dashboard actions of a browser that sends no `Sec-Fetch-Site` header ([cross-origin requests](authentication.md#requests-from-other-origins)).
- Send `X-Forwarded-Proto: https` with each request that it received over HTTPS.
- Leave the headers `Sec-Fetch-Site` and `Origin` in place. Without both, Sortie refuses every action of a signed-in person, sign-out included.

List the address range of the proxy's network:

```yaml
server:
  host: "0.0.0.0"
  public_url: https://sortie.example.com
  trusted_proxies: ['10.42.0.0/16']
```

This is an excerpt of the front matter. A range keeps matching when a proxy container gets another address, and a single address does not. In Kubernetes, list the pod range of the cluster. Add the range before you turn authentication on, because the list takes effect at a start.

### Event stream through a proxy

Sortie sends `X-Accel-Buffering: no` with the event stream, which nginx honors. Set the read timeout of the proxy above the 15 seconds between two heartbeats. nginx's `proxy_read_timeout` has a default of 60 seconds.

Over plain HTTP a browser opens at most six connections to one origin across all its tabs, and each open stream holds one. A client SHOULD open one stream per browser and share it between tabs.

### What Sortie cannot see

- A proxy that replaces `Host` with a loopback name and reports no scheme. Its requests count as local, so credentials are accepted whatever transport the client used. Such a proxy MUST pass `Host` on and terminate TLS.
- A proxy that receives plain HTTP, connects to Sortie over TLS, and reports nothing. The connection counts as protected, although the first hop was not.
