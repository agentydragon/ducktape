# Agentplane

Agentplane runs coding agents in Kubernetes Environments and mediates what they do outside them:
network egress with credentials substituted at the proxy, operator-approved or policy-approved
Actions, and notifications. Its services are separately deployable; the Action Service supplies
the approval gateway for any MCP-capable LLM product, exposed externally through the standalone MCP edge.

**Design principles:** [`docs/principles.md`](docs/principles.md). Check new designs against it.

**Decision log:** [Agentplane direction changes](docs/direction_changes.md).

## Services

Staging runs one Deployment per row.

| Deployment          | Code                                                                                         | Role                                                                                                                                                                                                                                                                                                                                                                           | Image                          | Server SPIFFE ID                                                     | Database             |
| ------------------- | -------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------ | -------------------------------------------------------------------- | -------------------- |
| `app`               | [`app/`](app/README.md)                                                                      | Integration app: the human-facing frontend over the services below, and a client of them.                                                                                                                                                                                                                                                                                      | `agentplane-app`               | `app`                                                                | `app`                |
| `frontend`          | [`frontend/`](frontend/serving/README.md)                                                    | The App's static browser shell.                                                                                                                                                                                                                                                                                                                                                | `agentplane-frontend`          | none                                                                 | none                 |
| `actions`           | [`action_service/`](action_service/README.md)                                                | ActionRequests, Decisions, auto-approval policies, upstream MCP execution and the gRPC/HTTP APIs the MCP edge uses.                                                                                                                                                                                                                                                            | `agentplane-action-service`    | `actions`                                                            | `actions`            |
| `mcp-edge`          | [`mcp_edge/`](mcp_edge/README.md)                                                            | External Connection/OAuth authority and `/mcp`; calls Actions and the offered services over gRPC as the agent.                                                                                                                                                                                                                                                                 | `agentplane-mcp-edge`          | `mcp-edge`                                                           | `mcp_edge`           |
| `sessions`          | [`controlplane/`](controlplane/README.md)                                                    | [Session Dispatcher](controlplane/session_dispatcher/README.md): admits and delivers Session commands, serves activity watches and Session mailboxes, applies automatic wake. [Environments](controlplane/environments/README.md): reconciles Environment records into state PVCs and Pods or KubeVirt VMs, serves EnvironmentService and relays the Sampler's Executor calls. | `agentplane-control-plane`     | `session-dispatcher`; Environments calls out as `sandbox-controller` | `session_dispatcher` |
| `runtime-gateway`   | [`runtime_gateway/`](runtime_gateway/SPEC.md)                                                | Serves HarnessHost for Sessions, forwarding each call to the assigned Runtime.                                                                                                                                                                                                                                                                                                 | `agentplane-runtime-gateway`   | `runtime-proxy`                                                      | none                 |
| `history-service`   | [`history_service/`](history_service/README.md), `journal/`                                  | Retained Session history, read by the App and other authorized clients.                                                                                                                                                                                                                                                                                                        | `agentplane-history-service`   | `history-ingress`                                                    | `sandbox_service`    |
| `central-sampler`   | [`sampler/`](sampler/README.md), `journal/`                                                  | Opt-in central sampling (below).                                                                                                                                                                                                                                                                                                                                               | `agentplane-central-sampler`   | `central-sampler`                                                    | `central_sampler`    |
| `threads`           | [`thread_service/`](thread_service/README.md)                                                | Authored Threads.                                                                                                                                                                                                                                                                                                                                                              | `agentplane-thread-service`    | `threads`                                                            | `threads`            |
| `egress`            | [`egress/`](egress/README.md)                                                                | Authenticates Environment workloads and substitutes credentials.                                                                                                                                                                                                                                                                                                               | `agentplane-egress-proxy`      | `egress-proxy`                                                       | `egress`             |
| `policy-controller` | [`policy/`](policy/README.md)                                                                | PolicyService: Identities and policy records; expires PolicyBindings. GitOps manages Kubernetes RBAC.                                                                                                                                                                                                                                                                          | `agentplane-policy-controller` | `policy-controller`                                                  | `policy`             |
| `github-observer`   | [`github_observer/`](github_observer/README.md), [`subscriptions/`](subscriptions/README.md) | GitHub App watches and state reconciliation, delivered to Dispatcher subscriptions; GitHub reads for Actions.                                                                                                                                                                                                                                                                  | `agentplane-github-observer`   | `github-observer`                                                    | `notifications`      |
| `llm-ingress`       | [`llm_ingress/`](llm_ingress/README.md)                                                      | Authenticated hop in front of LiteLLM.                                                                                                                                                                                                                                                                                                                                         | `agentplane-llm-ingress`       | `llm-ingress`                                                        | none                 |
| `docs`              | [`guides/`](guides/README.md)                                                                | Public workflow guides.                                                                                                                                                                                                                                                                                                                                                        | `agentplane-docs`              | `docs`                                                               | none                 |

