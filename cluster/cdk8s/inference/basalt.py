"""Basalt swaps Wyrm2 checkpoints after active generations drain."""

import hashlib
import json

from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import ConfigMap, k8s
from constructs import Construct
from prometheus_operator_podmonitor_crds.com.coreos.monitoring import (
    PodMonitor,
    PodMonitorSpec,
    PodMonitorSpecPodMetricsEndpoints,
    PodMonitorSpecSelector,
)

from cluster.cdk8s.container_resources import quantities
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.inference import gpu
from cluster.cdk8s.inference.backend import BASALT_NAME, BASALT_PORT, NAMESPACE
from cluster.cdk8s.service_ref import Port, ServiceRef
from model_catalog.catalog import BASALT_CONTEXT_TOKENS, BASALT_MUSE, BASALT_NANO, BASALT_QWEN4_ABLITERATED

SERVICE = ServiceRef.for_app(namespace=NAMESPACE, name=BASALT_NAME, port=Port(name="http", number=BASALT_PORT))
_IMAGE = f"{image_automation.GITLAB_REGISTRY}/basalt:unset"
_QWEN = "basalt-qwen4-nvfp4"
_MUSE = "basalt-muse"
_NANO = "basalt-nano"
_NANO_ABLITERATED = "basalt-nano-abliterated"
_QWEN_ABLITERATED = "basalt-qwen4-abliterated"


def _router_config() -> str:
    # Basalt preloads the first entry and waits for active turns before swapping.
    return json.dumps(
        {
            "version": 2,
            # LLM ingress supplies this verified ID via LiteLLM. Basalt still recognizes
            # OpenCode's own session header when the ingress header is absent.
            "server": {"max-loaded-models": 1, "session-headers": "x-litellm-session-id"},
            "models": [
                {
                    "alias": BASALT_MUSE.model.id,
                    "model": f"/models/{_MUSE}/Muse-Glimmer-1.5-30B-NVFP4.basalt",
                    "gpu": "1,0",
                    "gpu-mode": "pool",
                    # Pool limits apply per worker. A CLI limit would override every model.
                    "max-running": 2,
                    "vram-reserve-mib": 1792,
                    "max-context": BASALT_CONTEXT_TOKENS,
                    "kv": "int8",
                    # RAM parked-conversation tier for Muse Glimmer 1.5 30B NVFP4 (basalt-muse,
                    # muse-glimmer-1.5-30b-nvfp4-1m), sized 2026-12-28 from its 13 global layers' int8
                    # KV cost (~6.9 KiB/position, 13 x 2 x 288 B): a 455k-token conversation parks at
                    # ~3 GiB, the median cold prompt (183k) at ~1.2 GiB. 6144 MiB per replica holds two
                    # maximum-size conversations; 4 slots covers bursts beyond the 2 running slots.
                    # Value eviction drops the least prefill saved per MiB, and min-tokens keeps short
                    # conversations (seconds to re-read) out of slots meant for 100-275s reads.
                    "conversation-cache-mib": 6144,
                    "conversation-cache-slots": 4,
                    "conversation-cache-eviction": "value",
                    "conversation-cache-min-tokens": 32768,
                    # Page-locking is off: the container memlock cap is 8 MiB and this cdk8s_plus
                    # version cannot raise it, so parked pages are pageable by design.
                    "conversation-cache-page-lock": "off",
                    # Keep the low-effort fallback for clients that omit effort. Agentplane requests high.
                    "reasoning-effort": "low",
                },
                {
                    "gpu": "1,0",
                    "gpu-mode": "peer",
                    "max-running": 4,
                    "peer-reserve-mib": 2048,
                    "kv": "fp8",
                    "alias": BASALT_NANO.model.id,
                    "model": f"/models/{_NANO}/Mistral-5-Nano-Preview-MXFP4.basalt",
                    "max-context": BASALT_CONTEXT_TOKENS,
                    "reasoning-effort": BASALT_NANO.default_reasoning_effort,
                },
                {
                    "alias": BASALT_QWEN4_ABLITERATED.model.id,
                    "model": f"/models/{_QWEN_ABLITERATED}/Qwen4-35B-A3B-Abliterated-NVFP4.basalt",
                    # The planner counts fixed overhead. These shares give 20 layers on each GPU.
                    "gpu": "1,0",
                    "gpu-mode": "split",
                    "max-running": 4,
                    "gpu-share": "54,46",
                    "max-context": BASALT_CONTEXT_TOKENS,
                    "kv": "nvfp4",
                    "ple-io": "ram",
                    "drafter": "mtp",
                },
            ],
        },
        indent=2,
    )


