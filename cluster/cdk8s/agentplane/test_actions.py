"""Action Service routes, workload credentials, and direct and delegated service access."""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import replace
from typing import Any
from urllib.parse import urlsplit

import pytest
import pytest_bazel
from cdk8s import App, Chart
from cdk8s_plus_34 import EnvValue
from jsonschema import Draft202012Validator
from more_itertools import one

from agentplane.action_service import config_pb2
from agentplane.action_service.api import execution_profile_mode_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    GITHUB_OBSERVER_URI,
    HISTORY_SERVICE_URI,
    MCP_EDGE_URI,
    SESSION_DISPATCHER_URI,
)
from cluster.cdk8s.agentplane import (
    actions,
    central_sampler,
    environment_service,
    github_observer,
    history_service,
    mcp_edge,
    mounted_settings,
    session_dispatcher,
    staging,
    workload_tls,
)
from cluster.cdk8s.agentplane.environment import Environment, ServiceActionGroupProps
from cluster.cdk8s.monitoring import alloy_endpoints
from cluster.cdk8s.testing.manifests import find_resource
from cluster.cdk8s.testing.promtool import PromtoolRules

# types-jsonschema imports referencing in its stubs.
# gazelle:include_dep @pypi//referencing

# REST, docs, health and consent live behind the Action API's own authentication, never on
# the public MCP origin.
_PRIVATE_PREFIXES = ("/v1", "/docs", "/openapi", "/health", "/consent")
# Published FastMCP/MCP protocol endpoints, not a copy of the route's whole roster.
_MCP_PROTOCOL_PATHS = {
    "/mcp",
    "/register",
    "/authorize",
    "/token",
    "/revoke",
    "/auth/callback",
    "/.well-known/oauth-authorization-server",
    "/.well-known/oauth-protected-resource/mcp",
}


def _render_actions(app: App, env: Environment, *, connect_github_observer: bool = True) -> list[dict[str, Any]]:
    chart = Chart(app, "actions-test", disable_resource_name_hashes=True)
    # Supply all peers so the tests can detect an unused peer in the settings or egress policy.
    actions.Actions(
        chart,
        "actions",
        env,
        database_url=EnvValue.from_value("postgres://unused"),
        history=history_service.service(env.namespace),
        dispatcher=session_dispatcher.sessions_service(env.namespace),
        environment_service_endpoint=environment_service.peer(env.namespace),
        connect_github_observer=connect_github_observer,
        placement=None,
        registry_secret_name=None,
    ).add_platform_resources()
    return chart.to_json()


def test_disabling_observer_connection_removes_its_settings_and_network_policy(scratch_app: App) -> None:
    env = replace(staging.ENV, namespace="actions-without-observer")
    docs = _render_actions(scratch_app, env, connect_github_observer=False)
    settings = mounted_settings.actions(docs)
    assert not settings.get("github_observer")

    observer = github_observer.service(env.namespace).pods.cilium
    policy = find_resource(docs, "CiliumNetworkPolicy", actions.NAME)["spec"]
    assert all(
        endpoint.get("matchLabels") != observer
        for rule in policy["ingress"]
        for endpoint in rule.get("fromEndpoints", [])
    )
    assert all(
        endpoint.get("matchLabels") != observer for rule in policy["egress"] for endpoint in rule.get("toEndpoints", [])
    )


def test_public_route_exposes_protocol_paths_only(staging_manifests: list[dict[str, Any]]) -> None:
    route = find_resource(staging_manifests, "HTTPRoute", "mcp-edge-mcp")
    paths = set()
    for rule in route["spec"]["rules"]:
        for match in rule["matches"]:
            assert match["path"]["type"] == "Exact"
            paths.add(match["path"]["value"])
        # No rewrite may turn an allowed protocol path into a private API request.
        assert all(filter_["type"] == "ResponseHeaderModifier" for filter_ in rule.get("filters", []))
    assert not any(path == "/" or path.startswith(_PRIVATE_PREFIXES) for path in paths)
    assert paths >= _MCP_PROTOCOL_PATHS


def test_action_client_metadata_route_targets_mcp_edge(staging_manifests: list[dict[str, Any]]) -> None:
    route = find_resource(staging_manifests, "HTTPRoute", "actions-mcp")
    metadata = staging.ENV.actions.mcp_client_metadata
    assert metadata is not None
    edge = mcp_edge.http_service(staging.ENV.namespace)
    url = urlsplit(metadata.url)
    assert route["spec"]["hostnames"] == [url.hostname]
    rule = one(route["spec"]["rules"])
    assert one(rule["matches"])["path"] == {"type": "Exact", "value": url.path}
    backend = one(rule["backendRefs"])
    assert backend["name"] == edge.name
    assert backend["port"] == edge.port.number


