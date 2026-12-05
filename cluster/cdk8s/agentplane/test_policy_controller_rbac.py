"""PolicyService authority and the controller's remaining Kubernetes permissions."""

from typing import Any

import pytest
import pytest_bazel

from agentplane.crd_group import GROUP, VERSION
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    EGRESS_PROXY_URI,
    GATEWAY_SESSIONS_URI,
    HISTORY_SERVICE_URI,
    LLM_INGRESS_URI,
    NOTIFICATIONS_URI,
    SANDBOX_CONTROLLER_URI,
)
from agentplane.policy_controller.settings import Settings
from cluster.cdk8s.agent_rbac_test_support import Permission, Rbac
from cluster.cdk8s.agentplane import policy_controller
from cluster.cdk8s.agentplane.namespaces import STAGING_NAMESPACE
from cluster.cdk8s.testing.manifests import config_map_yaml, find_resource


@pytest.fixture(scope="module")
def controller_permissions(staging_manifests: list[dict[str, Any]]) -> set[Permission]:
    return Rbac(staging_manifests).identity("ServiceAccount", policy_controller.NAME, STAGING_NAMESPACE)


def _allowed(permissions: set[Permission], group: str, resource: str, *verbs: str) -> set[str | None]:
    """The namespaces where the grants allow any of verbs on group's resource."""
    return {
        grant.namespace
        for grant in permissions
        if any(grant.covers(Permission(grant.namespace, group, resource, verb, grant.name)) for verb in verbs)
    }


@pytest.fixture(scope="module")
def settings(staging_manifests: list[dict[str, Any]]) -> Settings:
    return Settings.model_validate(
        config_map_yaml(staging_manifests, "policy-controller-settings", "config.yaml"), strict=False
    )


def test_service_account_writes_are_scoped_to_the_accounts_namespace(
    settings: Settings, controller_permissions: set[Permission]
) -> None:
    accounts_namespace = settings.accounts_namespace
    assert accounts_namespace != STAGING_NAMESPACE
    assert _allowed(controller_permissions, "", "serviceaccounts", "create", "delete") == {accounts_namespace}


@pytest.mark.parametrize(
    "resource", ["serviceaccountgrants", "managedserviceaccounts", "kubernetesrolesets", "egresscredentials"]
)
def test_controller_has_no_legacy_intent_access(controller_permissions: set[Permission], resource: str) -> None:
    assert not _allowed(controller_permissions, GROUP, resource, "get", "list", "watch", "create", "patch", "delete")
    assert not _allowed(controller_permissions, GROUP, f"{resource}/status", "patch", "update")


def test_only_the_policy_controller_writes_workload_credential_status(staging_manifests: list[dict[str, Any]]) -> None:
    """Requesters write a record's spec. Verifiers trust the issuer alone to write its status."""
    rbac = Rbac(staging_manifests)
    writers = {
        (subject["kind"], subject["name"], subject.get("namespace"))
        for binding in rbac.bindings
        if _allowed(rbac.binding_rules(binding), GROUP, "workloadcredentials/status", "update", "patch")
        for subject in binding.get("subjects", [])
    }
    assert writers == {("ServiceAccount", policy_controller.NAME, STAGING_NAMESPACE)}


def test_staging_uses_only_crossplane_policy_declarations(staging_manifests: list[dict[str, Any]]) -> None:
    kinds = {"PolicySet", "PolicyBinding", "KubernetesRoleSet", "ServiceAccountGrant"}
    managed_group = "agentplane.m.allegedly.works"
    policies = [obj for obj in staging_manifests if obj["kind"] in kinds]
    assert {obj["kind"] for obj in policies} == kinds
    for obj in policies:
        assert obj["apiVersion"] == f"{managed_group}/{VERSION}"
        assert obj["metadata"]["namespace"] == STAGING_NAMESPACE
        assert "forProvider" in obj["spec"]

    rbac = Rbac(staging_manifests)
    for name in ("actions", "app", "egress", "environments", "policy-controller", "sessions"):
        permissions = rbac.identity("ServiceAccount", name, STAGING_NAMESPACE)
        assert not {
            (grant.resource, grant.verb)
            for grant in permissions
            if grant.api_group in {GROUP, managed_group}
            and grant.resource.split("/")[0]
            in {"policysets", "policybindings", "kubernetesrolesets", "serviceaccountgrants", "managedserviceaccounts"}
        }


def test_only_crossplane_manages_the_catalog(settings: Settings) -> None:
    assert settings.policy_manager_services == {CROSSPLANE_PROVIDER_AGENTPLANE_URI}


