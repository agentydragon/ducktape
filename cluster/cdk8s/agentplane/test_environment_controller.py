"""The Controller authenticates Gateway calls with its mounted service SVID."""

from dataclasses import replace
from pathlib import Path
from typing import Any
from urllib.parse import urlsplit

import pytest
import pytest_bazel
from google.protobuf.json_format import ParseDict
from more_itertools import one

from agentplane.action_service import config_pb2

# Aliased: the Environment Service's config_pb2 holds this module's `Settings`.
from agentplane.app import config_pb2 as app_config
from agentplane.controlplane.environments.config_pb2 import RuntimeGatewaySettings, Settings
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    ENVIRONMENT_CONTROLLER_URI,
    POLICY_CONTROLLER_URI,
    RUNTIME_PROXY_URI,
    SESSION_DISPATCHER_URI,
    SESSIONS_URI,
)
from cluster.cdk8s import crossplane_provider_agentplane
from cluster.cdk8s.agentplane import (
    actions,
    app,
    central_sampler,
    control_plane_workload,
    egress,
    environment_controller,
    environment_pod,
    mounted_settings,
    policy_controller,
    runtime_gateway,
    session_dispatcher,
    staging,
    workload_tls,
)
from cluster.cdk8s.agentplane.environment import ActionsProps, ExposedServiceKey
from cluster.cdk8s.testing.manifests import find_resource, mounted_config_yaml


@pytest.fixture(scope="module")
def controller_settings(staging_manifests: list[dict[str, Any]]) -> Settings:
    return ParseDict(mounted_settings.environments(staging_manifests), Settings())


def _environments_grpc_target(staging_manifests: list[dict[str, Any]]) -> str:
    service = find_resource(
        staging_manifests, "Service", session_dispatcher.sessions_service(staging.ENV.namespace).name
    )
    port = one(port for port in service["spec"]["ports"] if port["name"] == "grpc")
    return f"{service['metadata']['name']}.{service['metadata']['namespace']}.svc.cluster.local:{port['port']}"


def test_environments_monitor_scrapes_the_controllers_metrics_listener(
    staging_manifests: list[dict[str, Any]], controller_settings: Settings
) -> None:
    monitor = find_resource(staging_manifests, "ServiceMonitor", "controlplane")
    selector = monitor["spec"]["selector"]["matchLabels"]
    service = one(
        doc
        for doc in staging_manifests
        if doc["kind"] == "Service" and selector.items() <= doc["metadata"].get("labels", {}).items()
    )
    assert not any(
        doc["kind"] in {"Deployment", "Role", "ServiceAccount", "RoleBinding"}
        and doc["metadata"]["name"] == environment_controller.NAME
        for doc in staging_manifests
    )
    controller = find_resource(staging_manifests, "Deployment", session_dispatcher.NAME)
    assert service["spec"]["selector"].items() <= controller["spec"]["template"]["metadata"]["labels"].items()
    management = find_resource(staging_manifests, "Service", session_dispatcher.NAME)
    sessions = find_resource(staging_manifests, "Deployment", session_dispatcher.NAME)["spec"]["template"]
    selector = management["spec"]["selector"]
    assert selector.items() <= sessions["metadata"]["labels"].items()
    assert one(management["spec"]["ports"])["targetPort"] in {
        p["containerPort"] for p in one(sessions["spec"]["containers"])["ports"]
    }
    endpoint = one(monitor["spec"]["endpoints"])
    port = one(port for port in service["spec"]["ports"] if port["name"] == endpoint["port"])
    assert port["targetPort"] == 8084


