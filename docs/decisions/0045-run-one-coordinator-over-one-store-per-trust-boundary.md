---
status: accepted
date: 2026-12-16
decision-makers: Serghei Iakovlev
---

# Run One Coordinator Over One Store per Trust Boundary

## Context and Problem Statement

A Sortie process served one workflow file, one tracker configuration, and one SQLite database, and it made every dispatch decision in its own memory. That shape fits a developer with one repository. It does not say what an engineer with many repositories, a team, or an organization with single sign-on runs, and requests already pulled in opposite directions. One asked a single process to host several workflows over one store. Another asked for a view across independent instances. Operator authentication, team budgets, and a second database backend all depend on the answer, because each has to know whether a user, a cap, or a row belongs to a process, to a shared database, or to something in between.

The decision fixes the deployment model for every user group at once, so that work built now for one group never has to be re-cut for another. Only a small part of it is built first. The rest is recorded here so that each later step extends the model instead of replacing it.

Several facts about the code shaped the options. The SQLite store opened one connection for writes, and nothing guarded the database file against a second process. Every workflow file in one directory defaulted to the same `.sortie.db`. Retry entries were keyed by issue alone (`retry_entries.issue_id` was the primary key) while the GitHub adapter used repository-scoped issue numbers as identifiers, so two repositories in one store would have collided. Retry entries and parked issues were durable rows reloaded at startup, while the claim set and running sessions lived only in process memory. Remote execution over SSH already kept one orchestrator as the single source of truth for polling, claims, retries, and reconciliation, with the agent running on another host.

## Decision Drivers

1. **One vision for every user group.** A solo developer, an engineer with many repositories, a team, and an organization with single sign-on each get a supported shape, and the shape for the smaller groups is the degenerate case of the larger one.
2. **Zero setup stays the default.** A new user runs one binary with an embedded SQLite file and no external service, exactly as before.
3. **One authority per store.** The orchestrator serializes all state mutations through one authority. Correctness that rests on one decision point is cheaper to build and to reason about than coordination among peers.
4. **Organizations need one login, pooled caps, and one place to act.** A pooled budget reads one spend figure at every dispatch, and only one decision point over one store gives that figure without a distributed allocation protocol.
5. **Isolation where trust ends.** Parties that must not share credentials, data access, faults, or upgrade cadence must be separable without new code.
6. **Data stays where it is produced.** Nothing pushes run data across a deployment's boundary, and a view across deployments reads by pull.
7. **No capacity figure exists.** Nobody has measured how many sessions one Sortie process sustains, so no part of the design may depend on a throughput claim.

## Considered Options

- Sovereign instances federated by pull. Each team runs its own instance with its own store, and an organization is a federation of instances with a separate view on top.
- Active-active coordinators over a shared store. Every process is an interchangeable peer, and the decision that an issue is being worked on moves into claim rows that peers contend for.
- One coordinator and one store per trust boundary, with execution on hosts. One process decides for a whole deployment, teams and workflows are scopes inside it, and agent runs move out to execution hosts.

## Decision Outcome

Chosen option: **one coordinator and one store per trust boundary, with execution on hosts**, because it gives an organization one login and pooled caps enforced at one decision point while keeping one authority per store, and because its default deployment for a solo developer, a multi-repository engineer, or a single team is the binary they already run.

### The deployment

A **deployment** is one store and one active coordinator. The **coordinator** is the Sortie process that polls, claims, dispatches, retries, and reconciles. It is the only process that writes the store while it runs, and the only decision point for the deployment. An administration command may write identity records while no coordinator runs, and it holds the same guard while it does. A Sortie process with no remote execution configured is a coordinator whose own host is its only execution host.

Inside a deployment, every record belongs to a node of a **scope tree**. The tree has a deployment scope at its root, team scopes below it, and workflow scopes below those. A default team scope exists from the first release that carries the tree, so a deployment that never names a team keeps working unchanged, and an unscoped API route means the default scope. Each workflow carries a **workflow identifier** that is generated once when the workflow is first registered, persisted in the store, and globally unique. It is never derived from the workflow file's name or path. A starting process finds its identifier by comparing what it knows of itself (the tracker project, the path of the workflow file, and the filter that selects its issues) with what the store recorded, and no single one of these facts decides. A workflow the store does not know gets a new identifier and starts with empty state of its own. Every issue-keyed record carries the identifier, so two repositories in one store never collide, and issue records from different deployments never collide either. A later merge of stores therefore rekeys no issue record. It still remaps store-local keys, such as run identifiers, and recomputes derived totals, such as the stored size of retained agent events.

