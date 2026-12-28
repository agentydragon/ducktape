"""Basalt owns both Wyrm2 GPUs and serves the configured routes."""

import json
from pathlib import PurePosixPath

import pytest_bazel
from cdk8s import App

from cluster.cdk8s.inference import app
from cluster.cdk8s.inference.backend import BASALT_API_BASE
from model_catalog.catalog import BASALT_ROUTES, TokenLimits


def test_basalt(scratch_app: App) -> None:
    objects = app.chart(scratch_app).to_json()
    resources = {
        (o["kind"], o["metadata"]["name"]): o["spec"] for o in objects if o["kind"] in {"Deployment", "Service"}
    }
    assert set(resources) == {("Deployment", "basalt"), ("Service", "basalt")}
    deployment = resources["Deployment", "basalt"]
    assert deployment["replicas"] == 1
    assert resources["Service", "basalt"]["selector"].items() <= deployment["template"]["metadata"]["labels"].items()
    [server] = deployment["template"]["spec"]["containers"]
    assert int(server["resources"]["limits"]["nvidia.com/gpu"]) == 2
    args = server["args"]
    assert args[args.index("--config") + 1] == "/config/models.json"
    assert "--max-running" not in args
    assert args[args.index("--answer-room") + 1] == "0"
    [config] = [
        o["data"]["models.json"]
        for o in objects
        if o["kind"] == "ConfigMap" and o["metadata"]["name"] == "basalt-config"
    ]
    router = json.loads(config)
    assert router["server"]["max-loaded-models"] == 1
    assert router["server"]["session-headers"] == "x-litellm-session-id"
    mounts = {m["mountPath"] for m in server["volumeMounts"] if m.get("readOnly")}
    assert "/config" in mounts
    for route, entry in zip(BASALT_ROUTES, router["models"], strict=True):
        assert entry["alias"] == route.upstream_model
        assert str(PurePosixPath(entry["model"]).parent) in mounts
        limits = route.model.limits
        assert isinstance(limits, TokenLimits)
        assert entry["max-context"] == limits.max_input_tokens + limits.max_output_tokens
    muse, nano, qwen = router["models"]
    assert (muse["max-running"], nano["max-running"], qwen["max-running"]) == (2, 4, 4)
    assert qwen["model"] == "/models/basalt-qwen4-abliterated/Qwen4-35B-A3B-Abliterated-NVFP4.basalt"
    assert (qwen["gpu"], qwen["gpu-mode"], qwen["gpu-share"]) == ("1,0", "split", "54,46")
    assert (qwen["kv"], qwen["ple-io"], qwen["drafter"]) == ("nvfp4", "ram", "mtp")
    assert (muse["gpu"], muse["gpu-mode"], muse["vram-reserve-mib"]) == ("1,0", "pool", 1792)
    assert (muse["kv"], muse["reasoning-effort"]) == ("int8", "low")
    # RAM parked-conversation tier, sized 2026-12-28 (see basalt.py): ~6.9 KiB/position of
    # global-layer int8 KV, so 6144 MiB per replica holds two maximum-size (455k) conversations.
    assert (
        muse["conversation-cache-mib"],
        muse["conversation-cache-slots"],
        muse["conversation-cache-eviction"],
        muse["conversation-cache-min-tokens"],
    ) == (6144, 4, "value", 32768)
    assert "conversation-cache-mib" not in nano
    assert "conversation-cache-mib" not in qwen
    assert (nano["gpu"], nano["gpu-mode"], nano["peer-reserve-mib"]) == ("1,0", "peer", 2048)
    assert f"http://{args[args.index('--allowed-host') + 1]}:{args[args.index('--port') + 1]}/v1" == BASALT_API_BASE
    assert server["readinessProbe"]["httpGet"]["path"] == "/health"
    assert "/v1/status" in server["startupProbe"]["exec"]["command"][-1]


if __name__ == "__main__":
    pytest_bazel.main()