def test_controller_uses_its_mounted_service_certificate(
    staging_manifests: list[dict[str, Any]], controller_settings: Settings
) -> None:
    name = environment_controller.NAME
    config_env = environment_controller.CONFIG_FILE_ENV
    deployment = find_resource(staging_manifests, "Deployment", session_dispatcher.NAME)
    pod = deployment["spec"]["template"]["spec"]
    container = one(pod["containers"])
    env = {entry["name"]: entry for entry in container["env"]}

    assert {key for key in env if key.startswith(("AGENTPLANE_SANDBOX_CONTROLLER_", "AGENTPLANE_ENVIRONMENTS_"))} == {
        config_env
    }
    certificate = find_resource(staging_manifests, "Certificate", f"{name}-client-workload")
    assert controller_settings.HasField("runner_gateway_tls")
    client = controller_settings.runner_gateway_tls
    assert client.server_uri == SESSION_DISPATCHER_URI
    assert client.client_uri == ENVIRONMENT_CONTROLLER_URI
    assert certificate["spec"]["uris"] == [client.client_uri]
    assert set(certificate["spec"]["usages"]) == {"digital signature", "client auth", "server auth"}
    volume = one(
        v for v in pod["volumes"] if v.get("secret", {}).get("secretName") == certificate["spec"]["secretName"]
    )
    mount = one(m for m in container["volumeMounts"] if m["name"] == volume["name"])
    cert_path = Path(mount["mountPath"])
    assert mount["readOnly"]
    assert Path(client.cert_file) == cert_path / "tls.crt"
    assert Path(client.key_file) == cert_path / "tls.key"

    assert controller_settings.runner_security.HasField("mtls")
    listener = controller_settings.runner_security.mtls
    assert listener.cert_file == client.cert_file
    assert listener.key_file == client.key_file
    assert listener.ca_file == client.ca_file == workload_tls.TRUST_BUNDLE_FILE
    assert not listener.HasField("client_ca_file")


def test_controller_uses_the_retained_sessions_database(staging_manifests: list[dict[str, Any]]) -> None:
    deployment = find_resource(staging_manifests, "Deployment", session_dispatcher.NAME)
    namespace = deployment["metadata"]["namespace"]
    container = one(deployment["spec"]["template"]["spec"]["containers"])
    url = one(entry for entry in container["env"] if entry["name"] == control_plane_workload.DATABASE_URL_ENV)
    ref = url["valueFrom"]["secretKeyRef"]
    credentials = find_resource(staging_manifests, "ExternalSecret", ref["name"], namespace=namespace)
    database = find_resource(staging_manifests, "Database", "session-dispatcher", namespace=namespace)["spec"]
    uri = urlsplit(credentials["spec"]["target"]["template"]["data"][ref["key"]])
    assert (uri.path, uri.username) == (f"/{database['name']}", database["owner"])
    assert database["databaseReclaimPolicy"] == "retain"

    policy = find_resource(staging_manifests, "CiliumNetworkPolicy", session_dispatcher.NAME)["spec"]
    assert any(
        endpoint["matchLabels"].get("k8s:cnpg.io/cluster") == database["cluster"]["name"]
        for rule in policy["egress"]
        for endpoint in rule.get("toEndpoints", [])
    )


def test_controller_and_runtime_policies_admit_the_runtime_listener(staging_manifests: list[dict[str, Any]]) -> None:
    name = "embedded-controller"
    controller_policy = find_resource(staging_manifests, "CiliumNetworkPolicy", name)["spec"]
    runtime_label = environment_pod.pods("agentplane").selector["app.kubernetes.io/name"]
    assert any(
        endpoint["matchLabels"].get("app.kubernetes.io/name") == runtime_label
        and any(
            port["port"] == str(environment_pod.ENVIRONMENT_RUNTIME_SERVICE_PORT)
            for target in rule.get("toPorts", [])
            for port in target["ports"]
        )
        for rule in controller_policy["egress"]
        for endpoint in rule.get("toEndpoints", [])
    )

    runtime_listener = find_resource(staging_manifests, "CiliumNetworkPolicy", "embedded-runtime")["spec"]
    environments = session_dispatcher.sessions_service(staging.ENV.namespace).pods
    assert runtime_listener["ingress"] == [
        {
            "fromEndpoints": [{"matchLabels": environments.cilium}],
            "toPorts": [
                {"ports": [{"port": str(environment_pod.ENVIRONMENT_RUNTIME_SERVICE_PORT), "protocol": "TCP"}]}
            ],
        }
    ]


def test_controller_rbac_needs_no_lease_access(staging_manifests: list[dict[str, Any]]) -> None:
    role = find_resource(staging_manifests, "Role", "controlplane-controller")
    resources = {resource for rule in role["rules"] for resource in rule["resources"]}
    assert "services" not in resources
    assert "leases" not in resources


