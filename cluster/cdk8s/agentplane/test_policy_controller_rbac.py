"""PolicyService authority and the controller's remaining Kubernetes permissions."""

from collections.abc import Callable
from typing import Any

import pytest
import pytest_bazel
from google.protobuf import json_format

from agentplane.net.peertls.config import (
    ACTIONS_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    DOCS_URI,
    EGRESS_PROXY_URI,
    ENVIRONMENT_CONTROLLER_URI,
    HISTORY_SERVICE_URI,
    LLM_INGRESS_URI,
    SESSIONS_URI,
    THREADS_URI,
)
from agentplane.policy import config_pb2
from agentplane.policy.api import policy_service_pb2
from cluster.cdk8s.agent_rbac_test_support import Permission, Rbac
from cluster.cdk8s.agentplane import mounted_settings, policy_controller
from cluster.cdk8s.agentplane.namespaces import STAGING_NAMESPACE
from cluster.cdk8s.testing.manifests import find_resource

# API group of the retired Agentplane CRDs.
GROUP = "agentplane.allegedly.works"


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
def settings(staging_manifests: list[dict[str, Any]]) -> config_pb2.Settings:
    return json_format.ParseDict(mounted_settings.policy_controller(staging_manifests), config_pb2.Settings())


def _reader_scopes(settings: config_pb2.Settings) -> dict[str, set[str]]:
    return {caller: set(scope.namespaces) for caller, scope in settings.workload_reader_scopes.items()}


def test_controller_cannot_bind_roles(controller_permissions: set[Permission]) -> None:
    for resource in ("roles", "clusterroles", "rolebindings", "clusterrolebindings"):
        assert not _allowed(
            controller_permissions, "rbac.authorization.k8s.io", resource, "bind", "create", "patch", "update", "delete"
        )
    assert not _allowed(
        controller_permissions, "", "serviceaccounts", "get", "list", "watch", "create", "delete", "patch", "update"
    )


def test_workload_issuer_can_watch_only_its_certificate_namespaces(
    controller_permissions: set[Permission], settings: config_pb2.Settings
) -> None:
    namespaces = set(settings.kubernetes.workload_issuance.namespaces)
    for verb in ("get", "list", "watch"):
        assert _allowed(controller_permissions, "cert-manager.io", "certificates", verb) == namespaces
    assert not _allowed(controller_permissions, "", "secrets", "watch")


@pytest.mark.parametrize("resource", ["egresscredentials"])
def test_controller_has_no_egresscredential_access(controller_permissions: set[Permission], resource: str) -> None:
    assert not _allowed(controller_permissions, GROUP, resource, "get", "list", "watch", "create", "patch", "delete")
    assert not _allowed(controller_permissions, GROUP, f"{resource}/status", "patch", "update")


def test_staging_uses_only_crossplane_policy_declarations(staging_manifests: list[dict[str, Any]]) -> None:
    kinds = {"PolicySet", "PolicyBinding"}
    managed_group = "agentplane.m.allegedly.works"
    policies = [obj for obj in staging_manifests if obj["kind"] in kinds]
    assert {obj["kind"] for obj in policies} == kinds
    for obj in policies:
        assert obj["apiVersion"] == f"{managed_group}/v1alpha1"
        assert obj["metadata"]["namespace"] == STAGING_NAMESPACE
        assert "forProvider" in obj["spec"]

    rbac = Rbac(staging_manifests)
    for name in ("actions", "app", "egress", "environments", "policy-controller", "controlplane"):
        permissions = rbac.identity("ServiceAccount", name, STAGING_NAMESPACE)
        assert not {
            (grant.resource, grant.verb)
            for grant in permissions
            if grant.api_group in {GROUP, managed_group}
            and grant.resource.split("/")[0] in {"policysets", "policybindings"}
        }


def test_only_crossplane_manages_the_catalog_as_a_service(settings: config_pb2.Settings) -> None:
    callers = settings.service_caller_methods.callers
    for method in ("GetEgressCredential", "CreatePolicySet", "UpdatePolicyBinding"):
        assert {
            uri for uri, grant in callers.items() if f"/agentplane.policy.v1.PolicyService/{method}" in grant.methods
        } == {CROSSPLANE_PROVIDER_AGENTPLANE_URI}


