"""The direct cdk8s fixture keeps the Go listeners and their authentication wired."""

import json
import os
from pathlib import PurePosixPath
from typing import Any, cast
from urllib.parse import urlsplit

import pytest
import pytest_bazel
from google.protobuf import json_format
from more_itertools import one
from pydantic import AnyHttpUrl
from python.runfiles import Runfiles

from agentplane.controlplane.environments.runtimeconfig.model_catalog import ModelCatalog
from agentplane.egress.settings import CONFIG_FILE_ENV, DATABASE_URL_ENV
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    EGRESS_PROXY_URI,
    ENVIRONMENT_CONTROLLER_URI,
    GITHUB_OBSERVER_URI,
    HISTORY_SERVICE_URI,
    LLM_INGRESS_URI,
    MCP_EDGE_URI,
    RUNTIME_PROXY_URI,
    SESSION_DISPATCHER_URI,
    SESSIONS_URI,
)
from agentplane.proto import session_pb2
from agentplane.sampler import config_pb2
from agentplane.system_tests.deployment import fixture_chart, fixture_database, rendered_fixture
from agentplane.system_tests.deployment.rendered_fixture import LocalModel, RuntimeInputs
from agentplane.system_tests.driver.fixture_database import POSTGRES_NAME
from agentplane.system_tests.k3s.namespaces import NAMESPACE
from agentplane.system_tests.vm import environments as vm_environments, guest_root, infrastructure as vm_infrastructure
from cluster.cdk8s.agentplane import (
    central_sampler,
    environment_pod,
    environment_vm,
    exposed_services,
    history_service,
    llm_ingress,
    mcp_edge,
    mounted_settings,
    session_dispatcher,
    workload_tls,
)
from cluster.cdk8s.agentplane.service_database import Database
from cluster.cdk8s.testing.manifests import config_map_yaml, find_resource, mounted_config_file

_TEST_LOCAL_MODEL = LocalModel(url="http://scripted-model.k3s-fixture.invalid:4000")


def _pod_setup(docs: list[dict[str, Any]]) -> dict[str, Any]:
    """The Pod spec every Environment Pod starts from."""
    data = find_resource(docs, "ConfigMap", environment_pod.POD_SETUP_NAME)["data"]
    return cast(dict[str, Any], json.loads(data["pod.json"])["spec"])


def _vm_setup(docs: list[dict[str, Any]]) -> dict[str, Any]:
    """The VM instance spec every Environment VM starts from."""
    data = find_resource(docs, "ConfigMap", environment_vm.SETUP_NAME)["data"]
    return cast(dict[str, Any], json.loads(data["vm.json"])["template"]["spec"])


def _renders_vm(doc: dict[str, Any]) -> bool:
    return doc["kind"] == "ConfigMap" and "vm.json" in doc.get("data", {})


def test_fixture_policy_sets_only_grant_identity_rules(full_fixture: rendered_fixture.RenderedFixture) -> None:
    policies = [obj for obj in full_fixture.objects if obj["kind"] == "PolicySet"]
    assert policies
    for policy in policies:
        for rule in policy["spec"]["forProvider"]["grants"]:
            assert not any(key.startswith("kubernetes") for key in rule), policy["metadata"]["name"]


def test_fixture_grants_no_tokenreviews(full_fixture: rendered_fixture.RenderedFixture) -> None:
    docs = full_fixture.objects
    for doc in docs:
        if doc["kind"] in {"Role", "ClusterRole"}:
            for rule in doc.get("rules", []):
                assert "tokenreviews" not in rule.get("resources", []), doc["metadata"]["name"]
        if doc["kind"] in {"RoleBinding", "ClusterRoleBinding"}:
            assert "token-reviewer" not in doc["roleRef"]["name"], doc["metadata"]["name"]


def test_fixture_exposes_environments(full_fixture: rendered_fixture.RenderedFixture) -> None:
    docs = full_fixture.objects
    deployment = find_resource(docs, "Deployment", "controlplane")
    assert deployment["spec"]["replicas"] == 1
    certificate = find_resource(docs, "Certificate", "controlplane-workload")["spec"]
    assert certificate["dnsNames"] == [f"controlplane.{NAMESPACE}.svc.cluster.local"]
    assert certificate["uris"] == [SESSION_DISPATCHER_URI]
    assert not any(d["kind"] in {"Service", "Deployment"} and d["metadata"]["name"] == "environments" for d in docs)
    environments = mounted_settings.environments(docs)
    assert environments["policy_service"]["tls"]["client_uri"] == ENVIRONMENT_CONTROLLER_URI


def _host_port(address: str) -> tuple[str, int]:
    parsed = urlsplit(address if "://" in address else f"//{address}")
    assert parsed.hostname is not None
    assert parsed.port is not None
    return parsed.hostname, parsed.port


def _read_fixture(runfiles: Runfiles, location: str) -> rendered_fixture.RenderedFixture:
    return rendered_fixture.read(runfiles.root() / os.environ[location])


@pytest.fixture(scope="module")
def full_fixture(runfiles: Runfiles) -> rendered_fixture.RenderedFixture:
    """The fixture with every optional component: the App, the MCP edge and the central sampler."""
    return _read_fixture(runfiles, "K3S_CENTRAL_FIXTURE_RLOCATION")


def _filled_fixture(cached: rendered_fixture.RenderedFixture) -> rendered_fixture.RenderedFixture:
    return rendered_fixture.fill(
        cached,
        RuntimeInputs(
            ca_cert="fixture-ca\n", ca_key="fixture-key\n", system_roots="system-roots\n", cluster_ca="cluster-ca\n"
        ),
        _TEST_LOCAL_MODEL,
        "test-operator-public-key" if cached.operator_tokens is not None else None,
    )


@pytest.fixture(scope="module")
def _vm_fixture_template(runfiles: Runfiles) -> rendered_fixture.RenderedFixture:
    return _read_fixture(runfiles, "K3S_VM_FIXTURE_RLOCATION")


@pytest.fixture
def vm_fixture(_vm_fixture_template: rendered_fixture.RenderedFixture) -> rendered_fixture.RenderedFixture:
    return _vm_fixture_template.model_copy(deep=True)


