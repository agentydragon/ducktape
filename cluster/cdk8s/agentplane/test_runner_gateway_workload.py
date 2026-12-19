"""The Dispatcher listener and its Environments/sampler mTLS client credentials."""

from dataclasses import replace
from pathlib import PurePosixPath
from typing import Any

import pytest
import pytest_bazel
import yaml
from cdk8s import App
from cdk8s_plus_34 import ConfigMap
from more_itertools import one

from agentplane.action_service import config_pb2
from agentplane.action_service.api.contracts import execution_profile_mode_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    GATEWAY_SESSIONS_URI,
    HISTORY_SERVICE_URI,
    NOTIFICATIONS_URI,
    SANDBOX_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
)
from cluster.cdk8s.agentplane import (
    actions,
    app,
    egress,
    environment_sandbox,
    mounted_settings,
    notifications,
    runner_gateway,
    runner_gateway_workload,
    sandbox_controller,
    staging,
)
from cluster.cdk8s.agentplane.environment import ServiceActionGroupProps
from cluster.cdk8s.testing.manifests import find_resource, mounted_config_yaml


def test_dispatcher_serves_and_dials_with_its_respective_identities(
    staging_delivery_manifests: list[dict[str, Any]],
) -> None:
    docs = staging_delivery_manifests
    deployment = find_resource(docs, "Deployment", runner_gateway.NAME)
    pod = deployment["spec"]["template"]["spec"]
    container = one(pod["containers"])
    volumes = {volume["name"]: volume for volume in pod["volumes"]}
    mounts = {PurePosixPath(mount["mountPath"]): volumes[mount["name"]] for mount in container["volumeMounts"]}

    assert PurePosixPath("/etc/agentplane-runtime-canary") not in mounts

    env = {entry["name"]: entry for entry in container["env"] if entry["name"].startswith("AGENTPLANE_SESSIONS_")}
    assert env.keys() <= {runner_gateway_workload.CONFIG_FILE_ENV, runner_gateway_workload.DATABASE_URL_ENV}
    settings = mounted_settings.sessions(docs)
    assert settings["runner_control_target_template"].startswith("runtime-gateway.")

    rpc = settings["rpc"]
    auth = rpc["spiffe"]
    gateway = settings["gateway_tls"]
    sampler = settings["central_sampler"]["tls"]
    history = settings["handoff_history"]["tls"]
    assert history["server_uri"] == HISTORY_SERVICE_URI
    assert history["client_uri"] == GATEWAY_SESSIONS_URI
    assert gateway["server_uri"] == SANDBOX_CONTROLLER_URI
    assert sampler["server_uri"] == CENTRAL_SAMPLER_URI
    assert gateway["client_uri"] == sampler["client_uri"] == GATEWAY_SESSIONS_URI
    for field in ("cert_file", "key_file", "ca_file"):
        assert history[field] == sampler[field] == gateway[field]
    assert auth["ca_file"] == gateway["ca_file"]

    for tls, expected_uri in ((rpc["tls"], SESSION_DISPATCHER_URI), (gateway, GATEWAY_SESSIONS_URI)):
        for field, key in (("cert_file", "tls.crt"), ("key_file", "tls.key")):
            path = PurePosixPath(tls[field])
            secret = mounts[path.parent]["secret"]
            paths = {item["key"]: item["path"] for item in secret["items"]} if "items" in secret else {key: key}
            assert paths[key] == path.name
            cert = one(
                doc["spec"]
                for doc in docs
                if doc["kind"] == "Certificate"
                and doc["metadata"]["namespace"] == deployment["metadata"]["namespace"]
                and doc["spec"]["secretName"] == secret["secretName"]
            )
            assert cert["uris"] == [expected_uri]
            assert cert["privateKey"]["rotationPolicy"] == "Always"


