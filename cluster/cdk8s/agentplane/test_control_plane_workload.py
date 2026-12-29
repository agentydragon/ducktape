"""The Dispatcher listener and its Environments/sampler mTLS client credentials."""

from dataclasses import replace
from pathlib import PurePosixPath
from typing import Any

import pytest_bazel
import yaml
from cdk8s import App
from cdk8s_plus_34 import ConfigMap
from more_itertools import one

from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    GITHUB_OBSERVER_URI,
    HISTORY_SERVICE_URI,
    RUNTIME_PROXY_URI,
    SESSION_DISPATCHER_URI,
    SESSIONS_URI,
)
from cluster.cdk8s.agentplane import (
    actions,
    app,
    control_plane_workload,
    egress,
    environment_controller,
    environment_pod,
    github_observer,
    mounted_settings,
    session_dispatcher,
    staging,
)
from cluster.cdk8s.agentplane.environment import ServiceActionGroupProps
from cluster.cdk8s.testing.manifests import find_resource, mounted_config_yaml


def test_watch_write_deadlines(staging_manifests: list[dict[str, Any]]) -> None:
    for settings in (
        mounted_settings.sessions(staging_manifests),
        mounted_settings.environments(staging_manifests)["environment_service"],
        mounted_settings.actions(staging_manifests),
        mounted_settings.egress(staging_manifests),
        mounted_settings.mcp_edge(staging_manifests),
        mounted_settings.policy_controller(staging_manifests),
    ):
        assert settings["watch_write_timeout"] == "5s"


def test_dispatcher_serves_and_dials_with_its_respective_identities(
    staging_delivery_manifests: list[dict[str, Any]],
) -> None:
    docs = staging_delivery_manifests
    deployment = find_resource(docs, "Deployment", session_dispatcher.NAME)
    pod = deployment["spec"]["template"]["spec"]
    container = one(pod["containers"])
    volumes = {volume["name"]: volume for volume in pod["volumes"]}
    mounts = {PurePosixPath(mount["mountPath"]): volumes[mount["name"]] for mount in container["volumeMounts"]}

    assert PurePosixPath("/etc/agentplane-runtime-canary") not in mounts

    env = {entry["name"]: entry for entry in container["env"] if entry["name"].startswith("AGENTPLANE_SESSIONS_")}
    assert env.keys() <= {control_plane_workload.CONFIG_FILE_ENV, control_plane_workload.DATABASE_URL_ENV}
    settings = mounted_settings.sessions(docs)
    assert settings["dispatch_limits"] == {"active": 1024, "recent_per_category": 20, "filter_commands": 1000}
    assert settings["gateway_target"].startswith("runtime-gateway.")

    rpc = settings["rpc"]
    auth = rpc["spiffe"]
    gateway = settings["gateway_tls"]
    sampler = settings["central_sampler"]["tls"]
    history = settings["handoff_history"]["tls"]
    assert history["server_uri"] == HISTORY_SERVICE_URI
    assert history["client_uri"] == SESSIONS_URI
    assert gateway["server_uri"] == RUNTIME_PROXY_URI
    assert sampler["server_uri"] == CENTRAL_SAMPLER_URI
    assert gateway["client_uri"] == sampler["client_uri"] == SESSIONS_URI
    for field in ("cert_file", "key_file", "ca_file"):
        assert history[field] == sampler[field] == gateway[field]
    assert auth["ca_file"] == gateway["ca_file"]

    for tls, expected_uri in ((rpc["tls"], SESSION_DISPATCHER_URI), (gateway, SESSIONS_URI)):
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
    deployment = find_resource(docs, "Deployment", session_dispatcher.NAME)
    pod = deployment["spec"]["template"]["spec"]
    assert not pod.get("initContainers")
    container = one(c for c in pod["containers"] if c["name"] == session_dispatcher.NAME)
    assert pod["serviceAccountName"] == session_dispatcher.NAME
    listener_ports = {port["name"]: port["containerPort"] for port in container["ports"]}
    settings = mounted_settings.sessions(docs)
    assert settings["policy_namespace"] == staging.ENV.namespace
    assert settings["wake_budget"] == {"attempts_per_caller": 10, "window": "60s", "deadline": "600s"}
    assert settings["identity_claim_sync_interval"] == "60s"
    assert settings["rpc"]["listen_address"] == "0.0.0.0:8080"
    assert int(settings["rpc"]["listen_address"].rsplit(":", 1)[1]) == listener_ports["grpc"]
    assert set(settings["dispatcher_service_callers"]) == {ACTIONS_URI, APP_URI, GITHUB_OBSERVER_URI}
    service = find_resource(staging_manifests, "Service", session_dispatcher.NAME)["spec"]
    assert service["selector"] == {"app.kubernetes.io/name": session_dispatcher.NAME}
    assert service["selector"].items() <= deployment["spec"]["template"]["metadata"]["labels"].items()
    assert one(service["ports"]) == {
        "name": "grpc",
        "port": 8080,
        "protocol": "TCP",
        "targetPort": listener_ports["grpc"],
    }
    policy = find_resource(docs, "CiliumNetworkPolicy", session_dispatcher.NAME)["spec"]
    ingress = {
        (endpoint["matchLabels"].get("app.kubernetes.io/name"), port["port"])
        for rule in policy["ingress"]
        for endpoint in rule.get("fromEndpoints", [])
        for port in rule.get("toPorts", [{}])[0].get("ports", [])
    }
    assert (app.NAME, "8080") in ingress
    assert (github_observer.NAME, "8080") in ingress
    assert (session_dispatcher.NAME, "8080") not in ingress
    assert (egress.NAME, str(session_dispatcher.sessions_service(staging.ENV.namespace).pod_port)) in ingress
    assert (environment_controller.NAME, "8080") not in ingress
    assert find_resource(docs, "ServiceAccount", session_dispatcher.NAME)["automountServiceAccountToken"] is False
    pod = find_resource(docs, "Deployment", session_dispatcher.NAME)["spec"]["template"]["spec"]
    assert pod["automountServiceAccountToken"] is True
    assert "embed_environments" not in settings
    rules = find_resource(docs, "Role", "controlplane-controller")["rules"]
    verbs = {v for rule in rules if "pods" in rule["resources"] for v in rule["verbs"]}
    assert {"get", "create", "update"} <= verbs
    assert not any(
        doc["kind"] in {"ClusterRole", "ClusterRoleBinding"} and "token-reviewer" in doc["metadata"]["name"]
        for doc in docs
    )