def test_host_root_fixture_attaches_only_the_guest_root_as_a_read_only_host_disk(runfiles: Runfiles) -> None:
    container = _read_fixture(runfiles, "K3S_VM_NATIVE_FIXTURE_RLOCATION")
    host = _read_fixture(runfiles, "K3S_VM_NATIVE_HOST_ROOT_FIXTURE_RLOCATION")
    assert not guest_root.referenced_by(container.objects)
    assert guest_root.referenced_by(host.objects)
    host_spec = _vm_setup(host.objects)
    root_disk = one(disk for disk in host_spec["domain"]["devices"]["disks"] if "bootOrder" in disk)
    root_volume = one(volume for volume in host_spec["volumes"] if volume["name"] == root_disk["name"])
    assert root_volume == {"name": root_disk["name"], "hostDisk": {"path": str(guest_root.HOST_PATH), "type": "Disk"}}
    assert root_disk["disk"]["readonly"] is True
    # Apart from that disk and volume, the setup is the one production's construct renders.
    expected = _vm_setup(container.objects)
    expected_root = one(disk for disk in expected["domain"]["devices"]["disks"] if "bootOrder" in disk)
    expected_root["disk"]["readonly"] = True
    expected["volumes"] = [
        root_volume if volume["name"] == root_disk["name"] else volume for volume in expected["volumes"]
    ]
    assert host_spec == expected
    container_objects = [doc for doc in container.objects if not _renders_vm(doc)]
    host_objects = [doc for doc in host.objects if not _renders_vm(doc)]
    assert host_objects == container_objects


def _postgres_bootstrap(docs: list[dict[str, Any]]) -> tuple[dict[str, Any], str]:
    deployment = find_resource(docs, "Deployment", POSTGRES_NAME)
    container = one(c for c in deployment["spec"]["template"]["spec"]["containers"] if c["name"] == POSTGRES_NAME)
    return container, mounted_config_file(docs, deployment, container, PurePosixPath("/fixture/bootstrap.sql"))


def test_pod_profile_omits_mcp_edge_database_and_keeps_app_and_action_flows(runfiles: Runfiles) -> None:
    ordinary = _read_fixture(runfiles, "K3S_DEFAULT_FIXTURE_RLOCATION")
    pod = _read_fixture(runfiles, "K3S_POD_FIXTURE_RLOCATION")
    assert pod.backend is ordinary.backend is rendered_fixture.Backend.LOCAL_MODEL
    assert pod.runtime is ordinary.runtime is rendered_fixture.EnvironmentRuntime.POD
    ordinary_resources = {(doc["kind"], doc["metadata"]["name"]) for doc in ordinary.objects}
    pod_resources = {(doc["kind"], doc["metadata"]["name"]) for doc in pod.objects}
    removed = ordinary_resources - pod_resources
    assert ("Deployment", "mcp-edge") in removed
    assert ("ConfigMap", "mcp-edge-settings") in removed
    assert ("ServiceAccount", "mcp-edge") in removed
    assert ("Service", "mcp-edge") in removed
    assert ("Secret", "postgres-mcp-edge") in removed
    assert all(
        name.startswith(("mcp-edge", "postgres-mcp-edge")) or "github-observer" in name or "notifications" in name
        for _, name in removed
    )
    find_resource(pod.objects, "Deployment", "app")
    find_resource(pod.objects, "Deployment", "actions")
    assert not any(doc["kind"] == "Deployment" and doc["metadata"]["name"] == "github-observer" for doc in pod.objects)
    assert not mounted_settings.actions(pod.objects).get("github_observer")
    _, bootstrap = _postgres_bootstrap(pod.objects)
    assert "CREATE ROLE app " in bootstrap
    assert "CREATE ROLE mcp_edge " not in bootstrap
    assert not any(
        "agentplane-mcp-edge:" in container["image"]
        for doc in pod.objects
        if doc["kind"] == "Deployment"
        for container in doc["spec"]["template"]["spec"]["containers"]
    )
    # The app keeps its unused Connection routes; external Connections are out of scope here.
    app_config = mounted_settings.app(pod.objects)
    assert AnyHttpUrl(app_config["connection_service_url"]) == AnyHttpUrl(
        f"https://{fixture_chart.MCP_EDGE_SERVICE.authority}"
    )


def test_pod_platform_fixture_keeps_native_trust_and_cli_routes(runfiles: Runfiles) -> None:
    fixture = _read_fixture(runfiles, "K3S_POD_PLATFORM_FIXTURE_RLOCATION")
    full = _read_fixture(runfiles, "K3S_POD_NATIVE_FIXTURE_RLOCATION")
    receivers = {"history-service", "github-observer"}
    for kind in ("Deployment", "Service"):
        platform_names = {doc["metadata"]["name"] for doc in fixture.objects if doc["kind"] == kind}
        full_names = {doc["metadata"]["name"] for doc in full.objects if doc["kind"] == kind}
        assert platform_names == full_names - receivers

    # The CLI and the trust probes still use the ordinary workload's Pod, certificate and control route.
    for kind, name in (
        ("ConfigMap", environment_pod.POD_SETUP_NAME),
        ("Certificate", "controlplane-client-workload"),
        ("Certificate", "environments-client-workload"),
    ):
        assert find_resource(fixture.objects, kind, name) == find_resource(full.objects, kind, name)
    egress_settings = mounted_settings.egress(fixture.objects)
    passthrough = {target.rsplit(":", 1)[0].split(".", 1)[0] for target in egress_settings["tls_passthrough_targets"]}
    assert passthrough == {"egress-admin", "actions", "controlplane", "llm-ingress", "docs", "policy-controller"}


@pytest.mark.parametrize(
    ("location", "observer_enabled"),
    [
        ("K3S_DISPATCHER_FIXTURE_RLOCATION", True),
        ("K3S_DISPATCHER_CRASH_FIXTURE_RLOCATION", False),
        ("K3S_POD_FIXTURE_RLOCATION", False),
        ("K3S_POD_NATIVE_FIXTURE_RLOCATION", False),
        ("K3S_VM_FIXTURE_RLOCATION", False),
        ("K3S_VM_NATIVE_FIXTURE_RLOCATION", False),
        ("K3S_VM_NATIVE_HOST_ROOT_FIXTURE_RLOCATION", False),
        ("K3S_CENTRAL_NATIVE_FIXTURE_RLOCATION", False),
    ],
)
def test_suite_observer_selection_keeps_history(runfiles: Runfiles, location: str, observer_enabled: bool) -> None:
    fixture = _read_fixture(runfiles, location)
    workloads = {doc["metadata"]["name"] for doc in fixture.objects if doc["kind"] == "Deployment"}
    assert ("github-observer" in workloads) is observer_enabled
    assert "history-service" in workloads

    actions = mounted_settings.actions(fixture.objects)
    assert bool(actions.get("github_observer")) is observer_enabled
    policy = mounted_settings.policy_controller(fixture.objects)
    assert (GITHUB_OBSERVER_URI in policy["workload_reader_scopes"]) is observer_enabled

    _, bootstrap = _postgres_bootstrap(fixture.objects)
    assert f"CREATE DATABASE {Database.HISTORY} " in bootstrap
    assert (f"CREATE DATABASE {Database.GITHUB_OBSERVER} " in bootstrap) is observer_enabled


