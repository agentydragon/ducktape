"""Firecracker template: guest disks and a host-side launcher and egress relay."""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from pathlib import Path

from agentplane_m_environmenttemplate_crds.works.allegedly.m.agentplane import (
    EnvironmentTemplate,
    EnvironmentTemplateSpec,
    EnvironmentTemplateSpecForProvider,
    EnvironmentTemplateSpecForProviderFirecracker,
    EnvironmentTemplateSpecForProviderWorkspaceVolumeLayoutType,
)
from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import ConfigMap, k8s
from constructs import Construct

from agentplane.egress import sidecar_config
from agentplane.egress.platform_routes import PLATFORM_ROUTES_PORT
from agentplane.egress.sidecar.config_pb2 import ProxyAuth, ProxyTransport
from agentplane.env.config_pb2 import CodexReadiness
from agentplane.firecracker import config_pb2
from cluster.cdk8s.agentplane import platform_routes, sandbox_pod, template_storage, workload_routes
from cluster.cdk8s.agentplane.codex_config import CodexConfigValue
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.environment_guest import guest_config_data
from cluster.cdk8s.agentplane.guest_contract import FIRECRACKER
from cluster.cdk8s.config_format import json_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.providers.cilium.network_policy import Entity, IngressRule, NetworkPolicy
from cluster.cdk8s.settings_file import SettingsFile

NAME = "environment-firecracker"
BOOT_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-environment-firecracker:unset"
LAUNCHER_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-firecracker-launcher:unset"
GATEWAY = "192.0.2.1"
# Settings fields the Sandbox controller sets in the launcher Pod's environment
# (agentplane/controlplane/environments/internal/controller/firecracker.go); the rendered file leaves them out.
POD_ENVIRONMENT_FIELDS = frozenset(
    {"pod_uid", "sandbox_uid", "vcpu_count", "memory_mib", "boot_image", "runner_image", "workspace_kind"}
)


