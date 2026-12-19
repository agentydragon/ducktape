# Tests that read Flux manifest trees

Snapshot of `devel` at `30d01a2b9c51db28bc978d2b8df4bce8818eac93`. Rows are Bazel test targets; a target may hold several cases.

Tests should read the source they validate. Most cdk8s behavior is testable from focused constructs or in-memory synth output. Whole-graph checks belong with the owner of the Flux source graph.

| Class | Meaning                                                           |
| ----- | ----------------------------------------------------------------- |
| a     | Change detector or restatement of declarations; delete candidate. |
| b     | Durable relation between source or rendered artifacts.            |
| c     | Rendered schema/policy validation or full Flux graph validation.  |
| d     | Generator/model behavior that can run on cdk8s output in memory.  |
| e     | Other; the row gives the reason.                                  |

## Inventory

<!-- prettier-ignore -->
| Target | Reads and asserts | Class | Recommended home |
| --- | --- | --- | --- |
| `//cluster/cdk8s:test_generate_manifests` | Synthesizes cdk8s output; compares it with committed `cluster/generated/**` (closed both ways) and generated `*.k8s.yaml` beside hand-written files under `cluster/k8s/` and `cluster/parked/` (one way). Also reads `MODULE.bazel`, `tf/gitops/home-switch/variables.tf` and per-package manifest filegroups for generator-invariant cases. | b (also d) | Keep the snapshot comparison; it is the generated-output snapshot the repo prescribes. Keep invariant cases on in-memory output where they do not need committed files. |
| `//cluster/validation:test_cluster_integration` | Parses and builds (Flux CLI or Kustomize) every local owner from `cluster_k8s_inputs` plus `//cluster:generated_manifests` and `//:session_backup_sops_source`. Checks namespaces on rendered ConfigMaps/Secrets, dependencies, health checks, retry policy, credential ownership, secret-store wiring, session-archive credentials, staging image pins, ImageRepository/Receiver relation, image-policy markers and block style, Agentplane namespace-owner dependencies, SOPS decryption blocks, orphan files, Goldilocks labels, non-empty Cilium rules, absence of retired agent RBAC. | b (mixed with c) | Keep with the Flux graph owner. Move a check to a focused cdk8s test only when that test covers every Kustomization, Helm and hand-written resource the check sees. |
| `//cluster/validation:test_flux_build` | Runs `flux build kustomization flux-system` over `//cluster/k8s:flux_root` (`cluster/k8s/flux/**` and `flux-system` files). Asserts the tree builds and contains its `GitRepository`. | c | Keep with the Flux graph owner; it reads no generated tree. |
| `//cluster/validation:test_flux` | Reads `ducktape-flux.k8s.yaml`, `gotk-sync.yaml` and `artifact-generators.k8s.yaml`. Asserts each artifact copy path lies within its source's `sparseCheckout`, and that the bootstrap source fetches anonymously (Terraform needs it before Flux holds Git credentials; #18869). | b | Keep; the inputs are the exact relation. |
| `//cluster/cdk8s/authentik:test_blueprint_contracts` | Reads `cluster/k8s/authentik/app/blueprints/**` through `authentik_blueprints`. Asserts every proxy provider is assigned to an outpost and outpost provider references resolve (guard added in #2390). | b | Keep beside the Authentik package with only blueprint inputs. |
| `//cluster/cdk8s/haku:test_mailbox` | Reads `cluster/k8s/haku/mailbox/nginx.conf` and synthesizes the mailbox Service. Asserts the SMTP proxy-protocol setting and destination service name, namespace and port. | b | Keep with the Haku mailbox model. |
| `//cluster/cdk8s/clickhouse:test_public_coder_clickhouse_reader_contract` | Reads authored `cluster/k8s/clickhouse/cluster/public-coder-credentials.sops.yaml`. Asserts Secret name, namespace, password key and absence of Reflector annotations against `cluster.cdk8s.clickhouse.client`. | b | Keep with the ClickHouse client model. |
| `//cluster/cdk8s/agentplane:test_notifications` | Reads authored `cluster/k8s/agentplane-staging/github-app.sops.yaml`. Asserts the staging Deployment's `secretKeyRef`s name the Secret and existing keys. Other cases use in-memory synth. | b | Keep beside the notifications model. |
| `//cluster/cdk8s/monitoring:test_rules` | Reads `cluster/generated/platform-monitoring/platform-monitoring.k8s.yaml` and runs its `PrometheusRule`s through `promtool` against `testdata/*_rules.yaml`. | d | Run `promtool` on the in-memory synth of the monitoring constructs; drops the generated-file edge. |
| `//cluster/cdk8s:test_piraeus_metrics_rules` | Reads `cluster/generated/piraeus/cluster/cluster.k8s.yaml`; runs rule `piraeus-lvm-metrics-rugged` through `promtool`. | d | As `test_rules`: synth in memory. |
| `//cluster/cdk8s:test_buildbuddy_scaling` | Reads `cluster/k8s/buildbuddy-kvm-worker/buildbuddy-kvm-worker.k8s.yaml` and the autoscaler's generated `ScaledObject`; runs the demand query and worker rules through `promtool`. | d | As `test_rules`. |
| `//cluster/cdk8s/plaid_mcp:test_readonly_role` | Reads `cluster/k8s/agents/plaid-mcp/readonly-role.sql` and applies it to a Postgres container (needs Docker). Asserts the read-only role's grants. | e | Keep; the SQL file is authored source, not Flux YAML. |

`test_kustomize` and the other `cluster/validation` unit tests use temporary trees, not committed manifests.

## Searching

Candidates come from:

```sh
git grep -n -E 'cluster/(k8s|generated)|manifest_files\(|GENERATED_ROOT|generated_dir|k8s_dir' -- \
  ':(glob)**/test*.py' ':(glob)**/*_test.py' ':(glob)**/*_test.go' \
  ':(glob)**/*.test.ts' ':(glob)**/*test*.sh' ':(exclude,glob)props/**'
```

The hits are followed to `BUILD.bazel` `data` edges, including `//cluster:generated_manifests` and `//cluster/k8s:cluster_all_files`. Hits that are not readers of committed manifests: `test_checks`, `test_cluster` and `test_kustomize` (synthetic or temporary trees), the Authentik rotator test (`tmp_path`), `test_image_registry` (docstring) and `container_e2e` (single SOPS file staged for a fixture).

## Follow-ups

1. Move the `promtool` rule tests (`test_rules`, `test_piraeus_metrics_rules`, `test_buildbuddy_scaling`) to in-memory synth output, removing three generated-file data edges.
2. Compare `test_goldilocks_namespace_labels` with `test_goldilocks_explicit_decision` in `test_generate_manifests`; remove only proven duplication.
3. Compare `test_cilium_policy_rules_nonempty` with synth-time validation; keep it for hand-written or post-Kustomize resources.
4. Review `test_controller_resources_have_health_checks`, `test_retry_policy` and `test_external_credential_ownership` individually; move an assertion only when focused model tests cover every relevant Kustomization.
5. Keep image-policy markers, orphan detection, SOPS decryption, dependency resolution and namespace-owner checks with the graph owner.
