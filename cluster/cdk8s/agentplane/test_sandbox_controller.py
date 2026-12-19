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
from agentplane.action_service.api.contracts import execution_profile_mode_pb2

# Aliased: the Environment Service's config_pb2 holds this module's `Settings`.
from agentplane.app import config_pb2 as app_config
from agentplane.environments.config_pb2 import RuntimeGatewaySettings, Settings
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    GATEWAY_RUNTIME_PROXY_URI,
    GATEWAY_SESSIONS_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
)
from agentplane.subjects import ServiceAccountRef
from cluster.cdk8s import crossplane_provider_agentplane
from cluster.cdk8s.agentplane import (
    actions,
    app,
    central_sampler,
    egress,
    environment_sandbox,
    environment_service,
    mounted_settings,
    policy_controller,
    runner_gateway,
    runtime_gateway,
    sandbox_controller,
    staging,
    workload_tls,
)
from cluster.cdk8s.agentplane.environment import ServiceActionGroupProps
from cluster.cdk8s.testing.manifests import find_resource, mounted_config_yaml


@pytest.fixture(scope="module")
def controller_settings(staging_manifests: list[dict[str, Any]]) -> Settings:
    return ParseDict(mounted_settings.environments(staging_manifests), Settings())


def _environments_grpc_target(staging_manifests: list[dict[str, Any]]) -> str:
    service = find_resource(
        staging_manifests, "Service", environment_service.environments_service(staging.ENV.namespace).name
    )
    port = one(port for port in service["spec"]["ports"] if port["name"] == "grpc")
    return f"{service['metadata']['name']}.{service['metadata']['namespace']}.svc.cluster.local:{port['port']}"


def test_environments_monitor_scrapes_the_controllers_metrics_listener(
    staging_manifests: list[dict[str, Any]], controller_settings: Settings
) -> None:
    monitor = find_resource(staging_manifests, "ServiceMonitor", "sandbox-controller")
    selector = monitor["spec"]["selector"]["matchLabels"]
    service = one(
        doc
        for doc in staging_manifests
        if doc["kind"] == "Service" and selector.items() <= doc["metadata"].get("labels", {}).items()
    )
    controller = find_resource(staging_manifests, "Deployment", sandbox_controller.NAME)
    assert service["spec"]["selector"].items() <= controller["spec"]["template"]["metadata"]["labels"].items()
    management = find_resource(staging_manifests, "Service", sandbox_controller.NAME)
    sessions = find_resource(staging_manifests, "Deployment", runner_gateway.NAME)["spec"]["template"]
    selector = management["spec"]["selector"]
    assert selector.items() <= sessions["metadata"]["labels"].items()
    assert not selector.items() <= controller["spec"]["template"]["metadata"]["labels"].items()
    assert one(management["spec"]["ports"])["targetPort"] in {
        p["containerPort"] for p in one(sessions["spec"]["containers"])["ports"]
    }
    endpoint = one(monitor["spec"]["endpoints"])
    port = one(port for port in service["spec"]["ports"] if port["name"] == endpoint["port"])
    assert port["targetPort"] == int(controller_settings.metrics_bind_address.rsplit(":", 1)[1])


def test_controller_uses_its_mounted_service_certificate(
    staging_manifests: list[dict[str, Any]], controller_settings: Settings
) -> None:
    name = sandbox_controller.NAME
    config_env = sandbox_controller.CONFIG_FILE_ENV
    deployment = find_resource(staging_manifests, "Deployment", name)
    pod = deployment["spec"]["template"]["spec"]
    container = one(pod["containers"])
    env = {entry["name"]: entry for entry in container["env"]}

    assert {key for key in env if key.startswith(("AGENTPLANE_SANDBOX_CONTROLLER_", "AGENTPLANE_ENVIRONMENTS_"))} == {
        config_env,
        sandbox_controller.DATABASE_URL_ENV,
    }
    certificate = find_resource(staging_manifests, "Certificate", f"{name}-client-workload")
    assert controller_settings.HasField("runner_gateway_tls")
    client = controller_settings.runner_gateway_tls
    assert client.server_uri == client.client_uri == SANDBOX_CONTROLLER_URI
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