@pytest.mark.parametrize("location", ["K3S_DEFAULT_FIXTURE_RLOCATION", "K3S_CENTRAL_FIXTURE_RLOCATION"])
def test_mcp_edge_profiles_keep_real_connection_service(runfiles: Runfiles, location: str) -> None:
    fixture = _read_fixture(runfiles, location)
    edge = find_resource(fixture.objects, "Deployment", "mcp-edge")
    assert any(
        "agentplane-mcp-edge:" in container["image"] for container in edge["spec"]["template"]["spec"]["containers"]
    )
    find_resource(fixture.objects, "ConfigMap", "mcp-edge-settings")


def test_native_vm_fixture_runs_guests_without_app(runfiles: Runfiles) -> None:
    fixture = _read_fixture(runfiles, "K3S_VM_NATIVE_FIXTURE_RLOCATION")
    assert fixture.runtime is rendered_fixture.EnvironmentRuntime.KUBEVIRT
    assert fixture.selected_model_ids is not None
    assert fixture.selected_model_ids.claude == fixture_chart.LOCAL_MODEL_ROUTES.claude[0].id
    assert fixture.selected_model_ids.codex == fixture_chart.LOCAL_MODEL_ROUTES.codex[0].id
    assert fixture.selected_model_ids.central_sampler is None
    deployments = {doc["metadata"]["name"] for doc in fixture.objects if doc["kind"] == "Deployment"}
    assert "app" not in deployments
    assert fixture_chart.NATIVE_TEST_CLIENT in deployments
    find_resource(fixture.objects, "ConfigMap", environment_vm.SETUP_NAME)


def test_native_central_sampler_fixture_exposes_its_selected_model(runfiles: Runfiles) -> None:
    fixture = _read_fixture(runfiles, "K3S_CENTRAL_NATIVE_FIXTURE_RLOCATION")
    assert fixture.selected_model_ids is not None
    assert (
        fixture.selected_model_ids.central_sampler
        == fixture_chart.LOCAL_MODEL_ROUTES_WITH_SAMPLER.central_sampler[0].id
    )


def test_vm_profile_omits_unused_mcp_edge_and_database(runfiles: Runfiles) -> None:
    fixture = _read_fixture(runfiles, "K3S_VM_FIXTURE_RLOCATION")
    assert not any(doc["kind"] == "Deployment" and doc["metadata"]["name"] == "mcp-edge" for doc in fixture.objects)
    assert not any(
        doc["kind"] == "Secret" and doc["metadata"]["name"] == "postgres-mcp-edge" for doc in fixture.objects
    )
    find_resource(fixture.objects, "Deployment", "actions")


def test_disposable_postgres_bootstraps_the_database_in_each_service_uri(
    full_fixture: rendered_fixture.RenderedFixture,
) -> None:
    docs = full_fixture.objects
    assert not any(doc["kind"] in {"Cluster", "Database"} for doc in docs)
    container, bootstrap = _postgres_bootstrap(docs)
    # History migration 18 grants to this non-login replication role.
    assert "CREATE ROLE electric;" in bootstrap

    secrets = {entry["name"]: entry["valueFrom"]["secretKeyRef"] for entry in container["env"] if "valueFrom" in entry}
    admin = secrets["POSTGRES_PASSWORD"]
    assert admin["key"] in find_resource(docs, "Secret", admin["name"])["stringData"]

    service = find_resource(docs, "Service", fixture_database.SERVICE)
    [port] = service["spec"]["ports"]
    host = f"{service['metadata']['name']}.{service['metadata']['namespace']}.svc"
    uri_refs = {
        (ref["name"], ref["key"])
        for doc in docs
        if doc["kind"] == "Deployment"
        for client in doc["spec"]["template"]["spec"]["containers"]
        for env in client.get("env", [])
        if (ref := env.get("valueFrom", {}).get("secretKeyRef")) and ref["key"] in {"uri", "async-uri"}
    }
    assert ("postgres-app", "async-uri") in uri_refs
    for secret_name, key in uri_refs:
        credentials = find_resource(docs, "Secret", secret_name)["stringData"]
        uri = urlsplit(credentials[key])
        assert uri.scheme == ("postgresql+asyncpg" if key == "async-uri" else "postgresql")
        assert (uri.hostname, uri.port) == (host, port["port"])
        assert uri.username is not None
        assert uri.path == f"/{uri.username}"
        env_name = fixture_database.password_env(uri.username)
        assert secrets[env_name]["name"] == secret_name
        assert uri.password == credentials[secrets[env_name]["key"]]
        assert f"\\getenv {uri.username}_password {env_name}" in bootstrap
        assert uri.query == "sslmode=disable"


