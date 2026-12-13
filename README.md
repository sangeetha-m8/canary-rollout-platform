# Canary Rollout Platform

**Ship a bad build and watch the platform catch it.** A local, reproducible
progressive-delivery platform: a Go service is released to Kubernetes in
canary steps, Prometheus measures the canary's real error rate, and Argo
Rollouts automatically aborts and rolls back a release that breaks it, with
no human in the loop.

[![CI](https://github.com/sangeetha-m8/canary-rollout-platform/actions/workflows/ci.yml/badge.svg)](https://github.com/sangeetha-m8/canary-rollout-platform/actions/workflows/ci.yml)

## Why I built this

I spent 14 years shipping firmware to operator-grade set-top boxes and
connected devices, where a bad OTA update means bricked devices in customers'
homes. The defences there are staged rollouts to a small slice of the fleet,
health telemetry, and automatic recovery to the last known-good image.

Cloud services face the same problem with different tools. This project
rebuilds that playbook with cloud-native components:

| Device fleet (OTA) | This platform |
|---|---|
| Staged rollout to 1% → 10% → 100% of devices | `setWeight` 20 → 40 → 60 → 80 → 100% of replicas |
| Device health telemetry / crash reports | Prometheus scraping per-pod `http_requests_total` |
| Go/no-go criteria per rollout stage | `AnalysisTemplate`: canary 5xx ratio < 5% |
| A/B partition fallback to last known-good image | Rollout aborted, canary scaled to zero, stable keeps 100% |
| Comparing new-firmware devices against the rest | Metrics filtered by `rollouts_pod_template_hash` |

## Architecture

```mermaid
flowchart LR
  LG[loadgen<br/>~15 orders/s] --> SVC[Service<br/>orders-api]
  SVC --> S[stable pods<br/>v2]
  SVC --> C[canary pods<br/>v3]
  S -- /metrics --> P[(Prometheus)]
  C -- /metrics --> P
  AR[Argo Rollouts<br/>controller] -- "scale canary 20→100%" --> C
  AR -- "AnalysisRun every 30s:<br/>canary 5xx ratio < 5%?" --> P
  AR -. "fail → abort,<br/>scale canary to 0" .-> C
```

| Path | What it is |
|---|---|
| [`app/`](app) | `orders-api`: Go 1.23, standard library only. Order endpoints, Prometheus metrics, graceful shutdown, fault injection |
| [`deploy/`](deploy) | Kustomize: `Rollout`, `AnalysisTemplate`, `PodMonitor`, `Service`, load generator |
| [`infra/terraform/`](infra/terraform) | kind cluster + Argo Rollouts + kube-prometheus-stack via Helm |
| [`.github/workflows/ci.yml`](.github/workflows/ci.yml) | gofmt/vet/race tests, manifest schema validation (incl. CRDs), Terraform validate, image build → GHCR |
| [`docs/adr/`](docs/adr) | Architecture decision records |

## How a bad release gets caught

`FAULT_RATE` is baked into the image at build time, so `orders-api:v3-bad`
behaves like a real regression: 30% of API calls return HTTP 500.

1. Argo starts 1 canary pod (20%). The load generator's traffic is spread across all pods.
2. After 30s, the analysis queries Prometheus for **only the canary pods'** 5xx ratio.
3. It measures ~0.30 against a threshold of 0.05. The measurement fails (`failureLimit: 1`).
4. Argo aborts the rollout, scales the canary to zero, and the rollout is marked `Degraded`.
   Stable pods never stopped serving. Customer impact: about 20% of traffic for about 1 minute.

## Run it locally

### Prerequisites (Windows)

```powershell
winget install GoLang.Go Docker.DockerDesktop Kubernetes.kind Kubernetes.kubectl Hashicorp.Terraform
```

Also install the [Argo Rollouts kubectl plugin](https://argo-rollouts.readthedocs.io/en/stable/installation/#kubectl-plugin-installation)
(save `kubectl-argo-rollouts-windows-amd64` as `kubectl-argo-rollouts.exe` on your `PATH`).

### 1. Test the service

```powershell
cd app
go test -race ./...
go run .            # then: curl http://localhost:8080/metrics
```

### 2. Create the platform

```powershell
cd infra/terraform
terraform init
terraform apply
$env:KUBECONFIG = (terraform output -raw kubeconfig_path)
cd ../..
```

### 3. Build three releases and load them into the cluster

```powershell
docker build -t orders-api:v1     --build-arg VERSION=v1 app
docker build -t orders-api:v2     --build-arg VERSION=v2 app
docker build -t orders-api:v3-bad --build-arg VERSION=v3-bad --build-arg FAULT_RATE=0.3 app
kind load docker-image orders-api:v1 orders-api:v2 orders-api:v3-bad --name canary-lab
```

### 4. Deploy v1 (the first deploy goes straight to 100%)

```powershell
kubectl apply -k deploy
kubectl argo rollouts get rollout orders-api -n orders --watch
```

### 5. Good release: v2 is promoted step by step

```powershell
kubectl argo rollouts set image orders-api -n orders orders-api=orders-api:v2
kubectl argo rollouts get rollout orders-api -n orders --watch
```

Expect about 5 minutes of steps ending in `Healthy`, with the AnalysisRun `Successful`.

### 6. Bad release: v3-bad is aborted automatically

```powershell
kubectl argo rollouts set image orders-api -n orders orders-api=orders-api:v3-bad
kubectl argo rollouts get rollout orders-api -n orders --watch
kubectl get analysisrun -n orders
```

Expect `Degraded` / `RolloutAborted` about 1 minute after the canary starts, with all
traffic back on v2. To recover, point the rollout back at the stable image:
`kubectl argo rollouts set image orders-api -n orders orders-api=orders-api:v2`.

### Look inside

```powershell
kubectl port-forward -n monitoring svc/kps-prometheus 9090      # Prometheus UI
kubectl argo rollouts dashboard                                 # http://localhost:3100
```

Useful query: `sum by (version) (rate(http_requests_total{namespace="orders",code=~"5.."}[1m]))`

### Tear down

```powershell
cd infra/terraform; terraform destroy
```

## Design decisions

- **Argo Rollouts over Flagger or hand-rolled scripts.** See [ADR 0001](docs/adr/0001-progressive-delivery-with-argo-rollouts.md).
- **Judge the canary only on its own pods.** A fleet-wide error rate dilutes a bad canary 1:4. Filtering on `rollouts_pod_template_hash` compares like with like.
- **Treat "no data" carefully.** `or vector(0)` keeps a healthy canary with zero 5xx from producing an empty result, while still dividing by real traffic.
- **Probes stay out of the metrics.** Only `/api` routes are instrumented, so health checks can't make a failing build look healthy.
- **Fail readiness before draining.** On `SIGTERM` the pod fails `/readyz` first, then shuts down gracefully, so rollouts and scale-downs don't drop in-flight orders.
- **No third-party Go dependencies.** The Prometheus exposition format is about 100 lines by hand, so the supply chain is minimal and the format is explicit.

## Roadmap

- [ ] Real traffic splitting with the Gateway API or Istio (weights independent of replica count, and header-based canaries for internal users first)
- [ ] Latency gate: p99 from `http_request_duration_seconds` alongside the error-rate gate
- [ ] End-to-end CI job: spin up kind in GitHub Actions and assert that `v3-bad` ends `Degraded`
- [ ] SLO burn-rate alerts and a Grafana dashboard provisioned as code
- [ ] Image signing (cosign) and an admission policy that only allows signed images
