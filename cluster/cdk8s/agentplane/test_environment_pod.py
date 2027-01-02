"""The Environment Pod setup: shared execution paths, the Codex executor, sidecar tokens and routes."""

from __future__ import annotations

import json
from dataclasses import replace
from typing import Any, cast

import pytest
import pytest_bazel
from cdk8s import Chart
from cdk8s_plus_34 import ConfigMap
from google.protobuf import duration_pb2
from more_itertools import one

from agentplane.egress.platform_routes import PLATFORM_ROUTES_PORT
from agentplane.egress.sidecar_config import POSTGRES_LISTEN_PORT
from agentplane.env import config_pb2
from agentplane.env.config import CONFIG_FILE, LAUNCH_FILE
from agentplane.net.peertls.config import DOCS_URI, LLM_INGRESS_URI
from cluster.cdk8s import piraeus_storage
from cluster.cdk8s.agentplane import environment_vm, exposed_services, llm_ingress, staging, workload_pod
from cluster.cdk8s.agentplane.codex_config import PRODUCTION_CONFIG
from cluster.cdk8s.agentplane.environment_pod import NAME, POD_SETUP_NAME, PodSetup
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.pod_policy import workload_kind
from cluster.cdk8s.testing.manifests import config_map_yaml, find_resource


@pytest.fixture(scope="module")
def staging_runner_pod(staging_manifests: list[dict[str, Any]]) -> dict[str, Any]:
    setup = find_resource(staging_manifests, "ConfigMap", POD_SETUP_NAME)["data"]
    return cast(dict[str, Any], json.loads(setup["pod.json"])["spec"])


def _runner_configuration(docs: list[dict[str, Any]], pod: dict[str, Any]) -> dict[str, Any]:
    volume = one(volume for volume in pod["volumes"] if volume["name"] == "environment-runtime-config")
    config_map = find_resource(docs, "ConfigMap", volume["configMap"]["name"])
    return cast(dict[str, Any], json.loads(config_map["data"]["environment-runtime.json"]))


def _setup_pod(chart: Chart) -> dict[str, Any]:
    setup = one(
        construct
        for construct in chart.node.find_all()
        if isinstance(construct, ConfigMap) and construct.name == POD_SETUP_NAME
    )
    return cast(dict[str, Any], json.loads(setup.data["pod.json"])["spec"])


def test_harnesses_inherit_runtime_timezone(
    staging_manifests: list[dict[str, Any]], staging_runner_pod: dict[str, Any]
) -> None:
    pod = staging_runner_pod
    workload = one(container for container in pod["containers"] if container["name"] == "environment-runtime")
    workload_environment = {item["name"] for item in workload["env"]}
    inherited_environment = set(_runner_configuration(staging_manifests, pod)["harness_environment"]["inherit"])

    assert "TZ" in workload_environment & inherited_environment
    assert "TZDIR" in inherited_environment


def test_process_commands_get_pod_network_and_paths(
    staging_manifests: list[dict[str, Any]], staging_runner_pod: dict[str, Any]
) -> None:
    config = _runner_configuration(staging_manifests, staging_runner_pod)
    process = config["process_environment"]
    inherited = set(process["inherit"])
    assert {"PATH", "TZDIR"} <= inherited
    runtime = one(
        container for container in staging_runner_pod["containers"] if container["name"] == "environment-runtime"
    )
    supplied = {item["name"] for item in runtime["env"] if item.get("value")}
    assert {"TZ", "HTTPS_PROXY", "NO_PROXY", "SSL_CERT_FILE"} <= inherited & supplied


def test_pod_setup_leaves_storage_and_secrets_to_the_launch(staging_manifests: list[dict[str, Any]]) -> None:
    data = find_resource(staging_manifests, "ConfigMap", POD_SETUP_NAME)["data"]
    pod = json.loads(data["pod.json"])["spec"]
    containers = [*pod["containers"], *pod["initContainers"]]

    # Any Environment may get this Pod, so it holds no Secret; a launch adds those it is granted.
    assert not [volume["name"] for volume in pod["volumes"] if "secret" in volume]
    declared = {volume["name"] for volume in pod["volumes"]}
    mounted = {mount["name"] for container in containers for mount in container["volumeMounts"]}
    assert mounted - declared == {"state", "workspace"}
    images = {container["image"] for container in containers}
    images |= {volume["image"]["reference"] for volume in pod["volumes"] if "image" in volume}
    assert images == data.keys() - {"pod.json"}


