# Docker Examples

Complete working Dockerfiles that pair Sortie with a coding agent. For the full guide - volumes, health checks, persistence, process reaping, custom agents - see [How to use Sortie in Docker](https://docs.sortie-ai.com/guides/use-sortie-in-docker/).

## Quick start

Pick your agent in the table below, then build its image from the repository root. Replace `<agent>` with the file name without `.Dockerfile`, for example `kiro`:

```sh
docker build -f examples/docker/<agent>.Dockerfile -t sortie-<agent> .
```

Run it with the credential the table lists for that agent in place of `<CREDENTIAL>`, for example `KIRO_API_KEY`:

```sh
docker run --rm --init \
    --name sortie \
    -e <CREDENTIAL> \
    -e SORTIE_DB_PATH=/home/sortie/data/.sortie.db \
    -v sortie-data:/home/sortie/data \
    -v "$(pwd)/workspaces:/home/sortie/workspaces" \
    -v "$(pwd)/WORKFLOW.md:/home/sortie/WORKFLOW.md:ro" \
    -p 127.0.0.1:7678:7678 \
    sortie-<agent> /home/sortie/WORKFLOW.md
```

## Access to the API

A new store answers a client that sends no credential with `401` on every route except the health probes, the dashboard page, `/metrics`, and the sign-in and link exchange routes (`POST /api/v1/auth/sign-in` and `POST /api/v1/auth/exchange`), until setup is complete.

Sortie keeps setup in its store, which the command above puts on the `sortie-data` volume, so a later container on that volume stays set up. While no administrator exists, run this from a second terminal to print a one-time link that creates the first one and turns authentication on:

```sh
docker exec sortie sortie admin setup-link
```

The other remedy is to serve such clients without setup: set `server.trust_network: true` in `WORKFLOW.md`. Everyone who reaches the published port is then served with the `operator` role, which includes every action on the dashboard and the API.

After setup, a script needs an API token. A Prometheus scrape needs one too, unless `server.metrics_anonymous: true` serves it without one. That works for a scrape that reaches Sortie by an IP address, `localhost`, or a name from `server.allowed_hosts` or `server.public_url`. These commands create a service account named `prometheus` with the role `viewer`, then print a token for it:

```sh
docker exec sortie sortie admin service-account create --role viewer prometheus
docker exec sortie sortie admin token create --name scrape prometheus
```

Sortie shows the token only once. The client sends it as `Authorization: Bearer <token>`. Give each script a service account of its own, with the role `operator` if the script changes state.

A client on this machine that uses `localhost:7678` can send its token over plain HTTP. A token sent from another container needs HTTPS, either from `server.tls` or from a proxy that is listed in `server.trusted_proxies` and sends `X-Forwarded-Proto: https`. Without it, Sortie answers `403` with the error code `insecure_transport`. A scrape that `server.metrics_anonymous` serves is not refused, but it needs no token either. Remove the token from the scraper configuration, because anyone on the network path can read a token sent over plain HTTP. On a network that you trust, you can instead set `server.allow_insecure_transport: true` in `WORKFLOW.md` and restart the container.

With `server.tls` set, the port speaks HTTPS alone, and the health check built into these images marks the container unhealthy. Replace it with this option of `docker run`:

```sh
--health-cmd 'wget -qO /dev/null --no-check-certificate https://localhost:7678/readyz || exit 1'
```

## Available examples

The agent kind and `agent.command` come from the mounted `WORKFLOW.md`, so one image serves every kind its agent speaks. Each command links to the sample workflow that uses it.

| File | Agent | Credential | Agent kinds | `agent.command` on `agent-client-protocol` | Base image |
|---|---|---|---|---|---|
| `claude-code.Dockerfile` | Claude Code | `ANTHROPIC_API_KEY` | `claude-code` | none | `node:24-slim` |
| `codex.Dockerfile` | OpenAI Codex CLI | `CODEX_API_KEY` | `codex` | none | `debian:bookworm-slim` |
| `copilot.Dockerfile` | GitHub Copilot | `GITHUB_TOKEN` | `agent-client-protocol` | [`copilot --acp --allow-all-tools`](../WORKFLOW.agent-client-protocol.copilot.md) | `node:24-slim` |
| `gemini.Dockerfile` | Gemini CLI | `GEMINI_API_KEY` | `agent-client-protocol` | [`gemini --acp --skip-trust --approval-mode yolo`](../WORKFLOW.agent-client-protocol.md) | `node:24-slim` |
| `kiro.Dockerfile` | Kiro CLI | `KIRO_API_KEY` starts sessions without Sortie's tools; a stored device login delivers them ([details](https://docs.sortie-ai.com/reference/agent-client-protocol-kiro/#which-login-delivers-sorties-tools)) | `agent-client-protocol` | [`kiro-cli acp -a`](../WORKFLOW.agent-client-protocol.kiro.md) | `debian:bookworm-slim` |
| `opencode.Dockerfile` | OpenCode | The key of the provider your model uses, such as `ANTHROPIC_API_KEY` | `agent-client-protocol` | [`opencode acp`](../WORKFLOW.agent-client-protocol.opencode.md) | `node:24-slim` |

Each Dockerfile follows the same pattern: copy the Sortie binary from the distroless image (`ghcr.io/sortie-ai/sortie`), install the agent, create a non-root user, and set the entrypoint to Sortie. See the Dockerfiles themselves for the full details.
