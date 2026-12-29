from __future__ import annotations

from collections.abc import Mapping

from google.protobuf import struct_pb2

from agentplane.env import config_pb2

CodexScalar = bool | int | float | str
CodexConfigValue = CodexScalar | list[CodexScalar]

# Upstream "Our servers are currently overloaded" fails turns; see `features.unbounded_connection_retries`.
PRODUCTION_CONFIG: Mapping[str, CodexConfigValue] = {
    "model_providers.agentplane.request_max_retries": 10,
    "model_providers.agentplane.stream_max_retries": 10,
    # Responses WebSocket mode: each call after a thread's first names `previous_response_id` and sends only
    # the new input, instead of the whole history over HTTP. Needs LLM ingress to relay Environment sockets.
    # A refused handshake makes Codex fall back to HTTP for the Session after its reconnect attempts.
    "model_providers.agentplane.supports_websockets": True,
}


def codex_config(*, binary: str, llm_url: str, config: Mapping[str, CodexConfigValue]) -> config_pb2.Codex:
    """The Environment Runtime's Codex settings for every Environment template; only the image's `binary` differs.
    `config` is each deployment's own choice; `PRODUCTION_CONFIG` is the one real deployments pass."""
    values = struct_pb2.Struct()
    values.update(config)
    return config_pb2.Codex(binary=binary, base_url=f"{llm_url}/v1", token_env="OPENAI_API_KEY", config=values.fields)