def test_workload_resolution_grants_and_remaining_registration_reads(
    settings: Settings, staging_manifests: list[dict[str, Any]]
) -> None:
    egress_settings = config_map_yaml(staging_manifests, "egress-go-settings", "settings.yaml")
    assert "resolve_workloads_via_policy_service" not in egress_settings
    assert egress_settings["policy_service"]["tls"]["client_uri"] == EGRESS_PROXY_URI
    inference_settings = config_map_yaml(staging_manifests, "llm-ingress-settings", "settings.yaml")
    assert "resolve_workloads_via_policy_service" not in inference_settings
    assert "kubeconfig" not in inference_settings
    assert inference_settings["policy_service"]["tls"]["client_uri"] == LLM_INGRESS_URI
    assert inference_settings["policy_service"]["target"] == policy_controller.tls_service(STAGING_NAMESPACE).authority
    assert settings.workload_reader_namespaces == {
        ACTIONS_URI: {STAGING_NAMESPACE, "haku-sandbox"},
        EGRESS_PROXY_URI: {STAGING_NAMESPACE, "haku-sandbox", "haku-ci"},
        GATEWAY_SESSIONS_URI: {STAGING_NAMESPACE},
        HISTORY_SERVICE_URI: {STAGING_NAMESPACE},
        LLM_INGRESS_URI: {STAGING_NAMESPACE},
        NOTIFICATIONS_URI: {STAGING_NAMESPACE},
        SANDBOX_CONTROLLER_URI: {STAGING_NAMESPACE},
    }
    rbac = Rbac(staging_manifests)
    egress_permissions = rbac.identity("ServiceAccount", "egress", STAGING_NAMESPACE)
    egress_namespaces = _allowed(egress_permissions, GROUP, "workloadcredentials", "get")
    assert not egress_namespaces
    assert _allowed(egress_permissions, "", "serviceaccounts", "get") == {STAGING_NAMESPACE}
    history_settings = config_map_yaml(staging_manifests, "history-service-config", "config.yaml")
    assert history_settings["policy_service"]["tls"]["client_uri"] == HISTORY_SERVICE_URI
    history_permissions = rbac.identity("ServiceAccount", "history-service", STAGING_NAMESPACE)
    assert not _allowed(history_permissions, GROUP, "workloadcredentials", "get")
    assert not _allowed(history_permissions, GROUP, "sandboxes", "get")
    assert not _allowed(history_permissions, GROUP, "sandboxes", "list")
    assert not _allowed(history_permissions, "", "serviceaccounts", "get")
    inference_permissions = rbac.identity("ServiceAccount", "llm-ingress", STAGING_NAMESPACE)
    assert not _allowed(inference_permissions, GROUP, "workloadcredentials", "get")
    assert not _allowed(inference_permissions, GROUP, "sandboxes", "get")
    assert not _allowed(inference_permissions, GROUP, "sandboxes", "list")
    assert not _allowed(inference_permissions, "", "serviceaccounts", "get")
    notifications_settings = config_map_yaml(staging_manifests, "notifications-settings", "settings.yaml")
    assert notifications_settings["policy_service"]["tls"]["client_uri"] == NOTIFICATIONS_URI
    assert notifications_settings["namespace"] == STAGING_NAMESPACE


def test_staging_switches_every_registration_writer(
    settings: Settings, staging_manifests: list[dict[str, Any]], controller_permissions: set[Permission]
) -> None:
    writers = settings.workload_writer_namespaces
    assert writers is not None
    assert writers.sandbox_controller == {STAGING_NAMESPACE}
    assert writers.actions == {STAGING_NAMESPACE}
    # Every other namespace the issuer serves holds standing declarations.
    assert writers.standing == settings.workload_namespaces - {STAGING_NAMESPACE}
    actions = config_map_yaml(staging_manifests, "actions-settings", "settings.yaml")
    assert actions["policy_service_workload_writer"] is True
    config = config_map_yaml(staging_manifests, "environments-settings", "config.yaml")
    assert config["policy_service"]["tls"]["client_uri"] == SANDBOX_CONTROLLER_URI
    assert config["policy_service_workload_writer"] is True
    for verb in ("create", "update", "delete"):
        assert _allowed(controller_permissions, GROUP, "workloadcredentials", verb) == {STAGING_NAMESPACE}
    assert not _allowed(controller_permissions, GROUP, "workloadcredentials", "patch", "deletecollection")
    assert _allowed(controller_permissions, GROUP, "sandboxes", "get") == {STAGING_NAMESPACE}
    assert _allowed(controller_permissions, GROUP, "sandboxes/finalizers", "update") == {STAGING_NAMESPACE}
    assert not _allowed(controller_permissions, GROUP, "sandboxes", "update", "patch", "delete")
    direct_permissions = Rbac(staging_manifests).identity("ServiceAccount", "environments", STAGING_NAMESPACE)
    for verb in ("create", "update", "delete"):
        assert _allowed(direct_permissions, GROUP, "workloadcredentials", verb) == {STAGING_NAMESPACE}