The deployment boundary is the trust boundary. Everything inside one deployment shares one coordinator, which holds every scope's tracker and forge credentials, one store administrator, one upgrade, and one fault domain. Solo developers, multi-repository engineers, and single teams run one deployment. An organization runs one deployment by default and splits into several only along trust boundaries, which means a separate deployment for any group whose credentials or data must stay out of another group's reach, whose upgrade schedule or fault domain must be independent of the others, or whose network cannot reach the shared coordinator (an air-gapped site, a regulated segment). A deployment of one team is exactly what the first considered option calls a sovereign instance, so that option survives as the degenerate case of this one.

### Execution hosts

Agent sessions run on **execution hosts**. The coordinator's own host is one, and SSH hosts are others, assigned from host pools that may be bound to a team scope. An execution host never writes the store and never holds the writer lease. A process on an execution host that reads the store opens it as a reader. Every fact it produces (agent events, the run result, the workspace's source-control metadata) reaches the store through the coordinator.

Each dispatched session has an **execution lease**, a store row that names the execution host holding the session. When the coordinator supervises the session itself, in process or over its own SSH connection, the row carries no expiry and is never renewed, because the coordinator's own liveness is the fence, so a laptop that sleeps does not lose its sessions on wake. Where a standby can take over, that fence is the writer lease described under PostgreSQL. Where a standby is declared, a coordinator that cannot renew its writer lease stops every session it supervises before the lease can expire, and a standby that takes the lease treats every lease without expiry from the previous coordinator as ended. A coordinator paused past its lease, by a frozen virtual machine for example, can still overlap with its successor until it resumes, finds the lease lost, and stops its sessions. The lease generation keeps its writes out of the store, but nothing stops what its agents do on the tracker or forge in that window. A resident worker, a long-running Sortie process on an execution host, keeps its sessions alive across a coordinator restart. Its leases carry an expiry that its heartbeat renews through the coordinator, and an expired lease returns the issue to dispatch with a fresh workspace.

A resident worker MAY open its connection to the coordinator (dial-out) when the coordinator cannot route into the worker's network. Dial-out is optional. The coordinator never requires a route into a worker's network, and it dials hosts it can reach, as it does over SSH. A worker is a principal of the deployment, enrolled by its operator, and the channel between them is internal to the deployment, in the same way as the SSH channel. The push rule governs a deployment's boundary, so results a worker returns to the coordinator that dispatched the session are not a push to an aggregator.

### What is shared and what stays per deployment

| State | Where it lives |
| --- | --- |
| Run history | The deployment's store, under the workflow scope. A view across deployments reads it live through each deployment's API and keeps no copy. |
| Retry and parked state | The deployment's store, under the workflow scope, as durable rows the active coordinator reloads at startup. Only that coordinator acts on them. |
| Concurrency caps | Per workflow, per team scope, and per deployment, enforced by the coordinator at dispatch, plus a slot limit per execution host and per host pool. No cap spans deployments. |
| Spend budgets | Per scope, pooled at the team or deployment scope or partitioned per workflow, checked by the coordinator before each dispatch against the recorded spend and the live estimate of running sessions within the budget's scope and the scopes below it, so a partitioned budget never counts another scope's spend. A budget is a ceiling on new dispatch, as the instance spend ceiling already is: reaching it holds dispatch and stops no running session, so the final spend can pass it by what sessions already running spend. No budget spans deployments. |
| Users, tokens, sessions, and role bindings | The deployment's store, never process memory or local files, so a standby coordinator serves them after takeover and a revocation takes effect everywhere at once. Role bindings name a scope. Several deployments of one organization share identity through the organization's identity provider, not through a shared user table. |
| Workspaces, agent processes, and agent CLI credentials | The execution host. |

### PostgreSQL

