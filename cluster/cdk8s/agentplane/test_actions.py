"""Action Service routes, workload credentials, and direct and delegated service access."""

from __future__ import annotations

import json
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

from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    EGRESS_PROXY_URI,
    GITHUB_OBSERVER_URI,
    HISTORY_SERVICE_URI,
    MCP_EDGE_URI,
    POLICY_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
    THREADS_URI,
)
from cluster.cdk8s.agentplane import (
    actions,
    central_sampler,
    docs as docs_service,
    egress,
    exposed_services,
    github_observer,
    history_service,
    mcp_edge,
    mounted_settings,
    policy_controller,
    session_dispatcher,
    staging,
    threads,
    workload_tls,
)
from cluster.cdk8s.agentplane.environment import Environment, ExposedServiceKey, ServiceActionGroupProps
from cluster.cdk8s.agentplane.service_database import Database
from cluster.cdk8s.monitoring import alloy_endpoints
from cluster.cdk8s.service_ref import Pods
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
        egress=egress.admin(env.namespace),
        service_action_groups=exposed_services.service_action_groups(env),
        grpc_endpoints=exposed_services.grpc_endpoints(env),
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


def test_staging_peers_and_endpoints_use_the_mounted_workload_credentials(
    staging_manifests: list[dict[str, Any]], staging_settings: dict[str, Any]
) -> None:
    namespace = staging.ENV.namespace
    dispatcher = session_dispatcher.sessions_service(namespace)
    history = history_service.service(namespace)
    # The Deployment that serves each group's service, and its server identity.
    servers = {
        ExposedServiceKey.ENVIRONMENTS: (dispatcher, SESSION_DISPATCHER_URI),
        ExposedServiceKey.EXECUTOR: (dispatcher, SESSION_DISPATCHER_URI),
        ExposedServiceKey.SESSIONS: (dispatcher, SESSION_DISPATCHER_URI),
        ExposedServiceKey.HISTORY: (history, HISTORY_SERVICE_URI),
        ExposedServiceKey.DOCS: (docs_service.grpc_service(namespace), docs_service.URI),
        actions.HISTORY_WAIT_GROUP: (history, HISTORY_SERVICE_URI),
        actions.ENVIRONMENT_WAIT_GROUP: (dispatcher, SESSION_DISPATCHER_URI),
        ExposedServiceKey.THREADS: (threads.service(namespace), THREADS_URI),
        ExposedServiceKey.ACTIONS: (actions.service(namespace), ACTIONS_URI),
        ExposedServiceKey.POLICY: (policy_controller.tls_service(namespace), POLICY_CONTROLLER_URI),
        ExposedServiceKey.EGRESS_RULES: (egress.admin(namespace), EGRESS_PROXY_URI),
        ExposedServiceKey.EGRESS_ADMIN: (egress.admin(namespace), EGRESS_PROXY_URI),
    }
    endpoints = staging_settings["grpc_endpoints"]
    service_groups = {
        key: group["executor"]
        for key, group in staging_settings["action_groups"].items()
        if "endpoint" in group["executor"]
    }
    assert set(service_groups) == set(servers)
    assert {executor["endpoint"] for executor in service_groups.values()} == set(endpoints)
    peers = [
        ("github_observer", GITHUB_OBSERVER_URI, github_observer.service(namespace).authority),
        ("subscription_dispatcher", SESSION_DISPATCHER_URI, dispatcher.authority),
        *((key, server_uri, server.authority) for key, (server, server_uri) in servers.items()),
    ]
    deployment = find_resource(staging_manifests, "Deployment", actions.NAME)
    pod = deployment["spec"]["template"]["spec"]
    container = one(item for item in pod["containers"] if item["name"] == actions.NAME)
    volumes = {volume["name"]: volume for volume in pod["volumes"]}
    mounts = {mount["mountPath"]: volumes[mount["name"]] for mount in container["volumeMounts"]}
    certificate = find_resource(staging_manifests, "Certificate", f"{actions.NAME}-workload")
    assert certificate["spec"]["uris"] == [ACTIONS_URI]
    for name, server_uri, target in peers:
        peer = endpoints[service_groups[name]["endpoint"]] if name in service_groups else staging_settings[name]
        assert peer["target"] == target, name
        tls = peer["tls"]
        assert tls["server_uri"] == server_uri, name
        assert certificate["spec"]["uris"] == [tls["client_uri"]]
        for path_key in ["cert_file", "key_file"]:
            mount = mounts[tls[path_key].rsplit("/", 1)[0]]
            assert mount["secret"]["secretName"] == certificate["spec"]["secretName"]
        trust_mount = mounts[tls["ca_file"].rsplit("/", 1)[0]]
        assert trust_mount["configMap"]["name"] == "agentplane-workload-ca-bundle"


