# Workspaces: path, key, reuse, removal, and containment

A workspace is the directory in which the agent works on one issue. Sortie creates it under `workspace.root` before the first run, reuses it for later runs, and removes it when the issue is finished. Because its name comes from the tracker and its content from an agent, Sortie checks the path before it creates, enters, or removes anything there.

Sortie does not check out a repository itself. An operator fills the workspace with [hooks](../configuration/hooks.md). The files Sortie and the agent exchange in `.sortie/` are described in [workspace files](../agents/workspace-files.md).

```yaml
workspace:
  root: ~/workspace/sortie
  retention_days: 30
```

## Settings of `workspace`

| Key | Type | Default | Values | Environment variable | When a change applies | Effect |
| --- | --- | --- | --- | --- | --- | --- |
| `root` | path | `<system temp>/sortie_workspaces` | Any path | `SORTIE_WORKSPACE_ROOT` | Next use of the root; a run keeps the path it started with | The directory that holds one workspace per issue. |
| `retention_days` | integer, or a string that spells one | `0` | `0`, or `30` and more | `SORTIE_WORKSPACE_RETENTION_DAYS` | Next sweep pass, and the next check of a held reaction | [Removes a workspace by age](#the-age-bound-retention_days). `0` turns this off. |

`retention_days` is in days, unlike the settings in milliseconds, because thirty days in milliseconds is hard to read, and a dropped digit would delete workspaces.

`retention_days` also limits how long a pull request reaction can stay on hold. See [holds](../reactions/waits.md#holds-parked-budget-and-issue_state).

### How `workspace.root` is resolved

1. `~` alone or a leading `~/` becomes the home directory.
2. `$VAR` and `${VAR}` are expanded anywhere in the value. A value from `SORTIE_WORKSPACE_ROOT` skips this step, but `~` still works in it.
3. An empty result, or a value that is not a string, selects the default.
4. A relative path is resolved against the working directory of the Sortie process. Relative roots are allowed but discouraged, because a start from another directory then uses another root.

### Configuration errors

Each of these stops the start and rejects a reload. `sortie validate` prints it after `error: config.` and exits `1`.

| Message | Fix |
| --- | --- |
| `workspace.root: cannot expand ~: <error>` | Set the `HOME` environment variable, or write a full path. |
| `workspace.retention_days: must not be negative` | Use `0`, or `30` and more. |
| `workspace.retention_days: must be 0 to disable or at least 30 days` | Use `0`, or `30` and more. |
| `workspace.retention_days: invalid integer value: <value>` | Write a whole number. |

## Workspace key and path

The path of a workspace is `<workspace.root>/<workspace key>`. The workspace key is the issue identifier in which every character outside `A-Z`, `a-z`, `0-9`, `.`, `_`, and `-` is replaced with `_`. The same root and identifier always give the same path.

Sortie refuses an identifier that is empty or whose key is `.`, `..`, or `.sortie` in any letter case. Such an issue gets no workspace, and its run fails with `workspace preparation: workspace sanitize: ...`. The name `.sortie` is reserved because that directory holds the lock of the store when the database is in the workspace root, and a workspace is removed with everything in it.

Two identifiers that differ only in replaced characters, such as `A/1` and `A_1`, share one workspace. Jira and Linear keys and the issue numbers of GitHub, Gitea, and GitLab contain no replaced character. Identifiers in the [file tracker](../trackers/file-tracker.md) can.

## Creation and reuse

Before each run, the worker prepares the workspace:

1. Compute the key and the path, with the [containment checks](#the-path-stays-inside-the-root).
2. Create the root if it is missing. The [preflight](../configuration/validation.md) before dispatch also creates it, and reports `workspace.root_writable` when it cannot write there.
3. Create the workspace directory. If a directory exists already, reuse it as it is.
4. If step 3 created the directory, run the `after_create` hook.
5. Run the `before_run` hook.

A read-only review run does steps 1 to 3 and runs no hook. A later run does not make up for `after_create` in a directory that it created: see [A review run executes no hook](../configuration/hooks.md#a-review-run-executes-no-hook). A reused workspace keeps its content, apart from the old `.sortie/status` file, which is removed before the run. A successful run does not delete its workspace.

Preparation fails in these cases. The run then fails with an error that begins with `workspace preparation:`, which the log record `worker run failed, scheduling retry` shows.

- **Something other than a directory is at the path.** A file is refused with `path exists but is not a directory`, and a symbolic link with `workspace path is a symlink`. Sortie never replaces it.
- **`after_create` fails.** Sortie removes the new directory at once, so that the next try starts clean. If this removal fails, it logs `workspace rollback failed after after_create hook error`.
- **`before_run` fails.** The directory stays, because it can hold earlier work of the agent.

## When a workspace is removed

The **terminal gate** removes the workspace of an issue that the tracker reports in one of `tracker.terminal_states`. It is always on. The **age bound** is optional and covers workspaces that the terminal gate never reaches.

| Trigger | Terminal gate | Age bound |
| --- | --- | --- |
| Start of Sortie | yes | no |
| End of a run that was stopped because its issue became terminal | yes | no |
| Periodic sweep | yes | yes |

Each removal first runs the `before_remove` hook. A failed hook is logged as `before_remove hook failed`, and the removal goes on.

### At the start

Sortie lists the workspaces under the current root, asks the tracker for the states of those issues, and removes the terminal ones. It asks only about workspaces on disk, so a large project costs no full read of finished issues.

If the root cannot be listed or the tracker cannot be read, Sortie logs `failed to list workspace keys, skipping cleanup` or `failed to fetch issue states for workspace cleanup` and starts without the cleanup.

### After a run

When a poll tick finds the issue of a running agent in a terminal state, it stops the run. The workspace is removed after the worker has exited, at the path the run started with. A failed removal is logged as `workspace cleanup failed`. A retry never removes a workspace.

### The periodic sweep

The sweep finds workspaces whose worker has already exited, which nothing else watches. It runs on every 60th poll tick, because its cost grows with the number of directories left over. A leftover directory costs disk space but causes no wrong dispatch.

```text
keys = directories under workspace.root, without .sortie and symbolic links
if the listing failed: log a warning and end the pass

leave out keys of: running agents, then waiting retries,
                   then reactions that pin the workspace
states = states of the remaining keys in the tracker, or none if the read failed

remove each key whose state is terminal
apply the age bound to every other remaining key
log "sweep: pass complete"
```

- A key is counted under the first reason that leaves it out, so the counters of the summary add up to `candidates`.
- The terminal gate runs before the age bound, and the age bound never looks at a key that the terminal gate took in the same pass.
- A failed tracker read removes nothing by state. The age bound still runs, because it needs no answer from the tracker.
- A pass that listed the root logs one summary, also when it removed nothing. A failed removal counts as `failed`, and a later pass tries again.

The sweep and the cleanup at the start pass the directory name to the tracker as the issue identifier. A workspace whose key has a replaced character does not match its own issue there, so neither removes it when that issue becomes terminal. If another issue has the key as its identifier, the state of that issue decides for the shared workspace. The end of a run that was stopped for a terminal state still does. The age bound can remove it only by `pushed_at`, because the run history holds the original identifier.

### Which reactions pin a workspace

A pinned workspace is no candidate of the sweep while the reaction is pending.

| Reaction | Pins |
| --- | --- |
| `ci_failure`, `review_comments`, `bot_review`, `merge_conflicts`, `auto_merge` | yes |
| `label_commands`, `merge_completion` | no |
| A kind Sortie does not know | yes |

A kind pins when its watch has a time limit. `label_commands` and `merge_completion` poll without a limit, so pinning would keep the directory for as long as the poll runs. They MUST NOT depend on the directory between two polls. An unknown kind pins because keeping a directory is the safe error.

The kind decides, not the configured value: a kind that pins still does with `watch_window_ms: 0`, during a standing escalation, and on hold. An issue that [waits for its checks before the handoff](handoff-hold.md) is pinned by its `ci_failure` watch. What ends a watch is in [reaction watches](../reactions/watch.md).

### The age bound: `retention_days`

The age bound removes workspaces that no terminal state ever releases: of an issue left in the handoff state, left active after a permanent failure, moved to a state the configuration does not name, or deleted in the tracker.

The age counts from the later of two times:

- the end of the latest run in the run history whose issue identifier equals the workspace key;
- `pushed_at` in the workspace's `.sortie/scm.json`.

A workspace is removed when that time is more than `retention_days` days ago. If neither time exists or can be read, the workspace stays, whatever its age on disk: a missing record does not prove age. If the run history cannot be read, the pass removes nothing by age, logs `sweep: failed to read run history activity`, and reports `age_pass` as `unavailable`.

The smallest value is 30 days because [recovery of pending reactions](startup-and-recovery.md) looks back 30 days. A workspace that the age bound may remove is one that recovery would skip as stale.

The age bound writes nothing to the tracker or the forge and changes no reaction state. It removes through the same checks and the same hook as the terminal gate.

### Changing `workspace.root`

Workspaces under the old root are never cleaned up, because the cleanup at the start and the sweep read only the current root. This holds for a restart and for a reload. A run in progress is safe: it keeps its path and is cleaned up there. The next run of an issue gets an empty workspace under the new root.

To move to a new root, stop Sortie, delete the old workspace directories by hand, change `workspace.root`, and start Sortie. Keep a `.sortie` directory and a database file if they are in the old root. `before_remove` does not run for directories deleted by hand.

## Security boundaries

The checks below protect the host from a crafted issue identifier and from an agent that plants a symbolic link. They MUST NOT be weakened. They do not isolate the agent: it runs with the rights of its operating system user. Measures for that are in [security](../security.md).

### The key is sanitized

**What is checked:** the key holds only the allowed characters and is not empty, `.`, `..`, or `.sortie` in any letter case. So it is a single path element, with no separator.

**When:** each time a path is computed from an identifier. This is before the workspace is created, before a removal at the start or in the sweep, before a reaction's [triage command](../reactions/triage-command.md), and before Sortie reads `.sortie/scm.json` for recovery or for the comments of a fresh run. The sweep also computes the keys of running agents, retries, and pinning reactions this way.

**On failure:** nothing is created, read, or removed for that identifier.

### The path stays inside the root

**What is checked:**

1. The root is made absolute, and symbolic links in it are resolved. A root that is itself a link is allowed, and its target is then the root. For a root that does not exist yet, no links are resolved.
2. The workspace path must be a direct child of that root. The comparison uses path elements and not a text prefix, so `/data/ws-other` does not pass as inside `/data/ws`.
3. An existing entry at the workspace path must not be a symbolic link.

**When:** in the same call that computes the key, so at each moment listed above except the last, where the sweep only compares keys.

**On failure:** the operation ends with `workspace path is not under root` or `workspace path is a symlink`. For a run this is a failed preparation. For a removal it is `workspace cleanup failed` or `sweep: failed to resolve workspace path`, and the entry stays.

The removal after a run is the exception. It uses the path that was checked when the run prepared its workspace, because `workspace.root` can have changed since. It computes no key and does not compare with the root. It requires an absolute path in its shortest form that is not `/`. If the path has become a symbolic link, only the link is removed, and its target is untouched.

### Processes that work in the workspace start only after a check

**What is checked:** the workspace path exists, is a directory, and is not a symbolic link. The process gets this same path as its working directory, and an agent process also gets it in `PWD`.

**When:** immediately before each start of:

- an agent process, once per session or per turn, and each auxiliary command that an agent adapter runs in the workspace;
- a hook or a triage command;
- a self-review verification command;
- a `git` command with which Sortie inspects the workspace.

Some helpers do not work in the workspace. They start in Sortie's own working directory without this check: the tool server that Sortie runs for a remote session, and local lookups of the host name, the user name, or the keychain.

For a [remote session](../agents/ssh-workers.md), Sortie checks only the local directory. With the kind `agent-client-protocol`, it does so when it prepares the session, and then starts the local `ssh` process of the session in its own working directory without a second check. The other kinds check again just before they start `ssh`.

**On failure:** the process does not start. An agent launch fails with the error kind `invalid_workspace_cwd` and one of `workspace path is a symbolic link`, `workspace path is not a directory`, or `workspace path does not exist`.

The check holds for one moment. The operating system takes the working directory by path, so an entry swapped between the check and the start is not detected. The agent adapter does not compare the path with the root again. That happened when the workspace was prepared.

### Access to `.sortie/` goes through a verified directory

**What is checked:** Sortie opens the workspace directory and then `.sortie/` inside it. Each must be a directory and not a link, and the opened directory must be the one that was checked just before. Every later step is resolved inside the opened `.sortie/`. File names are fixed single names without a separator.

**When:** on each read, write, and removal that the orchestrator or a tool server makes in the `.sortie/` directory of a workspace.

| Operation | Further rule |
| --- | --- |
| Read | The file must be a plain file, and the same one before and after it is opened. |
| Write | Sortie creates a file under a new random name, fails if that name exists, and renames it into place. |
| Remove | Only a plain file is removed. A link or other entry is refused. |

**On failure:** the operation fails and the target of a link is neither read nor changed. Each caller logs the failure in its own record.

The boundary is the verified `.sortie/`, not the workspace as a whole. A real directory renamed into the workspace path is the workspace for every later operation, but this needs the right to rename in the workspace root. The lock files of the message cap add rules of their own, described with [`notify_operator`](../agents/tools.md).

### The sweep leaves work in progress alone

**What is checked:** the key belongs to no running agent, no waiting retry, and no pending reaction that [pins the workspace](#which-reactions-pin-a-workspace). The age of the workspace does not matter here.

**When:** once at the beginning of each sweep pass, before the tracker is asked. The sweep runs on the same event loop that starts runs, so no run starts during a pass.

**On failure:** the key is left out of both the terminal gate and the age bound of that pass.
