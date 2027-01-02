# Logging: `logging.level`, `logging.format`, and the form of a record

Sortie writes structured log records to standard error, so that an operator sees why a start, a configuration, or a dispatch failed without a debugger. This page holds the settings of the log, the rules for writing a record, and the way to [the pages that list records](#which-records-are-documented).

```yaml
logging:
  level: info
  format: json
```

## Settings of the `logging` block

Neither key has an environment override. Both apply at a start only: a reload of `WORKFLOW.md` changes neither.

| Key | Flag | Type | Default | Values | Effect |
| --- | --- | --- | --- | --- | --- |
| `logging.level` | `--log-level` | string | `info` | `debug`, `info`, `warn`, `error` | Drops every record below this level. |
| `logging.format` | `--log-format` | string | `text` | `text`, `json` | `text` writes `key=value` lines, `json` one JSON object per line. |

- A flag wins over the key. Letter case does not matter, and white space around the value is not removed.
- An unknown value, an empty string, or a value that is not a string stops the start with exit code 1. The message goes to standard error, as in `sortie: unknown log level "loud": accepted values are debug, info, warn, error`.
- `level: null` selects the default. `format: null` is refused like any other value that is not a string.
- `sortie validate` does not check the two values. It accepts a file that the start then refuses.
- An unknown key in the block has no effect and draws no warning.

### Before the workflow file is read

Sortie starts its log before it reads the `logging` block. Records up to that moment, such as `dispatch preflight failed` at a start, follow the flags alone, and without a flag the defaults. To get JSON for every record, pass `--log-format json`.

Errors that stop a start before that point, such as a wrong flag or a workflow file that does not parse, are plain lines that begin with `sortie:`, in both formats. A start that [finds the database in use](log-records-service.md#refused-start-on-a-database-in-use) writes plain lines in the text format and a record in the JSON format.

### Subcommands

The block and the two flags govern the service, `--once`, and `--dry-run`. `sortie mcp-server` writes `info` and above as text, and `sortie admin` writes `error` as text. `sortie validate` writes its findings as command output, not as log records.

## Fields of a record

| Field | Required on |
| --- | --- |
| `issue_id`, `issue_identifier` | Every record about one issue |
| `session_id` | Every record about the life of an agent session, once its ID is known |
| `principal_id`, `auth_method` | Every record of the HTTP server about a request whose caller is known, and every record of an action a caller requested |

`principal_id` is empty for an anonymous caller. `auth_method` says how the caller was authenticated, such as `password`, `host`, `network_trust`, `api_token`, or `anonymous`. A request that is refused before its caller is known carries neither field: see the order of checks in [Authentication](../server/authentication.md).

The tables of log records do not repeat these fields. A few records about an issue lack its fields, and [the page that lists them](log-records-issues.md#dispatch-and-retry) says so.

## Message and attributes

- The message MUST be a fixed text that says what happened and how it ended: completed, failed, retrying. Alerts match on it, so a value never goes into the message.
- Values MUST go into attributes with stable names in snake case. A failure carries its reason in `error`.
- A record SHOULD NOT hold a large raw payload.
- A duration attribute, such as `grace` or `bound`, reads `5s` in the text format and is a number of nanoseconds in JSON. Attributes whose name ends in `_ms` are milliseconds in both.

## Levels

| Level | Use |
| --- | --- |
| `error` | Something failed and Sortie could not do what it was about to do, or could not save it. |
| `warn` | Sortie goes on, but an operator may want to act. |
| `info` | A decision or a completed step. |
| `debug` | Detail for finding a fault, including each request served and each tool call. |

## Which records are documented

| Question | Page |
| --- | --- |
| Why does an issue run, wait, or stop? | [Log records of an issue](log-records-issues.md) |
| Which ceiling held or stopped work? | [Log records of budgets](log-records-budgets.md) |
| Did Sortie start, and do its parts work? | [Log records of the service](log-records-service.md) |
| Who was refused, and what is wrong with accounts? | [Log records of access](log-records-access.md) |

These pages are a choice, and the log has more messages. A record is there when an operator can act on it, or when it explains why an issue runs, waits, or stops. Left out are mainly:

- **Debug records**, except those in the tables.
- **Records of one integration**: the tracker and forge adapters, such as `rate limited`, and the protocol and process records of the agent kinds. What matters there is in the adapter notes.
- **Steps** of a healthy start or run, such as `turn started`, of a self-review, and of a reaction between its check and its result.
- **Actions that leave an audit event**, such as a requested retry. Their failures are listed.
- **Failed reads and writes of stored data** whose message names what was lost: most of `failed to persist ...`, `failed to delete ...`, `failed to load ...`, and `skipping malformed ...`.
- **Records of `sortie mcp-server`**, the process that serves Sortie's tools to an agent.

A message in a table that ends in `; ...` goes on in the log with what to do.

## Output and masking

Standard error is the only sink. Send it to a file or a log service with the means of the platform, such as the journal of systemd or the log driver of a container.

A write that fails, for example on a full disk, loses the record, and Sortie keeps running. When standard error is a pipe and its reader has ended, the next record ends Sortie on Linux and macOS: the system sends it `SIGPIPE`.

Records are masked before they are written, in both formats: a value that Sortie knows as a secret, and text in the form of a Sortie API token, become `[redacted]`. What counts as a secret is in [Security](../security.md). A secret shorter than 8 bytes is left readable, and the `warn` record `secret value too short to mask` names its source.

Code outside the logging package and the program's entry points MUST NOT build a log handler or write to the standard streams, because such output would skip the masking. A handler that discards every record is allowed.