def test_environment_receiver_owns_authority_on_shared_listener(
    staging_manifests: list[dict[str, Any]], controller_settings: Settings
) -> None:
    assert controller_settings.HasField("environment_service")
    receiver = controller_settings.environment_service
    assert controller_settings.lifecycle_gateway_target
    assert controller_settings.runtime_watch_heartbeat_timeout.ToJsonString() == "30s"
    assert controller_settings.quiesce_timeout.ToJsonString() == "30s"
    prefix = "/agentplane.environments.v1.EnvironmentService/"
    # Preserve the complete staging authority matrix across the settings cutover.
    expected = {
        ACTIONS_URI: {
            "CreateEnvironment",
            "CreateStoragePool",
            "CreateVolume",
            "DeleteEnvironment",
            "DeleteStoragePool",
            "DeleteVolume",
            "GetEnvironment",
            "GetEnvironmentByName",
            "GetEnvironmentIdentityRecord",
            "GetRuntimeDiagnostics",
            "GetStoragePool",
            "GetVolume",
            "ListEnvironments",
            "ListStoragePools",
            "ListVolumes",
            "ResumeEnvironment",
            "SetEnvironmentIdentity",
            "SetEnvironmentIdleSuspend",
            "SetEnvironmentWakeOnSend",
            "SuspendEnvironment",
            "UpdateStoragePool",
            "WatchEnvironment",
            "WatchEnvironmentIdentityRecord",
            "WatchEnvironments",
        },
        APP_URI: {
            "CreateEnvironment",
            "CreateStoragePool",
            "CreateVolume",
            "DeleteEnvironment",
            "DeleteStoragePool",
            "DeleteVolume",
            "GetEnvironment",
            "GetEnvironmentByName",
            "GetEnvironmentIdentityRecord",
            "GetRuntimeDiagnostics",
            "GetStoragePool",
            "GetVolume",
            "ListEnvironments",
            "ListStoragePools",
            "ListVolumes",
            "ResumeEnvironment",
            "SetEnvironmentIdentity",
            "SetEnvironmentIdleSuspend",
            "SetEnvironmentWakeOnSend",
            "SuspendEnvironment",
            "UpdateStoragePool",
            "WatchEnvironment",
            "WatchEnvironmentIdentityRecord",
            "WatchEnvironmentResourceSummaries",
            "WatchEnvironmentResources",
            "WatchEnvironments",
            "WatchRuntimeAssignments",
            "WatchRuntimeDiagnostics",
            "WatchVolumes",
        },
        CROSSPLANE_PROVIDER_AGENTPLANE_URI: {
            "CreateStoragePool",
            "DeleteStoragePool",
            "GetStoragePool",
            "UpdateStoragePool",
        },
        POLICY_CONTROLLER_URI: {
            "GetEnvironment",
            "GetEnvironmentByName",
            "GetEnvironmentIdentityRecord",
            "GetRuntimeDiagnostics",
            "ListEnvironments",
            "WatchEnvironment",
            "WatchEnvironmentIdentityRecord",
            "WatchEnvironments",
        },
        RUNTIME_PROXY_URI: {"WatchRuntimeAssignments"},
        SESSIONS_URI: {
            "GetEnvironment",
            "GetEnvironmentByName",
            "GetEnvironmentIdentityRecord",
            "GetRuntimeDiagnostics",
            "ListEnvironments",
            "WakeEnvironment",
            "WatchEnvironment",
            "WatchEnvironmentIdentityRecord",
            "WatchEnvironments",
        },
    }
    assert {caller: set(grant.methods) for caller, grant in receiver.service_caller_methods.callers.items()} == {
        caller: {prefix + method for method in methods} for caller, methods in expected.items()
    }
    assert {field.name for field, _ in receiver.ListFields()}.isdisjoint(
        {
            "service_readers",
            "service_managers",
            "volume_managers",
            "direct_creators",
            "service_deleters",
            "storage_pool_writers",
            "identity_binders",
            "wake_executors",
        }
    )
    assert set(receiver.service_operators) == {APP_URI, ACTIONS_URI}
    assert set(receiver.wake_service_callers) == {APP_URI, ACTIONS_URI, SESSIONS_URI}
    assert receiver.HasField("service_delegation")
    assert [actor.spiffe_id for actor in receiver.service_delegation.actors] == [ACTIONS_URI]
    assert list(receiver.service_delegation.methods) == [
        "/agentplane.environments.v1.EnvironmentService/WatchEnvironment"
    ]
    assert controller_settings.runner_security.HasField("mtls")
    assert not any(
        doc["kind"] == "Service" and doc["metadata"]["name"] == environment_controller.NAME for doc in staging_manifests
    )
    deployment = find_resource(staging_manifests, "Deployment", session_dispatcher.NAME)
    container = one(deployment["spec"]["template"]["spec"]["containers"])
    assert 8082 not in {entry["containerPort"] for entry in container["ports"]}


