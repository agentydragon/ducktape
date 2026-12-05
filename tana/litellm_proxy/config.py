"""Tana LiteLLM provider configuration and error type."""

from __future__ import annotations

import os
from dataclasses import dataclass

DEFAULT_FIREBASE_API_KEY = "AIzaSyA9LtJM6Ga9VAwCfj9w_mNORdOaq2yLshQ"


DEFAULT_FUNCTIONS_BASE_URL = "https://app.tana.inc/functions"


DEFAULT_REFRESH_TOKEN_SECRET = "tana-mcp/tana-firebase-refresh-token"


DEFAULT_REFRESH_TOKEN_KEY = "refresh_token"


TANA_PROVIDER = "tana"


class TanaProxyError(RuntimeError):
    """Raised when a Tana proxy request or token lookup fails."""


@dataclass(frozen=True)
class TanaProxyConfig:
    firebase_api_key: str = DEFAULT_FIREBASE_API_KEY
    functions_base_url: str = DEFAULT_FUNCTIONS_BASE_URL
    user_context: str = "Generic AI Query"
    tool_user_context: str = "Ask Tana"
    refresh_token: str | None = None
    refresh_token_file: str | None = None
    refresh_token_secret: str = DEFAULT_REFRESH_TOKEN_SECRET
    refresh_token_secret_key: str = DEFAULT_REFRESH_TOKEN_KEY
    request_timeout_seconds: float = 60.0
    ignore_large_context_warning: bool = True
    ignore_out_of_credits_warning: bool = False

    @classmethod
    def from_env(cls, *, include_refresh_token: bool = True) -> TanaProxyConfig:
        return cls(
            firebase_api_key=os.environ.get("TANA_FIREBASE_API_KEY", DEFAULT_FIREBASE_API_KEY),
            functions_base_url=os.environ.get("TANA_FUNCTIONS_BASE_URL", DEFAULT_FUNCTIONS_BASE_URL),
            user_context=os.environ.get("TANA_LLM_USER_CONTEXT", "Generic AI Query"),
            tool_user_context=os.environ.get("TANA_LLM_TOOL_USER_CONTEXT", "Ask Tana"),
            refresh_token=os.environ.get("TANA_FIREBASE_REFRESH_TOKEN") if include_refresh_token else None,
            refresh_token_file=os.environ.get("TANA_FIREBASE_REFRESH_TOKEN_FILE") if include_refresh_token else None,
            refresh_token_secret=os.environ.get("TANA_FIREBASE_REFRESH_TOKEN_SECRET", DEFAULT_REFRESH_TOKEN_SECRET),
            refresh_token_secret_key=os.environ.get("TANA_FIREBASE_REFRESH_TOKEN_KEY", DEFAULT_REFRESH_TOKEN_KEY),
            request_timeout_seconds=float(os.environ.get("TANA_LLM_TIMEOUT_SECONDS", "60")),
            ignore_large_context_warning=_env_bool("TANA_IGNORE_LARGE_CONTEXT_WARNING", True),
            ignore_out_of_credits_warning=_env_bool("TANA_IGNORE_OUT_OF_CREDITS_WARNING", False),
        )


def _env_bool(name: str, default: bool) -> bool:
    raw = os.environ.get(name)
    if raw is None:
        return default
    return raw.lower() in {"1", "true", "yes", "on"}
