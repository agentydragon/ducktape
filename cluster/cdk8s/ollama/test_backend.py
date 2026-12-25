"""A manual Wyrm2 switch must leave no second GPU consumer or ambiguous Service."""

import json
from pathlib import PurePosixPath

import pytest
import pytest_bazel
from cdk8s import App

from cluster.cdk8s.ollama import app
from cluster.cdk8s.ollama.backend import BASALT_API_BASE, Backend
from model_catalog.catalog import BASALT_ROUTES, TokenLimits


@pytest.mark.parametrize("backend", list(Backend))
def test_gpu_selection(scratch_app: App, backend: Backend) -> None:
    objects = app.chart(scratch_app, backend=backend).to_json()
    resources = {
        (o["kind"], o["metadata"]["name"]): o["spec"] for o in objects if o["kind"] in {"Deployment", "Service"}
    }
    live = [
        (name, deploy["replicas"], int(count))
        for (kind, name), deploy in resources.items()
        if kind == "Deployment" and deploy.get("replicas", 1)
        for container in deploy["template"]["spec"]["containers"]
        if (count := container.get("resources", {}).get("limits", {}).get("nvidia.com/gpu"))
    ]
    assert live == [(backend.value, 1, 2)]

    for name in ("tabbyapi", "tabbyapi-model-switching", "basalt"):
        selector = resources["Service", name]["selector"]
        matches = {
            engine.value
            for engine in Backend
            if selector.items() <= resources["Deployment", engine.value]["template"]["metadata"]["labels"].items()
        }
        assert matches == {"basalt" if name == "basalt" else "tabbyapi"}

    [server] = resources["Deployment", "basalt"]["template"]["spec"]["containers"]
    args = server["args"]
    assert args[args.index("--config") + 1] == "/config/models.json"
    assert args[args.index("--max-running") + 1] == "4"
    assert args[args.index("--answer-room") + 1] == "0"
    [config] = [
        o["data"]["models.json"]
        for o in objects
        if o["kind"] == "ConfigMap" and o["metadata"]["name"] == "basalt-config"
    ]
    router = json.loads(config)
    assert router["server"]["max-loaded-models"] == 1
    mounts = {m["mountPath"] for m in server["volumeMounts"] if m.get("readOnly")}
    assert "/config" in mounts
    for route, entry in zip(BASALT_ROUTES, router["models"], strict=True):
        assert entry["alias"] == route.upstream_model
        assert str(PurePosixPath(entry["model"]).parent) in mounts
        limits = route.model.limits
        assert isinstance(limits, TokenLimits)
        assert entry["max-context"] == limits.max_input_tokens + limits.max_output_tokens
    stock, muse, nano, nano_ablated, qwen_ablated = router["models"]
    assert qwen_ablated["model"] == "/models/basalt-qwen4-abliterated/Qwen4-35B-A3B-Abliterated-NVFP4.basalt"
    for qwen in (stock, qwen_ablated):
        assert (qwen["gpu"], qwen["gpu-mode"], qwen["gpu-share"]) == ("1,0", "split", "54,46")
        assert (qwen["kv"], qwen["ple-io"], qwen["drafter"]) == ("nvfp4", "ram", "mtp")
    assert (muse["gpu"], muse["kv"], muse["reasoning-effort"]) == ("1", "int8", "low")
    for model in (nano, nano_ablated):
        assert (model["gpu"], model["gpu-mode"], model["peer-reserve-mib"]) == ("1,0", "peer", 2048)
    assert f"http://{args[args.index('--allowed-host') + 1]}:{args[args.index('--port') + 1]}/v1" == BASALT_API_BASE
    assert server["readinessProbe"]["httpGet"]["path"] == "/health"
    assert "/v1/status" in server["startupProbe"]["exec"]["command"][-1]


if __name__ == "__main__":
    pytest_bazel.main()