def test_actions_environment_peer_shares_dispatcher_listener(
    staging_manifests: list[dict[str, Any]], controller_settings: Settings
) -> None:
    settings = ParseDict(mounted_settings.actions(staging_manifests), config_pb2.Settings())
    peer = settings.grpc_endpoints[settings.action_groups[ExposedServiceKey.ENVIRONMENTS].executor.endpoint]
    assert peer.target == _environments_grpc_target(staging_manifests)
    receiver = controller_settings.environment_service
    assert peer.HasField("tls")
    assert receiver.HasField("service_delegation")
    assert peer.tls.client_uri in {actor.spiffe_id for actor in receiver.service_delegation.actors}
    certificate = find_resource(staging_manifests, "Certificate", "controlplane-workload")
    assert certificate["spec"]["uris"] == [peer.tls.server_uri]
    client_certificate = find_resource(staging_manifests, "Certificate", f"{actions.NAME}-workload")
    assert client_certificate["spec"]["uris"] == [peer.tls.client_uri]
    assert settings.HasField("subscription_dispatcher")
    sessions = settings.grpc_endpoints[settings.action_groups[ExposedServiceKey.SESSIONS].executor.endpoint]
    for dispatcher in (settings.subscription_dispatcher, sessions):
        assert dispatcher.target == peer.target
        assert dispatcher.tls.server_uri == SESSION_DISPATCHER_URI


def _offering(key: ExposedServiceKey) -> ActionsProps:
    return replace(
        staging.ENV.actions,
        exposed_services=frozenset({key}),
        exposed_service_profile_id="test-service",
        history_wait=None,
    )


def test_environments_group_grants_no_storage_or_lifecycle_authority() -> None:
    """The group offers every Action under the service profile; the Environment Service refuses the Action Service's
    pool reads, and its Volume, create and delete calls."""
    env = replace(
        staging.ENV,
        actions=_offering(ExposedServiceKey.ENVIRONMENTS),
        volume_managers=frozenset(),
        direct_creators=frozenset(),
        service_deleters=frozenset(),
    )
    authority = environment_controller.environment_service_authority(
        env, operator_service_callers=frozenset(), wake_service_callers=frozenset(), delegate_to_actions=True
    )
    assert ACTIONS_URI not in authority.volume_managers | authority.direct_creators | authority.service_deleters
    assert ACTIONS_URI not in authority.service_managers
    assert ACTIONS_URI in authority.service_readers & authority.service_operators


def test_sessions_group_reads_environments_as_the_action_service() -> None:
    env = replace(staging.ENV, actions=_offering(ExposedServiceKey.SESSIONS))
    authority = environment_controller.environment_service_authority(
        env, operator_service_callers=frozenset(), wake_service_callers=frozenset(), delegate_to_actions=False
    )
    assert ACTIONS_URI in authority.service_readers
    assert ACTIONS_URI not in authority.service_managers | authority.service_operators


