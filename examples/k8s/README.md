# Kubernetes Examples

Plain Kubernetes manifests for deploying Sortie to a cluster. For the full
guide - secrets, networking, storage classes, monitoring - see
[Deploy Sortie to Kubernetes](https://docs.sortie-ai.com/guides/deploy-sortie-to-kubernetes/).

## Prerequisites

Build an agent-specific image using the Dockerfiles in `examples/docker/`:

```sh
docker build -f examples/docker/claude-code.Dockerfile -t sortie-claude .
```

Push it to a registry your cluster can pull from, then update the `image`
field in `deployment.yaml`.

## Quick start

Create a Secret with your API keys:

```sh
kubectl create secret generic sortie-secrets \
    --from-literal=ANTHROPIC_API_KEY="sk-..." \
    --from-literal=SORTIE_JIRA_API_KEY="you@your-org.com:your-api-token" \
    --from-literal=SORTIE_JIRA_ENDPOINT="https://your-org.atlassian.net" \
    --from-literal=SORTIE_JIRA_PROJECT="PROJ"
```

Apply the manifests:

```sh
kubectl apply -f examples/k8s/
```

Verify the pod is ready:

```sh
kubectl get pods -l app.kubernetes.io/name=sortie
```

## Access to the API

A new store answers a client that sends no credential with `401` on every route except the health probes, the dashboard page, `/metrics`, and the sign-in and link exchange routes (`POST /api/v1/auth/sign-in` and `POST /api/v1/auth/exchange`), until setup is complete. Setup is kept in the store, which `pvc.yaml` holds. A deployment without a volume for the store is a new installation at every start.

While no administrator exists, this prints a one-time link that creates the first one and turns authentication on:

```sh
kubectl exec deploy/sortie -- sortie admin setup-link /home/sortie/config/WORKFLOW.md
```

The link points at `localhost:7678`, so run `kubectl port-forward deploy/sortie 7678:7678` before you open it.

The other remedy is to serve such clients without setup: set `server.trust_network: true` in the front matter of the workflow in `configmap.yaml`. Everyone who reaches the Service port is then served with the `operator` role, which includes every action on the dashboard and the API.

A request that Sortie would serve without a credential must also name a host it knows, or it answers `403`. Add the Service name that your clients use, such as `sortie` or `sortie.default.svc`, to `server.allowed_hosts`. While authentication is off, a Prometheus scrape that goes through the Service name needs that name in `server.allowed_hosts` or an API token sent over HTTPS. The workflow in `configmap.yaml` already has a `server` block, so add the keys to it:

```yaml
server:
  port: 7678
  trust_network: true
  allowed_hosts:
    - sortie
    - sortie.default.svc
```

Sortie reads these keys only when it starts, so apply the ConfigMap and restart the Deployment:

```sh
kubectl apply -f examples/k8s/configmap.yaml
kubectl rollout restart deployment/sortie
```

After setup, a script needs an API token. A Prometheus scrape needs one too, unless `server.metrics_anonymous: true` serves it without one. That works for a scrape that reaches Sortie by an IP address, `localhost`, or a name from `server.allowed_hosts` or `server.public_url`. These commands create a service account named `prometheus` with the role `viewer`, then print a token for it:

```sh
kubectl exec deploy/sortie -- sortie admin service-account create --role viewer prometheus /home/sortie/config/WORKFLOW.md
kubectl exec deploy/sortie -- sortie admin token create --name scrape prometheus /home/sortie/config/WORKFLOW.md
```

Sortie shows the token only once. The client sends it as `Authorization: Bearer <token>`. Give each script a service account of its own, with the role `operator` if the script changes state.

A token sent to the Service name needs HTTPS, either from `server.tls` or from a proxy that is listed in `server.trusted_proxies` and sends `X-Forwarded-Proto: https`. Without it, Sortie answers `403` with the error code `insecure_transport`. A scrape that `server.metrics_anonymous` serves is not refused, but it needs no token either. Remove the token from the scraper configuration, because anyone on the network path can read a token sent over plain HTTP. On a network that you trust, you can instead set `server.allow_insecure_transport: true` in the `server` block and restart the Deployment. A client that reaches Sortie as `localhost`, such as through `kubectl port-forward`, can send its token over plain HTTP.

## Manifest files

| File | Description |
|---|---|
| `deployment.yaml` | Single-replica Deployment with Recreate strategy |
| `configmap.yaml` | Sample WORKFLOW.md mounted into the container |
| `service.yaml` | ClusterIP Service exposing port 7678 |
| `pvc.yaml` | 5Gi ReadWriteOnce PVC for the database and workspaces |

## Customization

1. **Image** - replace `sortie-claude:latest` in `deployment.yaml` with your
   registry image (e.g., `registry.example.com/sortie-claude:v1.0.0`).
   The Gemini image needs one more step, described under
   [Deploy the application](https://docs.sortie-ai.com/guides/deploy-sortie-to-kubernetes/#deploy-the-application).
2. **Workflow** - edit the `WORKFLOW.md` content in `configmap.yaml` to match
   your tracker and agent setup.
3. **Secrets** - the Deployment references a Secret named `sortie-secrets`.
   Add any environment variables your workflow requires.
4. **Storage** - adjust the PVC size or storage class to match your cluster.
   See [storage sizing](https://docs.sortie-ai.com/guides/deploy-sortie-to-kubernetes/#storage-sizing).
