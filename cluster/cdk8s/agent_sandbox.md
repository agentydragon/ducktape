# agent-sandbox controller

`agent_sandbox.py` installs the [kubernetes-sigs/agent-sandbox](https://github.com/kubernetes-sigs/agent-sandbox)
controller from its pinned `sandbox-with-extensions.yaml` release asset, upstream's
GitOps install: one controller Deployment, the core and extension CRDs, RBAC and the
controller Service. The v1 release serves only v1beta1 and removes the alpha conversion
webhook. Before upgrading from v0.5, verify all four deployed CRDs store only v1beta1. The generated `kustomization.yaml` names the
release URL, so the `agent-sandbox-controller` Flux Kustomization owns the CRDs and
upgrades them with the pin. Its strategic-merge patches keep the namespace's labels, and the
controller on OVH (region `hil`) with a restricted security context and health probes.

Kustomize fetches the release URL without checksum verification. One `VERSION` sets both
the release URL and the patch's controller image. Renovate finds that image in the generated
`patches.k8s.yaml`, but a bump belongs in `VERSION`: the release URL has no Renovate
manager, and an edit to the generated file alone fails `test_generate_manifests`.

Agentplane has a separate Sandbox API and controller, documented in
<../../agentplane/controlplane/environments/README.md>.