def test_app_environment_peer_matches_receiver_and_mounted_service_identity(
    staging_manifests: list[dict[str, Any]], controller_settings: Settings
) -> None:
    settings = ParseDict(mounted_settings.app(staging_manifests), app_config.Settings())
    peer = settings.environment_service
    assert peer.target == _environments_grpc_target(staging_manifests)
    certificate = find_resource(staging_manifests, "Certificate", "controlplane-workload")
    assert certificate["spec"]["uris"] == [peer.tls.server_uri]
    app_certificate = find_resource(staging_manifests, "Certificate", f"{app.NAME}-workload")
    assert app_certificate["spec"]["uris"] == [peer.tls.client_uri]
    assert peer.tls.client_uri == APP_URI
    receiver = controller_settings.environment_service
    methods = receiver.service_caller_methods.callers[peer.tls.client_uri].methods
    assert "/agentplane.environments.v1.EnvironmentService/GetEnvironment" in methods
    assert "/agentplane.environments.v1.EnvironmentService/ResumeEnvironment" in methods
    assert peer.tls.client_uri in receiver.service_operators
    assert settings.session_dispatcher_tls.server_uri == SESSION_DISPATCHER_URI
    assert settings.session_dispatcher_target == peer.target


def test_environment_receiver_can_watch_policy_and_mutate_only_desired_state(
    staging_manifests: list[dict[str, Any]],
) -> None:
    rules = find_resource(staging_manifests, "Role", "controlplane-controller")["rules"]

    def verbs(group: str, resource: str) -> set[str]:
        return {
            verb
            for rule in rules
            if group in rule["apiGroups"] and resource in rule["resources"]
            for verb in rule["verbs"]
        }

    for resource in ("policysets", "policybindings", "policybindings/status"):
        assert not verbs("agentplane.allegedly.works", resource)
    assert verbs("", "serviceaccounts") == {"get", "list", "watch"}


def test_runtime_proxy_receiver_limits_service_grants_and_separates_binding_identity(
    staging_manifests: list[dict[str, Any]], controller_settings: Settings
) -> None:
    name = environment_controller.NAME
    assert controller_settings.environment_service.HasField("runtime_proxy")
    proxy = controller_settings.environment_service.runtime_proxy
    assert not proxy.readers
    assert set(proxy.controller_callers) == {ENVIRONMENT_CONTROLLER_URI}
    assert proxy.runner_security.HasField("mtls")
    assert controller_settings.runner_security.HasField("mtls")
    assert proxy.runner_security.mtls.cert_file != controller_settings.runner_security.mtls.cert_file
    certificate = find_resource(staging_manifests, "Certificate", f"{name}-runtime-proxy-client-workload")
    assert certificate["spec"]["uris"] == [RUNTIME_PROXY_URI]
    deployment = find_resource(staging_manifests, "Deployment", session_dispatcher.NAME)
    pod = deployment["spec"]["template"]["spec"]
    volume = one(
        volume
        for volume in pod["volumes"]
        if volume.get("secret", {}).get("secretName") == certificate["spec"]["secretName"]
    )
    mount = one(mount for mount in one(pod["containers"])["volumeMounts"] if mount["name"] == volume["name"])
    assert mount["readOnly"]
    assert proxy.runner_security.mtls.cert_file == f"{mount['mountPath']}/tls.crt"


def test_environment_receiver_network_reachability_matches_enabled_callers(
    staging_manifests: list[dict[str, Any]],
) -> None:
    receiver = session_dispatcher.sessions_service(staging.ENV.namespace)
    callers = [
        app.service(staging.ENV.namespace).pods,
        egress.proxy(staging.ENV.namespace).pods,
        session_dispatcher.sessions_service(staging.ENV.namespace).pods,
        policy_controller.tls_service(staging.ENV.namespace).pods,
        runtime_gateway.service(staging.ENV.namespace).pods,
        environment_pod.pods(staging.ENV.namespace),
    ]
    if actions.environment_service_delegation_enabled(staging.ENV):
        callers.append(actions.service(staging.ENV.namespace).pods)
    policies = [doc["spec"] for doc in staging_manifests if doc["kind"] == "CiliumNetworkPolicy"]
    # Cilium unions the separate platform-route and workload policies. Check both ends
    # of each permitted connection, including the namespace.
    allowed = {
        frozenset(source["matchLabels"].items())
        for policy in policies
        if policy["endpointSelector"]["matchLabels"] == receiver.pods.selector
        for rule in policy.get("ingress", [])
        if any(
            str(port["port"]) == str(receiver.pod_port)
            for target in rule.get("toPorts", [])
            for port in target["ports"]
        )
        for source in rule.get("fromEndpoints", [])
    }
    # The template writer runs in crossplane-system, which has no egress policy to match.
    assert {frozenset(caller.cilium.items()) for caller in [*callers, crossplane_provider_agentplane.PODS]} <= allowed
    embedded = find_resource(staging_manifests, "CiliumNetworkPolicy", "embedded-api")["spec"]
    assert {
        frozenset(endpoint["matchLabels"].items()) for rule in embedded["ingress"] for endpoint in rule["fromEndpoints"]
    } == {frozenset(caller.cilium.items()) for caller in [*callers, crossplane_provider_agentplane.PODS]}
    for caller in callers:
        assert any(
            target["matchLabels"] == receiver.pods.cilium
            and any(
                str(port["port"]) == str(receiver.pod_port)
                for ports in rule.get("toPorts", [])
                for port in ports["ports"]
            )
            for policy in policies
            if policy["endpointSelector"]["matchLabels"] == caller.selector
            for rule in policy.get("egress", [])
            for target in rule.get("toEndpoints", [])
        )