Inside each Environment, the [Environment Runtime](env/README.md) and its [native drivers](env/native/README.md)
run Claude Code or Codex and journal Session activity in SQLite; Runtime delivers those journals to History. It hosts
the [execution service](env/runtime/execution/README.md), a typed process/filesystem API. The images are
`agentplane-runner-disk` and `agentplane-egress-sidecar`
(`egress/sidecar/`). [Indexing](x/indexing/README.md) (Git semantic search) is parked and not deployed.

A future SSH proxy for access to machines could use [sshpiper](https://github.com/tg123/sshpiper)
and its [Pipe CRD](https://github.com/tg123/sshpiper/blob/v1.6.2/plugin/kubernetes/crd.yaml).
The cluster is configured to retain that CRD through a [non-pruning Flux Kustomization](../cluster/cdk8s/flux_sources.py).
The CRD can outlive individual proxy deployments. Check for Pipe resources cluster-wide before removing it.

The opt-in [Sampler](sampler/README.md) keeps sampling, JavaScript
and continuation in a separate service and database; the Environment supplies only its executor.
Wrapped Codex and Claude continue to sample and execute inside their Environment. Staging enables the
optional cdk8s sampler with shared Responses routes. Existing native Sessions retain their harness.
Responses calls use LLM ingress with the sampler service SVID and typed Identity/Session delegation.
Staging's direct Anthropic Messages API routes, which skip LLM ingress, are off
(`CENTRAL_SAMPLER_DIRECT_ANTHROPIC` in [`model_selections.py`](../cluster/cdk8s/agentplane/model_selections.py)). The [k3s sampler scenarios](system_tests/README.md#central-sampler)
use the same workload construct, including its database migration and service SVIDs.

The Dispatcher watches the sampler's HarnessHost as well as delivering central Session commands.
One leased watch supplies current central activity; stream loss or lease expiry reads Unknown.

```mermaid
flowchart LR
    browser[App browser] -->|plain HTTP proxy: WatchSessions| app[Integration app]
    app -->|App SVID mTLS: WatchSessions + archive mutations| dispatcher[Session Dispatcher]
    dispatcher -->|Sessions SVID mTLS; commands + HarnessHost WatchSessions| sampler[Central sampler]
```

## Compatibility

- **Runs:** one instance, `agentplane-staging` in the ducktape cluster.
- **Cut:** `fast`, per service.
- **Outside:**
  - Environments keep the Runtime and sidecar images they started with. Check running and stopped ones, and
    their volumes' SQLite journals.
  - RPCs the frontend calls follow [rollout order](AGENTS.md#rollout-order).
  - The `agentplane` CLI on other machines follows the [machines' section](../nix/README.md#compatibility).
- **Keep:** whatever an operator hold in the [task DAG](plans/task_dag.md) covers. A background migration's code
  stays until its row has `finished_at` ([squashes](postgres/background/README.md#squashes)).

## Go service images

Go service images build with `pure = "on"` on the pinned
`gcr.io/distroless/static-debian13:nonroot` base (CA certificates and timezone data, no shell), with
explicit UID/GID `1000:1000` and working directory `/`. Images whose clients need the repository's CA
bundle add `//third_party/debian_slim:cacerts`. Environment Runtime uses the environment Nix images.

## System overview

The [system overview](docs/system_overview.md#system-overview) shows service boundaries, traffic,
database ownership, and rollout routing, with focused diagrams for each path.

## Feedback and investigations

[Staging storage](debug/storage/README.md) covers PostgreSQL capacity, journal compression, WAL and recovery measurements.

Record observations in the [Threads feedback log](x/feedback/thread_feedback.md) or the
[orchestration feedback log](x/feedback/orchestration_feedback.md). The
[December 2026 staging audit](x/feedback/thread_orchestration_audit.md) traces PR follow-up,
worker launches and guide use across Sessions.

## Implemented contracts

- [Action Service spec](action_service/SPEC.md) and [README](action_service/README.md): catalog,
  Decisions, events, bounded waits, cancellation, generic MCP, configured Identities, Connection
  grants, OAuth/consent.
- [Agent CLI](cli/SPEC.md): the `agentplane` command ([`cli/`](cli/)) over the Action,
  Session Dispatcher, EnvironmentService, History and Egress rules APIs; output, errors, exit codes, submitting and waiting.
- [App README](app/README.md): API and service boundaries, consent and Action integration. The
  [frontend contract](frontend/SPEC.md) owns browser behavior and presentation.
- [Run commands from MCP](mcp_edge/README.md#service-tools) in an Environment bound to your Identity.
  See [Kubernetes access](action_service/docs/agents/kubernetes.md) for cluster reads.
- [Sessions, authored Threads and execution](docs/session_layering.md): command/Event architecture,
  Thread identity continuity, native recovery, optional app-first acceptance.
- [Session view synchronization](docs/session_view_sync.md): conversation model, History's view reads,
  the browser's window, fold and cache, on-demand Raw.
- [Executor liveness](action_service/docs/executor_liveness.md), [operator federation](docs/operator_federation.md),
  [workload authentication](docs/workload_authentication.md), [launch presets](app/docs/launch_presets.md),
  [action policies](action_service/docs/action_policies.md); the rest under [`docs/`](docs/) and each component's `docs/`.
