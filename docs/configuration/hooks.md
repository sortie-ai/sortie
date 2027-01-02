# Workspace hooks: the `hooks` block

A hook is a shell script from `WORKFLOW.md` that Sortie runs at a fixed point in the life of an issue's workspace. Sortie itself never clones a repository, creates a branch, or commits, so hooks are the place for that work.

Hooks are trusted configuration: a script can do whatever the user that runs Sortie can do. The workspace directory around a hook, its name, and its removal are described in [Workspaces](../orchestration/workspaces.md).

```yaml
hooks:
  after_create: |
    set -e
    git clone --depth 1 git@github.com:org/repo.git .
    go mod download
  before_run: |
    set -e
    git fetch origin main
    git checkout -B "sortie/${SORTIE_ISSUE_IDENTIFIER}" origin/main
  after_run: |
    [ "$SORTIE_RUN_OUTCOME" = succeeded ] || exit 0
    git add -A
    git diff --cached --quiet || git commit -m "sortie(${SORTIE_ISSUE_IDENTIFIER}): auto"
  before_remove: |
    git push origin --delete "sortie/${SORTIE_ISSUE_IDENTIFIER}" 2>/dev/null || true
  timeout_ms: 120000
```

## Settings

No key has an environment override, and Sortie resolves no `$VAR` in a script: the shell does.

| Key | Type | Default | Values | Applies from | Effect |
| --- | --- | --- | --- | --- | --- |
| `after_create` | string | none | shell script | next attempt | Runs once, when a run that executes hooks creates the workspace directory. |
| `before_run` | string | none | shell script | next attempt | Runs before each agent session. |
| `after_run` | string | none | shell script | next attempt | Runs after each prepared attempt. |
| `before_remove` | string | none | shell script | next removal | Runs before Sortie deletes the workspace directory. |
| `timeout_ms` | integer | `60000` | above `0` | next attempt or removal | Time limit of each hook, in milliseconds. |

An attempt reads its scripts and its timeout when it starts. After a reload, the `after_run` of a running attempt is therefore still the old one.

The limit cannot be switched off. A hook that hangs would hold its attempt, and a hanging `before_remove` would stop Sortie's main loop.

A wrong value seldom stops Sortie, so run `sortie validate`:

- A script that is not a string counts as absent, with the warning `type_mismatch`.
- A `timeout_ms` of zero or less, or one that is not an integer, falls back to the default, with the same warning.
- A `timeout_ms` outside the range of an integer setting fails the load, as `config.hooks.timeout_ms`.

## When each hook runs and what its failure does

