# ADR 0001: Progressive delivery with Argo Rollouts and Prometheus analysis

- **Status:** Accepted
- **Context date:** 2026-12

## Context

Deployments replace all pods of a service with a plain Kubernetes rolling
update. Readiness probes catch pods that can't start, but not a build that
starts fine and then fails a fraction of real requests. By the time humans
notice on a dashboard, 100% of users are on the bad version.

We want a release process where:

1. A new version takes a small share of real traffic first.
2. Promotion is decided by production metrics, not by a timer or a person.
3. A failing release is rolled back automatically, with blast radius bounded
   to the canary's share of traffic for about one analysis interval.
4. Everything is declarative and reviewable in Git.

## Options considered

| Option | For | Against |
|---|---|---|
| **Plain Deployment + CI smoke test** | Simplest | Tests synthetic traffic only; no automatic rollback on real-traffic regressions |
| **Scripted canary (two Deployments + CI job)** | No new controller | Rollback logic lives in a pipeline that can itself fail; hard to reason about state |
| **Flagger** | Mature; strong mesh integration | Built around a service mesh or ingress for traffic shifting; heavier for a minimal local lab |
| **Argo Rollouts** | `Rollout` CRD replaces a Deployment; works without a mesh (replica-weighted); first-class Prometheus analysis; CLI and dashboard | Another controller to run; replica-weighted splitting is coarse |

## Decision

Use **Argo Rollouts** with a background **AnalysisRun** querying Prometheus
for the canary pods' 5xx ratio (threshold 5%, 30s interval, one failure aborts).

Canary pods are identified by the `rollouts-pod-template-hash` label, which
a `PodMonitor` relabeling copies onto every scraped series.

## Consequences

- **Good:** A regression that raises errors is stopped automatically at 20% of
  traffic. Promotion and rollback history is visible as Kubernetes objects.
- **Good:** The release policy (steps, thresholds) is versioned with the service.
- **Trade-off:** Without a mesh, the traffic share equals the replica share. Five
  replicas give 20% steps; finer steps need more replicas or a traffic router
  (roadmap: Gateway API).
- **Trade-off:** Low-traffic services may not produce enough requests per interval
  for a meaningful ratio. A minimum-request guard would be needed there.
- **Risk:** If Prometheus is unavailable, the analysis errors out. Argo treats
  repeated errors as failure, which fails safe (abort) rather than promoting blindly.
