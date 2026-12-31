"""Staging's LLM route PolicySets: which Identities may call which LiteLLM routes through LLM ingress."""

from model_catalog.catalog import HAIKU_5_5_API, HIDDEN_ALIASES, Provider
from model_catalog.policies import AGENTPLANE_STAGING_MODEL_LANES, KEY_MODEL_LANES

# A set holds the routes of the accounts that serve its calls, so it names who receives a call's data
# (operator, 2026-12-29: one set each for local LLMs, Anthropic and OpenAI, and Antigravity in a fourth).
LOCAL = "llm-routes-local"
ANTHROPIC = "llm-routes-anthropic"
HAIKU_CANARY = "llm-routes-haiku-canary"
OPENAI = "llm-routes-openai"
GOOGLE = "llm-routes-google"
_SET_PROVIDERS = {
    LOCAL: {Provider.BASALT},
    ANTHROPIC: {Provider.ANTHROPIC_API, Provider.ANTHROPIC_MAX20},
    OPENAI: {Provider.CHATGPT, Provider.OPENAI},
    GOOGLE: {Provider.ANTIGRAVITY, Provider.GOOGLE},
}
_PROVIDER_SET = {provider: name for name, providers in _SET_PROVIDERS.items() for provider in providers}


def account_route_sets() -> dict[str, list[str]]:
    """Each set's name and the route IDs it grants: every route staging's LiteLLM key allows, plus the hidden
    aliases of those routes, since a call names its route as the body's `model`. A route whose provider has no
    set fails synthesis."""
    allowed = list(
        dict.fromkeys(route for lane in AGENTPLANE_STAGING_MODEL_LANES for route in KEY_MODEL_LANES[lane].allowed)
    )
    sets: dict[str, list[str]] = {name: [] for name in _SET_PROVIDERS}
    aliases = [(alias.id, alias.target) for alias in HIDDEN_ALIASES if alias.target in allowed]
    for route_id, route in [*((route.id, route) for route in allowed), *aliases]:
        sets[_PROVIDER_SET[route.upstream.provider]].append(route_id)
    return {name: routes for name, routes in sets.items() if routes}


def route_sets() -> dict[str, list[str]]:
    # The Haiku canary is granted separately before its LiteLLM key admits the route.
    # Do not put it in the shared Anthropic account set.
    return account_route_sets() | {HAIKU_CANARY: [HAIKU_5_5_API.id]}