def test_only_actions_can_resolve_identity_references(settings: config_pb2.Settings) -> None:
    method = "/agentplane.policy.v1.PolicyService/ResolveIdentityReference"
    assert {uri for uri, grant in settings.service_caller_methods.callers.items() if method in grant.methods} == {
        ACTIONS_URI
    }


def test_actions_cannot_call_reflected_policy_methods_as_a_service(
    settings: config_pb2.Settings, staging_manifests: list[dict[str, Any]]
) -> None:
    policy = policy_service_pb2.DESCRIPTOR.services_by_name["PolicyService"]
    assert any(
        group.get("executor", {}).get("service") == policy.full_name
        for group in mounted_settings.actions(staging_manifests)["action_groups"].values()
    )
    exposed = {
        f"/{policy.full_name}/{method.name}"
        for method in policy.methods
        if any(option.full_name == "agentplane.proto.action" for option, _ in method.GetOptions().ListFields())
    }
    assert exposed
    direct = set(settings.service_caller_methods.callers[ACTIONS_URI].methods)
    assert not direct & exposed
    assert {
        f"/{policy.full_name}/{method}"
        for method in ("WatchIdentities", "WatchPolicyBindings", "WatchPolicySets", "ResolveIdentityReference")
    } <= direct


def test_docs_can_read_identities_without_policy_record_access(settings: config_pb2.Settings) -> None:
    policy = policy_service_pb2.DESCRIPTOR.services_by_name["PolicyService"]
    assert set(settings.service_caller_methods.callers[DOCS_URI].methods) == {
        f"/{policy.full_name}/GetIdentity",
        f"/{policy.full_name}/WatchIdentities",
    }


def test_workload_resolution_grants_and_remaining_registration_reads(
    settings: config_pb2.Settings, staging_manifests: list[dict[str, Any]]
) -> None:
    egress_settings = mounted_settings.egress(staging_manifests)
    assert "resolve_workloads_via_policy_service" not in egress_settings
    assert egress_settings["policy_service"]["tls"]["client_uri"] == EGRESS_PROXY_URI
    inference_settings = mounted_settings.llm_ingress(staging_manifests)
    assert "resolve_workloads_via_policy_service" not in inference_settings
    assert "kubeconfig" not in inference_settings
    assert inference_settings["policy_service"]["tls"]["client_uri"] == LLM_INGRESS_URI
    assert inference_settings["policy_service"]["target"] == policy_controller.tls_service(STAGING_NAMESPACE).authority
    assert _reader_scopes(settings) == {
        ACTIONS_URI: {STAGING_NAMESPACE, "haku-sandbox"},
        DOCS_URI: {STAGING_NAMESPACE},
        EGRESS_PROXY_URI: {STAGING_NAMESPACE, "haku-sandbox", "haku-gitlab-ci"},
        SESSIONS_URI: {STAGING_NAMESPACE},
        HISTORY_SERVICE_URI: {STAGING_NAMESPACE},
        THREADS_URI: {STAGING_NAMESPACE},
        LLM_INGRESS_URI: {STAGING_NAMESPACE},
        ENVIRONMENT_CONTROLLER_URI: {STAGING_NAMESPACE},
    }
    rbac = Rbac(staging_manifests)
    egress_permissions = rbac.identity("ServiceAccount", "egress", STAGING_NAMESPACE)
    assert _allowed(egress_permissions, "", "serviceaccounts", "get") == {STAGING_NAMESPACE}
    history_settings = mounted_settings.history(staging_manifests)
    assert history_settings["policy_service"]["tls"]["client_uri"] == HISTORY_SERVICE_URI
    history_permissions = rbac.identity("ServiceAccount", "history-service", STAGING_NAMESPACE)
    assert not _allowed(history_permissions, GROUP, "sandboxes", "get")
    assert not _allowed(history_permissions, GROUP, "sandboxes", "list")
    assert not _allowed(history_permissions, "", "serviceaccounts", "get")
    inference_permissions = rbac.identity("ServiceAccount", "llm-ingress", STAGING_NAMESPACE)
    assert not _allowed(inference_permissions, GROUP, "sandboxes", "get")
    assert not _allowed(inference_permissions, GROUP, "sandboxes", "list")
    assert not _allowed(inference_permissions, "", "serviceaccounts", "get")


