"""A manual Wyrm2 switch must leave no second GPU consumer or ambiguous Service."""

import pytest
import pytest_bazel
from cdk8s import App

from cluster.cdk8s.ollama import app
from cluster.cdk8s.ollama.backend import BASALT_API_BASE, Backend
from model_catalog.catalog import BASALT_QWEN4, QWEN4_CONTEXT_TOKENS


@pytest.mark.parametrize("backend", list(Backend))
def test_gpu_selection(scratch_app: App, backend: Backend) -> None:
    resources = {
        (o.kind, o.name): o.to_json()["spec"]
        for o in app.chart(scratch_app, backend=backend).api_objects
        if o.kind in {"Deployment", "Service"}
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
    assert args[args.index("--alias") + 1] == BASALT_QWEN4.upstream_model
    assert args[args.index("--gpu") + 1] == "0,1"
    assert args[args.index("--gpu-mode") + 1] == "pool"
    assert args[args.index("--max-running") + 1] == "4"
    assert args[args.index("--resident-budget-gib") + 1] == "2"
    assert "--no-kv-pool" not in args
    assert args[args.index("--max-context") + 1] == str(QWEN4_CONTEXT_TOKENS)
    assert args[args.index("--answer-room") + 1] == "0"
    assert args[args.index("--ple-io") + 1] == "ram"
    assert f"http://{args[args.index('--allowed-host') + 1]}:{args[args.index('--port') + 1]}/v1" == BASALT_API_BASE
    assert server["readinessProbe"]["exec"] == server["startupProbe"]["exec"]
    assert "/metrics" in server["readinessProbe"]["exec"]["command"][-1]


if __name__ == "__main__":
    pytest_bazel.main()