A second database backend is not required by this model, and the model is complete on SQLite. PostgreSQL is offered because operators ask for it and the model gives it a defined role, not because coordination needs it. SQLite remains the default and a production store for one coordinator.

PostgreSQL is a store the operator selects. It does not enable several writers. A PostgreSQL store has one active writer, the coordinator, exactly as a SQLite store does. Its value is operational. It brings managed backups and point-in-time recovery from the database service, a store not tied to one disk, and a declared standby coordinator on another host that takes over when the active one dies. Shared use of one store by several active writers belongs only to the active-active extension described below, which is deferred, so the PostgreSQL backend builds no multi-writer behavior.

The store backend and its connection settings belong to the process-level configuration layer. That layer owns everything process-wide (the store, the HTTP server, logging, the list of workflows with their scopes, and the deployment-wide caps), while each workflow file keeps the settings of its own workflow. A deployment with one workflow and no process-level file reads the process-wide settings from that workflow's front matter, as before, so the existing `db_path`, `server`, and `logging` keys and a backend setting beside them form the single-workflow shortcut. In a deployment with several workflows, a workflow file that sets a process-wide value is refused at load. Connection secrets use the same `$VAR` indirection as other secrets, so a password never sits in a configuration file.

An installation on PostgreSQL is one schema that the operator names, so several installations can share a server or a database without sharing a store. The name has no default, because installations that share a default name merge silently.

Every store enforces a single writer, and one rule holds on both backends: a second coordinator refuses to start, unless its operator declared it a standby. The guard is taken before the store is migrated.

On SQLite the active coordinator holds an exclusive operating system lock on a separate file beside the database. It does not lock the database file itself, because on macOS, on Windows, and on network disks such a lock keeps SQLite out of its own database. The lock ends with its process. Where the lock cannot be taken, the coordinator refuses to start, because SQLite needs locks on the same disk. No standby exists on SQLite.

On PostgreSQL the active coordinator holds a lease row timed by the database server's clock and renews it. A standby is declared outside the workflow file, because every checkout of that file would otherwise carry the permission to take over. An expired lease proves silence and not death. A declared standby takes it. Any other process takes it only with proof that the old coordinator ended, or on the word of a person. Where no standby is declared, an outage of the database therefore stops no session. Every coordinator write carries the lease generation, and the check of the generation and a takeover cannot interleave, so writes from a coordinator that lost its lease fail. A process whose tracker project the store does not know is refused on PostgreSQL until its operator confirms it. On SQLite it starts with empty state of its own, because existing users already take turns on one file. A connection-bound advisory lock is not enough on its own, because the server frees it only when it detects the dead session, which on an abrupt host loss depends on TCP keepalive settings that can leave a standby waiting for hours.

Processes that open the store beside a running coordinator are readers. When this decision was taken they were the `sortie stats` command and the tool server the agent runtime launches (`sortie mcp-server`), which served the session tools and opened the store read-only by path. Both work on either backend and never become a writer. They never take the writer lock or the lease. On SQLite they open the file read-only, and on PostgreSQL they connect with read-only access.

The supported way to move a deployment from SQLite to PostgreSQL is an offline copy. The operator stops the coordinator, copies the SQLite store into an empty PostgreSQL database in one transaction that verifies row counts and checksums, and then starts the coordinator with PostgreSQL selected. Nothing writes both stores at once, and no online migration exists. On PostgreSQL, state that a SQLite deployment keeps in files beside its database, such as the last accepted price tables, lives in the store, so a standby finds it after takeover, and the offline copy carries that state into the store with the rest.

### Growth past one coordinator

Throughput is bounded by one coordinator. The first extension past that bound is to shard workflows across coordinators, with each workflow owned by one coordinator through a per-workflow lease row of the same shape as the standby lease, so in-memory authority per workflow stays as it is. Active-active coordinators, the second considered option, are an extension past sharding, triggered only by a measurement that shows a single workflow exceeds one coordinator's capacity or that the measured takeover gap of a lease-row standby is longer than deployments accept. That extension moves the claim set and running ownership into fenced claim rows and rewrites restart recovery around takeover. Everything outside the decision core (the scope tree, the identity rows, the execution leases, the API) is built so that it does not change when that happens.

