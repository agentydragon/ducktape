# CI and BuildBuddy deployment options

Checked-in CI/BuildBuddy configuration and gates for evaluating other
topologies.

## Current configuration

- GitHub Actions runs the CI workflow. Bazel's workspace configuration sends
  build actions to BuildBuddy; `bbr` runs the outer Bazel invocation on a
  BuildBuddy Remote Runner. The ownership and locality contract is in the
  [Bazel configuration guide](../../docs/bazel_configuration.md),
  [BuildBuddy integration notes](integration.md)
  and [`bb remote` reference](remote.md).
- [`.bbrc`](../../../.bbrc) selects the hosted Remote Runner image and Firecracker,
  Docker-init and recycling properties. Its snapshot-save policy is deliberately
  unset. These settings describe the hosted path; they do not configure a local
  BuildBuddy server.
- [Ordinary CI](../../ci/README.md#where-bazel-ci-runs-tests) already routes `test_vm` and `test_firecracker` to self-hosted `kvm-vm` workers connected to [BuildBuddy Cloud](../kvm/worker/executor.yaml). Both recycle Docker runners inside KubeVirt VMs. The [manual cold comparisons](../kvm/README.md#agentplane-vm-system-test-lane) have separate targets.
- [Trusted code only](../../../cluster/k8s/buildbuddy-kvm-worker/README.md). Test root can control the persistent guest and its BuildBuddy key. The VM isolates the outer cluster.
- The [separate Wyrm2 pools](../kvm/README.md) have zero OCI replicas and a suspended Firecracker driver. See [self-hosted experiments](../plans/self_hosted_execution.md) for ordinary actions and outer runners.

Keep [executor lifecycle](service_reuse.md#local-execution-and-self-hosted-executors) separate from hosting the BuildBuddy service. The executor image name alone establishes no licensing or support terms.

## GitLab evaluation boundary

GitLab replaced Forgejo as the in-cluster Git host ([production GitLab](../../../cluster/cdk8s/gitlab/README.md)).
The 2026-10 spike proved Authentik OIDC login, a small Go test and `ko` image-publish path, private
registry access, Flux notification and deployment. It did not prove Dockerfile builds or general
compatibility with the repository's GitHub Actions workflows.

## Decision gates

Keep the CI orchestrator, BuildBuddy service and executor placement as separate
decisions:

| Option                                                  | What it evaluates                                                                      |
| ------------------------------------------------------- | -------------------------------------------------------------------------------------- |
| GitHub Actions + hosted BuildBuddy                      | Current baseline.                                                                      |
| GitLab CI + hosted BuildBuddy                           | CI migration without changing the RBE service.                                         |
| Existing self-hosted executor pools + hosted BuildBuddy | A constrained execution lane; not a self-hosted BuildBuddy service.                    |
| Self-hosted BuildBuddy service and executors            | A separate proposal requiring product, licensing, operational and workload validation. |

Before expanding a self-hosted topology or cutting over CI:

1. Confirm the desired boundary, current BuildBuddy edition and support terms,
   license entitlement and quote for the exact service/executor arrangement.
2. Validate the selected executor mode on its target nodes, including KVM and
   required isolation, image, storage and resource behavior. Use the checked-in
   executor configurations and their acceptance evidence.
3. Run a representative Bazel workload through the candidate endpoint. Check
   remote execution and cache behavior, required Docker use, cancellation and
   cleanup, and the same assertions as the hosted path. The KVM guide links the
   KVM trial evidence and its remaining limits.
4. For GitLab, prove each required workflow, private secret, artifact, registry
   publish, webhook and deployment path independently. In particular, choose
   and test the builder for workloads that need Dockerfile semantics.
5. Compare a vendor quote and measured infrastructure use with current hosted
   spend and ongoing operations. Keep the current workflows, credentials and
   hosted execution available until the required workloads and rollback path
   pass their acceptance gates.