def test_staging_rpc_actions_only_offer_caller_profile(staging_manifests: list[dict[str, Any]]) -> None:
    settings = mounted_settings.actions(staging_manifests)
    groups = {key: group for key, group in settings["action_groups"].items() if "endpoint" in group["executor"]}
    assert set(groups) == (set(ExposedServiceKey) - {ExposedServiceKey.PROCESSES}) | {
        actions.HISTORY_WAIT_GROUP,
        actions.ENVIRONMENT_WAIT_GROUP,
    }
    caller_profile_id = one(settings["execution_profiles"])
    caller_profile = settings["execution_profiles"][caller_profile_id]
    assert caller_profile["allow_named_identity"] is True
    assert caller_profile["execution_mode"] == "EXECUTION_PROFILE_MODE_CALLER_IDENTITY"
    for key, group in groups.items():
        assert group["caller_profile_id"] == caller_profile_id, key
        assert "service_profile_id" not in group, key


def test_direct_tools_do_not_require_a_profile(scratch_app_factory: Callable[[], App]) -> None:
    direct = replace(staging.ENV.actions, exposed_caller_profile_id=None)
    env = replace(staging.ENV, actions=direct)
    docs = (
        staging.chart(scratch_app_factory(), env).to_json()
        + staging.delivery_chart(scratch_app_factory(), env).to_json()
    )
    edge = mounted_settings.mcp_edge(docs)["tool_peers"]
    sampler = json.loads(mounted_settings.central_sampler_json(docs))["actions"]["tool_peers"]
    assert sampler == edge
    assert {peer["group"] for peer in edge} == set(direct.exposed_services)
    runtime_proxy = mounted_settings.environments(docs)["environment_service"]["runtime_proxy"]
    assert "identity_executor" in runtime_proxy
    assert runtime_proxy["identity_executor"]["service_delegation"]["actors"] == [{"spiffe_id": CENTRAL_SAMPLER_URI}]
    assert not set(mounted_settings.actions(docs)["action_groups"]) & set(direct.exposed_services)


def test_staging_keeps_direct_tools_and_native_executor(staging_manifests: list[dict[str, Any]]) -> None:
    edge = mounted_settings.mcp_edge(staging_manifests)["tool_peers"]
    sampler = json.loads(mounted_settings.central_sampler_json(staging_manifests))["actions"]["tool_peers"]
    assert sampler == edge
    assert {peer["group"] for peer in edge} == set(ExposedServiceKey)
    processes = one(peer for peer in edge if peer["group"] == ExposedServiceKey.PROCESSES)
    assert processes["service"] == "agentplane.environments.ProcessService"
    assert processes["server_uri"] == SESSION_DISPATCHER_URI
    runtime_proxy = mounted_settings.environments(staging_manifests)["environment_service"]["runtime_proxy"]
    assert "identity_executor" in runtime_proxy
    assert runtime_proxy["identity_executor"]["service_delegation"]["actors"] == [{"spiffe_id": CENTRAL_SAMPLER_URI}]


