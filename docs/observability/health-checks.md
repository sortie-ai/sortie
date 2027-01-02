# Health probes `/livez` and `/readyz`, and health checks

Sortie reports its own health in two places. The probes `/livez` and `/readyz` answer a container platform or a load balancer with a status code. The `health` object of `GET /api/v1/state` tells a person what Sortie checked, when, and why it failed. This document says what each of them measures, how they behave after a broken edit of the workflow file and during a stop, and which Kubernetes values fit. The meaning of each member is in [`openapi.json`](../openapi.json).

## The probes

| Probe | `200` | `503` | Use it for |
| --- | --- | --- | --- |
| `GET /livez` | The process serves HTTP and is not stopping | Sortie is stopping | Liveness |
| `GET /readyz` | Every check below passes | A check fails, or Sortie is stopping | Readiness and startup |

`/livez` runs no check. Without a session cookie in the request it does no I/O, so a slow or broken database cannot make a platform restart Sortie.

`/readyz` names each check in its body:

| Check | Passes when |
| --- | --- |
| `database` | The database answers a ping that the probe sends on each request. It does not read the result of the ping in `health.database`. |
| `preflight` | The dispatch preflight of the latest poll tick passed. Until the first tick of a start has run it, the check passes. |
| `workflow` | A configuration is in effect. It stays `pass` after an edit that fails to load. |

Both probes answer without a credential in every authentication mode and under any `Host` header. The TLS certificate is not a check of `/readyz`. But while Sortie has no certificate to serve, every TLS handshake fails, and so does a probe over HTTPS. An expired certificate is still served.

## `/readyz` after a broken edit of the workflow file

An edit that does not load makes `/readyz` answer `503`, but not at once and not through the `workflow` check:

1. Sortie notices the edit, fails to load it, and keeps the last configuration that loaded. `/readyz` still answers `200`. This step is missing for a mounted ConfigMap, because Sortie finds such an edit only at the next poll tick.
2. The next poll tick loads the file again as part of its preflight. The load fails, so the preflight fails, and `/readyz` answers `503` with `preflight: fail` and `workflow: pass`.
3. After the file is repaired, the next poll tick passes its preflight, and `/readyz` answers `200`.

A file that loads but fails another check of the preflight has the same effect from the next tick on.

`/livez` keeps answering `200`, so the platform does not restart Sortie. Running sessions continue, and a scheduled retry or continuation still starts a session when it comes due, with the last configuration that loaded. So a broken file does not stop the spending. Poll ticks dispatch no issue until the preflight passes.

In Kubernetes a pod that is not ready receives no traffic through its Service, so the dashboard and the API cannot be reached through the Service during that time. Read the cause in the log record `dispatch preflight failed`. An edit that Sortie noticed before the tick also logs `workflow reload failed`.

## Probes during a stop

`SIGTERM` or `SIGINT` starts a stop. From that moment `/livez` and `/readyz` answer `503`. All checks of `/readyz` then read `fail`, although none was run, so a `database: fail` during a stop does not mean a broken database.

The HTTP listener stays open while Sortie waits for its work to end, so a probe gets an answer instead of a refused connection. The listener closes after those waits, and new connections are refused from then on. A `--once` run that ends without a signal goes on answering as usual until its listener closes.

## How long a stop can take

Sortie waits for its work in this order. Each wait ends as soon as the work is done, so an idle Sortie stops at once.

| Wait | Limit | With defaults |
| --- | --- | --- |
| Agent sessions: cancel, stop, and record every run | `agent.stop_grace_ms` plus 45 s | 50 s |
| Triage commands of reactions | 35 s | 35 s |
| Tracker and forge writes and notifications under way | 35 s | 35 s |
| Open HTTP requests; event streams end before their next frame | 5 s | 5 s |
| Sum | `agent.stop_grace_ms` plus 120 s | 125 s |

The sessions stop in parallel, so their number does not change the limit. A wait that reaches its limit gives up on the work that is left and logs it: a warning such as `drain timeout exceeded, abandoning workers`, or the error `http server shutdown error` for open HTTP requests.

The limits cover the waits, not each step between them. Sortie finishes recording a run that it has begun to record, which can include a tracker request or a `before_remove` hook. A deployment whose `before_remove` hook is slow SHOULD add `hooks.timeout_ms` to the time it grants.

A second `SIGTERM` or `SIGINT` ends the waits for sessions, triage commands, and writes at once.

## Kubernetes values

`terminationGracePeriodSeconds` MUST be at least 120 plus `agent.stop_grace_ms` in seconds, which is 125 with the default of 5000 ms. Kubernetes kills the process when the period ends, so with a shorter one Sortie can be killed before it has recorded the runs that are still ending. Raise the period together with `agent.stop_grace_ms`.

This excerpt of a pod template has the values of [`examples/k8s/deployment.yaml`](../../examples/k8s/deployment.yaml):

```yaml
terminationGracePeriodSeconds: 125
containers:
  - name: sortie
    args: ["--host", "0.0.0.0", "/home/sortie/config/WORKFLOW.md"]
    ports:
      - name: http
        containerPort: 7678
    startupProbe:
      httpGet:
        path: /readyz
        port: http
      failureThreshold: 30
      periodSeconds: 2
    livenessProbe:
      httpGet:
        path: /livez
        port: http
      periodSeconds: 10
    readinessProbe:
      httpGet:
        path: /readyz
        port: http
      periodSeconds: 10
```

