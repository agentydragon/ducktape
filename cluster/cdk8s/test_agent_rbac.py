"""Agent RBAC across cdk8s charts and Agentplane account grants."""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

import pytest
import pytest_bazel
from cdk8s import App

from cluster.cdk8s import (
    agent_namespace_rbac,
    agent_rbac_base,
    agent_shared_rbac,
    buildbuddy_kvm_worker,
    cpap_sync,
    ducktape_flux,
    kube_system,
)
from cluster.cdk8s.agent_rbac_test_support import BoundRole, Permission, Rbac, uncovered
from cluster.cdk8s.agentplane import egress, mounted_settings, staging
from cluster.cdk8s.agentplane.namespaces import kubernetes_accounts_namespace
from cluster.cdk8s.clickhouse import installation as clickhouse_installation
from cluster.cdk8s.dashboard import app as dashboard
from cluster.cdk8s.haku import rbac as haku_rbac
from cluster.cdk8s.haku.charts import console_chart
from cluster.cdk8s.namespace_access import NAMESPACE_DIAGNOSTICS, AgentReadable
from cluster.cdk8s.plaid_mcp import db as plaid_db
from cluster.cdk8s.testing.manifests import find_resource

pytest_plugins = ("cluster.cdk8s.agentplane.testing.fixtures",)

_NAMESPACE = staging.ENV.namespace
_ACCOUNTS_NAMESPACE = kubernetes_accounts_namespace(_NAMESPACE)


@dataclass(frozen=True)
class Rendering:
    resources: list[dict[str, Any]]
    rbac: Rbac
    # Preset -> the policy sets a launch of it holds.
    launches: dict[str, list[str]]
    # Flux PolicyBinding name -> its spec.
    bindings: dict[str, dict[str, Any]]

    def launch(self, preset: str) -> set[Permission]:
        return self.rbac.launch(self.launches[preset], namespace=_NAMESPACE)

    def binding(self, name: str) -> set[Permission]:
        return self.rbac.held([ref["name"] for ref in self.bindings[name]["policySetRefs"]])


@pytest.fixture(scope="module")
def static_resources(scratch_app_factory: Callable[[], App]) -> list[dict[str, Any]]:
    """Roles and bindings owned outside Agentplane."""
    # chart.to_json() validates the whole owning App. These charts are independent.
    resources: list[dict[str, Any]] = []
    for build in (
        agent_rbac_base.chart,
        agent_shared_rbac.chart,
        buildbuddy_kvm_worker.chart,
        cpap_sync.chart,
        haku_rbac.chart,
        ducktape_flux.chart,
        kube_system.chart,
        plaid_db.chart,
        dashboard.chart,
        clickhouse_installation.agent_diagnostics_rbac_chart,
        console_chart,
    ):
        resources.extend(build(scratch_app_factory()).to_json())
    for namespace in NAMESPACE_DIAGNOSTICS:
        resources.extend(agent_namespace_rbac.chart(scratch_app_factory(), namespace).to_json())
    return resources


@pytest.fixture(scope="module")
def rendering(static_resources: list[dict[str, Any]], staging_manifests: list[dict[str, Any]]) -> Rendering:
    docs = static_resources + staging_manifests
    bindings = [doc for doc in docs if doc["kind"] == "PolicyBinding"]
    assert len({doc["metadata"]["name"] for doc in bindings}) == len(bindings)
    return Rendering(
        resources=docs,
        rbac=Rbac(docs),
        launches={
            preset: list(dict.fromkeys(sets)) for preset, sets in mounted_settings.preset_launch_sets(docs).items()
        },
        bindings={doc["metadata"]["name"]: doc["spec"]["forProvider"] for doc in bindings},
    )