A timeout counts as a failure. The read-only run that a review label starts is [an exception](#a-review-run-executes-no-hook) to this table.

| Hook | When it runs | On failure |
| --- | --- | --- |
| `after_create` | This attempt created the workspace directory | The attempt fails, and Sortie removes the directory |
| `before_run` | Each attempt, after `after_create` and before the agent starts | The attempt fails, and the directory stays |
| `after_run` | The end of each attempt whose `before_run` succeeded | Logged and ignored |
| `before_remove` | Before Sortie deletes an existing workspace directory | Logged and ignored; the directory is deleted |

A failed `after_create` or `before_run` fails the attempt like any other worker error, and [the retry rules](../orchestration/retry-and-backoff.md) apply. The agent does not start, so a `before_run` that exits with a nonzero status works as a gate in front of the agent. Because the directory is removed, a retry after a failed `after_create` starts in an empty directory again, so `git clone ... .` does not meet "directory not empty". This removal does not run `before_remove`.

`after_run` runs whether the attempt succeeded, stopped, failed, or was cancelled. It does not run when `after_create` or `before_run` failed.

A cancelled attempt stops a running `after_create` or `before_run`. `after_run` and `before_remove` ignore the cancellation, and only the timeout bounds them.

### A review run executes no hook

The read-only run that a review label starts runs none of `after_create`, `before_run`, and `after_run`; see [Label commands](../reactions/label-commands.md#review-run). The run that a fix label starts runs them.

If a review run finds no workspace, it creates an empty one. `after_create` does not run for that directory later, because it then exists, so the next normal or fix run starts without the clone. A `before_run` that needs the clone fails on each retry, and without such a hook the agent starts in an empty directory.

Delete the directory before that run, or let `before_run` set up a missing repository. `git clone ... .` does not work there, because Sortie has put `.sortie/` into the directory:

```yaml
hooks:
  before_run: |
    set -e
    [ -e .git ] || { git init --quiet && git remote add origin git@github.com:org/repo.git; }
    git fetch origin main
    git checkout -B "sortie/${SORTIE_ISSUE_IDENTIFIER}" origin/main
```

The same gap exists when Sortie is killed while `after_create` runs: the directory stays, and the hook is not repeated.

## How a script runs

- **Place.** Hooks run on the machine that runs Sortie, also when the agent runs on an SSH worker. The working directory is the workspace.
- **Path check.** Immediately before the start, Sortie verifies that the workspace path is a directory and not a link. A failed check counts as a failure of the hook.
- **Outcome.** The exit status of the shell, the timeout, and cancellation decide the outcome. A command that fails in the middle of a script does not fail the hook unless the script stops there, for example through `set -e`.
- **Output.** Standard output and standard error are captured together, and the last 8 KiB are kept. See [Log records](#log-records-of-a-hook).

### The shell on each platform

| Platform | Command |
| --- | --- |
| Linux, macOS | `sh -c <script>` |
| Windows | `cmd.exe /C <script>` |

No setting changes the shell.

On Linux and macOS, a script that needs `bash` or a login profile (`nvm`, `rbenv`) starts it itself:

```yaml
hooks:
  after_create: |
    bash -lc 'nvm use 20 && npm ci'
```

On Windows, the script uses the syntax of `cmd.exe`: `%SORTIE_WORKSPACE%`, not `$SORTIE_WORKSPACE`. `cmd.exe /C` executes only the first line of a script that has several. Join the commands with `&&`, or call a script file.

### Scripts in files

A hook can call a file instead of holding the script, which gives the script an editor mode and a linter. A relative path starts at the workspace, not at `WORKFLOW.md`, so the file below comes from the cloned repository and must be executable:

```yaml
hooks:
  after_run: ./hooks/post-run.sh
```

## Variables Sortie sets

Every hook receives these variables:

| Variable | Value |
| --- | --- |
| `SORTIE_ISSUE_ID` | The tracker's internal id of the issue |
| `SORTIE_ISSUE_IDENTIFIER` | The readable key, for example `PROJ-123` |
| `SORTIE_WORKSPACE` | Absolute path of the workspace |
| `SORTIE_ATTEMPT` | Number of the attempt, `0` on the first; the same number as [`attempt`](prompt-templates.md#attempt) in a prompt |

`after_create`, `before_run`, and `after_run` also receive these, each only when it has a value:

| Variable | Value |
| --- | --- |
| `SORTIE_SSH_HOST` | The SSH worker of the attempt |
| `SORTIE_RULE_NAME` | Name of the dispatch rule the attempt runs under |
| `SORTIE_STAGE` | The `stage` label of that rule, spelled as in `WORKFLOW.md` |

A variable without a value is absent, not empty. A script under `set -u` reads `${SORTIE_STAGE:-}`.

### `before_remove` receives less

Sortie gives `before_remove` no SSH host, no rule name, and no stage. A script that deletes a remote copy of the workspace has to learn the host another way, for example from a file that `before_run` wrote into the workspace.

The identity depends on what removes the workspace:

| Removal | `SORTIE_ISSUE_ID` | `SORTIE_ISSUE_IDENTIFIER` | `SORTIE_ATTEMPT` |
| --- | --- | --- | --- |
| A run ends after its issue became terminal | Internal id | Readable key | That attempt |
| Cleanup at startup, and the periodic sweep | Directory name | Directory name | `0` |

The directory name equals the readable key unless the key holds characters that a [workspace key](../orchestration/workspaces.md) replaces. A `before_remove` that calls the tracker by internal id therefore fails for workspaces removed by the sweep or at startup.

### Rule name and stage

Sortie decides `SORTIE_RULE_NAME` and `SORTIE_STAGE` once, when the attempt starts, from the recorded rule name and the configuration in force. Every hook of the attempt receives the same pair, whatever happens to the issue's labels or to `WORKFLOW.md` meanwhile.

- `SORTIE_RULE_NAME` is absent when no named rule was selected: no rules, a rule without `name`, the workflow-wide fallback, or `dispatch.default`.
- `SORTIE_STAGE` is absent when the rule name is absent, when the rule has no `stage`, and when the rule no longer exists.
- A retry or a reaction run that keeps its rule receives the recorded name, also after the rule was removed from `WORKFLOW.md`, and the stage from the configuration in force when it starts. A retry that is routed to another rule receives the values of that rule.

`SORTIE_STAGE` holds the label, while [`stage.current`](prompt-templates.md#stage) in a prompt holds the rule name.

A rule named `default` shares its recorded name with the selection of `dispatch.default`, and the record does not say which of the two was meant. The variables carry the values of that rule only while it exists and `dispatch.default` can select no issue: it names neither `agent` nor `template`, or a catch-all rule is configured. Otherwise both are absent, so give the rule another name. After a reload replaces `dispatch.default` with a rule named `default`, a waiting retry or reaction run of the old selection receives the values of the rule.

### Variables of `after_run`

| Variable | Value |
| --- | --- |
| `SORTIE_RUN_OUTCOME` | `succeeded`, `stopped`, `failed`, or `cancelled` |
| `SORTIE_SELF_REVIEW_STATUS` | `disabled`, `passed`, `cap_reached`, or `error`; see [Result of the phase](../orchestration/self-review.md#result-of-the-phase) |
| `SORTIE_SELF_REVIEW_SUMMARY_PATH` | Absolute path of `.sortie/review_summary.md`; absent when self-review did not run or wrote no summary |

`stopped` means that the run needed input, stopped at a budget or a usage limit, or ended with the agent declaring `blocked`. A hook that commits and pushes can skip every value other than `succeeded`, as the first example does.

The outcome can differ from the recorded one in two cases:

- Sortie decides the value before it looks for evidence of work. An attempt whose handoff [the evidence policy](../orchestration/handoff.md) then withholds reads `succeeded` and is recorded as failed.
- A cancellation that arrives while the hook runs can leave the hook with `failed` for an attempt recorded as cancelled.

## Inherited environment

A hook does not inherit the environment of the Sortie process. It receives the variables above, the variables on the list of its platform, and the variables of the Sortie process whose names start with `SORTIE_`. Everything else is stripped, for example `JIRA_API_TOKEN`, `AWS_ACCESS_KEY_ID`, and `GIT_SSH_COMMAND`.

| Platform | Inherited by name |
| --- | --- |
| Linux, macOS | `PATH`, `HOME`, `SHELL`, `TMPDIR`, `USER`, `LOGNAME`, `TERM`, `LANG`, `LC_ALL`, `SSH_AUTH_SOCK`, `XDG_RUNTIME_DIR`, `DBUS_SESSION_BUS_ADDRESS` |
| Windows | `PATH`, `SYSTEMROOT`, `COMSPEC`, `PATHEXT`, `USERPROFILE`, `TEMP`, `TMP`, `APPDATA`, `LOCALAPPDATA`, `HOMEDRIVE`, `HOMEPATH`, `USERNAME` |

On Windows, names match whatever their letter case.

These variables never reach a hook from the Sortie process, although their names would qualify:

- `SORTIE_SETUP_TOKEN`, and each variable that the [`access` block](../server/authentication.md) names, because they are secrets of the server.
- `SORTIE_RULE_NAME` and `SORTIE_STAGE`, because an inherited value would stand in for a rule the hook does not run for.

A variable that Sortie sets for the hook replaces an inherited one of the same name. One that Sortie does not set is inherited like any other: a `SORTIE_SSH_HOST` in the environment of the Sortie process reaches `before_remove`.

### Giving a hook a secret

- Set it in the environment of the Sortie process under a name that starts with `SORTIE_`, for example `SORTIE_GIT_TOKEN`. An entry of the `.env` file does not count, because Sortie reads that file for its own settings and does not export it.
- Or let the script load it from a file or a secrets manager.

`git` over SSH finds its key through `SSH_AUTH_SOCK` or through `~/.ssh` under `HOME`.

## Processes a hook leaves behind

When the shell of a hook exits, whatever its status, Sortie terminates every process left in the process group of the hook (on Windows, in its Job Object). The same happens after a timeout or a cancellation. A background command in the script ends with the hook:

- Linux and macOS: `&`, `nohup ... &`, `( ... & )`, and on Linux `systemd-run --scope`.
- Windows: `start /b`, `pg_ctl start`, and `pm2 start`.

Sortie repeats the termination until no process is left, for at most 2 seconds.

On Linux and macOS a process that starts a session of its own leaves the group and survives. On Windows a process leaves the Job Object only when something outside the job starts it.

### Services that must outlive a hook

Start such a service through a supervisor that runs outside the hook:

| Platform | Route | Prerequisite |
| --- | --- | --- |
| Linux, container engine | `docker compose up -d`, `docker run -d` | The user reaches the Docker daemon: group membership, `sudo`, or a rootless context |
| Linux, systemd user unit | `systemctl --user start`, `systemd-run --user` without `--scope`, `brew services start` as a non-root user | A running user manager, and `XDG_RUNTIME_DIR` or `DBUS_SESSION_BUS_ADDRESS` |
| Linux, systemd system unit | `systemctl start` | Sortie runs as `root`, or a polkit rule grants its user `org.freedesktop.systemd1.manage-units` |
| macOS, launchd | `brew services start` | The user is logged in at the graphical console |
| macOS, Docker Desktop | `docker compose up -d`, `docker run -d` | Docker Desktop has started for the user |
| Windows, Service Control Manager | `Start-Service`, `sc start` | The service is installed, and the account holds `SERVICE_START` on it |
| Windows, Docker Desktop | `docker compose up -d`, `docker run -d` | Docker Desktop is running for the user |
| Windows, Task Scheduler | `schtasks /run /tn <task>`, `Start-ScheduledTask` | The user registered the task, and it runs in the user's security context |

`DOCKER_HOST` is not inherited, so a script that needs it sets it. A user manager runs during a login session, or always when lingering is enabled.

Prefer a route that keeps the service across runs. `docker compose up -d` recreates a container only when its configuration or image changed. These commands can return before the service is ready, so a script whose next step uses the service waits until it accepts connections.

### Windows without a Job Object

Sortie creates the shell suspended, assigns it to a Job Object, and then resumes it, so that no child can start outside the job. If the job cannot be created or assigned, Sortie logs `process group assignment failed` and runs the hook anyway. Termination then reaches only the shell itself, and Sortie checks afterwards for processes that descend from it.

A hook whose deadline passes before the shell was resumed never executes and is reported as timed out. One whose attempt is cancelled by then does not execute either and is reported as cancelled, with `hook cancelled` in the error. A shell that cannot be resumed is reported as a failed start.

## Log records of a hook

| Level | Message | When |
| --- | --- | --- |
| `INFO` | `running hook` | Before the start |
| `DEBUG` | `hook completed` | After a success that produced output |
| `WARN` | `after_create hook failed, rolling back workspace` | `after_create` failed or timed out |
| `WARN` | `before_run hook failed`, `after_run hook failed`, `before_remove hook failed` | That hook failed or timed out |
| `INFO` | `leftover processes terminated after the command exited` | The shell exited on its own and left processes that Sortie terminated |
| `WARN` | `subprocess output was not fully collected before the launch returned` | A process outside the group held the output open for 5 seconds after the exit |
| `WARN` | `subprocess group termination failed after the launch returned` | Sortie could not confirm that all processes are gone |
| `WARN` | `process group assignment failed` | Windows: the shell could not be put into a Job Object |
| `WARN` | `process resume failed` | Windows: the shell was created but could not be resumed |
| `WARN` | `subprocess tree did not settle` | Windows without a Job Object: a descendant still runs, or could not be checked |

The records that name a hook carry `hook` and `workspace`. A failure adds `error`, and `hook_output` when there was output. `hook completed` carries `hook_output` too. Output that was cut starts with `[truncated: showing last 8192 bytes of hook output]`.

The `subprocess` and `process` records carry neither `hook` nor `workspace`. They name the launch by `command`, the file name of the shell, and the `process` records also by `dir`, the working directory.

On Windows, a process in the Job Object that Sortie cannot open or query counts as still running.