class EnvironmentFirecrackerTemplate(Construct):
    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        labels: Mapping[str, str],
        storage_class: str,
        runner_image: str,
        image_pull_secret_names: Sequence[str] = sandbox_pod.PULL_SECRETS,
        session_reconcile_concurrency: int | None = None,
        codex_readiness: CodexReadiness | None = None,
        codex_config_values: Mapping[str, CodexConfigValue],
    ) -> None:
        super().__init__(scope, id)
        resources = env.vm_resources
        if resources is None:
            raise ValueError("Firecracker requires vm_resources")
        image_sizes = env.firecracker_image_sizes
        if image_sizes is None:
            raise ValueError("Firecracker requires firecracker_image_sizes")
        namespace = env.namespace
        disks = FIRECRACKER["disks"]
        runtime_tls = FIRECRACKER["environment_runtime_tls"]
        self.configuration = ConfigMap(
            self,
            "guest-config",
            metadata=ApiObjectMetadata(name=f"{NAME}-config", namespace=namespace),
            data=guest_config_data(
                env,
                gateway=GATEWAY,
                guest_contract=FIRECRACKER,
                workload_api_socket=f"unix://{runtime_tls['runtime_path']}/workload.sock",
                session_reconcile_concurrency=session_reconcile_concurrency,
                codex_readiness=codex_readiness,
                codex_config_values=codex_config_values,
            ),
        )
        relay = sandbox_pod.add_sidecar_settings(
            self,
            env,
            name=f"{NAME}-relay",
            listen_address=f"[::]:{sandbox_pod.SIDECAR_LISTEN_PORT}",
            platform_routes=platform_routes.listener(*platform_routes.runner_routes(namespace), listen_host="0.0.0.0"),
            workload_routes=workload_routes.sidecar_routes(namespace),
            proxy_transport=ProxyTransport(
                ca_file=str(sidecar_config.RUNNER_WORKLOAD_TRUST_FILE),
                auth=ProxyAuth(
                    cert_file=str(Path(sidecar_config.RUNNER_TLS_MOUNT_PATH) / "tls.crt"),
                    key_file=str(Path(sidecar_config.RUNNER_TLS_MOUNT_PATH) / "tls.key"),
                ),
            ),
        )
        launcher_settings = SettingsFile(
            self,
            "launcher-settings",
            metadata=ApiObjectMetadata(name=f"{NAME}-launcher", namespace=namespace),
            path="/run/agentplane/firecracker/config.json",
            content=json_config(
                config_pb2.Config(
                    state_size_mib=image_sizes.state_mib,
                    workspace_size_mib=image_sizes.workspace_mib,
                    runtime_size_mib=image_sizes.runtime_mib,
                    relay_port=sandbox_pod.SIDECAR_LISTEN_PORT,
                    platform_route_ports=[PLATFORM_ROUTES_PORT, sidecar_config.POSTGRES_LISTEN_PORT],
                ),
                waive_required=POD_ENVIRONMENT_FIELDS,
            ),
        )
        wiring = launcher_settings.pod_wiring(volume_name="firecracker-settings", env="FIRECRACKER_CONFIG_FILE")
        memory_request = resources.guest_memory_bytes + 512 * 1024 * 1024
        # A full checkpoint writes a guest-sized buffered file while guest RAM is resident.
        memory_limit = memory_request + resources.guest_memory_bytes
        launcher = k8s.Container(
            name="environment-runtime",
            image=LAUNCHER_IMAGE,
            args=["--config", "/run/agentplane/firecracker/config.json"],
            env=[wiring.path_env],
            security_context=k8s.SecurityContext(
                privileged=True, allow_privilege_escalation=True, run_as_user=0, run_as_group=0, run_as_non_root=False
            ),
            resources=k8s.ResourceRequirements(
                requests={
                    "cpu": k8s.Quantity.from_number(resources.guest_vcpu_count),
                    "memory": k8s.Quantity.from_number(memory_request),
                    "devices.kubevirt.io/kvm": k8s.Quantity.from_number(1),
                },
                limits={
                    "cpu": k8s.Quantity.from_number(resources.guest_vcpu_count),
                    "memory": k8s.Quantity.from_number(memory_limit),
                    "devices.kubevirt.io/kvm": k8s.Quantity.from_number(1),
                },
            ),
            readiness_probe=k8s.Probe(
                http_get=k8s.HttpGetAction(path="/readyz", port=k8s.IntOrString.from_number(9092)),
                period_seconds=2,
                timeout_seconds=1,
                failure_threshold=1,
            ),
            volume_mounts=[
                wiring.mount,
                k8s.VolumeMount(name="guest-config", mount_path=disks["config"]["mount"], read_only=True),
                k8s.VolumeMount(name="guest-trust", mount_path=disks["egress_trust"]["mount"], read_only=True),
                k8s.VolumeMount(name="tun", mount_path="/dev/net/tun"),
            ],
        )
        pod = sandbox_pod.pod_spec(
            env,
            workload=launcher,
            sidecar_settings=relay,
            image_pull_secret_names=image_pull_secret_names,
            keep_sidecar_until_workload_exit=True,
            restart_policy="Never",
            security_context=k8s.PodSecurityContext(
                run_as_user=0,
                run_as_group=0,
                fs_group=1000,
                fs_group_change_policy="OnRootMismatch",
                # The relay inherits this profile; the privileged launcher is unconfined.
                seccomp_profile=k8s.SeccompProfile(type="RuntimeDefault"),
            ),
            workload_volumes=[
                wiring.volume,
                k8s.Volume(name="guest-config", config_map=k8s.ConfigMapVolumeSource(name=self.configuration.name)),
                k8s.Volume(name="guest-trust", config_map=k8s.ConfigMapVolumeSource(name=env.egress.ca_secret_name)),
                k8s.Volume(name="tun", host_path=k8s.HostPathVolumeSource(path="/dev/net/tun", type="CharDevice")),
            ],
        )
        NetworkPolicy(
            self,
            "launcher-status",
            metadata=ApiObjectMetadata(name=f"{NAME}-status", namespace=namespace),
            endpoint_selector={**labels, "agentplane.allegedly.works/environment-backend": "firecracker"},
            ingress=[IngressRule.from_entities(Entity.KUBE_APISERVER, Entity.HOST, ports=[9092])],
        )
        self.template = EnvironmentTemplate(
            self,
            "Resource",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            spec=EnvironmentTemplateSpec(
                for_provider=EnvironmentTemplateSpecForProvider(
                    firecracker=EnvironmentTemplateSpecForProviderFirecracker(
                        pod=sandbox_pod.render_pod_template(labels, pod),
                        boot_image=BOOT_IMAGE,
                        runner_image=runner_image,
                        vcpu_count=resources.guest_vcpu_count,
                        memory_mib=resources.guest_memory_bytes // (1024 * 1024),
                    ),
                    state_volume=template_storage.state_volume(storage_class, volume_mode="Filesystem", raw_disk=True),
                    runtime_volume=template_storage.runtime_volume(
                        storage_class, volume_mode="Filesystem", raw_disk=True
                    ),
                    workspace_volume=template_storage.workspace_volume(
                        storage_class,
                        EnvironmentTemplateSpecForProviderWorkspaceVolumeLayoutType.RAW_DISK_IMAGE,
                        size=env.workspace_claim_size,
                    ),
                )
            ),
        )