def test_runtime_gateway_allows_runtime_clients_without_controller_authority(
    staging_manifests: list[dict[str, Any]], controller_settings: Settings
) -> None:
    name = runtime_gateway.NAME
    settings = ParseDict(
        mounted_config_yaml(staging_manifests, name, name, runtime_gateway.CONFIG_FILE_ENV), RuntimeGatewaySettings()
    )
    assert settings.environments_target == session_dispatcher.sessions_service(staging.ENV.namespace).authority
    assert settings.environments_min_connect_timeout.ToSeconds() == 20
    assert settings.http_read_header_timeout.ToSeconds() == 10
    assert settings.shutdown_timeout.ToSeconds() == 5
    assert settings.environments_tls.client_uri == RUNTIME_PROXY_URI
    assert settings.environments_tls.server_uri == SESSION_DISPATCHER_URI
    assert settings.runner_security.mtls.cert_file == settings.environments_tls.cert_file
    pod = find_resource(staging_manifests, "Deployment", name)["spec"]["template"]["spec"]
    assert pod["automountServiceAccountToken"] is False
    assert pod["serviceAccountName"] != environment_controller.NAME
    certificate = find_resource(staging_manifests, "Certificate", f"{name}-workload")["spec"]
    assert certificate["uris"] == [RUNTIME_PROXY_URI]
    assert {v["secret"]["secretName"] for v in pod["volumes"] if "secret" in v} == {certificate["secretName"]}

    gateway = runtime_gateway.service(staging.ENV.namespace)
    assert controller_settings.lifecycle_gateway_target == gateway.authority
    callers = [
        session_dispatcher.sessions_service(staging.ENV.namespace).pods,
        central_sampler.pods(staging.ENV.namespace),
    ]
    service = find_resource(staging_manifests, "Service", name)
    metrics = one(port for port in service["spec"]["ports"] if port["name"] == "metrics")
    policy = find_resource(staging_manifests, "CiliumNetworkPolicy", name)["spec"]
    assert {port["port"] for rule in policy["ingress"] for group in rule["toPorts"] for port in group["ports"]} == {
        str(metrics["port"]),
        str(gateway.pod_port),
    }
    rpc_ports = [{"ports": [{"port": str(gateway.pod_port), "protocol": "TCP"}]}]
    assert [
        rule
        for rule in policy["ingress"]
        if any(port["port"] == str(gateway.pod_port) for group in rule["toPorts"] for port in group["ports"])
    ] == [{"fromEndpoints": [{"matchLabels": caller.cilium}], "toPorts": rpc_ports} for caller in callers]
    for caller in callers:
        client_name = f"{name}-client-{caller.selector['app.kubernetes.io/name']}"
        client = find_resource(staging_manifests, "CiliumNetworkPolicy", client_name)["spec"]
        assert client["endpointSelector"]["matchLabels"] == caller.selector
        assert client["egress"] == [{"toEndpoints": [{"matchLabels": gateway.pods.cilium}], "toPorts": rpc_ports}]


if __name__ == "__main__":
    pytest_bazel.main()
