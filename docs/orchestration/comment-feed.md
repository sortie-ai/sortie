# Comment feed: which issue comments reach the agent

The comment feed gives the agent the comments on its issue that its conversation has not been given yet. A person steers a running agent by commenting on the issue: the comment reaches the agent at the start of its next turn, whatever started the run.

The feed is on by default. Without it, a prompt contains only the comments that a template renders itself. The deprecated `tracker.comments` map configures comments that Sortie writes and has no effect on the feed.

```yaml
comment_feed:
  enabled: true
  authors: members
  include_authors: []
  exclude_authors: []
```

## Settings of `comment_feed`

Every key is optional, and none has an environment variable. A change applies to runs that start after it: a run reads the block once, so the feed never changes inside a run.

| Key | Type | Default | Values | Effect |
| --- | --- | --- | --- | --- |
| `enabled` | boolean | `true` | `true`, `false` | Turns the feed on or off. |
| `authors` | string | `members` | `members`, `all` | Whose comments are delivered. |
| `include_authors` | list of strings | `[]` | [Author identities](#author-identities), none empty | Delivered without a check of kind or access. |
| `exclude_authors` | list of strings | `[]` | Author identities, none empty | Never delivered, also under `all`. Wins over `include_authors`. |

An absent, null, or empty block takes every default. Sortie checks the block also while `enabled` is `false`. An unknown key gives the warning `unknown_sub_key`. Each of these mistakes stops the start and rejects a reload, and `sortie validate` prints it after `error: config.`:

| Message | Fix |
| --- | --- |
| `comment_feed: must be a map, got <type>` | Write a map. |
| `comment_feed.enabled: must be a boolean, got <type>` | Write `true` or `false` without quotes. |
| `comment_feed.authors: must be "members" or "all"` | Use `members` or `all`. |
| `comment_feed.authors: expected string, got <type>` | Use `members` or `all`. |
| `comment_feed.<list>: must be a list of non-empty strings` | Write a list, and quote an identity that looks like a number. |

Turning the feed on changes prompts and adds [tracker requests](#cost-of-the-reads). The first turn on each issue after that carries every comment of an author in scope, because no conversation has been given any.

## Whose comments are delivered

Sortie decides for each comment in this order:

1. An author in `exclude_authors` is refused.
2. Under `authors: all`, every other author is accepted, also one without an identity.
3. An author in `include_authors` is accepted.
4. A comment without an author identity is refused.
5. An author the tracker marks as a bot, app, or external person is refused.
6. On GitHub, Gitea, and GitLab, the author is accepted if the forge confirms write access. Anyone who can read a public project can comment there.
7. On the other trackers, the author is accepted. Commenting in Jira and Linear already needs access to the project or workspace, and the file tracker has no accounts.

A Jira project that lets many people comment therefore widens `members` to all of them.

### Author identities

An entry in `include_authors` or `exclude_authors` must equal the identity exactly, with the same letter case. A display name never matches.

| Tracker | Identity |
| --- | --- |
| GitHub, Gitea | Account login |
| GitLab | Username |
| Jira Cloud | Account ID |
| Jira Data Center | Username |
| Linear | ID of the user; without a user, ID of the external user or of the bot actor |
| File | Author string of the comment |

### Bots, apps, and external people

| Tracker | Refused under `members` unless included |
| --- | --- |
| GitHub | Bot accounts, and comments an app posted for a person |
| Gitea | Accounts the server marks as bots |
| GitLab | Accounts the server marks as bots |
| Jira Cloud | App accounts and service desk customers |
| Linear | Apps, comments an app posted for a person, external users, and bot actors |

Some servers do not mark such authors. Jira Data Center sends no account type, so a customer or an automation user counts as a person. Forgejo and older Gitea send no user type, so only the access lookup decides, and a bot with write access is delivered. List such accounts in `exclude_authors`.

### The access lookup on a forge

Sortie asks with the tracker token it already has.

| Forge | Write access means | The token needs |
| --- | --- | --- |
| GitHub | Permission `write` or `admin` on the repository | Push access to the repository (role Write or above) |
| GitLab | Project membership, direct or inherited, as Developer or above | The `api` scope |
| Gitea | The account is in the repository's list of assignees | `read:repository` or `write:repository` on a scoped token |

In a Gitea organization, the list of assignees also holds members of teams that can read but not write, so `members` covers them too.

Sortie remembers a grant until it restarts, so an author whose access was revoked still counts until then. It remembers a refusal for that comment only: the author's next comment is checked again, but an edit of the refused comment is not.

### A failed lookup

- **The token may not ask.** The comment is not delivered. The run makes no further access lookup and refuses each later comment that needs one. Sortie logs the error `comment author access lookup refused` once per process, with the tracker kind and a hint. To fix it, give the token the access, which helps from the next run on, list the author in `include_authors`, or set `authors: all`.
- **Any other error.** Only that comment is held back, and the turn goes out with the others. Sortie logs the warning `issue comments withheld after author lookup failed` and looks again at the next turn.

## When comments are selected

Sortie selects comments before every turn:

- the first turn of a run, also after a retry, a released park, a reopened issue, or a reaction;
- each continuation turn;
- each review and fix turn of a [self-review](self-review.md).

It selects the comments that are in scope, that Sortie did not post, and that the conversation does not hold with the same text.

### Conversations

A conversation is an agent session, named by the session identifier that the runtime reports. A resumed session that carries the earlier history continues its conversation. A session without that history is a new conversation, also when the runtime replaced a resume with a new session.

A new conversation also receives the comments that earlier conversations on the issue were given, in a separate group and with their current text. Its first read therefore covers the full comment list.

### Edits and deletions

Sortie compares a hash of the comment text. A comment whose text changed is delivered once more, in full, and marked as replacing the earlier version. A change only of line endings or of white space around the text is not an edit.

A deletion is ignored, because what the agent was given cannot be taken back. To retract a comment, edit it or write a new one.

### Sortie's own comments and the agent's

A comment that Sortie posts through its `tracker_comment` destination is [recorded when it is posted](../observability/notifications.md#the-record-of-posted-comments) and does not come back through the feed. After each comment read, the feed waits for posts on the issue that are still in flight, and only then reads that record. Otherwise a comment posted just before a retry could look like a person's. If the record could not be written, the comment is treated like any other.

No other filter exists, by time, text, or account: an operator who runs Sortie with a personal token also comments from that account.

A comment that the agent posts with its own tools is delivered if its author is in scope. When the agent uses an operator's account, a continuing conversation sees its own message once more, and a new one sees a report of earlier work. When it has an account of its own, list that account in `exclude_authors` to stop this.

### A failed read

If the tracker or the store cannot be read, the turn goes out without comments. Sortie logs the warning `issue comment feed read failed`, and the next turn reads again. A failed selection never fails a turn.

## Placement in the prompt

A template can place the comments itself through the `comment_feed` variable, whose fields are in [prompt templates](../configuration/prompt-templates.md). If it does not, Sortie appends a block. Sortie finds out by comparing a render without the comments to one with them:

```text
if no comment is pending:
  send the prompt as rendered once
emptied = render with the feed empty
filled  = render with the feed filled
if filled fails:
  fail the run like any render failure
if filled is the template's own output, and is not blank,
   and (emptied fails or filled differs from emptied):
  send filled
else:
  send filled, a blank line, and the block
```

"The feed" means `comment_feed.new`, `comment_feed.earlier`, and, on the first turn after a released park, `park.comments`. Everything else is the same in both renders. These cases follow from the rule:

- **Built-in prompts get the block.** The default continuation prompt and the built-in reaction prompts never show the feed. Self-review prompts have no operator template, so they get it too.
- **A blank render gets the block**, so a template that renders nothing cannot lose a comment.
- **A template that fails only with an empty feed counts as placing the comments**, because it reads a comment without a guard.

The block follows the operator's render or the built-in prompt. On the first turn, it comes before the tool advertisement and the [status instructions](../agents/status-file.md).

### Every pending comment counts as given

Both outcomes mark all pending comments as given. A template that shows only a part, such as one list or a count, still marks the rest, and Sortie does not deliver them to this conversation later.

- **One list only.** A template that renders only `.comment_feed.new` never shows the comments given to earlier sessions.
- **Some turns only.** A template that renders the feed on some turns gets the block on the others.
- **Leaving comments out on purpose.** Render a pointer in their place: `{{ if .comment_feed.new }}A person commented on the issue. Read it with your tracker tool.{{ end }}`. The other way is `enabled: false`.
- **`.issue.comments`** is the raw list from the tracker and is not part of the comparison. A template that renders it and not the feed gets the block too, so those comments appear twice.
- **`.park.comments`** holds the pending comments on the first turn after a [released park](parks.md), earlier ones first. A template that renders it places them.

### The appended block

The block has a group for earlier sessions and a group for new comments, in this order. An empty group is left out. Comments are oldest first. Each text is a JSON string, encoded as the template function `toJSON` does it, so that the text cannot end its own quotation.

```text
## Issue comments from earlier agent sessions

An earlier agent session on this issue was given these comments; this session has not seen them. Each shows its current text, oldest first. Each comment body is a JSON string.

### {author}, {created_at}

<issue_comment>{body as a JSON string}</issue_comment>

## New issue comments

Comments on this issue you have not been given yet, oldest first. Each comment body is a JSON string.

### {author}, {created_at} (edited: this text replaces the version you were given earlier)

<issue_comment>{body as a JSON string}</issue_comment>
```

`{author}` is the name the tracker reports, or `unknown author`. `{created_at}` is the time as the tracker sent it. The edit mark stands only on a comment that replaces a version this conversation holds.

### Example: placing the comments in a template

This template text gives the layout of the block:

```text
{{ if .comment_feed.earlier }}
## Issue comments from earlier agent sessions

Earlier agent sessions on this issue were given these comments; this session has not seen them. Each comment body is a JSON string.
{{ range .comment_feed.earlier }}
### {{ .author }}, {{ .created_at }}

<issue_comment>{{ .body | toJSON }}</issue_comment>
{{ end }}{{ end }}
{{ if .comment_feed.new }}
## New issue comments

Comments on this issue you have not been given yet, oldest first. Each comment body is a JSON string.
{{ range .comment_feed.new }}
### {{ .author }}, {{ .created_at }}{{ if .replacing }} (edited: this text replaces the version you were given earlier){{ end }}

<issue_comment>{{ .body | toJSON }}</issue_comment>
{{ end }}{{ end }}
```

## When a comment counts as given

The worker reports the comments of a prompt when it starts the turn, just before it hands the prompt to the agent runtime. The result of the turn does not matter: the comments also count as given when the turn fails or the launch of the runtime for it fails. Sortie logs `issue comments delivered` with the turn number and the size of both groups.

What the next run receives depends on its session:

- **The retry of a failed run** starts a new session. It receives the comments again, in the group for earlier sessions, also when the failed session never saw them.
- **The retry of a stalled run** resumes its session. If the runtime continues that session, the comments are not sent again, so the agent misses them if it had not read the prompt before the stall. If the runtime starts a new session instead, they come in the group for earlier sessions.

The record has one entry per issue, conversation, source, and comment, with the hash of the text, the channel, and the time. It holds no comment text. See [the table](../storage/tables-issues.md).

- **Only the orchestrator writes it**, on its event loop. It applies a report only while the same dispatch still runs the issue, also when the workspace waits for removal. Otherwise it drops the report.
- **Reports come before the end of the run.** Every report a worker queued is applied before its exit is handled, also during a shutdown.
- **Without a session identifier nothing is recorded.** The entries wait until the runtime reports one, and are dropped if the run ends without one.
- **A lost report repeats comments, and loses none.** After a crash, or after the error `failed to record given comments`, a later run delivers them again.
- **A turn that ends before this point** reports nothing, for example because its prompt cannot be rendered. Its comments stay pending.

## Cost of the reads

Each turn makes at most one comment read, with one request per page. A first turn whose dispatch already read the comments (a retry, a released park, or a stage hop) uses that read and makes none. When a stage hop and a released park both read the comments on the same tick, the turn uses the read of the park, because it is the later one. The first read that the run sends itself covers the full list, and later reads start from the point the last one returned.

| Tracker | How a later read finds changes |
| --- | --- |
| GitHub | Conditional requests. An answer "not modified" costs no rate limit. |
| GitLab | Notes ordered by update time, down to the first note older than the last read |
| Gitea | The server's `since` filter |
| Linear | The server's filter on update time |
| Jira | Pages from the newest comment, down to the first page with a comment that the last read returned among its newest |
| File | The full list |

On Jira, an edit of a comment older than those pages is not seen until a run reads the full list again.

Under `authors: members` on a forge, an author costs one access lookup until granted, and one more for each new comment after a refusal. GitLab also looks up the kind of an author from a full read, with at most two requests per author and process. `authors: all` and a match in `include_authors` cost no lookup.

## What a tracker adapter provides

The feed works with any adapter that can list comments. The operations below are optional. Error kinds are those of the [tracker contract](../trackers/tracker-contract.md).

### The change read

`fetch_issue_comment_changes` takes an issue and a read point, and returns comments and the next point. GitHub, Gitea, GitLab, Jira, Linear, and the file tracker provide it.

- An empty point, or one the adapter cannot decode, reads the full list. It is not an error.
- With a point, the result holds every comment created or edited since the read that returned it. A change that lands during a read is in that result or the next one. The exception is the old edit on Jira described above.
- The result MAY hold unchanged comments. The feed decides by identity and text what changed, never by presence in the result.
- Comments are oldest first by creation time, then by identity, each at most once. A deleted comment is absent without a mark.
- A point is valid only for its issue. It can move without a changed comment, and it stays the same when the tracker reports nothing new.
- The adapter MUST NOT use the issue's own update time to detect changes. GitLab can leave it unchanged for a new comment, and Sortie's own writes move it on Jira.
- This read sends the requests it needs to report the kind of each author. The full reads report a kind only when the tracker's answer contains it.
- A failed read returns no result, and the feed keeps its point.

The feed moves to the next point once every selected comment was given and no lookup failed. Comments it left out on purpose do not hold the point back, because a later read would leave them out again.

### Author access and author kind

`comment_author_can_write` reports whether an author has write access. Only the forge adapters provide it. An error is a failure and never a refusal, and the adapter remembers nothing on an error. A token without the right to ask gives `tracker_auth_error`.

`lookup_comment_author_kind` reports the kind for an author whose full read had none. Only the GitLab adapter provides it. The feed asks it before the access lookup, so that a bot with write access does not pass as a person on a first turn. The adapter remembers an answer until Sortie restarts, and nothing on an error. It counts as one tracker operation, `fetch_author_kind`, and MUST be safe for concurrent use.

Both answer an empty author identity without a request: as refused, and as unknown.