def test_public_coder_and_haku_configured_diagnostics_are_secret_free(static_resources: list[dict[str, Any]]) -> None:
    """Configured public diagnostics do not widen secret or exec access."""
    read = {"get", "list", "watch"}
    metadata_role = find_resource(static_resources, "ClusterRole", "agent-readable-namespace-metadata")
    assert all(set(rule["verbs"]) == read for rule in metadata_role["rules"])
    assert not {
        "secrets",
        "externalsecrets",
        "secretstores",
        "clustersecretstores",
        "pushsecrets",
        "clusterpushsecrets",
        "pods/log",
        "pods/exec",
        "pods/attach",
        "pods/portforward",
    } & {resource for rule in metadata_role["rules"] for resource in rule["resources"]}

    for name in ("agent-clickhouse-diagnostics-reader", "agent-haku-console-metadata-reader"):
        role = find_resource(static_resources, "Role", name)
        binding = find_resource(static_resources, "RoleBinding", name)
        assert binding["roleRef"]["name"] == role["metadata"]["name"]
        assert all(set(rule["verbs"]) == read for rule in role["rules"]), name
        assert not {"secrets", "pods/log", "pods/exec"} & {
            resource for rule in role["rules"] for resource in rule["resources"]
        }, name

    # The staging public-coder preset receives cluster diagnostics through its Agentplane grant.
    haku_cluster_binding = find_resource(static_resources, "ClusterRoleBinding", "agent-cluster-diagnostics-reader")
    assert {(s["kind"], s["name"], s.get("namespace")) for s in haku_cluster_binding["subjects"]} >= {
        ("Group", "oidc-ksbx-groups:haku", None),
        ("Group", "haku:access-profile:haku", None),
        ("ServiceAccount", "haku", "haku-sandbox"),
    }

    grants = Rbac(static_resources).binding_rules(haku_cluster_binding)
    required = {
        Permission(None, group, resource, verb)
        for group, resource in (
            ("kustomize.toolkit.fluxcd.io", "kustomizations"),
            ("redis.redis.opstreelabs.in", "redisreplications"),
            ("acme.cert-manager.io", "orders"),
            ("cilium.io", "ciliumnodes"),
            ("migrations.kubevirt.io", "migrationpolicies"),
            ("nfd.k8s-sigs.io", "nodefeatures"),
            ("resource.k8s.io", "resourceslices"),
            ("wgpolicyk8s.io", "policyreports"),
            ("wgpolicyk8s.io", "clusterpolicyreports"),
            ("snapshot.storage.k8s.io", "volumesnapshots"),
        )
        for verb in read
    }
    assert not uncovered(required, grants)
    # Authorization reviews query the apiserver and do not persist an object.
    assert {grant for grant in grants if grant.verb not in read} <= {
        Permission(None, "authorization.k8s.io", resource, "create")
        for resource in ("subjectaccessreviews", "localsubjectaccessreviews")
    }


@pytest.fixture(scope="module")
def namespace_readers() -> set[BoundRole]:
    return {
        BoundRole("ClusterRole", f"agent-readable-namespace-{level}", namespace)
        for namespace, classification in NAMESPACE_DIAGNOSTICS.items()
        for level in (("metadata", "logs") if classification is AgentReadable.LOGS else ("metadata",))
    }


def test_namespace_diagnostics_cover_static_and_managed_bindings(
    rendering: Rendering, namespace_readers: set[BoundRole]
) -> None:
    static_bindings = [
        doc
        for doc in rendering.resources
        if doc["kind"] == "RoleBinding"
        and doc["metadata"]["name"] in {"agent-diagnostics-metadata", "agent-diagnostics-logs"}
    ]
    assert {
        BoundRole(doc["roleRef"]["kind"], doc["roleRef"]["name"], doc["metadata"]["namespace"])
        for doc in static_bindings
    } == namespace_readers

    assert rendering.launches
    for preset, sets in rendering.launches.items():
        managed = {
            role
            for role in rendering.rbac.held_roles(sets)
            if role.kind == "ClusterRole"
            and role.name in {"agent-readable-namespace-metadata", "agent-readable-namespace-logs"}
        }
        assert managed == namespace_readers, preset


@pytest.mark.parametrize(
    ("kind", "name", "namespace"),
    [
        ("Group", "oidc-ksbx-groups:haku", ""),
        ("Group", "haku:access-profile:haku", ""),
        ("ServiceAccount", "haku", "haku-sandbox"),
    ],
)
def test_static_managed_agent_permission_parity(rendering: Rendering, kind: str, name: str, namespace: str) -> None:
    static = rendering.rbac.identity(kind, name, namespace)
    managed = rendering.launch("haku")
    assert not uncovered(static, managed)
    assert not uncovered(managed, static)


def test_finance_spend_policy_role_is_named_get_only(rendering: Rendering) -> None:
    role = BoundRole("Role", "plaid-spend-finance-config-reader", "plaid-mcp")
    assert role in rendering.rbac.account_roles(_ACCOUNTS_NAMESPACE, "finance-agent")
    assert rendering.rbac.bound({role}) == {Permission("plaid-mcp", "", "secrets", "get", "plaid-spend-policy")}


