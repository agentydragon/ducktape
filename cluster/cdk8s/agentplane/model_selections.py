"""Explicit consumer policy over canonical routes; no model facts or naming logic."""

from dataclasses import dataclass

from agentplane.llm_ingress import config_pb2
from cluster.cdk8s.ollama.backend import WYRM2_BACKEND, Backend
from model_catalog.catalog import (
    ANTHROPIC_API_ROUTES,
    ANTIGRAVITY_GEMINI_38_FLASH_HIGH,
    ANTIGRAVITY_GEMINI_FLASH,
    ANTIGRAVITY_GEMINI_FLASH_LITE,
    ANTIGRAVITY_OPUS,
    ANTIGRAVITY_SONNET,
    BASALT_MUSE,
    BASALT_QWEN4_ABLITERATED,
    GPT6_2_ASTRA_RESPONSES,
    GPT6_RESPONSES_ROUTES,
    OPENAI_API_ROUTES,
    QWEN4_35B_A3B,
    TABBYAPI_QWEN_318,
    TABBYAPI_QWEN_ABLITERATED,
    TABBYAPI_QWEN_STOCK,
    Route,
)
from model_catalog.policies import AGENTPLANE_BASALT_ROUTES


@dataclass(frozen=True)
class HarnessRoutes:
    """Generation-time selections retained until app and ingress settings are emitted."""

    claude: tuple[Route, ...]
    # Routes offered by Codex through the Responses API.
    codex: tuple[Route, ...]
    # Routes offered by the service-side central sampler. This is independent of Codex so
    # API-only models never become Codex models through the subscription-compatible wrapper.
    central_sampler: tuple[Route, ...] = ()
    central_sampler_chat: tuple[Route, ...] = ()

    @property
    def all(self) -> tuple[Route, ...]:
        return tuple(dict.fromkeys((*self.claude, *self.codex, *self.central_sampler)))


# Agentplane's hosted Claude and Codex pickers share the supported Antigravity Claude
# and Gemini routes. Claude uses Anthropic Messages; the central sampler reaches the same upstream
# through LiteLLM's Responses-to-Messages bridge.
_AGENTPLANE_ANTIGRAVITY_ROUTES = (
    ANTIGRAVITY_OPUS,
    ANTIGRAVITY_SONNET,
    ANTIGRAVITY_GEMINI_FLASH,
    ANTIGRAVITY_GEMINI_FLASH_LITE,
    ANTIGRAVITY_GEMINI_38_FLASH_HIGH,
)


def chat_completions_id(route: Route, responses_routes: tuple[Route, ...]) -> str:
    return f"{route.id}-chat-completions" if route in responses_routes else route.id


CHATGPT_SUB_ROUTES = tuple(route for route in GPT6_RESPONSES_ROUTES if route != GPT6_2_ASTRA_RESPONSES)
TABBY_FLASH_NEXT_CHAT_ROUTES = (TABBYAPI_QWEN_STOCK, TABBYAPI_QWEN_318, TABBYAPI_QWEN_ABLITERATED)
# These routes share the 1M Qwen Chat Completions policy. Only the selected backend's route is
# exposed for Wyrm2.
QWEN4_CHAT_ROUTES = (QWEN4_35B_A3B, BASALT_QWEN4_ABLITERATED)


def staging_app_models_for_backend(backend: Backend) -> HarnessRoutes:
    """Select routes for the configured Wyrm2 backend without exposing its retired peer."""
    common_routes = (*CHATGPT_SUB_ROUTES, *OPENAI_API_ROUTES, *_AGENTPLANE_ANTIGRAVITY_ROUTES)
    if backend is Backend.BASALT:
        return HarnessRoutes(
            central_sampler_chat=AGENTPLANE_BASALT_ROUTES,
            claude=_AGENTPLANE_ANTIGRAVITY_ROUTES,
            codex=common_routes,
            central_sampler=(*common_routes, *ANTHROPIC_API_ROUTES),
        )
    if backend is Backend.TABBYAPI:
        return HarnessRoutes(
            central_sampler_chat=(*TABBY_FLASH_NEXT_CHAT_ROUTES, QWEN4_35B_A3B),
            claude=_AGENTPLANE_ANTIGRAVITY_ROUTES,
            codex=(*common_routes, *TABBY_FLASH_NEXT_CHAT_ROUTES),
            central_sampler=(*common_routes, TABBYAPI_QWEN_STOCK, *ANTHROPIC_API_ROUTES),
        )
    raise ValueError(f"Unsupported Wyrm2 backend: {backend}")


STAGING_APP_MODELS = staging_app_models_for_backend(WYRM2_BACKEND)
HAKU_MODEL_ROUTE = BASALT_MUSE if WYRM2_BACKEND is Backend.BASALT else TABBYAPI_QWEN_STOCK
HAKU_REASONING_EFFORT = "high" if WYRM2_BACKEND is Backend.BASALT else "medium"

# Client context budgets, not inferred from Ollama num_ctx or provider limits. The ingress serves
# Claude's as `Model` settings; `codex_models.py` turns Codex's into catalog entries.
RUNNER_CONTEXT_OVERRIDES = {
    TABBYAPI_QWEN_318: 256 * 1024,
    TABBYAPI_QWEN_ABLITERATED: 256 * 1024,
    TABBYAPI_QWEN_STOCK: 256 * 1024,
}


def model_configs(models: HarnessRoutes) -> list[config_pb2.Model]:
    return [
        config_pb2.Model(model=route.id, total_context_budget_tokens=RUNNER_CONTEXT_OVERRIDES[route])
        for route in sorted(models.claude, key=lambda route: route.id)
        if route in RUNNER_CONTEXT_OVERRIDES
    ]
