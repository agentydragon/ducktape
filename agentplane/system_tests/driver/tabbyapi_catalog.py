"""Select live-smoke cases from the model catalog offered by Agentplane."""

from agentplane.controlplane.environments.runtimeconfig.model_catalog import ModelCatalog
from agentplane.proto import session_pb2

# gazelle:include_dep @pypi//protobuf


def tabbyapi_cases(catalog: ModelCatalog) -> list[tuple[session_pb2.Harness, str]]:
    routes = sorted(option.model for option in catalog.models if option.model.startswith("tabbyapi/"))
    cases = [
        (harness, route)
        for route in routes
        for harness in (session_pb2.HARNESS_CLAUDE, session_pb2.HARNESS_CODEX)
        if route in catalog.harnesses[harness]
    ]
    if not cases:
        raise ValueError("deployed model catalog offers no TabbyAPI smoke cases")
    return cases
