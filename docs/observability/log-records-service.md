# Log records of the service: start, configuration, and own parts

These log records tell whether Sortie started, whether its configuration is in force, and whether its own parts work: notifications, the workspace sweep, the store, and the HTTP server. Records about callers and sign-in are in [Log records of access](log-records-access.md).

"Level" is D, I, W, or E for `debug`, `info`, `warn`, or `error`. Which records are listed, and which fields the tables leave out, is in [Logging](logging.md#which-records-are-documented).

## Start and stop

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `sortie starting` | I | The configuration is valid and the start goes on. | `version`, `workflow_path`, `server_addr`, `log_level`, `log_format` |
| `dispatch preflight failed` | E | The configuration cannot dispatch. At a start, Sortie exits with code 1. On a poll tick, it starts no issue. | `error` |
| `failed to open database`, `failed to migrate database` | E | The start ends with code 1. | `error` |
| `failed to record costs of earlier runs` | E | Runs from before costs were recorded stay without one. | `error` |
| `failed to clear live passes` | E | The start goes on. | `error` |
| `failed to prepare the lock file` | W | The lock file of the store could not be prepared. | `lock_file`, `error` |
| `database file mode lets other local accounts read it; ...` | W | On Linux and macOS, a database or journal file is readable for every local account. | `files` |
| `pending reaction recovery failed` | W | The watches of pull requests could not be restored. | `retrying`, `error`, counts |
| `signal received, initiating shutdown` | I | The first stop signal. | `signal`, `pid` |
| `drain timeout exceeded, abandoning workers` | W | Workers did not end in time. | `remaining` |
| `once run finished` | I | The end of `sortie --once`. | `issues`, `not_succeeded`, `not_run`, `interrupted`, `poll_failed`, `exit_code` |

`log_level` and `log_format` are present only when they differ from the default, and `server_addr` only when the HTTP server is on.

Other faults that end a start with code 1 have an `error` record that names the setting, such as `server TLS configuration error`, `unknown tracker kind`, or `failed to construct agent adapter`.

### Refused start on a database in use

A start that finds the database in use by another Sortie exits with code 1. In the text format it writes plain lines without time and level, so that a person can read them as a message.

In the JSON format it writes one `error` record. `msg` holds the sentences, and the attributes hold the facts: `db_path`, `holder_project`, `holder_workflow_path`, `holder_pid`, `holder_host`, `project`, and `workflow_path`. When the holder is unknown, only `db_path` is there. When the lock itself cannot be taken, they are `lock_file` and `error`.

### Dry run

`sortie --dry-run` writes one `info` record `dry-run: candidate` for each issue and ends with `dry-run: complete`. The first carries `would_dispatch` and, when a blocker or a full SSH host holds the issue, `skip_reason`. The second carries `candidates_fetched`, `would_dispatch`, `ineligible`, and `max_concurrent_agents`.

## Configuration

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `workflow reloaded` | I | A change of `WORKFLOW.md` is in force. | `path` |
| `workflow reload failed` | E | The file cannot be read or parsed. The previous configuration stays. | `error`, `path` |
| `workflow reload rejected by validation` | E | The file is not valid. The previous configuration stays. | `error`, `path` |

### Configuration advisories

An advisory is a warning about a valid configuration. `sortie validate` prints it under a check name, and the service writes it as one `warn` record.

- The service writes it at the first poll tick that finds it, and again only after a tick whose configuration no longer had it. So an unchanged configuration logs it once.
- A dry run writes the same records once, before it reads the candidates.
- Loading the file logs nothing. `sortie stats` and `sortie mcp-server` print no advisory.

| Message | Cause | Attributes |
| --- | --- | --- |
| `agent kind is deprecated and will be removed in a later release` | A deprecated agent kind can be reached. | `agent_kind`, `replacement_kind` |
| `agent kind was removed and its configuration was converted to the replacement kind; the conversion will be removed in a later release` | The file names a retired agent kind. One record per kind. | `agent_kind`, `replacement_kind`, `detail` |
| `deprecated configuration in use` | A [deprecated comment setting](notifications.md#deprecated-comment-settings) is in use. One record per setting. | `setting`, `replacement` |
| `skipped invalid token rate entry` | An entry in `token_rates` is invalid or incomplete. | `detail` |
| `token rate entry turns off per-model pricing` | `token_rates` has an entry for an agent kind. | `detail` |
| `token rate entry for an unlisted model is incomplete` | An entry leaves a rate unset and no table has it. | `detail` |
| `setting has no effect` | Another setting makes this one useless. | `field`, `reason` |

`setting` is the key path, or the event that Sortie still sends without an entry for it. `replacement` is the `events` list to write. For a retired kind, `detail` names what was converted, set, and not carried over, and what to do. It does not print `agent.command` as written. The remaining advisories are in [Validation](../configuration/validation.md).

## Notifications

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `notification delivery failed` | W | A destination did not accept an event. | `event_type`, `destination`, `notifier_kind`, `error` |
| `dispatch comment failed`, `tracker comment failed` | W | A comment about the start or the end of a run failed. | `error`; for the end also `lifecycle` |
| `failed to record posted tracker comment` | E | A comment was written, but its ID was not saved. | `event_type`, `comment_id`, `error` |
| `notification template fell back to built-in text` | W | A template failed for an event. Once per template until the next load. | `destination`, `event_type`, `case`, and the cause |
| `notification routing update failed` | E | A reloaded `notifications` list could not be used. The previous one stays. | `error` |

`destination` is the position in the list, such as `notifications[0]`. The `tracker_comment` destination does not use `notification delivery failed`: a failure is logged under a message of its own, such as `tracker comment failed`. `failed to record posted tracker comment` does not change the delivery, which counts as done.

## Workspace sweep

`sweep: pass complete` is an `info` record at the end of each pass of the periodic sweep that could list its workspaces. It is written also when the pass had nothing to do or its read of the tracker failed. Otherwise a sweep that finds nothing would look like one that does not run.

| Attribute | Value |
| --- | --- |
| `candidates` | Workspaces the pass looked at |
| `excluded_running`, `excluded_retry`, `excluded_reaction` | Kept, because a run, a retry, or a reaction needs them |
| `removed_terminal`, `removed_age` | Removed, because the issue is finished or by age |
| `retained_in_window`, `retained_no_activity`, `retained_not_evaluated` | Kept: young enough, without a known last use, or not checked for age |
| `failed` | Could not be removed |
| `retention_days` | `workspace.retention_days` of the pass; `0` is off |
| `age_pass` | `on`, `off` when `retention_days` is `0` or below the minimum, or `unavailable` when the history could not be read |
| `tracker_read` | `ok` or `failed` |

`candidates` always equals the sum of the other counts.

Each workspace removed by age also writes `sweep: removed expired workspace` at `info`, with `workspace_key`, `last_activity` (RFC 3339), and `age_days`.

## Stored data

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `failed to persist run history` | E | The record of an ended run is lost. | `error` |
| `failed to persist live pass`, `failed to delete live pass` | E | The dispatch, the exit, or the hold goes on. | `kind`, `error` |
| `failed to persist attention acknowledgement` | E | The item stays open. | `item_id`, `kind`, `error` |

## Run events and price tables

The records of run events carry `dispatch_id` and the number of `events`: see [Event retention](event-retention.md#when-the-run-ends). Those of a price table carry `table` (`shared` or `operator`) and `url` for a download, and `path` for the kept copy: see [Pricing](pricing.md#download-of-a-price-table).

## HTTP server

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `http server listening` | I | The server accepts requests. | `addr`, `transport`, `trusted_proxies`, `allow_insecure_transport`, `metrics_anonymous` |
| `http server listen failed` | E | The configured port cannot be opened. The start ends with code 1. | `addr`, `error` |
| `http server listen failed; running without HTTP server` | W | The default port cannot be opened. Sortie goes on without a server. | `addr`, `error` |
| `cross-origin request rejected` | W | A change was asked for from another origin. | `method`, `path`, `origin`, `sec_fetch_site`, `host` |

`transport` is `https` or `http`. `trusted_proxies` is present when the list is not empty, and the last two attributes when they are `true`.

A failed TLS handshake is a `debug` record, because a TCP health check causes one with each connection. Other lines of the HTTP library are `info`.

### TLS certificate

| Message | Level | When | Attributes |
| --- | --- | --- | --- |
| `TLS certificate loaded` | I | A new pair of files is in use. | `serial`, `sha256_fingerprint`, `not_after` |
| `failed to load the TLS certificate` | E | The files cannot be used. Once per error text until they load. | `cert_file`, `key_file`, `serving_previous`, `error` |
| `TLS certificate expires soon` | W | The [warning time](attention.md#tls-certificate) has come. Once per loaded pair. | `serial`, `not_after` |
| `TLS certificate has expired` | W | The certificate in use has ended. Once per loaded pair. | `serial`, `not_after` |

`serial` and `sha256_fingerprint` belong to the first certificate of the file and are written as `openssl x509 -serial -fingerprint -sha256` prints them. `not_after` is RFC 3339 in UTC. The `error` of a read names the setting and the cause, as in `server.tls.cert_file: permission denied`, and no path. `serving_previous` says whether an older pair is still served. When both warnings are due at one check, only the second is written.
