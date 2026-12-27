"""Finish a suite-owned chart as the bare-k3s fixture consumed by the system-test stack."""

from __future__ import annotations

from cdk8s import Chart, Testing as Cdk8sTesting
from constructs import Construct

from agentplane.system_tests.deployment import fixture_chart
from agentplane.system_tests.deployment.rendered_fixture import (
    Backend,
    EnvironmentRuntime,
    LocalModel,
    Models,
    PublicLiteLLM,
    RenderedFixture,
    SelectedModelIds,
)
from cluster.cdk8s.agentplane.environment import Environment


def finalize_fixture(
    chart: Chart,
    env: Environment,
    models: Models,
    *,
    selected_model_ids: SelectedModelIds,
    app: fixture_chart.AppFixture | None = None,
    central_sampler: Construct | None = None,
) -> RenderedFixture:
    """Synthesize one directly-authored suite chart and derive its stack metadata."""
    if (env.app is None) != (app is None):
        raise ValueError("the App construction must match the fixture environment")
    if (env.central_sampler is None) != (central_sampler is None):
        raise ValueError("the central sampler construction must match the fixture environment")

    runtime = _runtime(env)
    backend = _backend(models)
    objects = list(Cdk8sTesting.synth(chart))
    fixture_chart.configure_port_forward_tls(objects)
    # The retained test node is bare k3s, which has neither Cilium nor the Prometheus Operator.
    objects = [document for document in objects if document["kind"] not in {"CiliumNetworkPolicy", "ServiceMonitor"}]

    return RenderedFixture(
        backend=backend,
        runtime=runtime,
        central_sampler=central_sampler is not None,
        namespace=env.namespace,
        app_origin=app.origin if app is not None else None,
        browser_services=[app.browser_service] if app is not None else [],
        selected_model_ids=selected_model_ids,
        operator_tokens=app.operator_tokens if app is not None else None,
        objects=objects,
    )


def _backend(models: Models) -> Backend:
    match models:
        case LocalModel():
            return Backend.LOCAL_MODEL
        case PublicLiteLLM():
            return Backend.PUBLIC_LITELLM
    raise TypeError(f"unsupported fixture model configuration: {type(models).__name__}")


def _runtime(env: Environment) -> EnvironmentRuntime:
    if env.vm_sandboxes and env.firecracker_sandboxes:
        raise ValueError("the fixture cannot use KubeVirt and Firecracker at the same time")
    if env.firecracker_sandboxes:
        return EnvironmentRuntime.FIRECRACKER
    if env.vm_sandboxes:
        return EnvironmentRuntime.KUBEVIRT
    return EnvironmentRuntime.POD