def test_workload_diagnostics_limit_migration_reads_to_vm_namespaces(rendering: Rendering) -> None:
    def migrations(namespace: str) -> set[Permission]:
        return {
            Permission(namespace, "kubevirt.io", "virtualmachineinstancemigrations", verb)
            for verb in ("get", "list", "watch")
        }

    grants = rendering.launch("public-coder")
    assert {g for g in grants if g.resource == "virtualmachineinstancemigrations"} == migrations(
        "cpap-sync"
    ) | migrations("buildbuddy-executor")
    denied = migrations(_NAMESPACE) | {
        Permission(_NAMESPACE, "cilium.io", "ciliumendpoints", "list"),
        Permission(_NAMESPACE, "acme.cert-manager.io", "challenges", "get"),
    }
    assert uncovered(denied, grants) == denied
    assert rendering.rbac.rules("Role", "cpap-gateway-reader", "cpap-sync") == {
        Permission("cpap-sync", "kubevirt.io", resource, "get", "cpap-gateway")
        for resource in ("virtualmachines", "virtualmachineinstances")
    } | migrations("cpap-sync")
    assert rendering.rbac.rules("Role", "buildbuddy-kvm-pool-reader", "buildbuddy-executor") == {
        Permission("buildbuddy-executor", "pool.kubevirt.io", "virtualmachinepools", "get", "buildbuddy-kvm-worker"),
        Permission("buildbuddy-executor", "keda.sh", "scaledobjects", "get", "buildbuddy-kvm-worker"),
    } | migrations("buildbuddy-executor")


def test_diagnostics_only_read_named_config_and_individual_artifacts(rendering: Rendering) -> None:
    assert rendering.rbac.rules("Role", "agent-network-config-reader", "kube-system") == {
        Permission("kube-system", "", "configmaps", "get", name) for name in ("coredns", "cilium-config")
    }
    grants = rendering.launch("public-coder")
    assert Permission(None, "source.toolkit.fluxcd.io", "externalartifacts", "get") in grants
    denied = {
        Permission(namespace, group, resource, verb, "other" if verb == "get" else None)
        for namespace, group, resource in (
            ("kube-system", "", "configmaps"),
            ("buildbuddy-executor", "keda.sh", "scaledobjects"),
            ("ducktape-flux", "source.toolkit.fluxcd.io", "externalartifacts"),
        )
        for verb in ("get", "list", "watch")
        if resource != "externalartifacts" or verb != "get"
    }
    assert uncovered(denied, grants) == denied


def test_launch_accounts_receive_their_scoped_roles(rendering: Rendering, namespace_readers: set[BoundRole]) -> None:
    # Inspect the native bindings. An additional
    # binding or an accidental promotion to a ClusterRoleBinding must be visible here.
    shared = {
        *namespace_readers,
        BoundRole("ClusterRole", "cluster-diagnostics-reader", None),
        BoundRole("Role", "cpap-gateway-reader", "cpap-sync"),
        BoundRole("Role", "buildbuddy-kvm-pool-reader", "buildbuddy-executor"),
        BoundRole("Role", "agent-network-config-reader", "kube-system"),
        BoundRole("Role", "agent-haku-console-metadata-reader", "haku-console"),
        BoundRole("Role", "agent-clickhouse-diagnostics-reader", "clickhouse"),
        BoundRole("Role", "ducktape-flux-reader", "ducktape-flux"),
        BoundRole("Role", "agentplane-policy-reader", _NAMESPACE),
    }
    inventory = {
        BoundRole("ClusterRole", "public-coder-agent-node-reader", None),
        BoundRole("ClusterRole", "public-coder-agent-cluster-metadata-reader", None),
    }
    credentials = {
        BoundRole("Role", "claude-ai-coinbase-reader", _NAMESPACE),
        BoundRole("Role", "ovh-billing-reader", _NAMESPACE),
        BoundRole("Role", "plaid-finance-diagnostics-reader", "plaid-mcp"),
    }
    expected = {
        "public-coder": shared | inventory,
        "finance-agent": shared
        | inventory
        | credentials
        | {BoundRole("Role", "plaid-spend-finance-config-reader", "plaid-mcp")},
        "haku": shared | credentials | {BoundRole("Role", "haku-sandbox-admin", "haku-sandbox")},
    }
    for account, roles in expected.items():
        assert rendering.rbac.account_roles(_ACCOUNTS_NAMESPACE, account) == roles, account