def test_gateway_preserves_services_and_fences_listener_ingress(
    staging_manifests: list[dict[str, Any]], staging_delivery_manifests: list[dict[str, Any]]
) -> None:
    docs = staging_delivery_manifests
    assert not [doc for doc in docs if doc["kind"] == "Service"]
    deployment = find_resource(docs, "Deployment", runner_gateway.NAME)
    pod = deployment["spec"]["template"]["spec"]
    assert not pod.get("initContainers")
    container = one(c for c in pod["containers"] if c["name"] == runner_gateway.NAME)
    assert pod["serviceAccountName"] == runner_gateway.NAME
    listener_ports = {port["name"]: port["containerPort"] for port in container["ports"]}
    settings = mounted_settings.sessions(docs)
    assert settings["policy_namespace"] == staging.ENV.namespace
    assert settings["rpc"]["listen_address"] == "0.0.0.0:8080"
    assert int(settings["rpc"]["listen_address"].rsplit(":", 1)[1]) == listener_ports["grpc"]
    assert set(settings["dispatcher_service_callers"]) == {ACTIONS_URI, APP_URI, NOTIFICATIONS_URI}
    service = find_resource(staging_manifests, "Service", runner_gateway.NAME)["spec"]
    assert service["selector"] == {"app.kubernetes.io/name": runner_gateway.NAME}
    assert service["selector"].items() <= deployment["spec"]["template"]["metadata"]["labels"].items()
    assert one(service["ports"]) == {
        "name": "grpc",
        "port": 8080,
        "protocol": "TCP",
        "targetPort": listener_ports["grpc"],
    }
    policy = find_resource(docs, "CiliumNetworkPolicy", runner_gateway.NAME)["spec"]
    ingress = {
        (endpoint["matchLabels"].get("app.kubernetes.io/name"), port["port"])
        for rule in policy["ingress"]
        for endpoint in rule.get("fromEndpoints", [])
        for port in rule.get("toPorts", [{}])[0].get("ports", [])
    }
    assert (app.NAME, "8080") in ingress
    assert (notifications.NAME, "8080") in ingress
    assert (runner_gateway.NAME, "8080") not in ingress
    assert (egress.NAME, str(runner_gateway.sessions_service(staging.ENV.namespace).pod_port)) in ingress
    assert (sandbox_controller.NAME, "8080") not in ingress
    # The embedded API may check the Lease but must never acquire it.
    assert find_resource(docs, "ServiceAccount", runner_gateway.NAME)["automountServiceAccountToken"] is False
    pod = find_resource(docs, "Deployment", runner_gateway.NAME)["spec"]["template"]["spec"]
    assert pod["automountServiceAccountToken"] is True
    assert settings["embed_environment_api_only"] is True
    rules = find_resource(docs, "Role", "sessions-environment-api")["rules"]
    for resource in ("leases", "pods"):
        verbs = {v for rule in rules if resource in rule["resources"] for v in rule["verbs"]}
        assert "get" in verbs
        assert verbs <= {"get", "list", "watch"}
    assert not any(
        doc["kind"] in {"ClusterRole", "ClusterRoleBinding"} and "token-reviewer" in doc["metadata"]["name"]
        for doc in docs
    )


def test_both_management_listeners_have_the_same_authority(staging_manifests: list[dict[str, Any]]) -> None:
    standalone = mounted_settings.environments(staging_manifests)
    embedded = mounted_config_yaml(staging_manifests, "sessions", "sessions", sandbox_controller.CONFIG_FILE_ENV)
    assert embedded == {**standalone, "metrics_bind_address": "0"}
    port = embedded["environment_service"]["rpc"]["listen_address"].rsplit(":", 1)[1]
    pod = find_resource(staging_manifests, "Deployment", "sessions")["spec"]["template"]["spec"]
    container = one(pod["containers"])
    probe = container["readinessProbe"]["exec"]["command"]
    assert probe[probe.index("--second-target") + 1] == f"127.0.0.1:{port}"
    # The Dispatcher needs its initial inventory before the Service has any ready endpoints.
    assert mounted_settings.sessions(staging_manifests)["environment_service_target"] == f"127.0.0.1:{port}"
    assert probe[probe.index("--second-server-uri") + 1] == SANDBOX_CONTROLLER_URI
    assert "--second-target" not in container["livenessProbe"]["exec"]["command"]