def test_action_service_exposes_only_grpc(staging_manifests: list[dict[str, Any]]) -> None:
    service = find_resource(staging_manifests, "Service", actions.NAME)
    ports = {port["name"] for port in service["spec"]["ports"]}
    assert "grpc" in ports
    assert "http" not in ports
    assert not any(
        doc["kind"] == "ServiceMonitor" and doc["metadata"]["name"] == actions.NAME for doc in staging_manifests
    )


def test_workload_tls_is_mounted_when_optional_secrets_are_unconfigured(scratch_app: App) -> None:
    props = replace(
        staging.ENV.actions,
        oauth_secret_items=(),
        bearer_mcp_mounts=(),
        web_push=None,
        github_mcp_client_secret_name=None,
        mcp_servers={},
        mcp_client_metadata=None,
    )
    env = replace(staging.ENV, actions=props)
    docs = _render_actions(scratch_app, env)
    pod = one(doc for doc in docs if doc["kind"] == "Deployment")["spec"]["template"]["spec"]
    container = one(container for container in pod["containers"] if container["name"] == "actions")
    tls_volume = one(
        volume for volume in pod["volumes"] if volume.get("secret", {}).get("secretName") == "actions-workload-tls"
    )
    assert any(mount["name"] == tls_volume["name"] for mount in container["volumeMounts"])


@pytest.fixture(scope="module")
def actions_without_sampler(scratch_app_factory: Callable[[], App]) -> list[dict[str, Any]]:
    env = replace(
        staging.ENV,
        namespace="agentplane-test",
        actions=replace(staging.ENV.actions, central_sampler_session_delegation=False),
    )
    return _render_actions(scratch_app_factory(), env)


def test_action_replica_alert(actions_without_sampler: list[dict[str, Any]], promtool: PromtoolRules) -> None:
    rule = find_resource(actions_without_sampler, "PrometheusRule", "actions-availability", namespace="agentplane-test")
    promtool("ducktape/cluster/cdk8s/agentplane/testdata/action_availability.yaml", {"actions.yaml": rule["spec"]})


def test_staging_approvals_use_only_typed_action_lists(staging_manifests: list[dict[str, Any]]) -> None:
    for doc in staging_manifests:
        if doc["kind"] != "PolicySet":
            continue
        for rule in doc["spec"]["forProvider"]["grants"]:
            if approval := rule.get("autoApprove"):
                assert "actionsV2" not in approval
                if "callerIdentity" in approval:
                    assert "actions" not in approval
                else:
                    assert approval["actions"]
                    for group in approval["actions"].values():
                        assert group["names"]
                        assert all(isinstance(name, str) for name in group["names"])


def test_gaffer_policy_approves_only_scoped_branch_and_pr_requests(staging_manifests: list[dict[str, Any]]) -> None:
    policy_set = find_resource(staging_manifests, "PolicySet", "gaffer-private-branch-and-pr-creation")
    required_args = {
        "create_branch": {"branch": "work"},
        "create_pull_request": {"title": "Change", "head": "work", "base": "devel"},
    }
    actions_seen = set()
    for rule in policy_set["spec"]["forProvider"]["grants"]:
        assert set(rule) == {"autoApprove"}
        policy = rule["autoApprove"]
        assert "argumentSchema" in policy
        ((group, targets),) = policy["actions"].items()
        assert group == "github"
        action = one(targets["names"])
        arguments = {"owner": "agentydragon", "repo": "gaffer-private", **required_args[action]}
        schema = Draft202012Validator(policy["argumentSchema"])
        assert schema.is_valid(arguments)
        for key in arguments:
            assert not schema.is_valid({k: v for k, v in arguments.items() if k != key}), key
        assert not schema.is_valid({**arguments, "owner": "another-owner"})
        assert not schema.is_valid({**arguments, "repo": "another-repo"})
        assert not schema.is_valid({**arguments, "unexpected": True})
        if action == "create_pull_request":
            assert schema.is_valid({**arguments, "maintainer_can_modify": False})
            assert not schema.is_valid({**arguments, "maintainer_can_modify": True})
            assert not schema.is_valid({**arguments, "reviewers": ["reviewer"]})
        actions_seen.add(action)
    assert actions_seen == required_args.keys()


@pytest.fixture(scope="module")
def staging_settings(staging_manifests: list[dict[str, Any]]) -> dict[str, Any]:
    return mounted_settings.actions(staging_manifests)