### The view across deployments

**Pull**, in this record, means that the reader opens the connection and starts every data request, and the deployment only answers. The word names the opposite direction in tools where a remote agent fetches its desired state from a hub, so every component in this model is described by who opens the connection, who starts each request, and where the data lives.

A view across deployments is a hub, a separate process shipped in the same binary with its own store for its inventory of deployments. The hub never opens a deployment's store. It reads each deployment through that deployment's public API, as an authenticated client, and forwards an operator's action to the deployment that owns the issue through the same API. A deployment knows nothing about the hub and exposes a stable deployment identity on its existing surfaces. A deployment the hub cannot reach shows as stale since its last successful read, and actions against it fail without queueing. Thanos recommends this shape over push for a global view of one tenant's data, and Prometheus federation uses the same direction.

### The order of the multi-user work

The order follows from the model. A scope must exist before anything binds to it, and the root scope is enough for the first bindings. Identity has to live at the coordinator before workers or a hub can authenticate. The workflow identifier comes before the PostgreSQL backend, so that the tables of that backend carry their final keys from the first migration and the keys change once.

1. The single-writer guard on the SQLite store.
2. Operator authentication at the coordinator, with credentials and sessions stored in the store and role bindings that name a scope from the first release, and transport protection, because a team deployment is reached over a network.
3. Bootstrap of the first administrator, once per deployment.
4. Service accounts with hashed tokens. Execution-host principals reuse their shape.
5. The workflow identifier on every issue-keyed record. Two workflows that take turns on one store then no longer share a row.
6. The PostgreSQL backend, its writer lease, the declared standby, and the offline copy.
7. Several workflows in one coordinator. This means the process-level configuration layer, the scope tree with its default scope, workspace paths that keep two workflows' issues with the same identifier in separate directories while an existing workflow's workspaces stay where they are as workflows are added or removed, an event loop per workflow so one team's slow tracker cannot stall another's dispatch, and first-load isolation so one bad workflow file does not stop the others from starting.
8. Per-scope secret references and host pools bound to team scopes, with local execution off on a deployment that hosts several teams.
9. Sign-in through the organization's identity provider, with its groups mapped to roles on scopes. It depends on operator authentication and not on several workflows, so it can land before them.

Resident workers and the hub come after operator authentication and service accounts, which they depend on.

### What this keeps and revises of earlier decisions

From `0002-use-sqlite-for-persistence.md`:

- Kept. Driver 2, "The orchestrator serializes all state mutations through one authority", holds for every store, because the coordinator is that authority. SQLite in WAL mode stays the default store, with a pure-Go driver and no CGo, and the same constraint binds the PostgreSQL driver. Driver 3, operational inspectability, stands.
- Revised. Driver 1, "adding a database server contradicts this constraint", becomes this rule. Zero external dependencies is the default, the binary still ships with no runtime dependency, and an operator MAY select a PostgreSQL server as the store.
- Revised. "The entire state lives in a single file scoped to the project directory" and "This ensures per-project isolation (different projects never share state)" now read as one store per deployment, shared by that deployment's workflows under the workflow scope. Isolation between parties that must not share state comes from separate deployments. A single-workflow deployment keeps the default `.sortie.db` beside its workflow file.
- Revised. The rejection of PostgreSQL as "Unnecessary for a single-process orchestrator that serializes all writes through one authority" stays true about coordination and no longer decides the question. PostgreSQL is adopted for operations and standby takeover, never for a second writer.

From `0019-keep-usage-data-on-the-host.md`:

- Kept. "The orchestrator does not push to any aggregator. Aggregation, if built, pulls." The posture that Sortie transmits no usage data, the export contract of the stats envelope, and the constraints on any future outbound feature all stand. The external pull-based consumer it names is the hub described here.
- Revised. "A Sortie process serves one workflow file, one database, and one tracker configuration, with no notion of a tenant anywhere in its state" now reads that a deployment serves one or more workflows, each with its own tracker configuration, from one store, and that its scopes are divisions inside one trust boundary. Parties that do not share a trust boundary still never share a deployment, which is the part of the multi-tenant non-goal that stands.
- Revised. "Every process owns its own database" now reads that every deployment owns its store and its coordinator is the store's only writer while it runs. Readers such as `sortie stats` open it without writing.
- Revised. "The only network destinations it reaches are the tracker, forge, and agent endpoints its own configuration names" now also admits the database server the operator selects as the store and the execution hosts the operator configures or enrolls.