def test_agent_permission_superset_and_finance_parity(rendering: Rendering) -> None:
    public = rendering.launch("public-coder")
    haku = rendering.launch("haku")
    finance = rendering.launch("finance-agent")
    assert not uncovered(public, haku)
    assert not uncovered(public, finance)
    assert uncovered(finance, public) == {
        Permission(_NAMESPACE, "", "secrets", "get", "coinbase-api-credentials"),
        Permission(_NAMESPACE, "", "secrets", "get", "ovh-billing-credentials"),
        Permission("plaid-mcp", "", "secrets", "get", "plaid-spend-policy"),
    }


@pytest.mark.parametrize("account", ["claude-ai", "haku-agent"])
def test_legacy_agentplane_accounts_are_not_haku_profile_aliases(
    rendering: Rendering, account: str, namespace_readers: set[BoundRole]
) -> None:
    agent_rbac = rendering.rbac
    expected: set[Permission] = set()
    if account == "claude-ai":
        for kind, name, namespace in (
            ("ClusterRole", "cluster-diagnostics-reader", None),
            ("Role", "claude-ai-coinbase-reader", _NAMESPACE),
            ("Role", "claude-ai-sandbox-reader", _NAMESPACE),
            ("Role", "agent-haku-console-metadata-reader", "haku-console"),
            ("Role", "agent-clickhouse-diagnostics-reader", "clickhouse"),
            ("Role", "agentplane-policy-reader", _NAMESPACE),
        ):
            expected.update(agent_rbac.rules(kind, name, namespace))
        expected.update(agent_rbac.bound(namespace_readers))
    actual = agent_rbac.identity("ServiceAccount", account, _NAMESPACE)
    assert not uncovered(actual, expected)
    assert not uncovered(expected, actual)


def test_standing_identity_account_preserves_exact_previous_kubernetes_rights(rendering: Rendering) -> None:
    """claude-ai's named account retains the old direct and mixed-policy Kubernetes rights."""
    caller = "claude-ai"
    previous = rendering.rbac.identity("ServiceAccount", caller, _NAMESPACE)
    # Reconstruct the former direct grants independently of the account's role sets.
    previous |= rendering.rbac.bound(
        {
            BoundRole("Role", "claude-ai-coinbase-reader", _NAMESPACE),
            BoundRole("Role", "plaid-finance-diagnostics-reader", "plaid-mcp"),
        }
    )
    current = rendering.binding(caller)

    assert not uncovered(previous, current), f"Identity account lost {sorted(map(str, uncovered(previous, current)))}"
    assert not uncovered(current, previous), f"Identity account gained {sorted(map(str, uncovered(current, previous)))}"


def test_haku_agent_acts_as_the_haku_preset_account_and_loses_no_rights(rendering: Rendering) -> None:
    """haku-agent shares the `haku` preset's account, a superset of the rights it held before."""
    previous = rendering.rbac.identity("ServiceAccount", "haku-agent", _NAMESPACE)
    previous |= rendering.rbac.bound(
        {
            BoundRole("Role", "claude-ai-coinbase-reader", _NAMESPACE),
            BoundRole("Role", "plaid-finance-diagnostics-reader", "plaid-mcp"),
        }
    )
    current = rendering.binding("haku-agent")
    assert not uncovered(previous, current), f"haku-agent lost {sorted(map(str, uncovered(previous, current)))}"


