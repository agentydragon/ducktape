"""GitOps-owned diagnostics bindings for static subjects, matching the account roles.

Labels alone grant no access.
"""

from functools import partial
from pathlib import Path

from cdk8s import App, Chart
from cdk8s_plus_34 import k8s
from source_watcher_crds.io.fluxcd.extensions.source import ArtifactGeneratorSpecArtifacts

from cluster.cdk8s import agent_access_profiles as access
from cluster.cdk8s.artifact_generators import artifact
from cluster.cdk8s.flux import Kustomization, flux_kustomization, flux_kustomization_depends_on
from cluster.cdk8s.generation import write_directory
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.namespace_access import NAMESPACE_DIAGNOSTICS


def chart(app: App, namespace: str) -> Chart:
    classification = NAMESPACE_DIAGNOSTICS[namespace]
    scope = Chart(app, f"agent-namespace-rbac-{namespace}", disable_resource_name_hashes=True)
    for level in classification.levels:
        k8s.KubeRoleBinding(
            scope,
            level,
            metadata=k8s.ObjectMeta(name=f"agent-diagnostics-{level}", namespace=namespace),
            role_ref=access.namespace_reader(namespace, level).ref(),
            subjects=[subject.k8s() for subject in access.NAMESPACE_READER_SUBJECTS],
        )
    return scope


def write_namespace_bindings(
    root: Path, flux_chart: Chart, roles: Kustomization
) -> list[ArtifactGeneratorSpecArtifacts]:
    """Write each namespace's bindings and their Kustomization; return the artifacts those read."""
    # Namespace existence is enforced by the API when the RoleBindings are applied.
    # On bootstrap Flux retries until the namespace exists; application readiness
    # must never gate the diagnostic access needed to investigate an unhealthy app.
    # Do not emit Namespaces here: their existing owners retain lifecycle control.
    artifacts = []
    for namespace in NAMESPACE_DIAGNOSTICS:
        name = f"agent-namespace-rbac-{namespace}"
        bindings = artifact(name, f"{GENERATED_ROOT}/agents/namespace-rbac/{namespace}")
        flux_kustomization(
            flux_chart,
            name,
            write_directory(root, bindings, partial(chart, namespace=namespace)),
            depends_on=[flux_kustomization_depends_on(roles)],
            description=f"Static agent diagnostics in {namespace}; policy shared with managed agents.",
        )
        artifacts.append(bindings)
    return artifacts