def test_staging_sampler_delegation_and_credential_files(
    staging_manifests: list[dict[str, Any]], staging_settings: dict[str, Any]
) -> None:
    deployment = find_resource(staging_manifests, "Deployment", "actions")
    container = one(item for item in deployment["spec"]["template"]["spec"]["containers"] if item["name"] == "actions")
    assert staging_settings["session_delegation_service"] == CENTRAL_SAMPLER_URI
    action_policy = find_resource(staging_manifests, "CiliumNetworkPolicy", actions.NAME)
    sampler_labels = central_sampler.service(staging.ENV.namespace).pods.cilium
    sampler_rule = one(
        rule
        for rule in action_policy["spec"]["ingress"]
        if any(endpoint.get("matchLabels") == sampler_labels for endpoint in rule.get("fromEndpoints", []))
    )
    assert any(
        port == {"port": str(actions.service(staging.ENV.namespace).pod_port), "protocol": "TCP"}
        for port_rule in sampler_rule.get("toPorts", [])
        for port in port_rule.get("ports", [])
    )
    assert "database_url" not in staging_settings
    assert "private_key_pem" not in staging_settings["web_push"]
    assert staging_settings["mcp_servers"]["github"]["client_id_file"] == "/etc/agentplane-github/client_id"
    assert (
        "client_id" not in staging_settings["mcp_servers"]["github"]
        or staging_settings["mcp_servers"]["github"]["client_id"] is None
    )
    names = {entry["name"] for entry in container["env"]}
    assert "AGENTPLANE_ACTIONS_MCP_SERVERS__GITHUB__CLIENT_ID" not in names


def test_action_service_allows_only_configured_service_callers(
    staging_manifests: list[dict[str, Any]], staging_settings: dict[str, Any]
) -> None:
    deployment = find_resource(staging_manifests, "Deployment", "actions")
    pod = deployment["spec"]["template"]["spec"]
    container = one(item for item in pod["containers"] if item["name"] == "actions")

    assert not staging_settings.get("service_readers")
    assert staging_settings["operator_services"] == [APP_URI]
    assert staging_settings["connection_delegation_service"] == MCP_EDGE_URI
    assert staging_settings["rpc"]["spiffe"]["ca_file"] == workload_tls.TRUST_BUNDLE_FILE

    volumes = {volume["name"]: volume for volume in pod["volumes"]}
    mounted = {mount["mountPath"]: volumes[mount["name"]] for mount in container["volumeMounts"]}
    assert mounted["/run/agentplane/workload-tls"]["secret"]["secretName"] == "actions-workload-tls"
    assert mounted["/run/agentplane/workload-trust"]["configMap"]["name"] == "agentplane-workload-ca-bundle"


def test_actions_push_otlp_metrics(staging_manifests: list[dict[str, Any]]) -> None:
    deployment = find_resource(staging_manifests, "Deployment", "actions")
    container = one(item for item in deployment["spec"]["template"]["spec"]["containers"] if item["name"] == "actions")
    env = {item["name"]: item.get("value") for item in container["env"]}
    assert env["OTEL_METRICS_EXPORTER"] == "otlp"
    assert env["OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE"] == "cumulative"
    assert env["OTEL_EXPORTER_OTLP_ENDPOINT"] == alloy_endpoints.OTLP_GRPC_ENDPOINT


def test_disabling_sampler_delegation_removes_its_caller_and_ingress_rule(
    actions_without_sampler: list[dict[str, Any]],
) -> None:
    settings = mounted_settings.actions(actions_without_sampler)
    assert not settings.get("session_delegation_service")
    policy = find_resource(actions_without_sampler, "CiliumNetworkPolicy", actions.NAME)
    sampler = central_sampler.service(policy["metadata"]["namespace"]).pods.cilium
    assert all(
        endpoint.get("matchLabels") != sampler
        for rule in policy["spec"]["ingress"]
        for endpoint in rule.get("fromEndpoints", [])
    )