### Considered Options in Detail

**Sovereign instances federated by pull.** This option isolates failure, upgrade cadence, and credentials per team with no new code and keeps both earlier decisions almost word for word. It fails the organization. One login needs identity-provider verification on every instance, and a pooled budget needs a hub that moves allocations between stores through a write route on every instance, which is an eventually consistent control plane rebuilding the coordinator's job across stores, and whose allocations lag the spend they divide. The Jenkins pattern of a controller per team is the field example, and it gained a central plane for login, policy, and view on top. This option is kept as the shape of a single-team deployment and as the rule for splitting an organization along trust boundaries.

**Active-active coordinators over a shared store.** This option gives a dead peer's issues to another peer after one lease period and spreads the blast radius of a peer loss. Grafana and Concourse run replicas against one database in this way. Its failover is not faster than a lease-row standby, since both wait for a lease of the same length, and without active dispatch it reduces to the chosen option. It rewrites the orchestrator core and restart recovery around fenced claims, imports partition and lease-loss failures into a product whose non-goals exclude a distributed job scheduler, and solves a throughput problem nobody has measured. Woodpecker supports PostgreSQL yet runs one server. This option is recorded as the deferred extension above, with its trigger.

## Consequences

### Positive

- One workflow, one SQLite file, and one process remain the default deployment, and its users see no change.
- An organization gets one login, pooled and per-team caps read from one store, and one place to act from one coordinator.
- Every store keeps one writer, so dispatch correctness still rests on one decision point.
- The PostgreSQL backend has a closed contract. The operator selects it, one writer holds it under a lease, a standby is declared, readers never write, and an offline copy is the migration path.
- A globally unique workflow identifier keeps issue records of different deployments from colliding, so an organization that started with several deployments can consolidate them without rekeying issue records.

### Negative

- A person who runs two processes on one store, on purpose or because two workflow files in one directory share the default database, finds the second one refused after the upgrade and has to give it a store of its own.
- On PostgreSQL, a host that is lost without a declared standby needs a person to start its replacement.
- A file lock does not reach across every boundary. A Windows process and a WSL process do not see each other's lock, and some bind mounts of a container runtime on macOS are reported to grant it twice. The documentation names these setups as unsupported.
- One upgrade, one forward-only migration, and one coordinator fault reach every team in a deployment, and a per-team canary is impossible inside one coordinator. The mitigation is the rule for splitting along trust boundaries, not code.
- Isolation inside a deployment has to be built. It needs an event loop per workflow, per-scope secret references, host pools bound to teams, local execution off on deployments with several teams, and refusal of process-wide environment overrides when several workflows share a process. A deployment that runs several teams before these exist gives each team's local agent the environment of the whole process.
- The coordinator holds every scope's tracker and forge credentials.
- No measurement shows how many sessions one coordinator sustains. A load test with the mock agent kind, sweeping running sessions, workflows, and local against SSH execution, is owed before any claim about organization scale.
- Sessions launched over SSH end when the coordinator restarts, so an upgrade restarts every team's running sessions until resident workers exist.

## Confirmation

The decision holds while all of the following are true:

1. A second coordinator on a store that already has an active one refuses to start on either backend and changes nothing in the store. On PostgreSQL it waits as a standby only when its operator declared it one.
2. `sortie stats` and the tool server open the store on either backend and perform no write.
3. No code path on an execution host writes the store or takes the writer lease.
4. Two workflows whose trackers number issues identically run in one deployment without sharing a retry, park, or reaction row.
5. A deployment never opens a connection to a hub or any other aggregator.
6. On SQLite, a running coordinator reads and writes its store while it holds the guard on Linux, macOS, and Windows, and a coordinator that was killed leaves no guard behind.
7. On PostgreSQL, a process whose tracker project the store does not know changes nothing until its operator confirms it, and a process that was not declared a standby does not take over a lease that ran out in silence.
