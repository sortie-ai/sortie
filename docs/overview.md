# Sortie overview

Sortie is a long-running service that reads issues from a tracker, creates an isolated workspace for each issue, and runs a coding agent session in that workspace. It exists so that a team can hand issues to coding agents as a repeatable service instead of starting agents by hand or from scripts.

This document describes what Sortie is for, what it leaves out, its components, and what a deployment is. The rules of each component stand in the documents that the [index](README.md) names.

## What Sortie does and where its job ends

Sortie polls the tracker, selects eligible issues, and runs an agent session for each of them with bounded concurrency. The orchestrator decides what runs, retries, and stops, and it keeps its state in a durable store, so stored retries and the history of finished runs survive a restart. `sortie --once` is the one-shot form: it finishes the work that one poll finds and exits ([once mode](orchestration/once-mode.md)).

Sortie solves these operational problems:

- Running an agent on an issue becomes a service instead of a manual script.
- Each agent starts in the workspace directory of its issue. Only the sandbox of its runtime, if it has one, [keeps it there](security.md#what-an-agent-can-reach).
- The agent prompt and the runtime settings live in the repository, in `WORKFLOW.md`, so a team versions them with its code.
- An operator can watch and debug many agent runs at the same time.

Sortie is a scheduler, a runner, and a tracker reader. Free-form changes to an issue belong to the coding agent, which makes them with the tools of its session. The orchestrator writes to the tracker only to report an event it observed, never to express a judgment about the work: it moves the issue to a configured state, adds and removes labels, and posts comments ([tracker writes](trackers/tracker-writes.md)).

A successful run does not have to end in `Done`. It can end at a handoff state that the workflow defines, for example `Human Review`, or move the issue to the next stage of a chain.

## Goals

- Poll the tracker on a fixed cadence and dispatch work with bounded concurrency.
- Keep one authoritative orchestrator state per deployment for dispatch, retries, and reconciliation.
- Give each issue a deterministic workspace and keep it across runs.
- Stop a run when a change of the issue's state makes the issue ineligible.
- Recover from transient failures with exponential backoff.
- Load runtime behavior from a `WORKFLOW.md` that the repository owns.
- Show an operator what happens, at least through structured logs.
- Survive a restart without losing retry queues, session metadata, or run history.
- Accept a new issue tracker or a new coding agent runtime as an adapter, without a change to the core orchestration logic.

## Non-goals

- A control plane shared by parties that do not share a trust boundary. Teams and workflows in one deployment are scopes within one trust boundary, not tenants.
- A frontend application that is deployed separately.
- A prescribed dashboard or terminal interface.
- A general workflow engine or a distributed job scheduler.
- Built-in business logic for how to edit issues, pull requests, or comments. That logic lives in the workflow prompt and the tools of the agent.
- Sandbox controls stronger than those of the coding agent and the host operating system.
- One mandatory approval, sandbox, or operator confirmation policy. Some deployments run in a trusted environment with high trust, and others need stricter approvals or a sandbox. Sortie documents its own trust and safety posture ([security](security.md)) and leaves the choice to the deployment.

## Components

- **Workflow loader**: reads `WORKFLOW.md` and splits it into the YAML front matter and the prompt template.
- **Configuration layer**: turns the front matter into typed settings, applies defaults and environment variables, and validates the settings before dispatch. Process-wide settings (the store, the HTTP server, logging, the workflows with their scopes, and the deployment-wide caps) belong to a process-level configuration. A deployment with one workflow and no process-level file reads them from the front matter of that workflow.
- **Issue tracker client**: the adapter interface over issue trackers. It reads candidate issues and the state of given issues, and turns each tracker's payload into one issue model.
- **Orchestrator**: owns the poll tick and the authoritative runtime state, and decides which issues to dispatch, retry, stop, or release. It is the coordinator of the deployment.
- **Workspace manager**: maps an issue to its workspace path, creates the directory, runs the hooks, and removes workspaces of finished issues. An opt-in retention limit also removes old ones.
- **Agent runner**: prepares the workspace, builds the prompt, runs the session through the configured agent adapter, and relays agent events to the orchestrator. An opt-in self-review loop can follow the coding turns.
- **Store**: keeps retry queues, session metadata, the workspace registry, token accounting, run history, and identity. It is an embedded SQLite file, or a PostgreSQL database that the operator selects ([the store](storage/stores-and-migrations.md)).
- **Status surface**: the HTTP server with the dashboard, the JSON API, health probes, and metrics. It starts unless it is disabled, and orchestration is correct without it ([HTTP server](server/http-server.md)).
- **Logging**: writes structured logs to one or more sinks.
- **CI status provider**: reads the CI result of a commit and the checks of a pull request, with an optional log excerpt of a failure. It is read-only and never starts or manages a pipeline ([operations](trackers/forge-contract.md#operations-of-cistatusprovider)).
- **SCM adapter**: reads review comments, review decisions, mergeability, and label events of a pull request. It can also merge a pull request, delete its branch, and remove a command label. Every configured reaction that works on a pull request uses it ([operations](trackers/forge-contract.md#operations-of-scmadapter)).

The CI status provider and the SCM adapter are separate because they answer different questions: the first reports on a commit and its checks, the second reads and changes a pull request.

## Layers and the direction of dependencies

- **Policy layer**: the prompt in `WORKFLOW.md` and the team's own rules for handling issues, validation, and handoff.
- **Configuration layer**: typed settings with defaults, environment variables, and normalized paths.
- **Coordination layer**: the orchestrator with polling, eligibility, concurrency, retries, and reconciliation.
- **Execution layer**: the workspace on disk and the agent process.
- **Integration layer**: tracker adapters, agent adapters, CI status providers, SCM adapters, and notification backends. Each family holds several adapters behind one contract.
- **Observability layer**: logs and the status surface.

Dependencies between layers run in one direction:

- The status surface depends on the coordination layer. The coordination layer never depends on the status surface.
- The coordination layer depends on the configuration and execution layers. Neither depends on the coordination layer.
- The coordination layer reaches an adapter only through its contract and the registry of kinds. It never imports an adapter.
- An adapter never depends on the orchestrator or on another adapter, so a new integration is an addition behind an existing contract.

Logging is the one part of the observability layer that every layer uses. It depends on none of them.

## External dependencies

Sortie depends on these systems outside its own process. The reasons for a concrete library stand in the [decision records](decisions/README.md).

- The API of the issue tracker, reached through the adapter that `tracker.kind` names.
- The local filesystem, for workspaces, the workflow file, and the embedded store.
- The executable of a coding agent, reached through the configured agent adapter.
- Credentials from the host environment for the tracker and the coding agent.
- SQL storage: embedded and in-process without an external server, or a PostgreSQL server that the operator selects.
- File change notification from the operating system, for live reload of the workflow file. It needs no external daemon.
- Optional tools that fill a workspace, for example a version control client that a hook calls.
- The API of a CI platform, only when CI feedback is configured.
- The API of a source control platform, only when a reaction that reads or changes a pull request is configured.
- The API of a notification service, and the SSH hosts of remote sessions, only when they are configured.

Sortie exposes Prometheus metrics itself and does not need a metrics server. It also sends one kind of request on its own account, the [price table download](security.md#outbound-requests).

## Deployment: one store and one coordinator

A deployment is one store and one active coordinator. The coordinator is the orchestrator process. It polls, claims, dispatches, retries, and reconciles for every workflow of the deployment, and it is the only process that writes the store while it runs. A single Sortie process without remote execution is a deployment whose coordinator is also its only execution host.

Every record belongs to a scope. The deployment scope is the root of the scope tree, team scopes sit below it, and workflow scopes below those. Caps, spend budgets, secret references, host pools, and role bindings attach to scopes.

A default team scope always exists. A deployment that names no team therefore behaves like a deployment with a single team, and an API route without a scope means the default scope.

These documents hold the other rules of a deployment:

- [Trust boundary](security.md#trust-boundary): what a deployment shares, and when an organization needs more than one.
- [The store](storage/stores-and-migrations.md): the single writer, the standby coordinator, workflow identifiers, execution hosts and their leases, and the view across deployments.
- [SSH workers](agents/ssh-workers.md): agent sessions on remote hosts.

## Polling and webhooks

Sortie learns about changes in the tracker only by polling, and the poll is the source of truth for reconciliation. Sortie receives no webhooks from a tracker, and a tracker adapter MUST NOT depend on webhook delivery.

## What an operator can do to a running Sortie

- **Edit `WORKFLOW.md`.** Sortie detects the change and applies the prompt and most runtime settings without a restart ([dynamic reload](configuration/loading-and-reload.md#reload-while-sortie-runs)).
- **Change the state of an issue in the tracker.** A terminal state stops the running session and removes the workspace. A state that is neither active nor terminal stops the session and keeps the workspace, except that a run started by a reaction or a label command goes on in the handoff state ([reconciliation](orchestration/reconciliation.md#what-a-state-does-to-a-run)).
- **Remove the state label of an issue**, on a tracker that derives the state from labels. If the issue stays without a state, its session stops and the workspace stays ([reconciliation](orchestration/reconciliation.md#an-issue-that-reads-no-state)). A new label for an active state makes it a candidate again.
- **Raise a daily, weekly, or monthly cost ceiling above what was spent, or remove it.** Dispatch resumes when no such ceiling holds it any more ([spend ceilings](orchestration/spend-ceilings.md#when-a-spend-hold-ends)).
- **Run a scheduled retry now.** The request skips the hold for a provider usage limit, so it tests whether the provider's allowance reopened early. A normal end of that run lifts the holds it proves open ([retry request](server/api-rules.md#retry-check-and-acknowledge)).
- **Restart the service** to recover the process or to deploy a version. A restart is not the normal way to apply a changed workflow.

The API also has operator actions that start a poll, check a pending reaction, and acknowledge an attention item. The [index](README.md#server-and-api) shows how to list them.
