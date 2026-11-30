from __future__ import annotations

from agentplane.env.config import Codex


def codex_config(*, binary: str, llm_url: str) -> Codex:
    """The Environment Runtime's Codex settings for every Sandbox template; only the image's `binary` differs."""
    return Codex(
        binary=binary,
        base_url=f"{llm_url}/v1",
        token_env="OPENAI_API_KEY",
        config={
            # Upstream "Our servers are currently overloaded" fails turns; see `features.unbounded_connection_retries`.
            "model_providers.agentplane.request_max_retries": 10,
            "model_providers.agentplane.stream_max_retries": 10,
        },
    )