def test_actions_uses_the_scoped_policy_service_reader(
    settings: Settings, staging_manifests: list[dict[str, Any]]
) -> None:
    actions = config_map_yaml(staging_manifests, "actions-settings", "settings.yaml")
    assert "resolve_workloads_via_policy_service" not in actions
    assert actions["policy_service"]["tls"]["client_uri"] == ACTIONS_URI
    assert actions["policy_service"]["target"] == policy_controller.tls_service(STAGING_NAMESPACE).authority
    caller_namespaces = set(actions["caller_service_account_namespaces"])
    assert caller_namespaces == settings.workload_reader_namespaces[ACTIONS_URI]
    permissions = Rbac(staging_manifests).identity("ServiceAccount", "actions", STAGING_NAMESPACE)
    for verb in ("get", "create", "update", "delete"):
        assert _allowed(permissions, GROUP, "workloadcredentials", verb) == {STAGING_NAMESPACE}
    for resource, verbs in {
        "podtemplates": ("get",),
        "pods": ("get", "list", "create", "delete"),
        "pods/exec": ("get", "create"),
    }.items():
        for verb in verbs:
            assert _allowed(permissions, "", resource, verb) == {STAGING_NAMESPACE}
    for verb in ("get", "list", "watch"):
        assert _allowed(permissions, "", "serviceaccounts", verb) == caller_namespaces
    # orchestration_v1 reads Sandboxes through EnvironmentService.
    assert not _allowed(permissions, GROUP, "sandboxes", "get")
    # Action box credentials remain readable only in Actions' own namespace; caller lookup is through PolicyService.
    assert _allowed(permissions, GROUP, "workloadcredentials", "get") == {STAGING_NAMESPACE}


def test_history_uses_policy_service_for_staging_workloads(staging_manifests: list[dict[str, Any]]) -> None:
    history = config_map_yaml(staging_manifests, "history-service-config", "config.yaml")
    assert "resolve_workloads_via_policy_service" not in history
    deployment = find_resource(staging_manifests, "Deployment", "history-service")
    assert deployment["spec"]["template"]["spec"]["automountServiceAccountToken"] is False
    account = find_resource(staging_manifests, "ServiceAccount", "history-service")
    assert account["automountServiceAccountToken"] is False
    assert history["policy_service"]["target"] == policy_controller.tls_service(STAGING_NAMESPACE).authority
    assert history["ingress"]["writer_namespaces"] == [STAGING_NAMESPACE]


def test_notifications_uses_policy_service_without_direct_reads(staging_manifests: list[dict[str, Any]]) -> None:
    settings = config_map_yaml(staging_manifests, "notifications-settings", "settings.yaml")
    assert "resolve_workloads_via_policy_service" not in settings
    assert settings["policy_service"]["target"] == policy_controller.tls_service(STAGING_NAMESPACE).authority
    deployment = find_resource(staging_manifests, "Deployment", "notifications")
    assert deployment["spec"]["template"]["spec"]["automountServiceAccountToken"] is False
    assert not any(
        obj["kind"] in {"Role", "RoleBinding"}
        and obj["metadata"]["name"] == "notifications"
        and obj["metadata"]["namespace"] == STAGING_NAMESPACE
        for obj in staging_manifests
    )
    permissions = Rbac(staging_manifests).identity("ServiceAccount", "notifications", STAGING_NAMESPACE)
    assert not _allowed(permissions, GROUP, "workloadcredentials", "get")
    assert not _allowed(permissions, "", "serviceaccounts", "get")


@pytest.mark.parametrize(
    ("account", "filename", "section", "client_uri", "retains_direct_read"),
    [
        ("environments", "config.yaml", "environment_service", SANDBOX_CONTROLLER_URI, True),
        ("sessions", "settings.yaml", None, GATEWAY_SESSIONS_URI, False),
    ],
)
def test_staged_grant_matches_the_outbound_client_and_direct_reads(
    settings: Settings,
    staging_manifests: list[dict[str, Any]],
    account: str,
    filename: str,
    section: str | None,
    client_uri: str,
    retains_direct_read: bool,
) -> None:
    config = config_map_yaml(staging_manifests, f"{account}-settings", filename)
    peer = config["policy_service"]
    assert peer["target"] == policy_controller.tls_service(STAGING_NAMESPACE).authority
    assert peer["tls"]["client_uri"] == client_uri
    receiver = config[section] if section is not None else config
    assert "resolve_workloads_via_policy_service" not in receiver
    permissions = Rbac(staging_manifests).identity("ServiceAccount", account, STAGING_NAMESPACE)
    assert settings.workload_reader_namespaces[client_uri] == {STAGING_NAMESPACE}
    assert _allowed(permissions, GROUP, "workloadcredentials", "get") == (
        {STAGING_NAMESPACE} if retains_direct_read else set()
    )


def test_binding_expiry_alerts_use_postgresql_metrics(staging_manifests: list[dict[str, Any]]) -> None:
    [rule] = [
        obj
        for obj in staging_manifests
        if obj["kind"] == "PrometheusRule" and obj["metadata"]["name"] == policy_controller.NAME
    ]
    expressions = {alert["alert"]: alert["expr"] for group in rule["spec"]["groups"] for alert in group["rules"]}
    metric = f'agentplane_policy_binding_expiry_overdue_seconds{{namespace="{STAGING_NAMESPACE}"}}'
    assert expressions["AgentplanePolicyBindingExpiryOverdue"] == f"max({metric}) > 300"
    assert expressions["AgentplanePolicyBindingExpiryUnobserved"] == f"absent_over_time({metric}[5m])"


if __name__ == "__main__":
    pytest_bazel.main()
