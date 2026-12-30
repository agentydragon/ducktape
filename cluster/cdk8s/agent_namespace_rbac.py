"""GitOps-owned diagnostics bindings for static subjects, matching the account roles.

Labels alone grant no access.
"""

from functools import partial
from pathlib import Path

from cdk8s import App, Chart
from cdk8s_plus_34 import k8s

from cluster.cdk8s import agent_access_profiles as access
from cluster.cdk8s.flux import (
    DUCKTAPE_SOURCE,
    Kustomization,
    flux_kustomization,
    flux_kustomization_depends_on,
    write_kustomization,
)
from cluster.cdk8s.generation import write_charts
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


def write_namespace_bindings(root: Path, flux_chart: Chart, roles: Kustomization) -> None:
    # Namespace existence is enforced by the API when the RoleBindings are applied.
    # On bootstrap Flux retries until the namespace exists; application readiness
    # must never gate the diagnostic access needed to investigate an unhealthy app.
    # Do not emit Namespaces here: their existing owners retain lifecycle control.
    for namespace in NAMESPACE_DIAGNOSTICS:
        directory = f"{GENERATED_ROOT}/agents/namespace-rbac/{namespace}"
        manifest = write_charts(root, directory, partial(chart, namespace=namespace))
        write_kustomization(root / directory, resources=[manifest])
        flux_kustomization(
            flux_chart,
            f"agent-namespace-rbac-{namespace}",
            DUCKTAPE_SOURCE,
            path=f"./{directory}",
            depends_on=[flux_kustomization_depends_on(roles)],
            description=f"Static agent diagnostics in {namespace}; policy shared with managed agents.",
        )