def test_controller_mirrors_records_into_its_own_retained_database(staging_manifests: list[dict[str, Any]]) -> None:
    deployment = find_resource(staging_manifests, "Deployment", sandbox_controller.NAME)
    namespace = deployment["metadata"]["namespace"]
    container = one(deployment["spec"]["template"]["spec"]["containers"])
    url = one(entry for entry in container["env"] if entry["name"] == sandbox_controller.DATABASE_URL_ENV)
    ref = url["valueFrom"]["secretKeyRef"]
    credentials = find_resource(staging_manifests, "ExternalSecret", ref["name"], namespace=namespace)
    database = find_resource(staging_manifests, "Database", "environments", namespace=namespace)["spec"]
    uri = urlsplit(credentials["spec"]["target"]["template"]["data"][ref["key"]])
    assert (uri.path, uri.username) == (f"/{database['name']}", database["owner"])
    assert database["databaseReclaimPolicy"] == "retain"

    policy = find_resource(staging_manifests, "CiliumNetworkPolicy", sandbox_controller.NAME)["spec"]
    assert any(
        endpoint["matchLabels"].get("k8s:cnpg.io/cluster") == database["cluster"]["name"]
        for rule in policy["egress"]
        for endpoint in rule.get("toEndpoints", [])
    )


def test_controller_and_runtime_policies_admit_the_runtime_listener(staging_manifests: list[dict[str, Any]]) -> None:
    name = sandbox_controller.NAME
    controller_policy = find_resource(staging_manifests, "CiliumNetworkPolicy", name)["spec"]
    runtime_label = environment_sandbox.pods("agentplane").selector["app.kubernetes.io/name"]
    assert any(
        endpoint["matchLabels"].get("app.kubernetes.io/name") == runtime_label
        and any(
            port["port"] == str(environment_sandbox.ENVIRONMENT_RUNTIME_SERVICE_PORT)
            for target in rule.get("toPorts", [])
            for port in target["ports"]
        )
        for rule in controller_policy["egress"]
        for endpoint in rule.get("toEndpoints", [])
    )

    runtime_listener = find_resource(staging_manifests, "CiliumNetworkPolicy", "environment-tools-listener")["spec"]
    environments = environment_service.environments_service(staging.ENV.namespace).pods
    assert runtime_listener["ingress"] == [
        {
            "fromEndpoints": [{"matchLabels": environments.cilium}],
            "toPorts": [
                {"ports": [{"port": str(environment_sandbox.ENVIRONMENT_RUNTIME_SERVICE_PORT), "protocol": "TCP"}]}
            ],
        }
    ]


def test_controller_rbac_keeps_only_leader_election_lease_access(staging_manifests: list[dict[str, Any]]) -> None:
    role = find_resource(staging_manifests, "Role", sandbox_controller.NAME)
    resources = {resource for rule in role["rules"] for resource in rule["resources"]}
    assert "services" not in resources
    assert one(rule for rule in role["rules"] if rule["resources"] == ["leases"])["verbs"] == [
        "get",
        "create",
        "update",
    ]


def test_environment_receiver_owns_authority_and_uses_controller_certificate(
    staging_manifests: list[dict[str, Any]], controller_settings: Settings
) -> None:
    assert controller_settings.HasField("environment_service")
    receiver = controller_settings.environment_service
    assert set(receiver.service_readers) == {ACTIONS_URI, APP_URI, GATEWAY_SESSIONS_URI, POLICY_CONTROLLER_URI}
    assert set(receiver.service_managers) == {APP_URI}
    assert set(receiver.service_launchers) == {ACTIONS_URI}
    # The direct operator role admits only ResumeEnvironment; service managers own other lifecycle writes.
    assert set(receiver.service_operators) == {APP_URI, ACTIONS_URI}
    assert receiver.HasField("service_delegation")
    assert [actor.spiffe_id for actor in receiver.service_delegation.actors] == [ACTIONS_URI]
    assert set(receiver.service_delegation.methods) == {
        "/agentplane.environments.v1.EnvironmentService/ListEnvironments",
        "/agentplane.environments.v1.EnvironmentService/GetEnvironment",
        "/agentplane.environments.v1.EnvironmentService/WatchEnvironment",
        "/agentplane.environments.v1.EnvironmentService/ResumeEnvironment",
    }
    assert controller_settings.runner_security.HasField("mtls")
    assert receiver.rpc.HasField("tls")
    assert receiver.rpc.tls.cert_file == controller_settings.runner_security.mtls.cert_file
    assert receiver.rpc.tls.key_file == controller_settings.runner_security.mtls.key_file
    service = find_resource(staging_manifests, "Service", sandbox_controller.NAME)
    port = one(port for port in service["spec"]["ports"] if port["name"] == "grpc")
    assert int(receiver.rpc.listen_address.rsplit(":", 1)[1]) == port["targetPort"]
    deployment = find_resource(staging_manifests, "Deployment", sandbox_controller.NAME)
    container = one(deployment["spec"]["template"]["spec"]["containers"])
    assert port["targetPort"] in {entry["containerPort"] for entry in container["ports"]}