def test_staging_session_delegation_tools_and_peer_credentials(
    staging_manifests: list[dict[str, Any]], staging_settings: dict[str, Any]
) -> None:
    namespace = staging.ENV.namespace
    groups = staging_settings["action_groups"]
    for key in ("threads", "sessions", "history", "history_wait", "environments"):
        group = groups[key]
        assert group["caller_profile_id"] == "caller_identity"
        assert "direct_tools" not in group
        if key != "environments":
            assert "actions" not in group
        if key == "threads":
            assert "service_profile_id" not in group
        else:
            assert group["service_profile_id"] == "action_service"
    assert groups["environments"]["executor"]["executor_kind"] == "EXECUTOR_KIND_ENVIRONMENTS"
    environments = groups["environments"]
    pools = {"GetStoragePool", "ListStoragePools"}
    for name in pools:
        assert environments["actions"][name]["allowed_profiles"] == ["caller_identity"]
    for name in ("CreateEnvironment", "DeleteEnvironment", "CreateVolume", "GetVolume", "ListVolumes", "DeleteVolume"):
        assert environments["actions"][name] == {"allowed_profiles": ["action_service"]}
    assert groups["sessions"]["executor"]["executor_kind"] == "EXECUTOR_KIND_SESSION_DISPATCHER"
    assert groups[actions.HISTORY_GROUP]["executor"]["executor_kind"] == "EXECUTOR_KIND_HISTORY"
    assert groups[actions.HISTORY_WAIT_GROUP]["executor"]["executor_kind"] == "EXECUTOR_KIND_HISTORY_WAIT"
    dispatcher = session_dispatcher.sessions_service(namespace)
    history = history_service.service(namespace)
    environments = session_dispatcher.sessions_service(namespace)
    assert staging_settings["environment_service"]["target"] == environments.authority
    assert staging_settings["environment_service"]["tls"]["server_uri"] == SESSION_DISPATCHER_URI
    deployment = find_resource(staging_manifests, "Deployment", actions.NAME)
    pod = deployment["spec"]["template"]["spec"]
    container = one(item for item in pod["containers"] if item["name"] == actions.NAME)
    volumes = {volume["name"]: volume for volume in pod["volumes"]}
    mounts = {mount["mountPath"]: volumes[mount["name"]] for mount in container["volumeMounts"]}
    certificate = find_resource(staging_manifests, "Certificate", f"{actions.NAME}-workload")
    assert certificate["spec"]["uris"] == [ACTIONS_URI]
    for peer_name, server_uri, target in [
        ("github_observer", GITHUB_OBSERVER_URI, github_observer.service(namespace).authority),
        ("subscription_dispatcher", SESSION_DISPATCHER_URI, dispatcher.authority),
        ("session_delegation_dispatcher", SESSION_DISPATCHER_URI, dispatcher.authority),
        ("session_delegation_history", HISTORY_SERVICE_URI, history.authority),
        ("session_service_history", HISTORY_SERVICE_URI, history.authority),
        ("session_service_dispatcher", SESSION_DISPATCHER_URI, dispatcher.authority),
    ]:
        peer = staging_settings[peer_name]
        assert peer["target"] == target
        tls = peer["tls"]
        assert tls["server_uri"] == server_uri
        assert certificate["spec"]["uris"] == [tls["client_uri"]]
        for path_key in ["cert_file", "key_file"]:
            mount = mounts[tls[path_key].rsplit("/", 1)[0]]
            assert mount["secret"]["secretName"] == certificate["spec"]["secretName"]
        trust_mount = mounts[tls["ca_file"].rsplit("/", 1)[0]]
        assert trust_mount["configMap"]["name"] == "agentplane-workload-ca-bundle"
        timeout_seconds = (
            actions._DELEGATED_PEER_TIMEOUT_SECONDS
            if peer_name.startswith("session_delegation_")
            else actions._PEER_TIMEOUT_SECONDS
        )
        assert peer["request_timeout"] == f"{timeout_seconds}s"


def test_session_delegation_network_caller_requires_the_group() -> None:
    env_without_actions = replace(
        staging.ENV,
        actions=replace(
            staging.ENV.actions, environments=None, sessions=None, threads=None, history=None, history_wait=None
        ),
    )
    assert actions.history_service_callers(env_without_actions) == {}

    env_with_sessions = replace(
        env_without_actions, actions=replace(env_without_actions.actions, sessions=ServiceActionGroupProps())
    )
    assert actions.history_service_callers(env_with_sessions) == {}
    for with_history in (
        replace(env_without_actions.actions, history=ServiceActionGroupProps()),
        replace(env_without_actions.actions, history_wait=ServiceActionGroupProps()),
    ):
        env_with_history = replace(env_without_actions, actions=with_history)
        caller = one(actions.history_service_callers(env_with_history))
        assert caller.namespace == env_with_history.namespace
        assert caller.name == actions.NAME