def test_direct_fixture_uses_sessions_and_embedded_migrations(full_fixture: rendered_fixture.RenderedFixture) -> None:
    fixture = _filled_fixture(full_fixture)
    assert fixture.central_sampler
    assert "k3s-env-placeholder-" not in fixture.model_dump_json()
    docs = fixture.objects
    # The k3s stack applies these objects directly, but installs none of these controllers/CRDs.
    assert all(
        doc["kind"]
        not in {
            "CiliumNetworkPolicy",
            "HTTPRoute",
            "ExternalSecret",
            "Password",
            "ServiceMonitor",
            "PrometheusRule",
            "ResourceQuota",
            "LimitRange",
        }
        for doc in docs
    )
    dispatcher_certificate = find_resource(docs, "Certificate", "controlplane-workload")
    assert dispatcher_certificate["spec"]["dnsNames"] == [f"controlplane.{NAMESPACE}.svc.cluster.local"]
    workload_issuer = find_resource(docs, "ClusterIssuer", "agentplane-workload")
    workload_ca = one(
        doc
        for doc in docs
        if doc["kind"] == "Certificate" and doc["spec"]["secretName"] == workload_issuer["spec"]["ca"]["secretName"]
    )
    assert workload_ca["metadata"]["namespace"] == "cert-manager"
    assert workload_ca["spec"]["issuerRef"] == {"name": "cluster-internal-ca", "kind": "ClusterIssuer"}
    assert find_resource(docs, "Bundle", "agentplane-workload-ca-bundle")["spec"]["sources"] == [
        {"secret": {"name": workload_ca["spec"]["secretName"], "key": "tls.crt"}}
    ]
    trust_bundle = find_resource(docs, "Bundle", "cluster-internal-ca-bundle")
    root = find_resource(docs, "Certificate", "test-runner-root")
    assert trust_bundle["spec"]["sources"] == [{"secret": {"name": root["spec"]["secretName"], "key": "ca.crt"}}]
    assert trust_bundle["spec"]["target"]["namespaceSelector"]["matchLabels"] == {
        "kubernetes.io/metadata.name": fixture.namespace
    }
    app_pod = find_resource(docs, "Deployment", "app")["spec"]["template"]["spec"]
    app_container = app_pod["containers"][0]
    assert app_container["startupProbe"]["httpGet"]["path"] == "/healthz"
    actions_settings = mounted_settings.actions(docs)
    assert actions_settings["connection_delegation_service"] == MCP_EDGE_URI
    assert actions_settings["rpc"]["spiffe"]["ca_file"] == workload_tls.TRUST_BUNDLE_FILE
    for workload in ("actions", "github-observer", "history-service", "controlplane", "llm-ingress"):
        pod = find_resource(docs, "Deployment", workload)["spec"]["template"]["spec"]
        container = pod["containers"][0]
        probes = (
            ("readinessProbe", "livenessProbe") if workload == "llm-ingress" else ("readinessProbe", "startupProbe")
        )
        for probe in probes:
            if workload == "llm-ingress" and probe == "livenessProbe":
                assert container[probe]["tcpSocket"]["port"] == llm_ingress.service(NAMESPACE).pod_port
                assert container[probe]["initialDelaySeconds"] == 20
                assert container[probe]["periodSeconds"] == 30
                assert container[probe]["timeoutSeconds"] == 5
                continue
            command = container[probe]["exec"]["command"]
            assert command[:2] == ["/healthprobe", "--target"]
            assert "--ca-file" in command
            assert "--server-uri" in command
            assert "--skip-verify" not in command
    egress_proxy = find_resource(docs, "Deployment", "egress")["spec"]["template"]["spec"]["containers"][0]
    assert "127.0.0.1:8081" in egress_proxy["readinessProbe"]["exec"]["command"]
    edge_pod = find_resource(docs, "Deployment", "mcp-edge")["spec"]["template"]["spec"]
    assert not edge_pod.get("initContainers")
    edge_container = edge_pod["containers"][0]
    edge_service_ports = {port["port"] for port in find_resource(docs, "Service", "mcp-edge")["spec"]["ports"]}
    assert 8080 not in edge_service_ports
    assert {8081, 8443} <= edge_service_ports
    edge_container_ports = {port["containerPort"] for port in edge_container["ports"]}
    assert edge_container_ports == {8081, 8443}
    assert edge_container["readinessProbe"]["httpGet"]["path"] == "/readyz"
    assert edge_container["readinessProbe"]["httpGet"]["port"] == 8081
    assert edge_container["livenessProbe"]["httpGet"]["path"] == "/healthz"
    assert edge_container["startupProbe"]["httpGet"]["path"] == "/healthz"
    edge_config = mounted_settings.mcp_edge(docs)
    assert edge_config["http_port"] == 8081
    assert edge_config["actions_target"] == (fixture_chart.ACTIONS_SERVICE.authority)
    assert edge_config["actions_tls"] == {
        "ca_file": "/run/agentplane/workload-trust/ca-certificates.crt",
        "server_uri": ACTIONS_URI,
        "cert_file": "/run/agentplane/workload-tls/tls.crt",
        "key_file": "/run/agentplane/workload-tls/tls.key",
        "client_uri": MCP_EDGE_URI,
    }
    app_settings = mounted_settings.app(docs)
    assert AnyHttpUrl(app_settings["connection_service_url"]) == AnyHttpUrl(
        f"https://{fixture_chart.MCP_EDGE_SERVICE.authority}"
    )
    edge_database_env_name = mcp_edge.DATABASE_URL_ENV
    edge_database_env = {entry["name"]: entry for entry in edge_container["env"]}[edge_database_env_name]
    assert edge_database_env["valueFrom"]["secretKeyRef"]["name"] == "postgres-mcp-edge"
    edge_settings_env = {
        entry["name"] for entry in edge_container["env"] if entry["name"].startswith("AGENTPLANE_MCP_EDGE_")
    }
    assert edge_settings_env == {mcp_edge.CONFIG_FILE_ENV, mcp_edge.DATABASE_URL_ENV}
    egress_pod = find_resource(docs, "Deployment", "egress")["spec"]["template"]["spec"]
    proxy = next(container for container in egress_pod["containers"] if container["name"] == "proxy")
    egress_config = mounted_settings.egress(docs)
    assert egress_config["forward"]["listen_address"] == "0.0.0.0:8888"
    assert egress_config["rules_namespace"] == NAMESPACE
    assert "resolve_workloads_via_policy_service" not in egress_config
    assert egress_config["policy_service"]["tls"]["client_uri"] == EGRESS_PROXY_URI
    proxy_env = {entry["name"]: entry for entry in proxy["env"]}
    assert {name for name in proxy_env if name.startswith("AGENTPLANE_EGRESS_")} == {CONFIG_FILE_ENV, DATABASE_URL_ENV}
    assert proxy_env[DATABASE_URL_ENV]["valueFrom"]["secretKeyRef"] == {"name": "postgres-egress", "key": "uri"}
    proxy_certificate = find_resource(docs, "Certificate", "agentplane-egress-proxy")["spec"]
    assert proxy_certificate["uris"] == ["spiffe://agentplane/egress-proxy"]
    assert proxy_certificate["dnsNames"] == [f"egress-admin.{NAMESPACE}.svc.cluster.local"]
    assert proxy_certificate["secretName"] == "agentplane-egress-proxy-tls"
    assert proxy_certificate["issuerRef"] == {"name": "agentplane-workload", "kind": "ClusterIssuer"}
    assert any(mount["name"] == "svid" for mount in proxy["volumeMounts"])
    assert egress_config["admin_grpc_service_callers"] == [APP_URI]
    proxy_env = {entry["name"]: entry for entry in proxy["env"]}
    assert proxy_env["PGSSLMODE"]["value"] == "disable"
    for workload in ("history-service", "github-observer"):
        pod_spec = find_resource(docs, "Deployment", workload)["spec"]["template"]["spec"]
        for container in pod_spec["containers"]:
            sslmode = {entry["name"]: entry.get("value") for entry in container.get("env", [])}.get("PGSSLMODE")
            assert sslmode == "disable", (workload, container["name"])

    sessions = find_resource(docs, "Deployment", "controlplane")
    pod = sessions["spec"]["template"]["spec"]
    container = pod["containers"][0]
    database_env = next(
        entry for entry in container["env"] if entry["name"] == "AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL"
    )
    assert database_env["valueFrom"]["secretKeyRef"]["name"] == "postgres-session-dispatcher"
    sessions_env = {entry["name"]: entry for entry in container["env"]}
    assert "AGENTPLANE_SESSIONS_CONFIG_FILE" in sessions_env
    sessions_config = mounted_settings.sessions(docs)
    assert sessions_config["identity_claims"] == "enabled"
    assert sessions_config["identity_claim_sync_interval"] == sessions_config["identity_claim_timeout"] == "5s"
    sessions_tls_mount = one(
        mount for mount in container["volumeMounts"] if mount["name"] == "controlplane-client-workload-tls"
    )
    sessions_tls_path = PurePosixPath(sessions_tls_mount["mountPath"])
    assert sessions_config["gateway_tls"] == {
        "ca_file": workload_tls.TRUST_BUNDLE_FILE,
        "server_uri": RUNTIME_PROXY_URI,
        "cert_file": str(sessions_tls_path / "tls.crt"),
        "key_file": str(sessions_tls_path / "tls.key"),
        "client_uri": SESSIONS_URI,
    }
    assert not any(key.startswith("environment_") for key in sessions_config)
    assert sessions_config["rpc"]["listen_address"] == "0.0.0.0:8080"
    assert sessions_config["rpc"]["tls"] == {
        "cert_file": "/run/agentplane/workload-tls/tls.crt",
        "key_file": "/run/agentplane/workload-tls/tls.key",
    }
    assert sessions_config["rpc"]["spiffe"] == {"ca_file": workload_tls.TRUST_BUNDLE_FILE}
    assert "runner_security" not in sessions_config
    app_certificate = find_resource(docs, "Certificate", "app-workload")["spec"]
    environments = mounted_settings.environments(docs)
    assert set(app_certificate["uris"]) <= set(environments["environment_service"]["wake_service_callers"])

    sessions_pod_labels = sessions["spec"]["template"]["metadata"]["labels"]
    sessions_listener_ports = {port["name"]: port["containerPort"] for port in container["ports"]}
    assert sessions_listener_ports["grpc"] == 8080
    dispatcher = find_resource(docs, "Service", "controlplane")
    assert dispatcher["spec"]["selector"]
    assert dispatcher["spec"]["selector"].items() <= sessions_pod_labels.items()
    assert all(port["targetPort"] == sessions_listener_ports[port["name"]] for port in dispatcher["spec"]["ports"])
    assert "workload" not in sessions_listener_ports

    dispatcher_port = next(port["port"] for port in dispatcher["spec"]["ports"] if port["name"] == "grpc")
    endpoint = f"{dispatcher['metadata']['name']}.{NAMESPACE}.svc.cluster.local:{dispatcher_port}"
    app_config = mounted_settings.app(docs)
    assert app_config["session_dispatcher_target"] == endpoint
    assert app_config["session_dispatcher_tls"]["server_uri"] == SESSION_DISPATCHER_URI
    app_container = find_resource(docs, "Deployment", "app")["spec"]["template"]["spec"]["containers"][0]
    assert app_container.get("args", []) == []
    app_env = {entry["name"]: entry for entry in app_container["env"]}
    assert app_env["AGENTPLANE_CONFIG_FILE"]["value"]
    assert {name for name in app_env if name.startswith("AGENTPLANE_")} == {
        "AGENTPLANE_CONFIG_FILE",
        "AGENTPLANE_DATABASE_URL",
        "AGENTPLANE_OIDC_CLIENT_ID",
        "AGENTPLANE_OIDC_CLIENT_SECRET",
        "AGENTPLANE_OIDC_SESSION_SECRET",
    }
    observer = mounted_settings.github_observer(docs)
    assert "resolve_workloads_via_policy_service" not in observer
    assert not any(
        obj["kind"] in {"Role", "RoleBinding"} and obj["metadata"]["name"] == "github-observer" for obj in docs
    )
    assert observer["session_dispatcher"]["target"] == endpoint
    assert observer["session_dispatcher"]["tls"]["server_uri"] == SESSION_DISPATCHER_URI
    actions_config = mounted_settings.actions(docs)
    assert actions_config["subscription_dispatcher"]["target"] == endpoint
    assert actions_config["subscription_dispatcher"]["tls"]["server_uri"] == SESSION_DISPATCHER_URI
    sessions_endpoint = actions_config["grpc_endpoints"][
        actions_config["action_groups"]["sessions"]["executor"]["endpoint"]
    ]
    assert sessions_endpoint["target"] == endpoint
    assert sessions_endpoint["tls"]["server_uri"] == SESSION_DISPATCHER_URI
    assert "resolve_workloads_via_policy_service" not in sessions_config
    policy_config = mounted_settings.policy_controller(docs)
    assert policy_config["workload_reader_scopes"][SESSIONS_URI] == {"namespaces": [NAMESPACE]}
    pod_setup = _pod_setup(docs)
    runner_sidecar = pod_setup["initContainers"]
    assert len(runner_sidecar) == 1
    assert runner_sidecar[0]["name"] == "egress-sidecar"
    assert runner_sidecar[0]["restartPolicy"] == "Always"
    sidecar_settings = config_map_yaml(docs, f"{environment_pod.NAME}-egress-sidecar-postgres", "settings.yaml")
    platform_routes = sidecar_settings["platform_routes"]
    routes = platform_routes["routes"]
    telemetry_route = routes["telemetry"]
    pod_listener = _host_port(platform_routes["listen_address"])
    assert pod_listener[0] == "127.0.0.1"
    assert len(routes["telemetry"]["service_prefixes"]) == 3
    runner_config = json.loads(
        find_resource(docs, "ConfigMap", f"{environment_pod.NAME}-config")["data"]["environment-runtime.json"]
    )
    assert _host_port(runner_config["model_config_target"]) == pod_listener
    history = history_service.service(fixture.namespace)
    assert runner_config["ingress"]["target"] == history.authority
    assert runner_config["ingress"]["svid"] == {
        "server_uri": HISTORY_SERVICE_URI,
        "proxy_address": sidecar_settings["listen_address"],
    }
    runtime = next(container for container in pod_setup["containers"] if container["name"] == "environment-runtime")
    runtime_env = {entry["name"]: entry["value"] for entry in runtime["env"] if "value" in entry}
    assert _host_port(runtime_env["OTEL_EXPORTER_OTLP_ENDPOINT"]) == pod_listener
    assert runtime_env.get("OTEL_SDK_DISABLED") != "true"
    sidecar_env = {entry["name"]: entry["value"] for entry in runner_sidecar[0]["env"] if "value" in entry}
    assert sidecar_env["OTEL_EXPORTER_OTLP_ENDPOINT"] == f"http://{telemetry_route['upstream']}"
    assert sidecar_env.get("OTEL_SDK_DISABLED") != "true"
    assert telemetry_route["upstream"] == "alloy.monitoring.svc.cluster.local:4317"
    rules_route = routes["egress-rules"]
    assert rules_route["transport"] == {"tls_connect": {"server_uri": "spiffe://agentplane/egress-proxy"}}
    assert rules_route["upstream"] in egress_config["tls_passthrough_targets"]
    services = json.loads(runtime_env[exposed_services.RPC_SERVICES_ENV])["services"]
    assert _host_port(one(entry["url"] for entry in services if entry["name"] == "egress_rules")) == pod_listener
    assert "AGENTPLANE_EGRESS_GRPC_CREDENTIAL" not in runtime_env
    for name in ("sandbox", "sandbox-build"):
        pod_template = find_resource(docs, "PodTemplate", name)
        command_pod = pod_template["template"]["spec"]
        assert command_pod["automountServiceAccountToken"] is False
        assert not command_pod.get("initContainers")
        workload = command_pod["containers"][0]
        sidecar = one(c for c in command_pod["containers"] if c["name"] == "egress-sidecar")
        projected_volumes = {v["name"] for v in command_pod["volumes"] if "projected" in v}
        assert not projected_volumes
        settings_volume = one(v for v in command_pod["volumes"] if v["name"] == "egress-sidecar-settings")
        assert settings_volume["name"] in {mount["name"] for mount in sidecar["volumeMounts"]}
        settings = config_map_yaml(docs, settings_volume["configMap"]["name"], "settings.yaml")
        transport = settings["proxy"]["transport"]
        # The Action Service mounts the box's SVID there (agentplane/action_service/sandbox/inventory.go).
        assert transport["auth"] == {
            "cert_file": "/run/agentplane/workload-svid/tls.crt",
            "key_file": "/run/agentplane/workload-svid/tls.key",
        }
        assert "tls_connect" in settings["platform_routes"]["routes"]["egress-rules"]["transport"]
        assert not any(
            source.get("serviceAccountToken", {}).get("audience") == "agentplane-egress"
            for volume in command_pod["volumes"]
            if "projected" in volume
            for source in volume["projected"]["sources"]
        )
        assert {"http_proxy", "https_proxy"} <= {entry["name"].lower() for entry in workload["env"]}
        assert all("secret" not in v for v in command_pod["volumes"])
    # The stack mints operator tokens with the key the App pins.
    assert fixture.operator_tokens is not None
    app_oidc = mounted_settings.app(docs)["oidc"]
    assert app_oidc["issuer"] == fixture.operator_tokens.issuer
    assert app_oidc["static_ed25519_keys"] == ["test-operator-public-key"]

    controller = mounted_settings.policy_controller(docs)
    assert "identity_store" not in controller
    assert controller["database_max_connections"] == 8
    assert controller["workload_reader_scopes"] == {
        ACTIONS_URI: {"namespaces": [NAMESPACE]},
        EGRESS_PROXY_URI: {"namespaces": [NAMESPACE]},
        SESSIONS_URI: {"namespaces": [NAMESPACE]},
        HISTORY_SERVICE_URI: {"namespaces": [NAMESPACE]},
        LLM_INGRESS_URI: {"namespaces": [NAMESPACE]},
        GITHUB_OBSERVER_URI: {"namespaces": [NAMESPACE]},
        ENVIRONMENT_CONTROLLER_URI: {"namespaces": [NAMESPACE]},
    }