def test_actions_delegation_is_explicit_for_each_receiving_backend(staging_manifests: list[dict[str, Any]]) -> None:
    gateway = mounted_settings.sessions(staging_manifests)
    history = mounted_settings.history(staging_manifests)
    gateway_delegation = gateway["dispatcher_service_delegation"]
    assert gateway_delegation["actors"] == [{"spiffe_id": ACTIONS_URI}]
    assert gateway_delegation["methods"] == [
        "/agentplane.runner_gateway.dispatcher.SessionDispatcher/SubmitInput",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcher/ChangeModel",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcher/ChangeReasoningEffort",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcher/InterruptTurn",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcher/CreateSession",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcher/AttachSession",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcher/GetSession",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcher/ListSessions",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcher/GetDispatch",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcher/WatchDispatches",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcher/ListDispatches",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcher/CancelDispatch",
    ]
    history_delegation = history["service_delegation"]
    assert history_delegation["actors"] == [{"spiffe_id": ACTIONS_URI}]
    assert history_delegation["methods"] == [
        "/agentplane.history_service.HistoryService/ReadSessionEvents",
        "/agentplane.history_service.HistoryService/FollowSession",
        "/agentplane.history_service.HistoryService/ReadSessionObservations",
        "/agentplane.history_service.HistoryService/GetSessionSummary",
        "/agentplane.history_service.HistoryService/BatchGetSessionSummaries",
        "/agentplane.history_service.HistoryService/ReadThreadEntities",
        "/agentplane.history_service.HistoryService/ReadEntityEvidence",
        "/agentplane.history_service.HistoryService/ReadNativeFrames",
        "/agentplane.history_service.HistoryService/FindSessions",
        "/agentplane.history_service.HistoryService/WatchSessionSummaries",
    ]
    assert history["reader_service_callers"] == [ACTIONS_URI, APP_URI]


def test_dispatcher_subscription_limits(scratch_app: App) -> None:
    env = staging.ENV
    chart = runner_gateway_workload.serving_chart(scratch_app, env=env)
    config = one(
        node
        for node in chart.node.find_all()
        if isinstance(node, ConfigMap) and node.name == f"{runner_gateway.NAME}-settings"
    )
    settings = yaml.safe_load(config.data["settings.yaml"])
    assert settings["subscription_limits"] == {"active_per_session": 64, "sessions_per_identity": 64}


@pytest.mark.parametrize("service_profile", [False, True])
def test_dispatcher_component_role_for_a_service_profile(scratch_app: App, service_profile: bool) -> None:
    env = replace(
        staging.ENV,
        actions=replace(
            staging.ENV.actions,
            orchestration_v1=None,
            execution_profiles={
                "broker-reviewed": config_pb2.ExecutionProfile(
                    execution_mode=execution_profile_mode_pb2.EXECUTION_PROFILE_MODE_ACTION_SERVICE,
                    description="Request an operator-reviewed model or effort change.",
                )
            },
            environments=None,
            sessions=ServiceActionGroupProps(
                direct_tools=frozenset(),
                action_profiles={"change_model": frozenset({"broker-reviewed"})} if service_profile else {},
            ),
            history=None,
        ),
    )
    chart = runner_gateway_workload.serving_chart(scratch_app, env=env)
    config = one(
        node
        for node in chart.node.find_all()
        if isinstance(node, ConfigMap) and node.name == f"{runner_gateway.NAME}-settings"
    )
    settings = yaml.safe_load(config.data["settings.yaml"])
    assert set(settings["dispatcher_service_callers"]) == {APP_URI, NOTIFICATIONS_URI} | (
        {ACTIONS_URI} if service_profile else set()
    )
    assert settings["dispatcher_service_delegation"]["actors"] == [{"spiffe_id": ACTIONS_URI}]