@pytest.mark.parametrize(
    ("group_key", "expected_group_services", "expected_peers"),
    [
        (actions.ENVIRONMENTS_GROUP, {session_dispatcher.NAME}, {"environment_service"}),
        (actions.SESSIONS_GROUP, {session_dispatcher.NAME}, {"environment_service", "session_delegation_dispatcher"}),
        (actions.HISTORY_GROUP, {history_service.NAME}, {"session_delegation_history"}),
    ],
)
def test_service_action_groups_scope_peers_and_egress(
    scratch_app: App, group_key: str, expected_group_services: set[str], expected_peers: set[str]
) -> None:
    group_action = {
        actions.ENVIRONMENTS_GROUP: "GetEnvironment",
        actions.SESSIONS_GROUP: "GetSession",
        actions.HISTORY_GROUP: "GetSessionSummary",
    }[group_key]
    group = ServiceActionGroupProps(direct_tools=frozenset({group_action}))
    env = replace(
        staging.ENV,
        namespace=f"only-{group_key}",
        actions=replace(
            staging.ENV.actions,
            environments=group if group_key == actions.ENVIRONMENTS_GROUP else None,
            sessions=group if group_key == actions.SESSIONS_GROUP else None,
            threads=None,
            history=group if group_key == actions.HISTORY_GROUP else None,
            history_wait=None,
        ),
    )
    docs = _render_actions(scratch_app, env)
    settings = mounted_settings.actions(docs)
    assert set(settings["action_groups"]) & {
        actions.ENVIRONMENTS_GROUP,
        actions.SESSIONS_GROUP,
        actions.HISTORY_GROUP,
    } == {group_key}
    assert settings["action_groups"][group_key]["direct_tools"] == [group_action]
    assert {
        key
        for key in settings
        if key in {"environment_service", "session_delegation_dispatcher", "session_delegation_history"}
    } == expected_peers

    policy = find_resource(docs, "CiliumNetworkPolicy", actions.NAME)["spec"]
    service_egress = {
        endpoint["matchLabels"].get("app.kubernetes.io/name")
        for rule in policy["egress"]
        for endpoint in rule.get("toEndpoints", [])
        if endpoint["matchLabels"].get("app.kubernetes.io/name")
        in {environment_service.NAME, session_dispatcher.NAME, history_service.NAME}
    }
    # Subscribed Action events go to the Dispatcher whatever the groups.
    assert service_egress == expected_group_services | {session_dispatcher.NAME}
    assert actions.session_dispatcher_delegation_enabled(env) == (group_key == actions.SESSIONS_GROUP)
    assert bool(actions.history_service_callers(env)) == (group_key == actions.HISTORY_GROUP)
    assert actions.environment_service_delegation_enabled(env) == (group_key != actions.HISTORY_GROUP)


def test_history_group_is_configured_only_by_its_profiles_or_direct_tools(scratch_app: App) -> None:
    profiles = dict(staging.ENV.actions.execution_profiles) | {
        "caller": config_pb2.ExecutionProfile(
            execution_mode=execution_profile_mode_pb2.EXECUTION_PROFILE_MODE_CALLER_IDENTITY,
            description="Use the submitting Identity.",
        ),
        "service": config_pb2.ExecutionProfile(
            execution_mode=execution_profile_mode_pb2.EXECUTION_PROFILE_MODE_ACTION_SERVICE,
            description="Use History's service reader role.",
        ),
    }
    history_actions = {
        "GetSessionSummary": frozenset({"caller", "service"}),
        "ReadSessionEvents": frozenset({"caller", "service"}),
    }
    history_group = ServiceActionGroupProps(
        direct_tools=frozenset(history_actions),
        action_profiles=history_actions,
        direct_tool_profiles=dict.fromkeys(history_actions, "caller"),
    )
    env = replace(
        staging.ENV,
        actions=replace(
            staging.ENV.actions, execution_profiles=profiles, environments=None, sessions=None, history=history_group
        ),
    )
    docs = _render_actions(scratch_app, env)
    settings = mounted_settings.actions(docs)
    group = settings["action_groups"][actions.HISTORY_GROUP]
    assert "environment_service" not in settings
    assert group["executor"]["executor_kind"] == "EXECUTOR_KIND_HISTORY"
    assert set(group["actions"]) == set(history_actions)
    assert group["actions"]["ReadSessionEvents"]["allowed_profiles"] == ["caller", "service"]
    assert set(group["direct_tools"]) == set(history_actions)
    assert group["actions"]["ReadSessionEvents"]["direct_tool_profile_id"] == "caller"
    assert "session_service_history" in settings
    assert "session_service_dispatcher" not in settings
    assert "session_delegation_history" in settings
    assert "session_delegation_dispatcher" not in settings


if __name__ == "__main__":
    pytest_bazel.main()
