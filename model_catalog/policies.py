"""Explicit consumer policy over canonical routes; no model facts or naming logic."""

from dataclasses import dataclass

from model_catalog.catalog import (
    ANTHROPIC_SUBSCRIPTION_ROUTES,
    ANTIGRAVITY_ROUTES,
    BASALT_MUSE,
    BASALT_NANO,
    BASALT_NANO_ABLITERATED,
    BASALT_QWEN4,
    BASALT_QWEN4_ABLITERATED,
    CHATGPT_MESSAGES_ROUTES,
    GEMINI_EMBEDDING_ALIAS,
    GEMINI_EMBEDDING_ROUTES,
    GEMINI_FLASH_LITE,
    GEMINI_ROUTES,
    GPT6_LUNA_MESSAGES,
    GPT6_LUNA_RESPONSES,
    GPT6_MESSAGES_ROUTES,
    GPT6_RESPONSES_ROUTES,
    HAIKU_5_5_API,
    MISTRAL_ROUTES,
    OLLAMA_CHAT_ROUTES,
    OLLAMA_EMBEDDING_ROUTE,
    OPENAI_API_ROUTES,
    QWEN4_35B_A3B,
    RUGGED_LOCAL_CANDIDATE_ROUTES,
    RUGGED_LOCAL_EXPERIMENTAL_ROUTES,
    SERVED_ROUTES,
    TABBYAPI_QWEN_318,
    TABBYAPI_QWEN_ABLITERATED,
    TABBYAPI_QWEN_STOCK,
    Route,
    RouteAlias,
)

# Keys may admit more routes than a picker offers. In particular, Ollama keys admit
# both wires, but the picker avoids the native adapter's Codex reasoning-option issue.
EMBEDDING_ROUTES: tuple[Route | RouteAlias, ...] = (
    GEMINI_EMBEDDING_ALIAS,
    *GEMINI_EMBEDDING_ROUTES,
    OLLAMA_EMBEDDING_ROUTE,
)
CHEAP_EXPERIMENTS_ROUTES = (
    *GEMINI_ROUTES,
    *GEMINI_EMBEDDING_ROUTES,
    *MISTRAL_ROUTES,
    *OLLAMA_CHAT_ROUTES,
    TABBYAPI_QWEN_STOCK,
    *RUGGED_LOCAL_CANDIDATE_ROUTES,
    *RUGGED_LOCAL_EXPERIMENTAL_ROUTES,
    HAIKU_5_5_API,
    GPT6_LUNA_MESSAGES,
    GPT6_LUNA_RESPONSES,
)


@dataclass(frozen=True)
class ModelLaneRoutes:
    """Authorization and routing policy for a named group of LiteLLM clients.

    Allowed routes scope virtual keys. Fallbacks are ordered targets of a team's
    wildcard router rule; they must already be allowed and do not grant access.
    An empty fallback tuple means this lane has no configured fallback.
    """

    allowed: tuple[Route | RouteAlias, ...]
    fallbacks: tuple[Route, ...] = ()

    def __post_init__(self) -> None:
        if unserved := [route.id for route in self.allowed if route not in SERVED_ROUTES]:
            raise ValueError(f"lane selects unserved routes: {unserved}")
        if any(route not in self.allowed for route in self.fallbacks):
            raise ValueError("lane selects fallback routes outside its allowlist")


AGENTPLANE_BASALT_ROUTES = (BASALT_MUSE, BASALT_NANO, BASALT_QWEN4_ABLITERATED)

# Lane identifiers bind these policies to Crossplane keys/teams; a key may combine lanes.
KEY_MODEL_LANES = {
    "gpt6_oai_lane_models": ModelLaneRoutes(allowed=GPT6_RESPONSES_ROUTES),
    "gpt6_codex_client_models": ModelLaneRoutes(allowed=GPT6_MESSAGES_ROUTES),
    "openai_api_client_models": ModelLaneRoutes(allowed=OPENAI_API_ROUTES),
    "codex_client_models": ModelLaneRoutes(allowed=CHATGPT_MESSAGES_ROUTES, fallbacks=(GPT6_LUNA_MESSAGES,)),
    "claude_client_models": ModelLaneRoutes(allowed=ANTHROPIC_SUBSCRIPTION_ROUTES),
    "embedding_client_models": ModelLaneRoutes(allowed=EMBEDDING_ROUTES),
    "gemini_client_models": ModelLaneRoutes(allowed=GEMINI_ROUTES, fallbacks=(GEMINI_FLASH_LITE,)),
    "antigravity_client_models": ModelLaneRoutes(allowed=ANTIGRAVITY_ROUTES),
    "ollama_chat_client_models": ModelLaneRoutes(allowed=OLLAMA_CHAT_ROUTES),
    "tabbyapi_chat_client_models": ModelLaneRoutes(
        allowed=(TABBYAPI_QWEN_STOCK, TABBYAPI_QWEN_318, TABBYAPI_QWEN_ABLITERATED)
    ),
    "tabbyapi_qwen4_client_models": ModelLaneRoutes(allowed=(QWEN4_35B_A3B,)),
    "basalt_chat_client_models": ModelLaneRoutes(
        allowed=(BASALT_QWEN4, BASALT_MUSE, BASALT_NANO, BASALT_NANO_ABLITERATED)
    ),
    "basalt_agentplane_models": ModelLaneRoutes(allowed=AGENTPLANE_BASALT_ROUTES),
    "cheap_experiments_models": ModelLaneRoutes(allowed=CHEAP_EXPERIMENTS_ROUTES),
}

# Agentplane staging uses one LiteLLM key for its ingress-backed routes.
AGENTPLANE_STAGING_MODEL_LANES = (
    "gpt6_oai_lane_models",
    "openai_api_client_models",
    "claude_client_models",
    "antigravity_client_models",
    "ollama_chat_client_models",
    "tabbyapi_chat_client_models",
    "tabbyapi_qwen4_client_models",
    "basalt_agentplane_models",
)
