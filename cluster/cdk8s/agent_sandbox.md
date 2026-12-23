# agent-sandbox controller

`agent_sandbox.py` installs the [kubernetes-sigs/agent-sandbox](https://github.com/kubernetes-sigs/agent-sandbox)
controller from its pinned `sandbox-with-extensions.yaml` release asset, upstream's
GitOps install: one controller Deployment, the core and extension CRDs, RBAC and the
controller Service. The v1 release serves only v1beta1 and removes the alpha conversion
webhook. Before upgrading from v0.5, verify all four deployed CRDs store only v1beta1. The generated `kustomization.yaml` names the
release URL, so the `agent-sandbox-controller` Flux Kustomization owns the CRDs and
upgrades them with the pin. Its strategic-merge patches keep the namespace's labels, and the
controller on OVH (region `hil`) with a restricted security context and health probes.

Flux fetches the release URL without checksum verification. Renovate finds the controller
image in the generated `patches.k8s.yaml`. Editing that file alone fails
`//cluster/cdk8s:test_generate_manifests`.

Agentplane has a separate Sandbox API and controller, documented in
<../../agentplane/controlplane/environments/README.md>.

## Upgrade the controller

1. Set `VERSION` in [agent_sandbox.py](agent_sandbox.py). It sets both the release URL
   and the controller image.
2. Set the same URL and the release asset's SHA-256 in `agent_sandbox_controller_bundle`
   in [artifacts.MODULE.bazel](../../devinfra/bazel/artifacts.MODULE.bazel).
   Cluster validation resolves the exact URL to the verified Bazel file.
3. Run `bb run //cluster/cdk8s:generate_manifests` and review the generated changes.
   Run `bbr test //cluster/cdk8s:test_generate_manifests //cluster/validation:test_cluster_integration`.