def test_native_executor_without_process_tools_admits_no_tool_hosts(scratch_app: App) -> None:
    props = replace(
        staging.ENV.actions, exposed_services=staging.ENV.actions.exposed_services - {ExposedServiceKey.PROCESSES}
    )
    docs = staging.delivery_chart(scratch_app, replace(staging.ENV, actions=props)).to_json()
    proxy = mounted_settings.environments(docs)["environment_service"]["runtime_proxy"]
    assert "process_delegation" not in proxy["identity_executor"]


def test_session_delegation_network_caller_requires_the_group() -> None:
    without_actions = replace(
        staging.ENV.actions,
        exposed_services=frozenset(),
        exposed_caller_profile_id=None,
        history_wait=None,
        environment_wait=None,
    )
    env_without_actions = replace(staging.ENV, actions=without_actions)
    assert actions.history_service_callers(env_without_actions) == {}

    def offering(key: ExposedServiceKey) -> Environment:
        return replace(
            staging.ENV,
            actions=replace(
                without_actions, exposed_services=frozenset({key}), exposed_caller_profile_id="test-caller"
            ),
        )

    history_wait = ServiceActionGroupProps(caller_profile_id="test-caller")
    assert actions.history_service_callers(offering(ExposedServiceKey.SESSIONS)) == {}
    for env_with_history in (
        offering(ExposedServiceKey.HISTORY),
        replace(staging.ENV, actions=replace(without_actions, history_wait=history_wait)),
    ):
        caller = one(actions.history_service_callers(env_with_history))
        assert caller.namespace == env_with_history.namespace
        assert caller.name == actions.NAME