def test_agent_permission_denials(rendering: Rendering) -> None:
    rbac = rendering.rbac
    profiles = {name: rendering.launch(name) for name in ("public-coder", "finance-agent", "haku")}
    profiles.update(
        {
            # Direct ServiceAccount RoleBindings remain independent of the standing Identity PolicyBinding.
            caller: rbac.identity("ServiceAccount", caller, _NAMESPACE) | rendering.binding(caller)
            for caller in ("claude-ai", "haku-agent")
        }
    )
    profiles.update(
        {
            "haku-console": rbac.identity("Group", "haku:access-profile:haku"),
            "haku-oidc": rbac.identity("Group", "oidc-ksbx-groups:haku"),
            "haku-sa": rbac.identity("ServiceAccount", "haku", "haku-sandbox"),
        }
    )
    denied = {
        Permission(_NAMESPACE, "", "pods/exec", "create"),
        Permission(_NAMESPACE, "agents.x-k8s.io", "sandboxes", "create"),
        Permission(_NAMESPACE, "agents.x-k8s.io", "sandboxes", "patch"),
        Permission(_NAMESPACE, "agents.x-k8s.io", "sandboxes", "delete"),
    }
    denied |= {
        Permission(_NAMESPACE, "agentplane.allegedly.works", "sandboxes", verb)
        for verb in ("create", "patch", "delete")
    }
    denied |= {
        Permission(_NAMESPACE, "", "serviceaccounts/token", "create", "environments"),
        Permission(_NAMESPACE, "apps", "deployments", "patch", "app"),
        Permission(_NAMESPACE, "apps", "deployments/scale", "patch", "sessions"),
    }
    denied |= {
        Permission(namespace, "kustomize.toolkit.fluxcd.io", "kustomizations", "patch")
        for namespace in ("flux-system", "ducktape-flux", _NAMESPACE)
    }
    # No agent may reach another account: not by impersonation, a token, or a grant of its own.
    denied |= {Permission(None, "", resource, "impersonate") for resource in ("serviceaccounts", "users", "groups")}
    denied |= {
        Permission(_ACCOUNTS_NAMESPACE, "", "serviceaccounts", "impersonate"),
        Permission(_ACCOUNTS_NAMESPACE, "", "serviceaccounts/token", "create"),
    }
    coinbase = Permission(_NAMESPACE, "", "secrets", "get", "coinbase-api-credentials")
    denied |= {
        Permission(_NAMESPACE, "", "secrets", verb)
        for verb in ("get", "list", "watch", "create", "update", "patch", "delete")
    }
    denied.add(Permission(None, "", "nodes/proxy", "get"))
    for name, permissions in profiles.items():
        assert bool(uncovered({coinbase}, permissions)) == (name == "public-coder"), name
        ovh_billing = Permission(_NAMESPACE, "", "secrets", "get", "ovh-billing-credentials")
        assert bool(uncovered({ovh_billing}, permissions)) == (name in {"public-coder", "claude-ai"}), name
        assert uncovered(denied, permissions) == denied, name
        if name == "claude-ai":
            sandbox_writes = {
                Permission("haku-sandbox", "", resource, verb)
                for resource in ("pods", "pods/exec", "secrets", "configmaps")
                for verb in ("create", "update", "patch", "delete")
            }
            assert uncovered(sandbox_writes, permissions) == sandbox_writes


def test_proxy_account_references_resolve(rendering: Rendering) -> None:
    """Kubernetes authorizes impersonation by name without checking ServiceAccount existence."""
    accounts = {
        (doc["metadata"]["namespace"], doc["metadata"]["name"])
        for doc in rendering.resources
        if doc["kind"] == "ServiceAccount" and doc["metadata"]["namespace"] == _ACCOUNTS_NAMESPACE
    }
    credentials = {
        (account["namespace"], account["name"])
        for source in rendering.rbac.credentials.values()
        if (account := source.get("kubernetesServiceAccount")) is not None
    }
    subjects = {
        (subject["namespace"], subject["name"])
        for binding in rendering.rbac.bindings
        for subject in binding.get("subjects", [])
        if subject["kind"] == "ServiceAccount" and subject.get("namespace") == _ACCOUNTS_NAMESPACE
    }
    assert credentials == accounts
    assert subjects == accounts
    assert rendering.rbac.accounts(rendering.rbac.policy_sets) == accounts


def test_egress_proxy_impersonates_only_and_every_account(rendering: Rendering) -> None:
    """The proxy's resolved bindings, wildcards and ClusterRoles included, let it impersonate only
    ServiceAccounts of the accounts namespace, and each rendered account credential names one
    it may impersonate."""
    proxy = rendering.rbac.identity("ServiceAccount", egress.NAME, _NAMESPACE)
    impersonation = {permission for permission in proxy if permission.verb in {"impersonate", "*"}}
    assert impersonation == {
        Permission(_ACCOUNTS_NAMESPACE, "", "serviceaccounts", "impersonate", name)
        for name in ("shared-diagnostics", "public-coder", "finance-agent", "haku", "claude-ai")
    }
    denied = {
        Permission(_ACCOUNTS_NAMESPACE, "", "serviceaccounts", "impersonate", name)
        for name in ("default", "undeclared")
    }
    assert uncovered(denied, proxy) == denied
    assert rendering.rbac.accounts(rendering.rbac.policy_sets) == {
        (permission.namespace, permission.name) for permission in impersonation
    }


