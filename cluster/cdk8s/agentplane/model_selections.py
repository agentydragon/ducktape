"""Explicit consumer policy over canonical routes; no model facts or naming logic."""

from dataclasses import dataclass

from model_catalog.catalog import (
    ANTHROPIC_API_ROUTES,
    ANTIGRAVITY_GEMINI_38_FLASH_HIGH,
    ANTIGRAVITY_GEMINI_FLASH,
    ANTIGRAVITY_GEMINI_FLASH_LITE,
    ANTIGRAVITY_OPUS,
    ANTIGRAVITY_SONNET,
    BASALT_ROUTES,
    GPT6_2_ASTRA_RESPONSES,
    GPT6_RESPONSES_ROUTES,
    HAIKU_5_5_API,
    OPENAI_API_ROUTES,
    Route,
)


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


CHATGPT_SUB_ROUTES = tuple(route for route in GPT6_RESPONSES_ROUTES if route != GPT6_2_ASTRA_RESPONSES)

# Whether staging's central sampler offers the direct Anthropic API routes. They call `api.anthropic.com` with a
# mounted key, so they skip LLM ingress and its LLM route grants. Off (operator, 2026-12-31) until they go through
# LLM ingress.
CENTRAL_SAMPLER_DIRECT_ANTHROPIC = False
CENTRAL_SAMPLER_HAIKU_CANARY = HAIKU_5_5_API
# Exclude the canary so enabling direct Anthropic access leaves Haiku on ingress.
DIRECT_ANTHROPIC_ROUTES = (
    tuple(route for route in ANTHROPIC_API_ROUTES if route != CENTRAL_SAMPLER_HAIKU_CANARY)
    if CENTRAL_SAMPLER_DIRECT_ANTHROPIC
    else ()
)

_COMMON_ROUTES = (*CHATGPT_SUB_ROUTES, *OPENAI_API_ROUTES, *_AGENTPLANE_ANTIGRAVITY_ROUTES)
STAGING_APP_MODELS = HarnessRoutes(
    central_sampler_chat=BASALT_ROUTES,
    claude=_AGENTPLANE_ANTIGRAVITY_ROUTES,
    codex=_COMMON_ROUTES,
    central_sampler=(*_COMMON_ROUTES, CENTRAL_SAMPLER_HAIKU_CANARY, *DIRECT_ANTHROPIC_ROUTES),
)
