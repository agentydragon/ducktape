"""Staging's LLM route PolicySets: which Identities may call which LiteLLM routes through LLM ingress."""

from model_catalog.catalog import HIDDEN_ALIASES, Provider, RouteAlias
from model_catalog.policies import AGENTPLANE_STAGING_MODEL_LANES, KEY_MODEL_LANES

# A set holds the routes of the accounts that serve its calls, so it names who receives a call's data
# (operator, 2026-12-29: one set each for local LLMs, Anthropic and OpenAI, and Antigravity in a fourth).
_SET_PROVIDERS = {
    "llm-routes-local": {Provider.BASALT},
    "llm-routes-anthropic": {Provider.ANTHROPIC_API, Provider.ANTHROPIC_MAX20},
    "llm-routes-openai": {Provider.CHATGPT, Provider.OPENAI},
    "llm-routes-google": {Provider.ANTIGRAVITY, Provider.GOOGLE},
}
_PROVIDER_SET = {provider: name for name, providers in _SET_PROVIDERS.items() for provider in providers}


def route_sets() -> dict[str, list[str]]:
    """Each set's name and the route IDs it grants: every route staging's LiteLLM key allows, plus the hidden
    aliases of those routes, since a call names its route as the body's `model`. A route whose provider has no
    set fails synthesis."""
    allowed = list(
        dict.fromkeys(entry for lane in AGENTPLANE_STAGING_MODEL_LANES for entry in KEY_MODEL_LANES[lane].allowed)
    )
    sets: dict[str, list[str]] = {name: [] for name in _SET_PROVIDERS}
    for entry in [*allowed, *(alias for alias in HIDDEN_ALIASES if alias.target in allowed)]:
        route = entry.target if isinstance(entry, RouteAlias) else entry
        sets[_PROVIDER_SET[route.upstream.provider]].append(entry.id)
    return {name: routes for name, routes in sets.items() if routes}