def test_actions_environment_peer_matches_receiver_and_separates_dispatcher(
    staging_manifests: list[dict[str, Any]], controller_settings: Settings
) -> None:
    settings = ParseDict(mounted_settings.actions(staging_manifests), config_pb2.Settings())
    assert settings.HasField("environment_service")
    peer = settings.environment_service
    assert peer.target == _environments_grpc_target(staging_manifests)
    receiver = controller_settings.environment_service
    assert peer.HasField("tls")
    assert peer.tls.client_uri in receiver.service_launchers
    assert receiver.HasField("service_delegation")
    assert peer.tls.client_uri in {actor.spiffe_id for actor in receiver.service_delegation.actors}
    certificate = find_resource(staging_manifests, "Certificate", f"{sandbox_controller.NAME}-client-workload")
    assert certificate["spec"]["uris"] == [peer.tls.server_uri]
    client_certificate = find_resource(staging_manifests, "Certificate", f"{actions.NAME}-workload")
    assert client_certificate["spec"]["uris"] == [peer.tls.client_uri]
    assert settings.HasField("session_dispatcher")
    assert settings.HasField("session_delegation_dispatcher")
    for dispatcher in (settings.session_dispatcher, settings.session_delegation_dispatcher):
        assert dispatcher.target != peer.target
        assert dispatcher.tls.server_uri == SESSION_DISPATCHER_URI


@pytest.mark.parametrize(
    ("launcher", "allowed"),
    [
        (None, False),
        (ServiceAccountRef(namespace="receiver-test", name="actions"), True),
        (ServiceAccountRef(namespace="other-test", name="actions"), False),
        (ServiceAccountRef(namespace="receiver-test", name="other-launcher"), False),
    ],
)
def test_actions_service_launcher_and_reader_require_its_existing_namespaced_launcher_grant(
    launcher: ServiceAccountRef | None, allowed: bool
) -> None:
    authority = sandbox_controller.environment_service_authority(
        replace(
            staging.ENV,
            namespace="receiver-test",
            actions=replace(staging.ENV.actions, environments=None, sessions=None, history=None),
        ),
        launchers=() if launcher is None else (launcher,),
        operator_service_callers=frozenset(),
        wake_service_callers=frozenset(),
        delegate_to_actions=False,
    )
    assert authority.service_delegation is None
    assert authority.service_launchers == (frozenset({ACTIONS_URI}) if allowed else frozenset())
    assert (ACTIONS_URI in authority.service_readers) == allowed
    assert ACTIONS_URI not in authority.service_managers
    assert ACTIONS_URI not in authority.service_operators


@pytest.mark.parametrize(("action", "needs_reader"), [("create", True), ("change_model", False)])
def test_session_profile_environment_authority(action: str, needs_reader: bool) -> None:
    env = staging.ENV
    configured = replace(
        env.actions,
        execution_profiles={
            "operator": config_pb2.ExecutionProfile(
                execution_mode=execution_profile_mode_pb2.EXECUTION_PROFILE_MODE_ACTION_SERVICE,
                description="Use service authority",
            )
        },
        environments=None,
        sessions=ServiceActionGroupProps(action_profiles={action: frozenset({"operator"})}),
        history=None,
    )
    authority = sandbox_controller.environment_service_authority(
        replace(env, actions=configured),
        launchers=(),
        operator_service_callers=frozenset(),
        wake_service_callers=frozenset(),
        delegate_to_actions=False,
    )
    assert (ACTIONS_URI in authority.service_readers) == needs_reader
    assert ACTIONS_URI not in authority.service_launchers
    assert ACTIONS_URI not in authority.service_managers
    assert ACTIONS_URI not in authority.service_operators


def test_orchestration_direct_access_does_not_need_environment_delegation() -> None:
    assert staging.ENV.actions.orchestration_v1 is not None
    orchestration = replace(staging.ENV.actions.orchestration_v1, action_profiles={}, direct_tool_profiles={})
    env = replace(
        staging.ENV,
        actions=replace(
            staging.ENV.actions, orchestration_v1=orchestration, environments=None, sessions=None, history=None
        ),
    )
    authority = sandbox_controller.environment_service_authority(
        env,
        launchers=actions.orchestration_callers(env),
        operator_service_callers=frozenset(),
        wake_service_callers=frozenset(),
        delegate_to_actions=False,
    )
    assert ACTIONS_URI in authority.service_readers
    assert ACTIONS_URI in authority.service_launchers
    assert authority.service_delegation is None
    assert sandbox_controller.environment_service_delegation_actor(env) is None