def test_embedded_management_readiness(staging_manifests: list[dict[str, Any]]) -> None:
    embedded = mounted_config_yaml(
        staging_manifests, "controlplane", "controlplane", environment_controller.CONFIG_FILE_ENV
    )
    assert embedded["metrics_bind_address"] == ":8084"
    pod = find_resource(staging_manifests, "Deployment", "controlplane")["spec"]["template"]["spec"]
    container = one(pod["containers"])
    probe = container["readinessProbe"]["exec"]["command"]
    assert "--second-target" not in probe
    assert "environment_service_target" not in mounted_settings.sessions(staging_manifests)
    assert "--second-target" not in container["livenessProbe"]["exec"]["command"]


def test_actions_delegation_is_explicit_for_each_receiving_backend(staging_manifests: list[dict[str, Any]]) -> None:
    gateway = mounted_settings.sessions(staging_manifests)
    history = mounted_settings.history(staging_manifests)
    gateway_delegation = gateway["dispatcher_service_delegation"]
    assert gateway_delegation["actors"] == [{"spiffe_id": ACTIONS_URI}]
    assert gateway_delegation["methods"] == [
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/SubmitInput",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/ChangeModel",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/ChangeReasoningEffort",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/InterruptTurn",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/CreateSession",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/AttachSession",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/GetSession",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/ListSessions",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/GetDispatch",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/ReadMailbox",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/GetMailboxStatus",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/AcknowledgeMailbox",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/AppendMailboxMessage",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/GetMailboxMessage",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/CreateSubscription",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/ListSubscriptions",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/GetSubscription",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/RenewSubscription",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/CancelSubscription",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/WatchDispatches",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/ListDispatches",
        "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/CancelDispatch",
    ]
    history_delegation = history["service_delegation"]
    assert history_delegation["actors"] == [{"spiffe_id": ACTIONS_URI}]
    assert history_delegation["methods"] == [
        "/agentplane.history_service.HistoryService/ReadSessionEvents",
        "/agentplane.history_service.HistoryService/ListSessionTurns",
        "/agentplane.history_service.HistoryService/FollowSession",
        "/agentplane.history_service.HistoryService/ReadSessionObservations",
        "/agentplane.history_service.HistoryService/GetSessionSummary",
        "/agentplane.history_service.HistoryService/BatchGetSessionSummaries",
        "/agentplane.history_service.HistoryService/ReadSessionViewEntities",
        "/agentplane.history_service.HistoryService/ReadEntityEvidence",
        "/agentplane.history_service.HistoryService/ReadNativeFrames",
        "/agentplane.history_service.HistoryService/FindSessions",
        "/agentplane.history_service.HistoryService/WatchSessionSummaries",
    ]
    assert history["reader_service_callers"] == [ACTIONS_URI, APP_URI]