def test_vm_setup_leaves_storage_to_the_launch(staging_manifests: list[dict[str, Any]]) -> None:
    data = find_resource(staging_manifests, "ConfigMap", environment_vm.SETUP_NAME)["data"]
    vm = json.loads(data["vm.json"])["template"]["spec"]

    assert not [volume["name"] for volume in vm["volumes"] if "secret" in volume]
    declared = {volume["name"] for volume in vm["volumes"]}
    assert {disk["name"] for disk in vm["domain"]["devices"]["disks"]} - declared == {"workspace"}
    images = {volume["containerDisk"]["image"] for volume in vm["volumes"] if "containerDisk" in volume}
    assert images == data.keys() - {"vm.json"}


def test_staging_delete_reclaim_pools_have_a_byte_ceiling(staging_manifests: list[dict[str, Any]]) -> None:
    delete_classes = {name for name, (_, reclaim) in piraeus_storage.LOCAL_CLASSES.items() if reclaim == "Delete"}
    pools = [
        doc
        for doc in staging_manifests
        if workload_kind(doc) == ("agentplane.m.allegedly.works", "StoragePool")
        and doc["spec"]["forProvider"]["kubernetes"]["storageClass"] in delete_classes
    ]
    assert pools, "staging must declare a StoragePool on a Delete reclaim class"
    for pool in pools:
        assert "ceilingBytes" in pool["spec"]["forProvider"], pool["metadata"]["name"]


def test_claude_ai_has_two_distinct_retained_volumes(staging_manifests: list[dict[str, Any]]) -> None:
    names = {"claude-ai-workspace", "claude-ai-harness-store"}
    pair = {
        doc["metadata"]["name"]: doc["spec"]["forProvider"]
        for doc in staging_manifests
        if workload_kind(doc) == ("agentplane.m.allegedly.works", "Volume")
        and doc["metadata"]["name"] in names
        and doc["metadata"]["namespace"] == staging.ENV.namespace
    }
    assert set(pair) == names
    workspace, harness = pair["claude-ai-workspace"], pair["claude-ai-harness-store"]
    assert workspace["uid"] != harness["uid"]
    assert {workspace["purpose"], harness["purpose"]} == {"Workspace", "HarnessStore"}
    assert workspace["identityUid"] == harness["identityUid"]
    assert workspace["poolUid"] == harness["poolUid"]


