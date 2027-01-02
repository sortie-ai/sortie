# Files under `.sortie/` in the workspace: `scm.json`, `dispatch.json`, and reserved names

Every issue workspace has a directory `.sortie/` that is reserved for files passed between Sortie, the agent, and the hooks. This document lists them and owns `scm.json`, which names the pushed branch and pull request, `dispatch.json`, which names the current agent session, and the slot files that count messages to the operator. The file an agent uses to end its run has a [document of its own](status-file.md).

Without the pull request in `scm.json`, Sortie does not know which one belongs to an issue, and a normal run starts no reaction to CI, reviews, or merges.

## Reserved names

An agent, a hook, or a repository MUST NOT use these names for anything else. A new file in this directory needs a description here or in the document that owns it.

| Name | Written by | Purpose |
| --- | --- | --- |
| `status` | Agent, or a hook | Ends the run: [status-file.md](status-file.md) |
| `scm.json` | Agent or a hook | Names the [branch, commit, and pull request](#scmjson-the-pushed-branch-and-pull-request) |
| `review_verdict.json` | Agent | Result of a review turn: [self-review.md](../orchestration/self-review.md) |
| `review_summary.md` | Sortie | Summary of self-review for the `after_run` hook: [self-review.md](../orchestration/self-review.md) |
| `dispatch.json` | Sortie | Names the [session of the current dispatch](#dispatchjson-the-session-of-the-current-dispatch) |
| `state.json` | Sortie | Live figures behind the `sortie_status` tool: [tools.md](tools.md) |
| `mcp.json`, `claude-mcp.json` | Sortie | Tool server configuration for the agent: [tools.md](tools.md) |
| `notification_slots/` | Sortie's tool server | [Counts the calls](#notification_slots-the-count-of-operator-messages) of `notify_operator` |
| `.gitignore` | Sortie | Holds `*`, so that git ignores the directory |
| `tmp-*` | Sortie | A file being written, before it is renamed into place |

Sortie creates the directory, and writes `.gitignore` again, before each agent session, after the `before_run` hook. A hook or an agent that writes here MUST create the directory if it is absent.

A directory `.sortie/` can also stand beside the database file. It belongs to the process, not to a workspace, and is described in [stores-and-migrations.md](../storage/stores-and-migrations.md).

## Links and swapped entries are refused

The agent can write anywhere in the workspace, so Sortie checks each file here before it touches it. The workspace directory, `.sortie/`, and the file must each be a real entry of the expected kind, and still the same entry after it is opened. A symbolic link, another kind of entry, or one swapped during the check is refused.

Sortie writes each of its files here, except the slot files, through a temporary file and a rename, so a reader never sees half of a file. It opens files without waiting for a writer, so a named pipe cannot block it.

These checks protect paths, not content. An agent can change any file in this directory, `dispatch.json` included, and can reset its own notification count.

## `scm.json`: the pushed branch and pull request

The agent, a hook, or another process in the workspace writes this file after a push. Sortie never writes, corrects, or deletes it.

```json
{
  "branch": "feature/PROJ-42",
  "sha": "9f2c1e7a4b0d5c6e8f1a2b3c4d5e6f7a8b9c0d1e",
  "pushed_at": "2026-11-02T14:05:00Z",
  "pr_number": 118,
  "owner": "acme",
  "repo": "billing"
}
```

| Field | Type | Meaning |
| --- | --- | --- |
| `branch` | string | Name of the pushed branch |
| `sha` | string | Commit at the time of the push |
| `pushed_at` | string | Time of the push, in RFC 3339 form |
| `pr_number` | integer | Number of the pull request; `0` or absent when there is none |
| `owner` | string | Owner of the repository on the forge, such as an organization |
| `repo` | string | Name of the repository on the forge |

`owner` and `repo` are the only source of the repository's identity. Sortie never derives them from the tracker project, which can be a Jira key or another name that no forge knows.

### Which fields a reaction needs

A reaction can watch a pull request only when `pr_number` is positive and `owner` and `repo` are not empty. Which kinds also need `branch` is in [When a watch starts](../reactions/watch.md#when-a-watch-starts).

If a needed field is missing, the reaction is not started from this file. CI feedback then logs `ci watch not seeded: workspace metadata missing pull request identity` at level debug, if `branch` is set. The other reactions log nothing. A fix run whose file names no usable pull request falls back to the one it was started for, as [watch.md](../reactions/watch.md) describes.

### What `sha` and `pushed_at` do

`sha` tells Sortie which commit the run pushed. A [handoff hold](../orchestration/handoff-hold.md) compares it with the head of the pull request. CI feedback does not read CI for this commit but for the [live head](../reactions/ci-feedback.md) of the pull request.

`sha` and `pr_number` also count as [evidence of work](../orchestration/handoff.md#evidence-of-work) for the handoff. The file stays in the workspace between runs, so the writer SHOULD replace it after each push.

`pushed_at` is the time of the last activity for recovery and for the sweep of workspaces. After a restart, Sortie [recovers a reaction](../orchestration/startup-and-recovery.md) only if that time is recent enough, and uses the end of the last run when the field is absent. A value that is not RFC 3339 is not replaced in this way: the reaction is not recovered. The [workspace sweep](../orchestration/workspaces.md) takes the later of the two times and ignores a value it cannot parse.

### When Sortie reads `scm.json`

Sortie reads the file at these moments:

- after a run that ends normally, and after each end of a run that fixed CI, review comments, bot comments, or a merge conflict. The `after_run` hook has finished by then, so it can still write the file;
- at the start, to recover reactions;
- when a fresh run starts, to look for [review comments](../reactions/review-comments.md) the agent should get;
- in the sweep of old workspaces.

Which ends of a run start a reaction is in [watch.md](../reactions/watch.md).

Sortie reads the file on its own host. For an agent on an [SSH worker](ssh-workers.md), the `after_run` hook can copy it back from the remote host, because the read follows the hook.

### Limits and errors of `scm.json`

The file may have up to 4096 bytes. A file that is too large, is refused as a link, or cannot be read is logged as the warning `failed to read .sortie/scm.json`. Invalid JSON, or a field of the wrong type such as `"pr_number": "118"`, is logged as `malformed .sortie/scm.json`.

In each of these cases Sortie uses none of the fields and goes on as if the file were missing. An error in this file never fails a run. A missing file is not logged.

## `dispatch.json`: the session of the current dispatch

Sortie's tool server runs as a separate process and has to know in which agent session it is called. Sortie tells it through this file:

```json
{"dispatch_id": "<id of the dispatch>", "session_id": "<id of the agent session>"}
```

`session_id` is the latest id that Sortie accepted from the agent runtime. Which ids it accepts is in [adapter-contract.md](adapter-contract.md). Sortie writes the file:

- when the agent session starts;
- before each coding turn and each self-review turn;
- when an event of the agent reports a new session id;
- when the result of a turn reports another session id than the accepted one.

A failed write is logged as the warning `failed to write dispatch identity record`, and the run goes on.

The reader accepts the session id only when `dispatch_id` is its own. A tool server that outlives its dispatch, or that reads a file a later dispatch has replaced, therefore never takes a foreign session for its own.

The reader takes at most 4096 bytes. When the file is missing, belongs to another dispatch, or cannot be used, the session id is empty, and the tool call does not fail. The last case is logged as the warning `dispatch identity record unusable`, with a `reason`.

## `notification_slots/`: the count of operator messages

The directory holds, as files, the number of `notify_operator` calls in a dispatch. What the cap counts, and what a call answers when it is reached, is in [The cap on messages](tools.md#the-cap-on-messages). All tool server processes of a dispatch use the same files.

A claim creates the directory with the mode `0750` if it is absent. Slot `n` counts from 1, without leading zeros, and has these names:

| Name | Meaning |
| --- | --- |
| `<dispatch_id>-<n>` | The slot counts. Any entry with this name counts, whatever its type |
| `<dispatch_id>-<n>.lock` | A call holds an exclusive file lock on it while it claims the slot |
| `<dispatch_id>-<n>.pending` | Created by the claiming call while it holds the lock. It does not count |

### How a call claims a slot

1. It takes the lowest `n` up to the cap that has no slot file and whose lock it gets without waiting.
2. It checks the slot file again and creates the pending file. A pending file that an ended process left is removed first.
3. It sends the message. When a backend accepts it, the call renames the pending file to the slot file, or creates the slot file if the rename fails, and then releases the lock.
4. When no backend accepted it, the call removes the pending file and releases the lock. If that removal fails, it logs `failed to release notification slot`, and the next claim of the slot removes the file.

Every claim creates a file before it sends. A directory that refuses new files therefore stops the call with `state_unavailable` before delivery, and the tool server logs `notification slot directory unusable`.

A slot is taken while its slot file exists, while another call holds its lock, or while its lock or pending name holds something other than a plain file. A lock file with more than one link also takes the slot.

### Slots after a process ends

The operating system releases the lock of a process that ended, so its slot is free again. No clock, age, or process ID frees a slot. A claim of a living process is never taken over, however long its delivery takes. Windows releases the lock after a delay without a stated bound, and until then the slot stays taken.

A process that ends after a backend accepted the message and before the slot file exists leaves the slot free, so that message does not count. The same holds when the directory refuses the slot file after delivery, and the log then has `failed to record notification slot`. While that refusal lasts, the next claim of the slot stops before delivery.

When the file system cannot grant a lock at all, the call logs `notification slot lock unavailable` and creates the slot file before it sends. It removes that file when no backend accepted the message. If its process ends in between, the slot counts until the dispatch ends.

### Links among the slot files

These rules keep a planted link from leading a write outside the workspace:

- The slot directory is verified in the same way as the [directories above it](#links-and-swapped-entries-are-refused).
- New lock and pending files are created only exclusively, which never follows a link. A slot file is created exclusively, or by renaming the pending file's own entry, which replaces whatever has the slot name.
- An existing lock file is opened only as the plain file checked just before, without blocking on a pipe. If it is a link, not a plain file, has several links, or was replaced, the slot is taken, and the file is neither locked nor written.
- Only the call that holds the lock renames or removes the pending file, and it removes only a plain file.
- A lock file is never removed. A slot file is removed only by the call that created it, on a file system without locks.

The directory keeps at most one slot, lock, and pending file for each slot number of a dispatch, until the workspace is removed.