def test_staging_scopes_every_registration_writer(
    settings: config_pb2.Settings, staging_manifests: list[dict[str, Any]]
) -> None:
    assert settings.HasField("workload_writer_namespaces")
    writers = settings.workload_writer_namespaces
    assert set(writers.environment_controller) == {STAGING_NAMESPACE}
    assert set(writers.actions) == {STAGING_NAMESPACE}
    # Every other namespace the issuer serves holds standing declarations.
    assert set(writers.standing) == set(settings.kubernetes.workload_issuance.namespaces) - {STAGING_NAMESPACE}
    config = mounted_settings.environments(staging_manifests)
    assert config["policy_service"]["tls"]["client_uri"] == ENVIRONMENT_CONTROLLER_URI


def test_actions_uses_the_scoped_policy_service_reader(
    settings: config_pb2.Settings, staging_manifests: list[dict[str, Any]]
) -> None:
    actions = mounted_settings.actions(staging_manifests)
    assert "resolve_workloads_via_policy_service" not in actions
    assert actions["policy_service"]["tls"]["client_uri"] == ACTIONS_URI
    assert actions["policy_service"]["target"] == policy_controller.tls_service(STAGING_NAMESPACE).authority
    caller_namespaces = set(actions["caller_service_account_namespaces"])
    assert caller_namespaces == _reader_scopes(settings)[ACTIONS_URI]
    permissions = Rbac(staging_manifests).identity("ServiceAccount", "actions", STAGING_NAMESPACE)
    for resource, verbs in {
        "podtemplates": ("get",),
        "pods": ("get", "list", "create", "delete"),
        "pods/exec": ("get", "create"),
    }.items():
        for verb in verbs:
            assert _allowed(permissions, "", resource, verb) == {STAGING_NAMESPACE}
    for verb in ("get", "list", "watch"):
        assert _allowed(permissions, "", "serviceaccounts", verb) == caller_namespaces
    # The environments group reads Environments through EnvironmentService.
    assert not _allowed(permissions, GROUP, "sandboxes", "get")


def test_history_uses_policy_service_for_staging_workloads(staging_manifests: list[dict[str, Any]]) -> None:
    history = mounted_settings.history(staging_manifests)
    assert "resolve_workloads_via_policy_service" not in history
    deployment = find_resource(staging_manifests, "Deployment", "history-service")
    assert deployment["spec"]["template"]["spec"]["automountServiceAccountToken"] is False
    account = find_resource(staging_manifests, "ServiceAccount", "history-service")
    assert account["automountServiceAccountToken"] is False
    assert history["policy_service"]["target"] == policy_controller.tls_service(STAGING_NAMESPACE).authority
    assert history["ingress"]["writer_namespaces"] == [STAGING_NAMESPACE]


def test_github_observer_has_no_policy_peer_or_direct_reads(staging_manifests: list[dict[str, Any]]) -> None:
    settings = mounted_settings.github_observer(staging_manifests)
    assert "resolve_workloads_via_policy_service" not in settings
    assert "policy_service" not in settings
    deployment = find_resource(staging_manifests, "Deployment", "github-observer")
    assert deployment["spec"]["template"]["spec"]["automountServiceAccountToken"] is False
    assert not any(
        obj["kind"] in {"Role", "RoleBinding"}
        and obj["metadata"]["name"] == "github-observer"
        and obj["metadata"]["namespace"] == STAGING_NAMESPACE
        for obj in staging_manifests
    )
    permissions = Rbac(staging_manifests).identity("ServiceAccount", "github-observer", STAGING_NAMESPACE)
    assert not _allowed(permissions, "", "serviceaccounts", "get")


@pytest.mark.parametrize(
    ("read_settings", "section", "client_uri"),
    [
        (mounted_settings.environments, "environment_service", ENVIRONMENT_CONTROLLER_URI),
        (mounted_settings.sessions, None, SESSIONS_URI),
    ],
)
def test_staged_grant_matches_the_outbound_client(
    settings: config_pb2.Settings,
    staging_manifests: list[dict[str, Any]],
    read_settings: Callable[[list[dict[str, Any]]], dict[str, Any]],
    section: str | None,
    client_uri: str,
) -> None:
    config = read_settings(staging_manifests)
    peer = config["policy_service"]
    assert peer["target"] == policy_controller.tls_service(STAGING_NAMESPACE).authority
    assert peer["tls"]["client_uri"] == client_uri
    receiver = config[section] if section is not None else config
    assert "resolve_workloads_via_policy_service" not in receiver
    assert _reader_scopes(settings)[client_uri] == {STAGING_NAMESPACE}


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