@pytest.mark.parametrize(
    ("group_key", "expected_group_services"),
    [
        (ExposedServiceKey.ENVIRONMENTS, {session_dispatcher.NAME}),
        (ExposedServiceKey.EXECUTOR, {session_dispatcher.NAME}),
        (ExposedServiceKey.SESSIONS, {session_dispatcher.NAME}),
        (ExposedServiceKey.HISTORY, {history_service.NAME}),
        (actions.HISTORY_WAIT_GROUP, {history_service.NAME}),
        (actions.ENVIRONMENT_WAIT_GROUP, {session_dispatcher.NAME}),
        # Threads adds the Action Service's egress itself.
        (ExposedServiceKey.THREADS, set()),
        # Docs adds the Action Service's egress itself.
        (ExposedServiceKey.DOCS, set()),
        (ExposedServiceKey.ACTIONS, {actions.NAME}),
        # The Action Service reaches PolicyService for its own reads whatever the groups.
        (ExposedServiceKey.POLICY, set()),
        (ExposedServiceKey.EGRESS_RULES, {egress.NAME}),
        (ExposedServiceKey.EGRESS_ADMIN, {egress.NAME}),
    ],
)
def test_service_action_groups_scope_endpoints_and_egress(
    scratch_app: App, group_key: str, expected_group_services: set[str]
) -> None:
    history_wait = group_key == actions.HISTORY_WAIT_GROUP
    environment_wait = group_key == actions.ENVIRONMENT_WAIT_GROUP
    hand_written_wait = history_wait or environment_wait
    env = replace(
        staging.ENV,
        namespace=f"only-{group_key.replace('_', '-')}",
        actions=replace(
            staging.ENV.actions,
            exposed_services=frozenset() if hand_written_wait else frozenset({ExposedServiceKey(group_key)}),
            exposed_caller_profile_id=None if hand_written_wait else staging.ENV.actions.exposed_caller_profile_id,
            history_wait=staging.ENV.actions.history_wait if history_wait else None,
            environment_wait=staging.ENV.actions.environment_wait if environment_wait else None,
        ),
    )
    docs = _render_actions(scratch_app, env)
    settings = mounted_settings.actions(docs)
    service_groups = {key for key, group in settings["action_groups"].items() if "endpoint" in group["executor"]}
    assert service_groups == {group_key}
    assert set(settings["grpc_endpoints"]) == {settings["action_groups"][group_key]["executor"]["endpoint"]}

    policy = find_resource(docs, "CiliumNetworkPolicy", actions.NAME)["spec"]
    group_services = {session_dispatcher.NAME, history_service.NAME, actions.NAME, egress.NAME}
    service_egress = {
        endpoint["matchLabels"].get("app.kubernetes.io/name")
        for rule in policy["egress"]
        for endpoint in rule.get("toEndpoints", [])
        if endpoint["matchLabels"].get("app.kubernetes.io/name") in group_services
    }
    # Subscribed Action events go to the Dispatcher whatever the groups.
    assert service_egress == expected_group_services | {session_dispatcher.NAME}
    own_pods = actions.service(env.namespace).pods.cilium
    admits_itself = any(
        endpoint.get("matchLabels") == own_pods
        for rule in policy["ingress"]
        for endpoint in rule.get("fromEndpoints", [])
    )
    assert admits_itself == (group_key == ExposedServiceKey.ACTIONS)
    threads_chart = Chart(scratch_app, "threads-test", disable_resource_name_hashes=True)
    threads.Threads(threads_chart, "threads", env, callers=[])
    # A receiver lets the Action Service run its Actions as their caller only while their group is on.
    assert ("service_delegation" in settings) == (group_key == ExposedServiceKey.ACTIONS)
    threads_settings = mounted_settings.threads(threads_chart.to_json())
    assert threads_settings["policy_namespace"] == env.namespace
    assert ("service_delegation" in threads_settings) == (group_key == ExposedServiceKey.THREADS)
    policy_chart = Chart(scratch_app, "policy-test", disable_resource_name_hashes=True)
    policy_controller.PolicyController(
        policy_chart,
        "policy-controller",
        env,
        workload_namespaces={env.namespace},
        database_url=Database.POLICY.url(policy_chart, namespace=env.namespace),
        policy_manager_services=set(),
        crossplane_provider_agentplane=None,
        workload_reader_namespaces={},
    )
    policy_settings = mounted_settings.policy_controller(policy_chart.to_json())
    assert ("service_delegation" in policy_settings) == (group_key == ExposedServiceKey.POLICY)
    egress_chart = Chart(scratch_app, "egress-test", disable_resource_name_hashes=True)
    egress.Egress(
        egress_chart,
        "egress",
        env,
        database_url=EnvValue.from_value("postgres://unused"),
        runners=Pods.for_app(namespace=env.namespace, name="test-runner"),
        placement=None,
        registry_secret_name=None,
    ).add_platform_resources()
    egress_docs = egress_chart.to_json()
    egress_settings = mounted_settings.egress(egress_docs)
    egress_group = group_key in {ExposedServiceKey.EGRESS_RULES, ExposedServiceKey.EGRESS_ADMIN}
    assert ("service_delegation" in egress_settings) == egress_group
    egress_ingress = find_resource(egress_docs, "CiliumNetworkPolicy", egress.NAME)["spec"]["ingress"]
    admits_actions = any(
        endpoint.get("matchLabels") == own_pods
        and {"port": str(egress.admin(env.namespace).pod_port), "protocol": "TCP"} in rule["toPorts"][0]["ports"]
        for rule in egress_ingress
        for endpoint in rule.get("fromEndpoints", [])
    )
    assert admits_actions == egress_group
    assert actions.session_dispatcher_delegation_enabled(env) == (group_key == ExposedServiceKey.SESSIONS)
    assert bool(actions.history_service_callers(env)) == (
        group_key in {ExposedServiceKey.HISTORY, actions.HISTORY_WAIT_GROUP}
    )
    assert actions.environment_service_delegation_enabled(env) == (
        group_key in {ExposedServiceKey.ENVIRONMENTS, ExposedServiceKey.SESSIONS, actions.ENVIRONMENT_WAIT_GROUP}
    )


if __name__ == "__main__":
    pytest_bazel.main()