def test_runner_mtls_is_direct_and_outside_platform_routes(staging_manifests: list[dict[str, Any]]) -> None:
    routes = find_resource(staging_manifests, "CiliumNetworkPolicy", "platform-route-clients")["spec"]
    routed_services = {
        endpoint["matchLabels"].get("app.kubernetes.io/name")
        for rule in routes["egress"]
        for endpoint in rule.get("toEndpoints", [])
    }
    assert runner_gateway.NAME not in routed_services

    gateway = find_resource(staging_manifests, "CiliumNetworkPolicy", runner_gateway.NAME)["spec"]
    assert all(
        port["port"] != "8090"
        for rule in gateway["ingress"]
        for target in rule.get("toPorts", [])
        for port in target["ports"]
    )
    runner_label = environment_sandbox.pods(staging.ENV.namespace).selector["app.kubernetes.io/name"]
    assert not any(
        endpoint["matchLabels"].get("app.kubernetes.io/name") == runner_label
        and any(
            port["port"] == str(environment_sandbox.ENVIRONMENT_RUNTIME_SERVICE_PORT)
            for target in rule.get("toPorts", [])
            for port in target["ports"]
        )
        for rule in gateway["egress"]
        for endpoint in rule.get("toEndpoints", [])
    )
    runner_listener = find_resource(staging_manifests, "CiliumNetworkPolicy", "environment-tools-listener")["spec"]
    gateway_label = runner_gateway.sessions_service(staging.ENV.namespace).pods.selector["app.kubernetes.io/name"]
    assert not any(
        endpoint["matchLabels"].get("app.kubernetes.io/name") == gateway_label
        and any(
            port["port"] == str(environment_sandbox.ENVIRONMENT_RUNTIME_SERVICE_PORT)
            for target in rule.get("toPorts", [])
            for port in target["ports"]
        )
        for rule in runner_listener["ingress"]
        for endpoint in rule.get("fromEndpoints", [])
    )


def test_dispatcher_senders_have_credentials_and_egress(staging_manifests: list[dict[str, Any]]) -> None:
    pod = find_resource(staging_manifests, "Deployment", runner_gateway.NAME)["spec"]["template"]["spec"]
    container = one(pod["containers"])
    settings = mounted_settings.sessions(staging_manifests)
    callers = set(settings["dispatcher_service_callers"])
    senders = (app.NAME, notifications.NAME, actions.NAME)
    assert callers == {
        uri
        for sender in senders
        for uri in find_resource(staging_manifests, "Certificate", f"{sender}-workload")["spec"]["uris"]
    }
    database = find_resource(staging_manifests, "Database", "session-dispatcher")["spec"]
    assert database["name"] == "session_dispatcher"
    assert database["owner"] == "session_dispatcher"
    assert {item["name"]: item.get("valueFrom") for item in container["env"]}[
        "AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL"
    ] == {"secretKeyRef": {"name": "postgres-session-dispatcher", "key": "uri"}}
    for sender in senders:
        policy = find_resource(staging_manifests, "CiliumNetworkPolicy", sender)["spec"]
        assert any(
            target["matchLabels"].get("app.kubernetes.io/name") == runner_gateway.NAME
            for rule in policy["egress"]
            for target in rule.get("toEndpoints", [])
        )


def test_app_reads_its_serving_database_uri(staging_manifests: list[dict[str, Any]]) -> None:
    pod = find_resource(staging_manifests, "Deployment", app.NAME)["spec"]["template"]["spec"]
    container = one(container for container in pod["containers"] if container["name"] == "app")
    database_url = one(variable for variable in container["env"] if variable["name"] == "AGENTPLANE_DATABASE_URL")
    assert database_url == {
        "name": "AGENTPLANE_DATABASE_URL",
        "valueFrom": {"secretKeyRef": {"name": "postgres-app", "key": "uri"}},
    }


def test_app_uses_dispatcher_grpc_target(staging_manifests: list[dict[str, Any]]) -> None:
    service = find_resource(staging_manifests, "Service", runner_gateway.sessions_service(staging.ENV.namespace).name)
    grpc_port = one(port for port in service["spec"]["ports"] if port["name"] == "grpc")
    endpoint = f"{service['metadata']['name']}.{staging.ENV.namespace}.svc.cluster.local:{grpc_port['port']}"
    app_config = mounted_settings.app(staging_manifests)
    assert app_config["session_dispatcher_target"] == endpoint


if __name__ == "__main__":
    pytest_bazel.main()
