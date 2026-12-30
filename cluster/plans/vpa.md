# Cluster VPA rollout

Use the [VPA dashboard](https://agentydragon.github.io/ducktape/vpa/) for inventory,
request gaps, policy drift and rollout evidence. Refresh before choosing each wave.
Target intentional CPU and memory requests for every regular and init container,
VPA sizing where compatible and automatic updates where safe. Record each exception's
owner and reason.

## Choose a cohort

Group workloads by policy, evidence and recovery path. Include placement, HA,
PDBs and rollout settings needed for the change. Prepare independent cohorts in
parallel, including admission-only sizing while HA work proceeds. Use
[native stacks](../../devinfra/skills/github_stacks/SKILL.md) for content dependencies.
Open blocked waves as drafts with the missing condition in title and body.

- **`Initial`** — size compatible singletons and restart-sensitive services at
  admission. Keep [ntfy](../cdk8s/ntfy/app.py) free from VPA eviction. Review CDviz
  and other singletons individually.
- **`Recreate`** — promote spread, replicated, restart-safe workloads after
  [acceptance checks](#wave-acceptance-and-completion). Review controllers,
  admission webhooks, CoreDNS, Cilium and Loki reads by failure domain and client
  recovery. Add replicas or PDBs where they improve availability.
- **`Off` or static requests** — resolve uncertain ownership or insufficient
  history with the controller owner. Check operator support, persistence and
  per-node availability for storage, DaemonSets, batch and ephemeral workloads.
  Keep [CNPG recommendation-only](../docs/cnpg_conventions.md#r7-cnpg-vpas-are-recommendation-only).
  Coordinate storage changes with ongoing migrations.
- Evaluate `InPlace` where eviction is unsafe. Check feature gates, admission,
  resizing, kubelet restarts, capacity and rollback. `InPlaceOrRecreate` permits
  eviction. Neither mode authorizes an ntfy restart.

Prioritize request gaps and memory-only policies in `monitoring`, `kube-system`,
MCP/application singletons and Goldilocks-disabled namespaces. Review
[static Agentplane staging services](../cdk8s/agentplane/staging_vpa.py) on
ordinary replacements. Check admitted CPU, uncapped demand and node headroom
before raising ceilings. Leave dynamic Sandbox sizing to its owner.

## Size requests

- Inventory mode, controlled resources and values, bounds, HPA metrics, template
  and admitted resources, startup and historical demand. Keep sidecars outside
  VPA control where their owners require it.
- Expand to both CPU and memory where compatible. Exclude resources used by HPA
  metrics. CPU utilization needs a stable request denominator. `AverageValue`
  still shares a feedback loop. Review custom/external metrics separately.
- Default new policies to `RequestsOnly`. Preserve existing `RequestsAndLimits`,
  including the implicit VPA default, unless reviewed per workload. Proportional
  limit changes can break [cold starts](../k8s/TODO.md#vpa-memory-audit--are-these-limits-really-needed).
- Keep template floors for first admission, unavailable recommendations and
  owner-cache misses. Justify request bounds with measured peaks, rare tasks,
  placement or failover constraints. Bounds affect scheduling. Container limits
  govern runtime use.
- Use [`VpaProfile.requests_only`](../cdk8s/namespaces.py) and
  [`ContainerPolicy.cpu_and_memory_requests_only`](../cdk8s/vpa_policy.py).
  Give each VPA one owner. A workload's Goldilocks annotation replaces its
  namespace policy. Render the complete policy including exceptions and `Off`
  entries. Check namespace effects before [refreshing a stale annotation](../docs/troubleshooting.md#goldilocks-vpa-stays-stale-after-a-deployment-annotation-change).
  Prefer an upstream or declarative fix. Retain Kyverno where simpler than
  a custom scanner.

## Wave acceptance and completion

- Compare capped and uncapped recommendations with history, startup floors,
  actual requests and limits, HPA metrics, eligible-node capacity and surge overlap.
  Investigate sustained cap hits.
- For `Recreate` (Goldilocks `auto`), verify placement, updater minimum replicas,
  PDBs, replacement capacity and serving endpoints. Exercise relevant reconnect,
  leader handoff, admission and data recovery paths. Rollout and eviction have
  different disruption controls.
- For `Initial`, inspect natural replacements or safe owner-matched admission
  dry runs. Avoid singleton restarts for sizing checks.
- After Flux applies, verify effective modes and policies. Check for unexpected
  eviction, OOM, unschedulable Pods and service loss. Refresh the dashboard
  with dated evidence, unresolved gates and next cohorts.
