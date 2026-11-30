from __future__ import annotations

from collections.abc import Mapping

from agentplane.env.config import Codex, CodexConfigValue

# Upstream "Our servers are currently overloaded" fails turns; see `features.unbounded_connection_retries`.
DEFAULT_CONFIG: Mapping[str, CodexConfigValue] = {
    "model_providers.agentplane.request_max_retries": 10,
    "model_providers.agentplane.stream_max_retries": 10,
}


def codex_config(*, binary: str, llm_url: str, config: Mapping[str, CodexConfigValue] | None = None) -> Codex:
    """The Environment Runtime's Codex settings for every Sandbox template; only the image's `binary` differs.
    `config` replaces `DEFAULT_CONFIG`, for a deployment whose scripted model must fail a turn at once."""
    return Codex(
        binary=binary,
        base_url=f"{llm_url}/v1",
        token_env="OPENAI_API_KEY",
        config=DEFAULT_CONFIG if config is None else config,
    )
