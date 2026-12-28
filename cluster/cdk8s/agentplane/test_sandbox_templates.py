"""The runner templates: shared execution paths, the Codex executor, sidecar tokens and routes."""

from __future__ import annotations

import json
from dataclasses import replace
from typing import Any, cast

import pytest
import pytest_bazel
from cdk8s import Chart
from cdk8s_plus_34 import ConfigMap, k8s
from google.protobuf import duration_pb2
from more_itertools import one

from agentplane.egress.platform_routes import PLATFORM_ROUTES_PORT
from agentplane.egress.sidecar_config import POSTGRES_LISTEN_PORT
from agentplane.env import config_pb2
from agentplane.env.config import CONFIG_FILE, LAUNCH_FILE
from agentplane.net.peertls.config import LLM_INGRESS_URI
from cluster.cdk8s.agentplane import llm_ingress, sandbox_pod, staging
from cluster.cdk8s.agentplane.codex_config import PRODUCTION_CONFIG
from cluster.cdk8s.agentplane.environment_sandbox import EnvironmentSandboxTemplate
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.pod_policy import workload_kind
from cluster.cdk8s.testing.manifests import config_map_yaml, find_resource


def _templates(docs: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """Our templates that start Pods; a VM template has no `pod`."""
    return [
        doc
        for doc in docs
        if workload_kind(doc) == ("agentplane.m.allegedly.works", "EnvironmentTemplate")
        and "pod" in doc["spec"]["forProvider"]
    ]


@pytest.fixture(scope="module")
def staging_runner_pod(staging_manifests: list[dict[str, Any]]) -> dict[str, Any]:
    template = find_resource(staging_manifests, "EnvironmentTemplate", staging.POD_TEMPLATE)
    return cast(dict[str, Any], template["spec"]["forProvider"]["pod"]["spec"])


def _runner_configuration(docs: list[dict[str, Any]], pod: dict[str, Any]) -> dict[str, Any]:
    volume = one(volume for volume in pod["volumes"] if volume["name"] == "environment-runtime-config")
    config_map = find_resource(docs, "ConfigMap", volume["configMap"]["name"])
    return cast(dict[str, Any], json.loads(config_map["data"]["environment-runtime.json"]))


def _runner_pod(
    chart: Chart,
    *,
    isolated_executor: bool,
    environment_runtime_resources: k8s.ResourceRequirements | None = None,
    executor_resources: k8s.ResourceRequirements | None = None,
) -> dict[str, Any]:
    template = EnvironmentSandboxTemplate(
        chart,
        "runner-template",
        replace(staging.ENV, isolated_codex_executor=isolated_executor),
        name="test-runner",
        image="example.invalid/runner",
        environment_runtime_resources=environment_runtime_resources,
        executor_resources=executor_resources,
        codex_config_values=PRODUCTION_CONFIG,
    )
    return cast(dict[str, Any], template.spec.pod["spec"])


def test_sandbox_harnesses_inherit_runtime_timezone(staging_manifests: list[dict[str, Any]]) -> None:
    templates = _templates(staging_manifests)
    assert templates
    for template in templates:
        pod = template["spec"]["forProvider"]["pod"]["spec"]
        workload = one(container for container in pod["containers"] if container["name"] == "environment-runtime")
        workload_environment = {item["name"] for item in workload["env"]}
        config = _runner_configuration(staging_manifests, pod)
        inherited_environment = set(config["harness_environment"]["inherit"])

        assert "TZ" in workload_environment & inherited_environment
        assert "TZDIR" in inherited_environment


def test_staging_catalog_and_presets_use_rendered_templates(staging_manifests: list[dict[str, Any]]) -> None:
    rendered = {
        doc["metadata"]["name"]
        for doc in staging_manifests
        if workload_kind(doc) == ("agentplane.m.allegedly.works", "EnvironmentTemplate")
    }
    env = staging.ENV
    assert env.runtime_catalog is not None
    assert set(env.runtime_catalog.templates) == rendered
    assert env.app is not None
    assert {preset.template for preset in env.app.config.sandbox_preset_list} <= rendered


def test_operator_pools_use_uncapped_local_retain_classes(staging_manifests: list[dict[str, Any]]) -> None:
    pools = [doc for doc in staging_manifests if workload_kind(doc) == ("agentplane.m.allegedly.works", "StoragePool")]
    assert len(pools) == 2
    for pool in pools:
        assert pool["metadata"]["namespace"] == staging.ENV.namespace
    assert {pool["metadata"]["name"]: pool["spec"]["forProvider"] for pool in pools} == {
        "hdd-local": {"kubernetes": {"storageClass": "piraeus-hdd-local"}},
        "ssd-local": {"kubernetes": {"storageClass": "piraeus-ssd-local"}},
    }


def test_staging_pod_templates_offer_local_ssd_for_new_claims(staging_manifests: list[dict[str, Any]]) -> None:
    hdd = find_resource(staging_manifests, "EnvironmentTemplate", staging.POD_TEMPLATE)["spec"]["forProvider"]
    ssd = find_resource(staging_manifests, "EnvironmentTemplate", staging.SSD_POD_TEMPLATE)["spec"]["forProvider"]
    assert "runtimeVolume" not in hdd
    assert "runtimeVolume" not in ssd
    for volume in ("stateVolume", "workspaceVolume"):
        assert hdd[volume]["claim"]["storageClassName"] == "piraeus-hdd-local"
        assert ssd[volume] == {
            **hdd[volume],
            "claim": {**hdd[volume]["claim"], "storageClassName": "piraeus-ssd-local"},
        }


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
    assert config["environment"]["executor"]["implementation"] == "native"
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
    assert "transport" not in config["environment"]["executor"]
    assert "deadlines" not in config
    assert config["runtime_dir"] == "/runtime"  # Older runners still validate the path on restart.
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
    # The executor shares the BuildBuddy key, which `bbr` in a Codex shell needs; the runner's own
    # config and the sidecar's token are its alone.
    assert "buildbuddy-api-key" in executor_mount_names
    assert executor_mount_names.isdisjoint({"egress-token", "environment-runtime-config"})
    executor_env = {variable["name"]: variable["value"] for variable in executor["env"]}
    runner_env = {variable["name"]: variable["value"] for variable in runner["env"]}
    for name in (*sandbox_pod.PROXY_VAR_NAMES, *sandbox_pod.NO_PROXY_VAR_NAMES, *sandbox_pod.CA_BUNDLE_VAR_NAMES):
        assert executor_env[name] == runner_env[name]
    assert "KUBECONFIG" not in executor_env | runner_env
    assert "/run/agentplane/config/kubeconfig" not in executor_mounts.keys() | runner_mounts.keys()
    assert {"ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "LITELLM_URL"}.isdisjoint(executor_env)


def test_runner_template_can_override_executor_resources_independently(scratch_chart: Chart) -> None:
    pod = _runner_pod(
        scratch_chart,
        isolated_executor=True,
        environment_runtime_resources=container_resources(
            cpu="17m", memory="127Mi", cpu_limit="31m", memory_limit="251Mi"
        ),
        executor_resources=container_resources(cpu="43m", memory="509Mi", cpu_limit="71m", memory_limit="997Mi"),
    )
    containers = {container["name"]: container for container in pod["containers"]}
    assert containers["environment-runtime"]["resources"]["requests"] == {"cpu": "17m", "memory": "127Mi"}
    assert containers["environment-runtime"]["resources"]["limits"] == {"cpu": "31m", "memory": "251Mi"}
    assert containers["codex-executor"]["resources"]["requests"] == {"cpu": "43m", "memory": "509Mi"}
    assert containers["codex-executor"]["resources"]["limits"] == {"cpu": "71m", "memory": "997Mi"}


def test_environment_can_keep_codex_execution_inside_the_runner(scratch_chart: Chart) -> None:
    pod = _runner_pod(scratch_chart, isolated_executor=False)
    containers = {container["name"]: container for container in pod["containers"]}
    assert "codex-executor" not in containers
    assert containers["environment-runtime"]["args"] == ["--config", CONFIG_FILE, "--launch-file", LAUNCH_FILE]
    assert {"home", "tmp", "codex-executor"}.isdisjoint({volume["name"] for volume in pod["volumes"]})


def test_runtime_overrides_reach_the_runner_container(scratch_chart: Chart) -> None:
    transport = config_pb2.ExecutorTransport(
        native_send_timeout=duration_pb2.Duration(seconds=3),
        codex_send_timeout=duration_pb2.Duration(seconds=6),
        codex_dial_timeout=duration_pb2.Duration(seconds=9),
        codex_notification_queue_capacity=7,
    )
    deadlines = config_pb2.RuntimeDeadlines(
        session_startup=duration_pb2.Duration(seconds=110),
        command_startup=duration_pb2.Duration(seconds=40),
        command_message=duration_pb2.Duration(nanos=250_000_000),
        command_fence=duration_pb2.Duration(seconds=150),
        session_watch_write_timeout=duration_pb2.Duration(seconds=7),
    )
    template = EnvironmentSandboxTemplate(
        scratch_chart,
        "runner-template",
        replace(staging.ENV, runtime_deadlines=deadlines, pod_executor_transport=transport),
        name="test-runner",
        image="example.invalid/runner",
        session_reconcile_concurrency=2048,
        codex_readiness=config_pb2.CodexReadiness(
            exec_server_ready_timeout=duration_pb2.Duration(seconds=60),
            exec_server_probe_timeout=duration_pb2.Duration(seconds=5),
            exec_server_dependency_timeout=duration_pb2.Duration(seconds=120),
        ),
        codex_config_values=PRODUCTION_CONFIG,
    )
    runtime_config = one(
        construct
        for construct in scratch_chart.node.find_all()
        if isinstance(construct, ConfigMap) and construct.name == template.config_map_name
    ).data
    config = json.loads(runtime_config["environment-runtime.json"])

    assert config["environment"]["executor"]["transport"] == {
        "native_send_timeout": "3s",
        "codex_send_timeout": "6s",
        "codex_dial_timeout": "9s",
        "codex_notification_queue_capacity": 7,
    }
    assert config["deadlines"] == {
        "session_startup": "110s",
        "command_startup": "40s",
        "command_message": "0.250s",
        "command_fence": "150s",
        "session_watch_write_timeout": "7s",
    }
    assert config["session_reconcile_concurrency"] == 2048
    assert config["codex_readiness"] == {
        "exec_server_ready_timeout": "60s",
        "exec_server_probe_timeout": "5s",
        "exec_server_dependency_timeout": "120s",
    }


def test_environment_cannot_configure_resources_for_a_disabled_executor(scratch_chart: Chart) -> None:
    resources = k8s.ResourceRequirements(limits={"memory": k8s.Quantity.from_string("1Gi")})
    with pytest.raises(ValueError, match="executor_resources cannot be set"):
        _runner_pod(scratch_chart, isolated_executor=False, executor_resources=resources)


def test_runner_template_renders_mtls_server_listener(
    staging_manifests: list[dict[str, Any]], staging_runner_pod: dict[str, Any]
) -> None:
    pod = staging_runner_pod
    runner = one(container for container in pod["containers"] if container["name"] == "environment-runtime")
    config = _runner_configuration(staging_manifests, pod)

    port = one(runner["ports"])
    assert len(port["name"]) <= 15  # Kubernetes port names are limited to 15 characters.
    assert config["control"]["listen_address"] == f"0.0.0.0:{port['containerPort']}"
    assert "mtls" in config["control"]["security"]


def test_pod_template_projects_the_buildbuddy_key_to_runner_and_executor(
    staging_manifests: list[dict[str, Any]], staging_runner_pod: dict[str, Any]
) -> None:
    """The canonical key reaches the runner container and its isolated executor, and by name the harness
    children the runner spawns (agentplane/egress/docs/buildbuddy_remote_auth.md). The egress sidecar, which
    holds a Session's bearers, gets neither. The existing coding and assistant presets launch here."""
    key_copies = [
        doc
        for doc in staging_manifests
        if doc["kind"] == "ExternalSecret"
        and doc["metadata"]["name"] == "buildbuddy-api-key"
        and doc["metadata"]["namespace"] == staging.ENV.namespace
    ]
    assert len(key_copies) == 1

    pod = staging_runner_pod
    containers = {container["name"]: container for container in pod["containers"]}
    secret = next(volume for volume in pod["volumes"] if volume["name"] == "buildbuddy-api-key")
    assert secret["secret"] == {"secretName": "buildbuddy-api-key", "defaultMode": 288}
    for name in ("environment-runtime", "codex-executor"):
        mount = next(mount for mount in containers[name]["volumeMounts"] if mount["name"] == "buildbuddy-api-key")
        assert mount == {"name": "buildbuddy-api-key", "mountPath": "/run/buildbuddy", "readOnly": True}
        key_file = next(env for env in containers[name]["env"] if env["name"] == "BBR_BUILDBUDDY_API_KEY_FILE")
        assert key_file["value"] == "/run/buildbuddy/api-key"
    sidecar = one(container for container in pod["initContainers"] if container["name"] == "egress-sidecar")
    assert all(mount["name"] != "buildbuddy-api-key" for mount in sidecar["volumeMounts"])
    assert all(env["name"] != "BBR_BUILDBUDDY_API_KEY_FILE" for env in sidecar.get("env", []))
    config = _runner_configuration(staging_manifests, pod)
    assert "BBR_BUILDBUDDY_API_KEY_FILE" in config["harness_environment"]["inherit"]


def test_runner_clients_use_loopback_and_the_launcher_relay_accepts_guest_connections(
    staging_manifests: list[dict[str, Any]], staging_runner_pod: dict[str, Any]
) -> None:
    runner_name = f"{staging.POD_TEMPLATE}-egress-sidecar"
    launcher_name = "launcher-relay-egress-sidecar"
    runner_settings = config_map_yaml(staging_manifests, f"{runner_name}-postgres", "settings.yaml")
    launcher_settings = config_map_yaml(staging_manifests, f"{launcher_name}-postgres", "settings.yaml")
    for current in (runner_settings, launcher_settings):
        routes = current["workload_routes"]
        docs = next(host for host, route in routes.items() if route["server_uri"] == "spiffe://agentplane/docs")
        assert routes[docs]["server_only"] is True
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
    for key in ("AGENTPLANE_EGRESS_GRPC_URL", "OTEL_EXPORTER_OTLP_ENDPOINT"):
        assert env[key] == f"http://{listener}", key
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
    # The relay is copied from the runner template, so its mounts must name volumes the template Pod has.
    template_relay = one(c for c in pod["initContainers"] if c["name"] == "egress-sidecar")
    assert {mount["name"] for mount in template_relay["volumeMounts"]} <= {volume["name"] for volume in pod["volumes"]}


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
    find_resource(staging_manifests, "ConfigMap", "sandbox-tool-config")
    role = find_resource(staging_manifests, "Role", "agentplane-sandbox-tool-config-reader")
    assert role["rules"] == [
        {"apiGroups": [""], "resourceNames": ["sandbox-tool-config"], "resources": ["configmaps"], "verbs": ["get"]}
    ]

    volumes = staging_runner_pod["volumes"]
    config_maps = {volume["name"]: volume["configMap"]["name"] for volume in volumes if "configMap" in volume}
    assert config_maps["environment-runtime-config"] == f"{staging.POD_TEMPLATE}-config"
    assert config_maps["tool-config"] == "sandbox-tool-config"

    for container in [*staging_runner_pod["containers"], *staging_runner_pod.get("initContainers", [])]:
        env_names = {item["name"] for item in container.get("env", [])}
        mount_paths = {item["mountPath"] for item in container.get("volumeMounts", [])}
        assert "KUBECONFIG" not in env_names
        assert "/run/agentplane/config/kubeconfig" not in mount_paths


if __name__ == "__main__":
    pytest_bazel.main()