def test_runner_pod_gives_codex_a_private_executor_with_shared_paths(
    staging_manifests: list[dict[str, Any]], staging_runner_pod: dict[str, Any]
) -> None:
    pod = staging_runner_pod
    containers = {container["name"]: container for container in pod["containers"]}
    runner = containers["environment-runtime"]
    executor = containers["codex-executor"]

    assert pod["shareProcessNamespace"] is False
    assert pod["securityContext"]["runAsUser"] == pod["securityContext"]["runAsGroup"] == 1000
    assert executor["securityContext"] == runner["securityContext"]
    assert [container["name"] for container in pod["containers"]] == ["environment-runtime", "codex-executor"]
    assert [container["name"] for container in pod["initContainers"]] == ["egress-sidecar"]
    assert pod["initContainers"][0]["restartPolicy"] == "Always"
    assert runner["command"] == ["/run/agentplane/environment/bin/agentplane-environment-runtime"]
    assert runner["args"] == ["--config", CONFIG_FILE, "--launch-file", LAUNCH_FILE]
    config = _runner_configuration(staging_manifests, pod)
    assert config["environment"]["supervision"] == "pid1"
    assert config["environment"]["executor"]["shell"] == {"name": "bash", "path": "/bin/bash"}
    assert config["environment"]["executor"]["placement"] == "direct"
    assert executor["command"] == ["/run/agentplane/environment/bin/agentplane-execution-service"]
    args = executor["args"]
    assert args[0] == "companion"
    assert args[args.index("--socket") + 1] == config["environment"]["executor"]["owner"]["companion"]["socket"]
    assert args[args.index("--listen") + 1] == config["environment"]["executor"]["url"]
    assert args[args.index("--binary") + 1] == "/run/agentplane/environment/bin/agentplane-execution-service"
    health_port = int(args[args.index("--health-listen") + 1].removeprefix(":"))
    for probe in ("livenessProbe", "readinessProbe"):
        assert executor[probe]["httpGet"] == {"path": "/healthz", "port": health_port}
    assert executor["image"] == runner["image"]
    assert runner["workingDir"] == "/state"
    assert executor["workingDir"] == "/state/workspaces"

    runner_mounts = {mount["mountPath"]: mount["name"] for mount in runner["volumeMounts"]}
    executor_mounts = {mount["mountPath"]: mount["name"] for mount in executor["volumeMounts"]}
    # Runtime and harness state (journals, CODEX_HOME, Claude config) stays out of reach of commands.
    assert runner_mounts["/state"] == "state"
    assert "/runtime" not in runner_mounts
    assert {"state", "runtime"}.isdisjoint(executor_mounts.values())
    for path in (
        "/state/workspaces",
        "/run/agentplane/environment",
        "/home/runner",
        "/tmp",
        "/run/agentplane/executor",
        "/etc/ssl/certs/ca-certificates.crt",
        "/run/agentplane/trust/ca-certificates.crt",
        "/run/agentplane/trust/ca-certificates.p12",
    ):
        assert runner_mounts[path] == executor_mounts[path]
    volumes = {volume["name"]: volume for volume in pod["volumes"]}
    assert pod["automountServiceAccountToken"] is False
    assert all(
        "serviceAccountToken" not in source
        for volume in volumes.values()
        for source in volume.get("projected", {}).get("sources", [])
    ), "command box workloads must not receive a ServiceAccount token projection"
    for path in ("/home/runner", "/tmp", "/run/agentplane/executor"):
        assert "emptyDir" in volumes[runner_mounts[path]]

    executor_mount_names = set(executor_mounts.values())
    # The runner's own config and the sidecar's token are its alone.
    assert executor_mount_names.isdisjoint({"egress-token", "environment-runtime-config"})
    executor_env = {variable["name"]: variable["value"] for variable in executor["env"]}
    runner_env = {variable["name"]: variable["value"] for variable in runner["env"]}
    for name in (*workload_pod.PROXY_VAR_NAMES, *workload_pod.NO_PROXY_VAR_NAMES, *workload_pod.CA_BUNDLE_VAR_NAMES):
        assert executor_env[name] == runner_env[name]
    assert "KUBECONFIG" not in executor_env | runner_env
    assert "/run/agentplane/config/kubeconfig" not in executor_mounts.keys() | runner_mounts.keys()
    assert {"ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "LITELLM_URL"}.isdisjoint(executor_env)


def test_runtime_resources_can_be_overridden_and_the_launch_sizes_the_executor(scratch_chart: Chart) -> None:
    PodSetup(
        scratch_chart,
        "pod-setup",
        staging.ENV,
        image="example.invalid/runner",
        environment_runtime_resources=container_resources(
            cpu="17m", memory="127Mi", cpu_limit="31m", memory_limit="251Mi"
        ),
        codex_config_values=PRODUCTION_CONFIG,
    )
    containers = {container["name"]: container for container in _setup_pod(scratch_chart)["containers"]}
    assert containers["environment-runtime"]["resources"]["requests"] == {"cpu": "17m", "memory": "127Mi"}
    assert containers["environment-runtime"]["resources"]["limits"] == {"cpu": "31m", "memory": "251Mi"}
    assert "resources" not in containers["codex-executor"]


def test_environment_can_keep_codex_execution_inside_the_runner(scratch_chart: Chart) -> None:
    PodSetup(
        scratch_chart,
        "pod-setup",
        replace(staging.ENV, isolated_codex_executor=False),
        image="example.invalid/runner",
        codex_config_values=PRODUCTION_CONFIG,
    )
    pod = _setup_pod(scratch_chart)
    containers = {container["name"]: container for container in pod["containers"]}
    assert "codex-executor" not in containers
    assert containers["environment-runtime"]["args"] == ["--config", CONFIG_FILE, "--launch-file", LAUNCH_FILE]
    assert {"home", "tmp", "codex-executor"}.isdisjoint({volume["name"] for volume in pod["volumes"]})


def test_runtime_overrides_reach_the_runner_container(scratch_chart: Chart) -> None:
    transport = config_pb2.ExecutorTransport(native_send_timeout=duration_pb2.Duration(seconds=3))
    deadlines = config_pb2.RuntimeDeadlines(
        session_startup=duration_pb2.Duration(seconds=110),
        command_startup=duration_pb2.Duration(seconds=40),
        command_message=duration_pb2.Duration(nanos=250_000_000),
        command_fence=duration_pb2.Duration(seconds=150),
        session_watch_write_timeout=duration_pb2.Duration(seconds=7),
    )
    setup = PodSetup(
        scratch_chart,
        "pod-setup",
        replace(staging.ENV, runtime_deadlines=deadlines, pod_executor_transport=transport),
        image="example.invalid/runner",
        session_reconcile_concurrency=2048,
        codex_readiness=config_pb2.CodexReadiness(
            app_server_start_timeout=duration_pb2.Duration(seconds=70),
            app_server_initialize_timeout=duration_pb2.Duration(seconds=40),
            executor_dependency_timeout=duration_pb2.Duration(seconds=120),
        ),
        codex_config_values=PRODUCTION_CONFIG,
    )
    runtime_config = one(
        construct
        for construct in scratch_chart.node.find_all()
        if isinstance(construct, ConfigMap) and construct.name == setup.config_map_name
    ).data
    config = json.loads(runtime_config["environment-runtime.json"])

    executor = config["environment"]["executor"]
    assert executor["transport"] == {"native_send_timeout": "3s"}
    assert executor["readiness"] == {"ready_timeout": "20s", "probe_timeout": "2s", "probe_interval": "0.100s"}
    assert executor["health"] == {"failure_window": "10s", "probe_timeout": "3s"}
    assert executor["shutdown"] == {"fence_timeout": "90s", "stop_grace": "5s"}
    assert config["deadlines"] == {
        "session_startup": "110s",
        "command_startup": "40s",
        "command_message": "0.250s",
        "command_fence": "150s",
        "session_watch_write_timeout": "7s",
    }
    assert config["session_reconcile_concurrency"] == 2048
    assert config["codex_readiness"] == {
        "app_server_start_timeout": "70s",
        "app_server_initialize_timeout": "40s",
        "executor_dependency_timeout": "120s",
    }


def test_pod_setup_renders_mtls_server_listener(
    staging_manifests: list[dict[str, Any]], staging_runner_pod: dict[str, Any]
) -> None:
    pod = staging_runner_pod
    runner = one(container for container in pod["containers"] if container["name"] == "environment-runtime")
    config = _runner_configuration(staging_manifests, pod)

    port = one(runner["ports"])
    assert len(port["name"]) <= 15  # Kubernetes port names are limited to 15 characters.
    assert config["control"]["listen_address"] == f"0.0.0.0:{port['containerPort']}"
    assert "mtls" in config["control"]["security"]


def test_runner_clients_use_loopback_and_the_launcher_relay_accepts_guest_connections(
    staging_manifests: list[dict[str, Any]], staging_runner_pod: dict[str, Any]
) -> None:
    runner_name = f"{NAME}-egress-sidecar"
    launcher_name = "launcher-relay-egress-sidecar"
    runner_settings = config_map_yaml(staging_manifests, f"{runner_name}-postgres", "settings.yaml")
    launcher_settings = config_map_yaml(staging_manifests, f"{launcher_name}-postgres", "settings.yaml")
    for current in (runner_settings, launcher_settings):
        routes = current["workload_routes"]
        assert sorted(
            route.get("server_only", False) for route in routes.values() if route["server_uri"] == DOCS_URI
        ) == [
            False,  # gRPC presents the Environment's SVID.
            True,  # Legacy HTTP only verifies the server.
        ]
    assert runner_settings["listen_address"] == "127.0.0.1:3128"
    assert launcher_settings["listen_address"] == "0.0.0.0:3128"
    assert runner_settings["postgres_listen_address"] == f"127.0.0.1:{POSTGRES_LISTEN_PORT}"
    assert launcher_settings["postgres_listen_address"] == f"0.0.0.0:{POSTGRES_LISTEN_PORT}"
    sidecar_settings_volume = one(
        volume for volume in staging_runner_pod["volumes"] if volume["name"] == "egress-sidecar-settings"
    )
    assert sidecar_settings_volume["configMap"]["name"] == f"{runner_name}-postgres"
    listener = runner_settings["platform_routes"]["listen_address"]
    assert listener == f"127.0.0.1:{PLATFORM_ROUTES_PORT}"
    assert launcher_settings["platform_routes"]["listen_address"] == f"0.0.0.0:{PLATFORM_ROUTES_PORT}"
    pod = staging_runner_pod
    runner = one(container for container in pod["containers"] if container["name"] == "environment-runtime")
    env = {entry["name"]: entry.get("value") for entry in runner["env"]}
    services = json.loads(env[exposed_services.RPC_SERVICES_ENV])["services"]
    assert one(entry["url"] for entry in services if entry["name"] == "egress_rules") == f"http://{listener}"
    assert env["OTEL_EXPORTER_OTLP_ENDPOINT"] == f"http://{listener}"
    assert "AGENTPLANE_EGRESS_GRPC_CREDENTIAL" not in env
    assert _runner_configuration(staging_manifests, pod)["model_config_target"] == listener
    assert launcher_settings["proxy"]["transport"] == runner_settings["proxy"]["transport"]

    policy = find_resource(staging_manifests, "MutatingPolicy", f"{staging.ENV.namespace}-launcher-relay")
    volume_patch = one(
        m["jsonPatch"]["expression"]
        for m in policy["spec"]["mutations"]
        if "launcher-relay-egress-sidecar" in m["jsonPatch"]["expression"]
    )
    assert "egress-sidecar-settings" in volume_patch
    assert f"{launcher_name}-postgres" in volume_patch
    # The relay is copied from the runner Pod, so its mounts must name volumes that Pod has.
    pod_relay = one(c for c in pod["initContainers"] if c["name"] == "egress-sidecar")
    assert {mount["name"] for mount in pod_relay["volumeMounts"]} <= {volume["name"] for volume in pod["volumes"]}


def test_llm_sidecar_route_uses_the_svid_listener(
    staging_manifests: list[dict[str, Any]], staging_runner_pod: dict[str, Any]
) -> None:
    pod = staging_runner_pod
    settings_volume = one(volume for volume in pod["volumes"] if volume["name"] == "egress-sidecar-settings")
    settings = config_map_yaml(staging_manifests, settings_volume["configMap"]["name"], "settings.yaml")
    service = llm_ingress.service(staging.ENV.namespace)
    route = settings["workload_routes"][service.authority]
    assert route["upstream"] == service.authority
    assert route["server_uri"] == LLM_INGRESS_URI


def test_runner_tool_config_role_is_scoped_to_the_canonical_map(
    staging_manifests: list[dict[str, Any]], staging_runner_pod: dict[str, Any]
) -> None:
    find_resource(staging_manifests, "ConfigMap", "environment-tool-config")
    role = find_resource(staging_manifests, "Role", "agentplane-environment-tool-config-reader")
    assert role["rules"] == [
        {"apiGroups": [""], "resourceNames": ["environment-tool-config"], "resources": ["configmaps"], "verbs": ["get"]}
    ]

    volumes = staging_runner_pod["volumes"]
    config_maps = {volume["name"]: volume["configMap"]["name"] for volume in volumes if "configMap" in volume}
    assert config_maps["environment-runtime-config"] == f"{NAME}-config"
    assert config_maps["tool-config"] == "environment-tool-config"

    for container in [*staging_runner_pod["containers"], *staging_runner_pod.get("initContainers", [])]:
        env_names = {item["name"] for item in container.get("env", [])}
        mount_paths = {item["mountPath"] for item in container.get("volumeMounts", [])}
        assert "KUBECONFIG" not in env_names
        assert "/run/agentplane/config/kubeconfig" not in mount_paths


if __name__ == "__main__":
    pytest_bazel.main()