def test_dispatcher_subscription_limits(scratch_app: App) -> None:
    env = staging.ENV
    chart = control_plane_workload.serving_chart(scratch_app, env=env)
    config = one(
        node
        for node in chart.node.find_all()
        if isinstance(node, ConfigMap) and node.name == f"{session_dispatcher.NAME}-settings"
    )
    settings = yaml.safe_load(config.data["settings.yaml"])
    assert settings["subscription_limits"] == {"active_per_session": 64, "sessions_per_identity": 64}


def test_dispatcher_admits_action_events_without_an_action_service_profile(scratch_app: App) -> None:
    env = replace(
        staging.ENV,
        actions=replace(
            staging.ENV.actions, environments=None, sessions=ServiceActionGroupProps(), history=None, threads=None
        ),
    )
    chart = control_plane_workload.serving_chart(scratch_app, env=env)
    config = one(
        node
        for node in chart.node.find_all()
        if isinstance(node, ConfigMap) and node.name == f"{session_dispatcher.NAME}-settings"
    )
    settings = yaml.safe_load(config.data["settings.yaml"])
    assert set(settings["dispatcher_service_callers"]) == {APP_URI, GITHUB_OBSERVER_URI, ACTIONS_URI}
    assert settings["dispatcher_service_delegation"]["actors"] == [{"spiffe_id": ACTIONS_URI}]


def test_runner_mtls_is_direct_and_outside_platform_routes(staging_manifests: list[dict[str, Any]]) -> None:
    routes = find_resource(staging_manifests, "CiliumNetworkPolicy", "platform-route-clients")["spec"]
    # EnvironmentService shares the Dispatcher endpoint. Only its gRPC port
    # belongs in the platform route; Runtime traffic remains direct.
    routed_ports = {
        port["port"]
        for rule in routes["egress"]
        for endpoint in rule.get("toEndpoints", [])
        if endpoint["matchLabels"].get("app.kubernetes.io/name") == session_dispatcher.NAME
        for target in rule.get("toPorts", [])
        for port in target["ports"]
    }
    assert routed_ports == {str(session_dispatcher.sessions_service(staging.ENV.namespace).pod_port)}

    gateway = find_resource(staging_manifests, "CiliumNetworkPolicy", session_dispatcher.NAME)["spec"]
    assert all(
        port["port"] != "8090"
        for rule in gateway["ingress"]
        for target in rule.get("toPorts", [])
        for port in target["ports"]
    )
    runner_label = environment_pod.pods(staging.ENV.namespace).selector["app.kubernetes.io/name"]
    assert not any(
        endpoint["matchLabels"].get("app.kubernetes.io/name") == runner_label
        and any(
            port["port"] == str(environment_pod.ENVIRONMENT_RUNTIME_SERVICE_PORT)
            for target in rule.get("toPorts", [])
            for port in target["ports"]
        )
        for rule in gateway["egress"]
        for endpoint in rule.get("toEndpoints", [])
    )


def test_dispatcher_senders_have_credentials_and_egress(staging_manifests: list[dict[str, Any]]) -> None:
    pod = find_resource(staging_manifests, "Deployment", session_dispatcher.NAME)["spec"]["template"]["spec"]
    container = one(pod["containers"])
    settings = mounted_settings.sessions(staging_manifests)
    callers = set(settings["dispatcher_service_callers"])
    senders = (app.NAME, github_observer.NAME, actions.NAME)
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
            target["matchLabels"].get("app.kubernetes.io/name") == session_dispatcher.NAME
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
    service = find_resource(
        staging_manifests, "Service", session_dispatcher.sessions_service(staging.ENV.namespace).name
    )
    grpc_port = one(port for port in service["spec"]["ports"] if port["name"] == "grpc")
    endpoint = f"{service['metadata']['name']}.{staging.ENV.namespace}.svc.cluster.local:{grpc_port['port']}"
    app_config = mounted_settings.app(staging_manifests)
    assert app_config["session_dispatcher_target"] == endpoint


if __name__ == "__main__":
    pytest_bazel.main()