def test_accounts_hold_only_their_grants(rendering: Rendering) -> None:
    """Direct and group permissions must equal the previous account grants."""
    accounts = [
        doc["metadata"]["name"]
        for doc in rendering.resources
        if doc["kind"] == "ServiceAccount" and doc["metadata"]["namespace"] == _ACCOUNTS_NAMESPACE
    ]
    assert accounts
    for name in accounts:
        direct = rendering.rbac.subjects(
            {
                ("ServiceAccount", name, _ACCOUNTS_NAMESPACE),
                ("User", f"system:serviceaccount:{_ACCOUNTS_NAMESPACE}:{name}", ""),
                ("Group", f"system:serviceaccounts:{_ACCOUNTS_NAMESPACE}", ""),
            }
        )
        assert direct == rendering.rbac.bound(rendering.rbac.account_roles(_ACCOUNTS_NAMESPACE, name)), name


def test_rule_coverage_is_not_role_name_equality() -> None:
    narrow = Permission("testing", "", "pods/log", "get")
    assert not uncovered({narrow}, {Permission(None, "*", "*", "*")})
    assert uncovered({Permission(None, "", "pods/log", "get")}, {narrow})
    assert uncovered({Permission("staging", "", "pods/log", "get")}, {narrow})
    assert uncovered({narrow}, {Permission("testing", "", "pods", "get")})
    assert uncovered({Permission("testing", "", "pods/exec", "create")}, {narrow})
    assert not uncovered({narrow}, {Permission("testing", "", "*/log", "get")})
    assert uncovered({narrow}, {Permission("testing", "", "pods/*", "get")})


def test_resource_names_do_not_mean_unrestricted_secret_access() -> None:
    named = Permission("testing", "", "secrets", "get", "testing-login")
    for forbidden in (
        Permission("testing", "", "secrets", "get"),
        Permission("testing", "", "secrets", "get", "staging-login"),
        Permission("testing", "", "secrets", "list"),
    ):
        assert uncovered({forbidden}, {named})
    assert not uncovered({named}, {Permission("testing", "", "secrets", "get")})


def test_non_resource_url_prefixes() -> None:
    prefix = Permission(None, "", "", "get", url="/healthz/*")
    assert prefix.covers(Permission(None, "", "", "get", url="/healthz/ready"))
    assert not prefix.covers(Permission(None, "", "", "get", url="/healthz"))
    assert not prefix.covers(Permission(None, "", "", "post", url="/healthz/ready"))
    assert not prefix.covers(Permission(None, "", "pods", "get"))


def test_binding_scope_and_subjects_are_resolved_separately() -> None:
    rbac = Rbac(
        [
            {
                "kind": "ClusterRole",
                "metadata": {"name": "reader"},
                "rules": [
                    {"apiGroups": [""], "resources": ["pods", "pods/log"], "verbs": ["get", "list"]},
                    {"nonResourceURLs": ["/healthz"], "verbs": ["get"]},
                ],
            },
            {
                "kind": "RoleBinding",
                "metadata": {"name": "read", "namespace": "testing"},
                "roleRef": {"apiGroup": "rbac.authorization.k8s.io", "kind": "ClusterRole", "name": "reader"},
                "subjects": [{"kind": "Group", "name": "console"}],
            },
        ]
    )
    console = rbac.identity("Group", "console")
    assert len(console) == 4
    assert not rbac.identity("Group", "oidc"), "Do not union separate agent access paths"
    assert Permission("testing", "", "pods/log", "get") in console
    assert not any(permission.url for permission in console)
    with pytest.raises(KeyError):
        rbac.rules("Role", "reader", "testing")


def test_managed_profiles_include_standing_serviceaccount_group_bindings() -> None:
    rbac = Rbac(
        [
            {
                "kind": "Role",
                "metadata": {"name": "reader", "namespace": "testing"},
                "rules": [{"apiGroups": [""], "resources": ["pods"], "verbs": ["get"]}],
            },
            {
                "kind": "RoleBinding",
                "metadata": {"name": "group-read", "namespace": "testing"},
                "roleRef": {"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": "reader"},
                "subjects": [{"kind": "Group", "name": "system:serviceaccounts:testing"}],
            },
        ]
    )
    assert rbac.launch([], namespace="testing") == {Permission("testing", "", "pods", "get")}
    assert not rbac.launch([], namespace="staging")


def test_aggregation_is_not_silently_ignored() -> None:
    rbac = Rbac(
        [{"kind": "ClusterRole", "metadata": {"name": "aggregate"}, "aggregationRule": {"clusterRoleSelectors": []}}]
    )
    with pytest.raises(AssertionError, match="aggregated"):
        rbac.rules("ClusterRole", "aggregate", None)


if __name__ == "__main__":
    pytest_bazel.main()