def _kernel_args(fixture: rendered_fixture.RenderedFixture) -> str:
    args = _vm_setup(fixture.objects)["domain"]["firmware"]["kernelBoot"]["kernelArgs"]
    assert isinstance(args, str)
    return args


@pytest.mark.parametrize("sampled", [True, False])
def test_vm_native_profile_uses_the_manual_root_and_opt_in_sampling(
    vm_fixture: rendered_fixture.RenderedFixture, sampled: bool
) -> None:
    original_args = _kernel_args(vm_fixture)
    vm_environments.select_native_profile(vm_fixture.objects, enabled=sampled, profile_root=True)
    assert _kernel_args(vm_fixture) == original_args + (" agentplane.env.native-profile=1" if sampled else "")
    setup = find_resource(vm_fixture.objects, "ConfigMap", environment_vm.SETUP_NAME)["data"]
    root = one(volume for volume in _vm_setup(vm_fixture.objects)["volumes"] if volume["name"] == "rootdisk")
    assert setup[root["containerDisk"]["image"]].endswith("/agentplane-vm-guest-root-profile:unset")


def test_kubevirt_baseline_selects_emulation_from_the_explicit_kvm_mode(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("AGENTPLANE_K3S_REQUIRE_KVM", raising=False)
    tcg = vm_infrastructure.baseline_objects()[0]["spec"]["configuration"]["developerConfiguration"]
    assert tcg["useEmulation"] is True

    monkeypatch.setenv("AGENTPLANE_K3S_REQUIRE_KVM", "1")
    kvm = vm_infrastructure.baseline_objects()[0]["spec"]["configuration"]["developerConfiguration"]
    assert kvm["useEmulation"] is False


def test_libvirt_monitor_debug_is_opt_in_and_confined_to_test_vms(vm_fixture: rendered_fixture.RenderedFixture) -> None:
    objects = vm_fixture.objects
    original = json.loads(json.dumps(objects))
    vm_environments.select_libvirt_monitor_debug(objects, enabled=False)
    assert objects == original

    vm_environments.select_libvirt_monitor_debug(objects, enabled=True)
    for before, after in zip(original, objects, strict=True):
        if "vm.json" not in before.get("data", {}):
            assert after == before
            continue
        before_meta = json.loads(before["data"]["vm.json"])["template"].get("metadata", {})
        after_meta = json.loads(after["data"]["vm.json"])["template"]["metadata"]
        assert after_meta["labels"] == {**before_meta.get("labels", {}), "debugLogs": "true"}
        assert after_meta["annotations"] == {
            **before_meta.get("annotations", {}),
            "kubevirt.io/libvirt-log-filters": "1:qemu.qemu_monitor 3:*",
        }


def test_vm_fixture_guest_reaches_its_services_through_the_launcher_relay(
    vm_fixture: rendered_fixture.RenderedFixture,
) -> None:
    vm_spec = _vm_setup(vm_fixture.objects)
    runner_disk = next(disk for disk in vm_spec["domain"]["devices"]["disks"] if disk["name"] == "runner")
    assert runner_disk["serial"] == "agentplane-runner"  # vm.nix mounts virtio-agentplane-runner from fstab.
    interface = next(item for item in vm_spec["domain"]["devices"]["interfaces"] if item["name"] == "default")
    config_map = find_resource(vm_fixture.objects, "ConfigMap", "environment-vm-config")
    config = json.loads(config_map["data"]["environment-runtime.json"])
    relay = config_map_yaml(vm_fixture.objects, "launcher-relay-egress-sidecar-postgres", "settings.yaml")
    vm_listener = _host_port(relay["platform_routes"]["listen_address"])
    assert vm_listener[0] == "0.0.0.0"
    guest_listener = ("10.0.2.1", vm_listener[1])
    assert _host_port(config["model_config_target"]) == guest_listener
    history = history_service.service(vm_fixture.namespace)
    assert config["ingress"]["target"] == history.authority
    assert config["ingress"]["svid"]["server_uri"] == HISTORY_SERVICE_URI
    assert _host_port(config["ingress"]["svid"]["proxy_address"]) == (
        "10.0.2.1",
        _host_port(relay["listen_address"])[1],
    )
    harness_env = config["harness_environment"]["values"]
    services = json.loads(harness_env[exposed_services.RPC_SERVICES_ENV])["services"]
    service_urls = {entry["name"]: entry["url"] for entry in services}
    assert _host_port(service_urls["egress_rules"]) == guest_listener
    assert _host_port(service_urls["environments"]) == guest_listener
    sessions = session_dispatcher.sessions_service(vm_fixture.namespace)
    environment_route = relay["platform_routes"]["routes"]["environments"]
    assert environment_route["upstream"] == sessions.authority
    assert environment_route["transport"] == {"tls_connect": {"server_uri": SESSION_DISPATCHER_URI}}
    sessions_authority = sessions.authority
    assert service_urls["sessions"] == f"http://{sessions_authority}"
    assert relay["workload_routes"][sessions_authority] == {
        "upstream": sessions_authority,
        "server_uri": SESSION_DISPATCHER_URI,
    }
    vm_runtime_env = dict(line.split("=", 1) for line in config_map["data"]["environment-runtime.env"].splitlines())
    assert _host_port(vm_runtime_env["OTEL_EXPORTER_OTLP_ENDPOINT"].strip('"')) == guest_listener
    assert "AGENTPLANE_EGRESS_GRPC_CREDENTIAL" not in config["harness_environment"]["values"]
    control = config["control"]
    assert {"port": int(control["listen_address"].rsplit(":", 1)[1])} in interface["ports"]
    assert control["security"] == {
        "mtls": {
            "cert_file": "/run/agentplane/environment-runtime-tls/tls.crt",
            "key_file": "/run/agentplane/environment-runtime-tls/tls.key",
            "ca_file": "/run/agentplane/environment-runtime-trust/ca-certificates.crt",
            "client_ca_file": "/run/agentplane/environment-runtime-workload-trust/ca-certificates.crt",
        }
    }


def test_central_sampler_fixture_renders_app_ingress_executor_and_history_wiring(
    full_fixture: rendered_fixture.RenderedFixture,
) -> None:
    fixture = _filled_fixture(full_fixture)
    assert fixture.central_sampler
    assert fixture.runtime is not rendered_fixture.EnvironmentRuntime.KUBEVIRT
    docs = fixture.objects

    app_config = mounted_settings.app(docs)
    catalog = ModelCatalog.model_validate(app_config["models"])
    assert "central_sampler" not in app_config["models"]
    [selected_model] = catalog.harnesses[session_pb2.HARNESS_CENTRAL_SAMPLER]

    deployment = find_resource(docs, "Deployment", central_sampler.NAME)
    pod = deployment["spec"]["template"]["spec"]
    assert pod["serviceAccountName"] == central_sampler.NAME
    container = next(container for container in pod["containers"] if container["name"] == central_sampler.NAME)
    service = find_resource(docs, "Service", central_sampler.NAME)
    assert service["spec"]["selector"]
    assert all(
        deployment["spec"]["template"]["metadata"]["labels"][key] == value
        for key, value in service["spec"]["selector"].items()
    )
    service_ports = {port["name"]: port for port in service["spec"]["ports"]}
    container_ports = {port["name"]: port["containerPort"] for port in container["ports"]}
    assert set(service_ports) == {"grpc-tls"}
    assert service_ports["grpc-tls"]["targetPort"] == container_ports["grpc-tls"]
    assert container["startupProbe"]["grpc"]["port"] == container_ports["health"]
    database_env = next(entry for entry in container["env"] if entry["name"] == central_sampler.DATABASE_URL_ENV)
    assert database_env["valueFrom"]["secretKeyRef"]["name"] == "postgres-central-sampler"
    sampler_settings = mounted_settings.central_sampler_json(docs)
    settings = json_format.Parse(sampler_settings, config_pb2.Settings())
    assert settings.health_listen == f"0.0.0.0:{container_ports['health']}"
    assert settings.HasField("actions")
    assert settings.actions.target == fixture_chart.ACTIONS_SERVICE.authority
    assert settings.actions.HasField("tls")
    assert settings.actions.tls.cert_file == "/run/agentplane/workload-tls/tls.crt"
    assert settings.actions.tls.key_file == "/run/agentplane/workload-tls/tls.key"
    assert settings.actions.tls.ca_file == "/run/agentplane/workload-trust/ca-certificates.crt"
    action_settings = mounted_settings.actions(docs)
    assert action_settings["session_delegation_service"] == CENTRAL_SAMPLER_URI
    ingress_connection = settings.connections["llm-ingress"]
    assert ingress_connection.base_url == (f"https://{llm_ingress.service(NAMESPACE).authority}")
    assert ingress_connection.auth == config_pb2.Auth(agentplane_ingress=config_pb2.AgentplaneIngressAuth())
    assert ingress_connection.HasField("tls")
    assert str(ingress_connection.tls.ca_file) == "/run/agentplane/workload-trust/ca-certificates.crt"
    assert ingress_connection.tls.server_uri == LLM_INGRESS_URI
    assert ingress_connection.tls.client_uri == CENTRAL_SAMPLER_URI
    assert str(ingress_connection.tls.cert_file) == settings.actions.tls.cert_file
    assert str(ingress_connection.tls.key_file) == settings.actions.tls.key_file
    model = settings.models[selected_model]
    assert model.connection == "llm-ingress"
    assert model.provider_model == selected_model
    assert model.api == "responses"
    database_uri = urlsplit(find_resource(docs, "Secret", "postgres-central-sampler")["stringData"]["uri"])
    assert database_uri.username == "central_sampler"
    assert database_uri.path == "/central_sampler"
    assert database_uri.hostname == f"{fixture_database.SERVICE}.{NAMESPACE}.svc"

    llm_pod = find_resource(docs, "Deployment", "llm-ingress")["spec"]["template"]["spec"]
    llm_container = llm_pod["containers"][0]
    llm_env = {entry["name"]: entry for entry in llm_container["env"]}
    assert {name for name in llm_env if name.startswith("AGENTPLANE_LLM_INGRESS_")} == {
        llm_ingress.CONFIG_FILE_ENV,
        llm_ingress.LITELLM_KEY_ENV,
    }
    assert llm_env[llm_ingress.LITELLM_KEY_ENV]["valueFrom"]["secretKeyRef"]["key"] == "api-key"
    llm_config = mounted_settings.llm_ingress(docs)
    assert llm_config["allowed_service_account_namespaces"] == [NAMESPACE]
    assert llm_config["central_sampler_services"] == [CENTRAL_SAMPLER_URI]
    assert llm_config["rpc"]["spiffe"]["ca_file"] == workload_tls.TRUST_BUNDLE_FILE
    assert AnyHttpUrl(llm_config["litellm_url"]) == AnyHttpUrl(_TEST_LOCAL_MODEL.url)
    assert "log_levels" not in llm_config
    assert "litellm_key" not in llm_config
    assert "kubeconfig" not in llm_config
    assert "resolve_workloads_via_policy_service" not in llm_config
    gateway_config = mounted_settings.sessions(docs)
    assert gateway_config["gateway_target"].startswith("runtime-gateway.")
    assert not settings.HasField("gateway")
    assert settings.identity_executor.target == session_dispatcher.sessions_service(NAMESPACE).authority
    assert settings.identity_executor.tls.server_uri == SESSION_DISPATCHER_URI
    assert settings.identity_executor.tls.client_uri == CENTRAL_SAMPLER_URI
    sampler_target = gateway_config["central_sampler"]
    assert sampler_target["target"] == central_sampler.service(NAMESPACE).authority
    assert sampler_target["tls"]["server_uri"] == CENTRAL_SAMPLER_URI
    assert sampler_target["tls"]["client_uri"] == SESSIONS_URI
    for field in ("cert_file", "key_file", "ca_file"):
        assert sampler_target["tls"][field] == gateway_config["gateway_tls"][field]
    sampler_certificate = find_resource(docs, "Certificate", f"{central_sampler.NAME}-workload")["spec"]
    controller = mounted_settings.environments(docs)
    assert sampler_certificate["uris"] == [CENTRAL_SAMPLER_URI]
    proxy = controller["environment_service"]["runtime_proxy"]
    assert not proxy.get("session_callers")
    assert not proxy.get("executor_callers")
    grant = proxy["identity_executor"]["service_delegation"]
    assert grant["actors"] == [{"spiffe_id": CENTRAL_SAMPLER_URI}]
    assert "/agentplane.executor.Executor/OpenSession" in grant["methods"]
    gateway = find_resource(docs, "Deployment", "runtime-gateway")
    assert gateway["spec"]["replicas"] == 1
    history_config = mounted_settings.history(docs)
    assert history_config["migration_timeout"] == "600s"
    assert history_config["fold_concurrency"] == 4
    assert history_config["native_frame_read_batch_size"] == 200
    assert "database_url" not in history_config
    assert "log_levels" not in history_config
    assert sampler_certificate["uris"] == [history_config["ingress"]["sampler_service_actor"]]
    history_pod = find_resource(docs, "Deployment", "history-service")["spec"]["template"]["spec"]
    history_container = history_pod["containers"][0]
    history_env = {entry["name"]: entry for entry in history_container["env"]}
    assert history_env["AGENTPLANE_HISTORY_SERVICE_CONFIG_FILE"]["value"] == (
        "/etc/agentplane-history-service/config.yaml"
    )
    history_database_env = history_env["AGENTPLANE_HISTORY_SERVICE_DATABASE_URL"]
    assert history_database_env["valueFrom"]["secretKeyRef"]["name"] == "postgres-sandbox-service"


@pytest.mark.parametrize(
    ("location", "central_enabled"),
    [
        ("K3S_CENTRAL_NATIVE_FIXTURE_RLOCATION", True),
        ("K3S_POD_NATIVE_FIXTURE_RLOCATION", False),
        ("K3S_VM_NATIVE_FIXTURE_RLOCATION", False),
    ],
)
def test_native_recovery_profile_uses_service_caller_without_app(
    runfiles: Runfiles, location: str, central_enabled: bool
) -> None:
    fixture = _read_fixture(runfiles, location)
    assert fixture.central_sampler is central_enabled
    assert fixture.app_origin is None
    assert fixture.operator_tokens is None
    assert fixture.browser_services == []
    docs = fixture.objects
    deployments = {doc["metadata"]["name"] for doc in docs if doc["kind"] == "Deployment"}
    assert {"controlplane", "history-service"} <= deployments
    assert "github-observer" not in deployments
    assert ("central-sampler" in deployments) is central_enabled
    assert not {"app", "dex", "mcp-edge"} & deployments
    assert not any(doc["metadata"]["name"] in {"postgres-app", "agentplane-oidc", "app-config"} for doc in docs)
    native = fixture_chart.NATIVE_TEST_CLIENT
    pod = find_resource(docs, "Deployment", native)["spec"]["template"]["spec"]
    assert pod["serviceAccountName"] == native
    assert pod["automountServiceAccountToken"] is False
    certificate = find_resource(docs, "Certificate", "app-workload")["spec"]
    assert certificate["uris"] == ["spiffe://agentplane/app"]
    assert any(volume.get("secret", {}).get("secretName") == certificate["secretName"] for volume in pod["volumes"])
    gateway = mounted_settings.sessions(docs)
    controller = mounted_settings.environments(docs)
    assert "dispatcher_service_callers" not in gateway
    dispatcher_callers = gateway["service_caller_methods"]["callers"]
    assert set(dispatcher_callers) == {*certificate["uris"], GITHUB_OBSERVER_URI}
    prefix = "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/"
    common = set(dispatcher_callers[GITHUB_OBSERVER_URI]["methods"])
    app = set(dispatcher_callers[one(certificate["uris"])]["methods"])
    assert len(common) == 28
    assert all(method.startswith(prefix) for method in common)
    assert {prefix + "CreateSession", prefix + "AppendMailboxEvent", prefix + "WatchSessions"} <= common
    assert common < app
    assert app - common == {
        prefix + name
        for name in (
            "ArchiveHistoricalSession",
            "ArchiveSession",
            "CloseSession",
            "ReopenSession",
            "SetupThreadSubscription",
            "UnarchiveHistoricalSession",
            "UnarchiveSession",
            "WatchHistoricalSessions",
        )
    }
    callers = controller["environment_service"]["service_caller_methods"]["callers"]
    assert (
        "/agentplane.environments.v1.EnvironmentService/ListEnvironments"
        in callers[one(certificate["uris"])]["methods"]
    )
    proxy_readers = set(controller["environment_service"]["runtime_proxy"]["readers"])
    assert set(certificate["uris"]).isdisjoint(proxy_readers)
    runtime_proxy_test_reader = find_resource(docs, "Certificate", fixture_chart.RUNTIME_PROXY_TEST_READER_CERTIFICATE)[
        "spec"
    ]
    assert runtime_proxy_test_reader["uris"] == [fixture_chart.RUNTIME_PROXY_TEST_READER_URI]
    assert proxy_readers == set(runtime_proxy_test_reader["uris"])
    assert not any(
        doc["kind"] == "Certificate" and doc["metadata"]["name"] == "github-observer-workload" for doc in docs
    )
    assert "github_observer" not in mounted_settings.actions(docs)
    history = mounted_settings.history(docs)
    history_readers = history["service_caller_methods"]["callers"]
    assert "reader_service_callers" not in history
    assert set(certificate["uris"]) == set(history_readers)
    assert (
        "/agentplane.history_service.HistoryService/GetSessionSummary"
        in history_readers[one(certificate["uris"])]["methods"]
    )
    assert "resolve_workloads_via_policy_service" not in history
    history_pod = find_resource(docs, "Deployment", "history-service")["spec"]["template"]["spec"]
    assert history_pod["automountServiceAccountToken"] is False
    _, bootstrap = _postgres_bootstrap(docs)
    assert "CREATE ROLE app " not in bootstrap
    assert "CREATE ROLE notifications " not in bootstrap


if __name__ == "__main__":
    pytest_bazel.main()