def add_basalt(scope: Construct) -> None:
    gpu.local_claim(scope, f"{gpu.MODELS_ROOT}/{_QWEN}", _QWEN, "33Gi")
    gpu.local_claim(scope, f"/var/lib/llm-models-ssd/{_MUSE}", _MUSE, "18Gi")
    gpu.local_claim(scope, f"{gpu.MODELS_ROOT}/{_NANO}", _NANO, "56Gi")
    gpu.local_claim(scope, f"/var/cache/agentydragon/llm-models/{_NANO_ABLITERATED}", _NANO_ABLITERATED, "56Gi")
    gpu.local_claim(scope, f"/var/lib/llm-models-ssd/{_QWEN_ABLITERATED}", _QWEN_ABLITERATED, "33Gi")
    # Keep the two inactive local claims for rollback. Only mount the selected packs.
    claims = (_MUSE, _NANO, _QWEN_ABLITERATED)
    config = _router_config()
    settings = ConfigMap(
        scope,
        "basalt-config",
        metadata=ApiObjectMetadata(name="basalt-config", namespace=NAMESPACE),
        data={"models.json": config},
    )
    labels = SERVICE.pods.selector
    # Fail startup if any configured pack failed validation or Muse could not preload.
    loaded = k8s.ExecAction(
        command=[
            "python3",
            "-c",
            "import json, sys, urllib.request as u; "
            f"s = json.load(u.urlopen('http://127.0.0.1:{BASALT_PORT}/v1/status', timeout=3)); "
            "sys.exit(s['startup']['state'] != 'ready' or bool(s['startup']['failed']) "
            "or s['models'][0]['status']['value'] != 'loaded')",
        ]
    )
    server = k8s.Container(
        name=SERVICE.name,
        image=_IMAGE,
        args=[
            "--config",
            "/config/models.json",
            "--host",
            "0.0.0.0",
            "--port",
            str(BASALT_PORT),
            "--allowed-host",
            SERVICE.host,
            "--allowed-host",
            SERVICE.fqdn,
            "--answer-room",
            "0",
        ],
        ports=[SERVICE.k8s_container_port()],
        security_context=k8s.SecurityContext(
            run_as_non_root=True, allow_privilege_escalation=False, capabilities=k8s.Capabilities(drop=["ALL"])
        ),
        resources=k8s.ResourceRequirements(
            requests=quantities({"cpu": "8", "memory": "40Gi"}),
            limits=quantities({"memory": "52Gi", "nvidia.com/gpu": "2"}),
        ),
        startup_probe=k8s.Probe(exec=loaded, period_seconds=5, timeout_seconds=5, failure_threshold=120),
        # /health remains available while the router queues requests during a switch.
        readiness_probe=k8s.Probe(
            http_get=k8s.HttpGetAction(
                path="/health",
                port=k8s.IntOrString.from_number(BASALT_PORT),
                http_headers=[k8s.HttpHeader(name="Host", value=SERVICE.host)],
            ),
            period_seconds=10,
            timeout_seconds=5,
            failure_threshold=3,
        ),
        volume_mounts=[
            *(k8s.VolumeMount(name=name, mount_path=f"/models/{name}", read_only=True) for name in claims),
            k8s.VolumeMount(name="config", mount_path="/config", read_only=True),
            k8s.VolumeMount(name="shm", mount_path="/dev/shm"),
        ],
    )
    k8s.KubeDeployment(
        scope,
        "basalt-deployment",
        metadata=k8s.ObjectMeta(name=SERVICE.name, namespace=NAMESPACE, labels=labels),
        spec=k8s.DeploymentSpec(
            replicas=1,
            strategy=k8s.DeploymentStrategy(type="Recreate"),
            selector=k8s.LabelSelector(match_labels=labels),
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(
                    labels=labels, annotations={"checksum/config": hashlib.sha256(config.encode()).hexdigest()}
                ),
                spec=k8s.PodSpec(
                    automount_service_account_token=False,
                    image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
                    runtime_class_name="nvidia",
                    node_selector={gpu.HOSTNAME_LABEL: gpu.NODE},
                    security_context=k8s.PodSecurityContext(seccomp_profile=k8s.SeccompProfile(type="RuntimeDefault")),
                    containers=[server],
                    volumes=[
                        *(
                            k8s.Volume(
                                name=name,
                                persistent_volume_claim=k8s.PersistentVolumeClaimVolumeSource(
                                    claim_name=name, read_only=True
                                ),
                            )
                            for name in claims
                        ),
                        k8s.Volume(name="config", config_map=k8s.ConfigMapVolumeSource(name=settings.name)),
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
