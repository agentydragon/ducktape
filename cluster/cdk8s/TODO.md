# cdk8s contract backlog

Priority and overall direction: [PLAN.md](PLAN.md). Remaining hand-written manifests,
overlays and application payloads: [remainder backlog](../docs/cdk8s_remainder.md).
Remove entries when their acceptance conditions land; this is not a history of the
conversion.

## ESO store/consumer agreement

The [rendered-tree check](../docs/cdk8s.md#sops-secrets-in-a-converted-directory) includes
local Flux `targetNamespace` overrides. Report consumers it cannot resolve because their
namespace or selector labels come from outside the render. Keep access grants explicit.

Acceptance: all resolvable consumers are checked and any unresolved cases are described without
claiming the render proves live readiness or maintaining a duplicate provider roster.

## Fleet rule references

`reference_kind_mismatches` is limited to wrong-kind matches by name and explicit
namespace in the same App. Unknown names and namespaces pass.
It suppresses a mismatch when the expected kind
exists anywhere in the App, since external producers may also exist. Whole-tree resolution
must distinguish:

- Namespaced Secret/ConfigMap objects and controller-created targets (ESO, Certificate,
  CNPG, trust-manager), with their actual output semantics.
- SOPS metadata and Kustomize-generated names after composition.
- Optional references and outputs produced outside the rendered tree (Terraform,
  runtime token brokers, Jobs and reflector copies).

Report unresolved external producers as a coverage limit. Do not invent consumer-side
`provides` records or add readiness edges for every reference. The correct boundary is
where the necessary inputs already coexist; a global cdk8s App is not a prerequisite.

Acceptance: precise coverage and diagnostics, with no false promise that synthesis proves
live Secret existence or service readiness.

## Lightweight settings imports

Move remaining deployment schemas and their required submodels out of service runtime
modules, updating all callers. Follow the application-owned schema pattern:
`cluster/rotators/authentik_jwt_rotation/config.py` for Python, a `config.proto` such as
`agentplane/llm_ingress/config.proto` for Agentplane services. Inspect transitive imports too: a settings
module importing runtime helpers still pulls those runtimes into synthesis.

Acceptance: synthesis imports the deployment contract without importing service runtimes.
Measure before changing Bazel test sizes; removing an import is not timing evidence.

## Cilium peer references

Repeated endpoint labels should come from the workload owner. Prefer a concrete
construct within a resource chart, or exported labels passed explicitly across charts.
Sharing a label value prevents spelling drift; it does not prove a workload exists or
that policy permits traffic.

Acceptance per neighborhood: producer and consumers share labels without import cycles or a
new peer registry.

## Watch GitHub secret inputs declaratively (deferred)

Keep the current polling and Attic rotator Workspace notification for now.
The deployed provider-opentofu v1.2.0 defaults to a 10-minute poll interval
with plus-or-minus one minute of jitter, so unrelated Secret changes normally
propagate on the next poll, plus OpenTofu execution time.

Before adding production watch infrastructure, evaluate native Secret dependency
watches in provider-opentofu. Its Secret references currently supply values at
reconcile time without triggering reconciliation; dependencies read inside HCL
would need an explicit declaration. A Crossplane required-resource Composition
watch with Workspace UID/resourceVersion annotations is a verified alternative;
see [the spike](../debug/native_secret_watch.md). The production implementation
is deferred by decision on 2026-10-30.

Acceptance: changing or recreating any input Secret promptly reconciles the Workspace,
including changes outside the rotator; retries survive controller restarts, no
credential values are copied into Workspace metadata/spec, and the rotator no
longer needs Workspace patch permission. Keep OpenTofu as the sole GitHub secret
owner and preserve the existing Workspace identity and state during migration.