def test_app_environment_peer_matches_receiver_and_mounted_service_identity(
    staging_manifests: list[dict[str, Any]], controller_settings: Settings
) -> None:
    settings = ParseDict(mounted_settings.app(staging_manifests), app_config.Settings())
    peer = settings.environment_service
    assert peer.target == _environments_grpc_target(staging_manifests)
    certificate = find_resource(staging_manifests, "Certificate", f"{sandbox_controller.NAME}-client-workload")
    assert certificate["spec"]["uris"] == [peer.tls.server_uri]
    app_certificate = find_resource(staging_manifests, "Certificate", f"{app.NAME}-workload")
    assert app_certificate["spec"]["uris"] == [peer.tls.client_uri]
    assert peer.tls.client_uri == APP_URI
    receiver = controller_settings.environment_service
    assert peer.tls.client_uri in receiver.service_readers
    assert peer.tls.client_uri in receiver.service_managers
    assert peer.tls.client_uri in receiver.service_operators
    assert settings.session_dispatcher_tls.server_uri == SESSION_DISPATCHER_URI
    assert settings.session_dispatcher_target != peer.target


def test_environment_receiver_can_watch_policy_and_mutate_only_desired_state(
    staging_manifests: list[dict[str, Any]],
) -> None:
    rules = find_resource(staging_manifests, "Role", sandbox_controller.NAME)["rules"]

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
    name = sandbox_controller.NAME
    assert controller_settings.environment_service.HasField("runtime_proxy")
    proxy = controller_settings.environment_service.runtime_proxy
    assert not proxy.readers
    assert set(proxy.controller_callers) == {SANDBOX_CONTROLLER_URI}
    assert proxy.runner_security.HasField("mtls")
    assert controller_settings.runner_security.HasField("mtls")
    assert proxy.runner_security.mtls.cert_file != controller_settings.runner_security.mtls.cert_file
    certificate = find_resource(staging_manifests, "Certificate", f"{name}-runtime-proxy-client-workload")
    assert certificate["spec"]["uris"] == [GATEWAY_RUNTIME_PROXY_URI]
    deployment = find_resource(staging_manifests, "Deployment", name)
    pod = deployment["spec"]["template"]["spec"]
    volume = one(
        volume
        for volume in pod["volumes"]
        if volume.get("secret", {}).get("secretName") == certificate["spec"]["secretName"]
    )
    mount = one(mount for mount in one(pod["containers"])["volumeMounts"] if mount["name"] == volume["name"])
    assert mount["readOnly"]
    assert proxy.runner_security.mtls.cert_file == f"{mount['mountPath']}/tls.crt"


@pytest.mark.parametrize("embedded", [False, True])
def test_environment_receiver_network_reachability_matches_enabled_callers(
    embedded: bool, staging_manifests: list[dict[str, Any]]
) -> None:
    receiver = environment_service.environments_service(staging.ENV.namespace)
    callers = [
        app.service(staging.ENV.namespace).pods,
        egress.proxy(staging.ENV.namespace).pods,
        runner_gateway.sessions_service(staging.ENV.namespace).pods,
        policy_controller.tls_service(staging.ENV.namespace).pods,
        runtime_gateway.service(staging.ENV.namespace).pods,
        receiver.pods,
        environment_sandbox.pods(staging.ENV.namespace),
    ]
    if (
        staging.ENV.actions.orchestration_v1 is not None
        or staging.ENV.actions.environments is not None
        or staging.ENV.actions.sessions is not None
    ):
        callers.append(actions.service(staging.ENV.namespace).pods)
    if embedded:
        receiver = replace(receiver, pods=runner_gateway.sessions_service(staging.ENV.namespace).pods)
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
    assert allowed == {frozenset(caller.cilium.items()) for caller in [*callers, crossplane_provider_agentplane.PODS]}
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
    assert settings.environments_target == controller_settings.runner_gateway_target
    assert settings.environments_tls.client_uri == GATEWAY_RUNTIME_PROXY_URI
    assert settings.environments_tls.server_uri == SANDBOX_CONTROLLER_URI
    assert settings.runner_security.mtls.cert_file == settings.environments_tls.cert_file
    pod = find_resource(staging_manifests, "Deployment", name)["spec"]["template"]["spec"]
    assert pod["automountServiceAccountToken"] is False
    assert pod["serviceAccountName"] != sandbox_controller.NAME
    certificate = find_resource(staging_manifests, "Certificate", f"{name}-workload")["spec"]
    assert certificate["uris"] == [GATEWAY_RUNTIME_PROXY_URI]
    assert {v["secret"]["secretName"] for v in pod["volumes"] if "secret" in v} == {certificate["secretName"]}
    container = one(pod["containers"])
    assert sandbox_controller.DATABASE_URL_ENV not in {v["name"] for v in container["env"]}

    gateway = runtime_gateway.service(staging.ENV.namespace)
    assert controller_settings.lifecycle_gateway_target == gateway.authority
    callers = [
        runner_gateway.sessions_service(staging.ENV.namespace).pods,
        environment_service.environments_service(staging.ENV.namespace).pods,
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
    assert (
        controller_settings.runner_gateway_target
        == environment_service.environments_service(staging.ENV.namespace).authority
    )


if __name__ == "__main__":
    pytest_bazel.main()
