from __future__ import annotations

from collections.abc import Mapping

from agentplane.env.config import Codex, CodexConfigValue

# Upstream "Our servers are currently overloaded" fails turns; see `features.unbounded_connection_retries`.
PRODUCTION_CONFIG: Mapping[str, CodexConfigValue] = {
    "model_providers.agentplane.request_max_retries": 10,
    "model_providers.agentplane.stream_max_retries": 10,
}


def codex_config(*, binary: str, llm_url: str, config: Mapping[str, CodexConfigValue]) -> Codex:
    """The Environment Runtime's Codex settings for every Sandbox template; only the image's `binary` differs.
    `config` is each deployment's own choice; `PRODUCTION_CONFIG` is the one real deployments pass."""
    return Codex(binary=binary, base_url=f"{llm_url}/v1", token_env="OPENAI_API_KEY", config=config)
