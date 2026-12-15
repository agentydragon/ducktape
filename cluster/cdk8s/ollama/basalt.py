"""Basalt serving Qwen4 NVFP4 on both Wyrm2 GPUs."""

from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import k8s
from constructs import Construct
from prometheus_operator_podmonitor_crds.com.coreos.monitoring import (
    PodMonitor,
    PodMonitorSpec,
    PodMonitorSpecPodMetricsEndpoints,
    PodMonitorSpecSelector,
)

from cluster.cdk8s.container_resources import quantities
from cluster.cdk8s.forgejo_registry.pull_credentials import SECRET_NAME
from cluster.cdk8s.ollama import gpu
from cluster.cdk8s.ollama.backend import BASALT_PORT, NAMESPACE, Backend
from cluster.cdk8s.service_ref import Port, ServiceRef
from model_catalog.catalog import BASALT_QWEN4, QWEN4_CONTEXT_TOKENS

SERVICE = ServiceRef.for_app(namespace=NAMESPACE, name=Backend.BASALT.value, port=Port(name="http", number=BASALT_PORT))
_IMAGE = "git.allegedly.works/ducktape-ci/basalt:unset"
_CHECKPOINT = "basalt-qwen4-nvfp4"
_GPU_IDS = (0, 1)


def add_basalt(scope: Construct, *, enabled: bool) -> None:
    gpu.local_claim(scope, f"{gpu.MODELS_ROOT}/{_CHECKPOINT}", _CHECKPOINT, "33Gi")
    labels = SERVICE.pods.selector
    # /health reports only the primary engine. /metrics includes both replicas, even during loading.
    loaded = k8s.ExecAction(
        command=[
            "python3",
            "-c",
            "import json, sys, urllib.request as u; "
            f"replicas = json.load(u.urlopen('http://127.0.0.1:{BASALT_PORT}/metrics', timeout=3))['replicas']; "
            f"sys.exit(not (len(replicas) == {len(_GPU_IDS)} and "
            "all(r['state'] in ('idle', 'reading', 'generating') for r in replicas)))",
        ]
    )
    assert BASALT_QWEN4.upstream_model is not None
    server = k8s.Container(
        name=SERVICE.name,
        image=_IMAGE,
        args=[
            "/models/Qwen4-35B-A3B-NVFP4.basalt",
            "--alias",
            BASALT_QWEN4.upstream_model,
            "--host",
            "0.0.0.0",
            "--port",
            str(BASALT_PORT),
            "--allowed-host",
            SERVICE.host,
            "--allowed-host",
            SERVICE.fqdn,
            "--gpu",
            ",".join(map(str, _GPU_IDS)),
            "--gpu-mode",
            "pool",
            # Each engine shares one KV pool across its four slots.
            "--max-running",
            "4",
            # Limit the host copy of experts already in VRAM. Each engine also holds a 10.7 GiB n-gram table.
            "--resident-budget-gib",
            "2",
            "--max-context",
            str(QWEN4_CONTEXT_TOKENS),
            "--kv",
            "nvfp4",
            "--ple-io",
            "ram",
            "--drafter",
            "dflash2",
            # Preserve high reasoning effort across small output caps.
            "--answer-room",
            "0",
        ],
        ports=[SERVICE.k8s_container_port()],
        security_context=k8s.SecurityContext(
            run_as_non_root=True, allow_privilege_escalation=False, capabilities=k8s.Capabilities(drop=["ALL"])
        ),
        resources=k8s.ResourceRequirements(
            requests=quantities({"cpu": "8", "memory": "40Gi"}),
            limits=quantities({"memory": "52Gi", "nvidia.com/gpu": str(len(_GPU_IDS))}),
        ),
        startup_probe=k8s.Probe(exec=loaded, period_seconds=5, timeout_seconds=5, failure_threshold=72),
        readiness_probe=k8s.Probe(exec=loaded, period_seconds=10, timeout_seconds=5, failure_threshold=3),
        volume_mounts=[
            k8s.VolumeMount(name="weights", mount_path="/models", read_only=True),
            k8s.VolumeMount(name="shm", mount_path="/dev/shm"),
        ],
    )
    k8s.KubeDeployment(
        scope,
        "basalt-deployment",
        metadata=k8s.ObjectMeta(name=SERVICE.name, namespace=NAMESPACE, labels=labels),
        spec=k8s.DeploymentSpec(
            replicas=int(enabled),
            strategy=k8s.DeploymentStrategy(type="Recreate"),
            selector=k8s.LabelSelector(match_labels=labels),
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(labels=labels),
                spec=k8s.PodSpec(
                    automount_service_account_token=False,
                    image_pull_secrets=[k8s.LocalObjectReference(name=SECRET_NAME)],
                    runtime_class_name="nvidia",
                    node_selector={gpu.HOSTNAME_LABEL: gpu.NODE},
                    security_context=k8s.PodSecurityContext(seccomp_profile=k8s.SeccompProfile(type="RuntimeDefault")),
                    containers=[server],
                    volumes=[
                        k8s.Volume(
                            name="weights",
                            persistent_volume_claim=k8s.PersistentVolumeClaimVolumeSource(
                                claim_name=_CHECKPOINT, read_only=True
                            ),
                        ),
                        k8s.Volume(
                            name="shm",
                            empty_dir=k8s.EmptyDirVolumeSource(
                                medium="Memory", size_limit=k8s.Quantity.from_string("8Gi")
                            ),
                        ),
                    ],
                ),
            ),
        ),
    )
    k8s.KubeService(
        scope,
        "basalt-service",
        metadata=k8s.ObjectMeta(name=SERVICE.name, namespace=NAMESPACE, labels=labels),
        spec=k8s.ServiceSpec(selector=labels, ports=[SERVICE.k8s_service_port()]),
    )
    gpu.ingress(scope, SERVICE)
    PodMonitor(
        scope,
        "basalt-monitor",
        metadata=ApiObjectMetadata(name=SERVICE.name, namespace=NAMESPACE),
        spec=PodMonitorSpec(
            selector=PodMonitorSpecSelector(match_labels=labels),
            # /metrics also serves JSON for the readiness probe.
            pod_metrics_endpoints=[
                PodMonitorSpecPodMetricsEndpoints(
                    port=SERVICE.port.name, path="/metrics", interval="15s", params={"format": ["prometheus"]}
                )
            ],
        ),
    )