- **Host.** Sortie listens on `127.0.0.1` by default, where the kubelet cannot reach it. Bind it to the address of the pod, as `--host 0.0.0.0` does.
- **Startup.** The listener opens after the startup work, such as database migrations and the cleanup of workspaces. The startup probe allows 60 seconds for it. Raise `failureThreshold` when a start takes longer, because the kubelet otherwise restarts the container.
- **Liveness.** The probe needs no extra tolerance for a stop. When a pod is deleted, which includes a rollout, the kubelet stops its liveness probe ([kubelet source](https://github.com/kubernetes/kubernetes/blob/v1.34.0/pkg/kubelet/prober/worker.go)), so the `503` of a stopping Sortie does not cut the stop short. Liveness MUST use `/livez`: with `/readyz`, a broken edit of the workflow file would restart the container, and Sortie does not start with a broken file.
- **TLS.** When Sortie serves TLS itself, each `httpGet` needs `scheme: HTTPS`, because the port then speaks TLS alone.

## What each health check measures

The checks of the `health` object keep a record of their runs in memory. A restart empties the record, so each check reads `pass` with a null `checked_at` until it has run. Only `workflow` has a run from the start, because Sortie records the first load of the file. A `pass` says that the latest run did not fail; it does not say that health was proven.

| Check | One run is |
| --- | --- |
| `database` | The ping that each poll tick sends |
| `preflight` | The dispatch preflight of each poll tick |
| `workflow` | Each load of the workflow file |
| `poll` | Each poll tick, started by the timer or by `POST /api/v1/refresh`, unless a stop interrupts its read of the tracker |
| `scm` | Each read of the forge that a reaction needs |

Reading the object does no I/O. A failure of `workflow`, or of `preflight` for another reason, is also an item of the [attention list](attention.md).

Secrets in each `error` text are masked when the object is read, so a secret registered after the failure is masked too. In the errors of `workflow` and `preflight`, the absolute path of the workflow file is first cut to its name, because the API must not show the directories of the host. Log records keep the full path.

### Database check

The tick sends the ping after it has applied the configuration and before it reconciles running issues. A ping that a stop interrupts is not recorded.

### Preflight check

A failing preflight reports the problems it found, and only the load error when the file does not load. The `error` text starts with `dispatch preflight failed:` and joins the messages with `; `. The log record `dispatch preflight failed` carries the same problems. Warnings do not fail the check and are not in the text. The preflight at startup is not recorded, but the first tick runs at once.

### Workflow check

The file is loaded when Sortie notices a change and again by the preflight of every poll tick. That repetition gives the times their meaning:

- While the file loads, `checked_at` and `last_success_at` advance with each tick.
- While it does not load, `last_success_at` stays at the load that gave the configuration in effect. `failing_since` is the first failed load after it, and `checked_at` is the latest repetition.

### A failed load fails other checks

A failed load fails the `preflight` of the same tick, with the load error after `workflow file cannot be loaded:`. The `poll` of that tick ends `preflight_failed`, because the tick stops before it reads the tracker. The tick still applies the configuration in effect, reconciles running issues, and sweeps workspaces when a sweep is due.

`health.workflow` then reads `fail` while the `workflow` check of `/readyz` reads `pass`. The first asks whether the file loads, and the second asks whether Sortie has a configuration to work with.

### Poll check

A poll succeeds when the tracker answers the request for candidate issues without an error. An empty list is a success. A failure to dispatch an issue after that read does not fail the poll.

`poll.error` holds the latest failed read of the tracker. A poll that ends `preflight_failed` leaves it as it is, so the text can stand beside that outcome. Only a successful poll clears it. In a `--once` run, a tick that does not need to read the tracker again records no poll.

`next_poll_at` follows the poll timer: it is due at once when the poll loop starts, each timer tick sets it to one poll interval after the tick's work ended, and a stop clears it.

`poll.summary_text` is one of these sentences:

| State | Sentence |
| --- | --- |
| No poll yet | `Sortie has not polled the tracker yet.` |
| Latest poll succeeded | `The latest poll read the tracker without an error.` |
| Latest poll failed | How many polls failed in a row, whether the latest stopped at the preflight or could not read the tracker, and how long ago a poll succeeded, or that none has since Sortie started |

It follows the [rules of status sentences](status-sentences.md#what-a-sentence-may-say), and reads `Status not available` when it cannot be rendered.

### Forge check

`health.scm` records the reads that the orchestrator makes for pull request reactions:

- pull request reviews and bot review comments, and the facts about outdated comments
- the review decision and the mergeability
- the CI status and the checks of a pull request or a commit
- label events
- the repeated check of the token's scopes for auto-merge, which runs once when the check at startup could not be completed

A read that returns an error fails the check. That includes "not found", because a forge gives this answer to a token that cannot see the repository, and because it can end a reaction.

These are not recorded:

- Writes: merging, deleting a branch, and removing a label. Each forge words a refused write in its own way, and the reaction handles the refusal.
- The reads that recover pending reactions, at startup or when a tick repeats a failed recovery, and the check of token scopes at startup.
- A read that a stop interrupts.

The check shows the latest read over all pull requests, so a failure for one pull request can be replaced by a success for another. It has no run while no reaction reads the forge.
