# The store: `db_path`, the store lock, migrations, and PostgreSQL

Sortie keeps its durable state in one store: retries, run history, parks, reaction records, and operator accounts. A restart continues from it. By default the store is an embedded SQLite database file. An operator can select a PostgreSQL database instead.

One process writes the store at a time. That is the [coordinator](../overview.md#deployment-one-store-and-one-coordinator), or an administration command while no coordinator runs. The tables are described by subject: [runs](tables-runs.md), [usage, turns, and events](tables-usage.md), [issue state](tables-issues.md), [reactions](tables-reactions.md), and [identity and audit](tables-identity.md).

| Key | Type | Default | Environment variable | Applies | Effect |
| --- | --- | --- | --- | --- | --- |
| `db_path` | string, a path | `.sortie.db` beside the workflow file | `SORTIE_DB_PATH` | At the next start | Path of the SQLite database file |

## The path in `db_path`

- An absolute path is used as it is. A relative path starts at the directory of the workflow file, not at the working directory of the process.
- A leading `~` or `~/` becomes the home directory, and `$VAR` is replaced from the environment.
- `SORTIE_DB_PATH` wins over `db_path`. Its value follows the same rules, except that `$VAR` in it is not replaced.
- An empty string or `null` means the default path.
- A value that is empty only after `$VAR` was replaced stops the start with `config.db_path: resolved to empty (check environment variable)`.
- Any other type stops the start, for example with `config.db_path: expected string, got integer`. `sortie validate` reports both errors.
- SQLite takes everything from the first `?` in the path as driver parameters. Readers open the same file and ignore the parameters.

A reload accepts a changed `db_path`, but the open database stays in use until the next start.

### Moving to another database file

With a path to a file that does not exist, the next start creates an empty database. Nothing is carried over: run history, retries, parks, and accounts stay in the old file.

To keep them, stop Sortie, copy the database file to the path, and start Sortie again. If a `-wal` file is still beside the old database, which happens after a crash, copy it too and keep its suffix, because it can hold committed changes.

## Files beside the database

| File | Content |
| --- | --- |
| `<database>-wal`, `<database>-shm` | Journal files of SQLite. They exist while a process has the database open, and can remain after a crash |
| `<database>.price-table-shared.json`, `<database>.price-table-operator.json` | The last price tables accepted from a [download](../observability/pricing.md#kept-copies) |
| `.sortie/<database name>.lock` | The store lock |
| `.sortie/<database name>.setup-token` | The setup file, which holds the token for the [first administrator](../server/admin-commands.md#the-setup-file) |
| `.sortie/<database name>.sock` | The [host socket](../server/admin-commands.md#the-host-socket) for `sortie admin`, on Linux and macOS |
| `.sortie/.gitignore` | `*`, so that Git ignores the directory |

[`server.data_dir`](../server/http-server.md#settings-of-the-server-block) moves the setup file and the host socket elsewhere. Sortie finds the directory of the lock after it has resolved links to the database, so two spellings of one path meet on one lock.

### Who can read the files

The database holds the identity records and the audit trail, so on Linux and macOS Sortie creates it with mode `0600` before the database driver opens it. The journal files take the same mode. A `-shm` file left over beside a missing database is set to `0600` too.

Sortie never changes the mode of an existing database. While every local account can read the database or one of its journal files, each start logs the warning `database file mode lets other local accounts read it` with the list `files`. Read access of the group draws no warning. Run `chmod 600` on each listed file, unless another account runs `sortie stats`.

With mode `0600`, `sortie stats` has to run as the account that runs Sortie, or as root.

On Linux and macOS the `.sortie/` directory has mode `0700`. When Sortie or `sortie admin` runs as root and the database belongs to another account, the directory and the lock file go to that account.

On Windows modes have no effect. The database and the `.sortie/` directory take the access list of their parent directory. Only the setup file has an access list of its own: the system, the administrators, the account that runs Sortie, and the owner of the database can open it.

## One Sortie per database

One running Sortie uses a database at a time, `sortie --once` included. Two of them would dispatch the same issues twice and overwrite each other's records. A coordinator takes the single-writer guard before it opens or migrates the store, and gives it up after it has closed the store. No setting turns the guard off.

On SQLite the guard is the store lock: an exclusive lock of the operating system on `.sortie/<database name>.lock`. A second Sortie waits up to 5 seconds for it, then refuses to start and exits with status `1`. There is no standby on SQLite.

These commands take no lock and run beside a running Sortie:

- `sortie validate` and `sortie --dry-run`, which do not open the database
- `sortie stats` and `sortie mcp-server`, which are [readers](#readers)

`sortie admin` uses the host socket of the running Sortie. When nothing listens there, it takes the lock itself, and it writes only to a database with exactly the migrations of its own release.

### The refusal

The refusal goes to standard error: as plain lines in the text log format, and as one `ERROR` record in the JSON log format. It has one of these causes:

| Cause | What the refusal says |
| --- | --- |
| The same project is already running | Which process holds the database, that a second one needs a database of its own only for other issues, and how to replace the running one |
| Another project uses the database | Which process holds it, and how to give this project its own database |
| The holder left no name in the lock file | That it is probably a `sortie admin` command. Start Sortie again when that has finished |
| The lock cannot be taken at all | The lock file and the reason of the system |

To run a second Sortie, give it its own database:

- Set `db_path` in its workflow file, or `SORTIE_DB_PATH`.
- When both use one workflow file, set `SORTIE_DB_PATH` for the second one alone. A change in the workflow file, or in an env file that both read, also moves the running one at its next start.
- When both serve HTTP on one machine, give the second one another port with `--port`.

The second database starts empty, so its dashboard and API can need a [first administrator](../server/admin-commands.md#create-the-first-administrator) of their own. Two Sorties that select the same issues run them twice, also with separate databases. To replace a running Sortie, stop it first.

### Rules of the lock file

- The lock alone decides who owns the store. The name in the file only serves the message of a refusal: the coordinator writes its project, workflow path, process ID, and host there, and a command that takes the lock leaves the file empty.
- The lock ends with its process, a crash included. It does not pass to a child that still runs. A leftover lock file holds no lock and needs no cleanup, and the next owner empties it before it writes its own name.
- Sortie never deletes the lock file. Do not delete it while Sortie runs: a second Sortie would create and lock a new file.
- A coordinator MUST NOT lock the database file itself. On macOS, on Windows, and on network disks such a lock keeps SQLite out of its own database.
- Where the lock cannot be taken, a start and an admin command MUST be refused with the reason of the system. The lock needs a real `.sortie/` directory that the account can write to, on a disk that supports file locks. A symbolic link in place of the directory is refused.

### Setups the lock does not cover

Do not share one database across these setups, because neither side sees the lock of the other:

- Windows and WSL
- a bind mount of Docker Desktop on a Mac (a named volume works)
- hard links to one database file, which SQLite does not support either
- a Sortie release from before the lock existed. Stop every older Sortie before an upgrade

## Migrations

A migration is a numbered change of the schema. Migrations ship inside the binary, and each store has its own, written in its SQL dialect. Every store carries the same tables.

The coordinator applies the missing migrations at every start, in order and before normal operation. Nothing else migrates: a reader and an admin command never change the schema. The table `schema_migrations` holds one row per applied migration, with its number and the time in whole seconds.

| State of the store | What a start does |
| --- | --- |
| No recorded migration | The store counts as new and takes all migrations in one transaction. A start that fails before the commit records none, so the next one again treats the store as new and sets no [legacy-trust marker](tables-identity.md#auth_state) |
| Some recorded | Each missing migration runs, and records its number, in a transaction of its own |
| One recorded that the binary does not know | The start fails with `failed to migrate database`, because a newer release wrote the store |

Going back to an older release therefore needs a copy of the database from before the upgrade. On a database of another release, `sortie admin` refuses and changes nothing, while `sortie stats` [reads what it can](../observability/run-statistics.md#databases-of-older-versions).

### Rules for a new migration

- A migration SHOULD only add columns and tables. A destructive one needs an explicit version of its own.
- The number of each migration is recorded after its last statement. The migration that introduces identity reads a recorded number as proof that an earlier release created the store.
- The time of some migrations is data. The one that creates `reaction_activity` dates the [first recorded passes](tables-reactions.md#reaction_activity), and the one that creates `run_turns` dates the [first recorded turns](tables-usage.md#run_turns-and-run_turn_models).
- A nullable column without a default keeps "not recorded" apart from "recorded, none" in older rows. The documents of the tables say what an older row holds there.

## Access from the code

Callers reach the store through storage contracts, one per domain, that name records and operations but no SQL and no driver. The SQLite store implements them in a component of its own, which holds the driver, the connection setup, the dialect, and the migrations. PostgreSQL implements the same contracts in a sibling component, so neither the contracts nor their callers depend on a store. Only the place that opens the database does.

An operation that has to see or change two domains at one instant is a single operation of one contract, and every store MUST carry it out atomically. Each tables document names the transactions of its tables.

### The writing connection on SQLite

The coordinator writes through a handle with one connection. These rules apply to it:

- **Durability.** A committed write MUST survive a power loss, because an undone disable, revocation, or switch to [mode `on`](tables-identity.md#auth_state) gives access back. SQLite therefore runs with a write-ahead log and `synchronous=FULL`.
- **Identity writes do not overlap.** Writes that read or change more than one identity record, their audit events not counted, MUST NOT overlap. Otherwise two calls both pass a check that only one may pass. The one connection ensures this.
- **One open statement.** A second statement opened beside the first waits for the connection forever. So a read first gets any other value it needs.

The HTTP server writes identity records through this handle too, the last use of a session or an API token included. Those writes do not pass through the event loop, because they change no orchestrator state.

### Reads of the JSON API

The run and issue routes, and the routes for the events of a run, read the store through the writing connection, on the goroutine of the request. The state route makes one read there, of the [reaction activity](tables-reactions.md#reaction_activity) of the passes it shows, after it has taken its snapshot. The run and issue routes read that table too. Each read delays the next store call of the orchestrator by its own duration.

- The per-model parts of the served runs are read in one more statement, by run ID and only for the page, after the read of the runs has returned.
- The groups of `GET /api/v1/runs/issues` come from one streamed selection, which stops once it holds the groups of the page plus one. The runs and totals of each served issue are read after it has closed.
- A filter by issue goes through an index on the issue ID, the identifier, or the display identifier. No index serves the time range, so filters that match few runs read the history down to its start.

### Readers

A reader opens the store read-only, never writes, and never takes the lock or the lease. On SQLite a reader sees every change that was committed before its read began, and does not wait behind a write transaction.

- `sortie stats` and the stats routes open their own read-only connection for each report, so a long range delays no write. The turn records of running sessions come as a copy from the memory of the orchestrator, taken before the read and without I/O.
- The tool server `sortie mcp-server` opens one for the tools that read the history and the budget of an issue.
- The coordinator keeps one while it serves HTTP or the host socket, for the identity records a request needs: authentication state, principals, role bindings, sessions, API tokens, passwords, and single-use tokens.

A reader fails when the database does not exist, when the account cannot read it or a journal file, and when the file is not a database. [Errors of `sortie stats`](../observability/run-statistics.md#exit-status-and-errors-of-sortie-stats) lists the messages.

## PostgreSQL

SQLite is the default, and a production store for one coordinator. PostgreSQL is for operators who want managed backups and recovery, a store that is not tied to one disk, or a standby coordinator. It does not admit a second writer. See [ADR-0045](../decisions/0045-run-one-coordinator-over-one-store-per-trust-boundary.md).

An installation is one schema, and the operator MUST name it. There is no default name, because two installations with the same name would share a store without notice. With different schemas, several installations can use one server or one database.

The backend and its connection settings belong to the process-level configuration. A deployment with one workflow and no process-level file MAY set them in the front matter of that workflow, beside `db_path`. In a deployment with several workflows, a workflow file that sets a process-wide value is refused at load. Secrets of the connection use `$VAR`.

What SQLite keeps in files beside the database, such as the last accepted price tables, lives in the PostgreSQL store, so a standby finds it.

### Writer lease and standby

On PostgreSQL the single-writer guard is a writer lease: a row whose expiry the clock of the database server decides, and which the active coordinator renews. A second coordinator refuses to start unless its operator declared it a standby. The declaration stands outside the workflow file, because every checkout of that file would otherwise carry it.

- An expired lease proves silence, not death. A declared standby takes it. Any other process takes it only with proof that the old coordinator ended, or on the word of a person.
- Every write of a coordinator carries the generation of its lease. The check of the generation MUST NOT interleave with a takeover, so a write from a coordinator that lost the lease fails.
- An advisory lock that is bound to a connection is not enough for this guard, because the server frees it only once it notices that the connection is dead.
- A process whose tracker project the store does not know MUST change nothing until its operator confirms it.

### Transactions on PostgreSQL

A PostgreSQL store has several connections, so nothing else keeps identity writes apart. Each transaction that reads or changes more than one identity record MUST begin with a statement that only locks the `auth_state` row, which always exists. At Read Committed, a statement that waits for a lock still reads other rows as they were before the wait, so the lock has to come first.

### Moving from SQLite to PostgreSQL

The supported way is an offline copy:

1. Stop the coordinator.
2. Copy the SQLite store into an empty PostgreSQL database. The copy moves every table and the files with store state in one transaction, and verifies row counts and checksums.
3. Start the coordinator with PostgreSQL selected.

No process writes both stores, and there is no online migration. The copy MUST carry the rows of [`auth_state`](tables-identity.md#auth_state) and [`outdated_comment_cutover`](tables-reactions.md#outdated_comment_cutover) instead of those that the migrations of the new store wrote.

## Workflow identifiers and scopes

Each workflow has an identifier that is generated once, when the workflow is first registered, and stored. It is globally unique and never derived from the name or path of the workflow file.

A starting process finds its identifier by comparing its tracker project, workflow path, and issue filter with what the store recorded. No single one of these facts decides. A workflow that the store does not know gets a new identifier and starts with empty state of its own.

Every record keyed by an issue carries the workflow identifier. Two workflows whose trackers number issues identically therefore never share a row, and issue records of different deployments never collide. A merge of stores remaps only keys that are local to a store, and recomputes derived totals.

A record also carries its [scope](../overview.md#deployment-one-store-and-one-coordinator) wherever a cap, a budget, a credential, or a role binding is enforced per scope.

## Execution hosts and leases

Agent sessions run on execution hosts: the coordinator's own host, [SSH hosts](../agents/ssh-workers.md), and resident workers. An execution host MUST NOT write the store or hold the writer lease. Every fact it produces reaches the store through the coordinator, and a process on it that reads the store is a reader.

Each dispatched session has an execution lease, a row that names the host holding the session. The coordinator writes these rows.

- **Session the coordinator supervises itself.** Its lease has no expiry, because the writer lease of the coordinator fences it.
- **Session on a resident worker.** Its lease expires unless the heartbeat of the worker renews it. An expired lease returns the issue to dispatch.

A resident worker MAY open the connection to its coordinator when the coordinator cannot route into the worker's network. The coordinator never requires a route into that network. This channel is internal to the deployment.

### Sessions at a takeover

Where a standby is declared, a coordinator that cannot renew its writer lease MUST stop every session it supervises before the lease can expire. The standby that takes over treats every lease without expiry from the previous coordinator as ended.

A coordinator that was paused past its lease can still overlap its successor until it resumes, finds the lease lost, and stops its sessions. In that window the lease generation rejects its store writes, but nothing stops its agents from acting on the tracker or the forge.

## Across deployments

A hub is a separate process with an inventory store of its own. It gives a view across deployments by pull: the hub opens the connection and starts every request, and the deployment only answers. It reads each deployment through the public API, forwards operator actions through the same API, and never opens a deployment's store.

A deployment never opens a connection to a hub or any other aggregator. It exposes a stable deployment identity on its existing surfaces. A deployment that cannot be reached shows as stale since its last successful read.
