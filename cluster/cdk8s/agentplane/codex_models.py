"""The model catalog LLM ingress serves to Codex."""

import json
from collections.abc import Sequence
from pathlib import Path
from typing import Any

from python.runfiles import Runfiles

from model_catalog.catalog import Provider, Route

_UPSTREAM_MODELS = "ducktape/cluster/cdk8s/agentplane/codex_deployment_models.json"
# The direct OpenAI API pages declare 1,050,000 total context and a 128,000 output
# ceiling, leaving a 922,000 input budget. Astra and Sol list that input limit directly;
# Terra and Luna list the total context and output ceiling.
# https://developers.openai.com/api/docs/models/gpt-6.2-astra
# https://developers.openai.com/api/docs/models/gpt-6.2-sol
# https://developers.openai.com/api/docs/models/gpt-6.1-terra
# https://developers.openai.com/api/docs/models/gpt-6-luna
OPENAI_API_CONTEXT_WINDOW = 1_050_000
OPENAI_API_MAX_OUTPUT_TOKENS = 128_000
OPENAI_API_AUTO_COMPACT_TOKENS = (OPENAI_API_CONTEXT_WINDOW - OPENAI_API_MAX_OUTPUT_TOKENS) * 9 // 10


def _upstream_models(root: Path) -> dict[str, dict[str, Any]]:
    return {entry["slug"]: entry for entry in json.loads((root / _UPSTREAM_MODELS).read_text())["models"]}


def codex_auto_compact_tokens(routes: Sequence[Route]) -> dict[Route, int]:
    """Resolve ModelInfo::auto_compact_token_limit from the pinned Codex deployment catalog."""
    upstream = _upstream_models(Runfiles.CreateOrRaise().root())
    thresholds = {}
    for route in routes:
        entry = upstream[route.model.id]
        window = entry.get("context_window")
        if window is None:
            window = entry.get("max_context_window")
        configured = entry.get("auto_compact_token_limit")
        if window is not None:
            default = window * 9 // 10
            thresholds[route] = default if configured is None else min(configured, default)
        elif configured is not None:
            thresholds[route] = configured
        else:
            raise ValueError(f"The pinned Codex catalog has no compaction limit or context window for {route.model.id}")
    return thresholds


def codex_catalog(routes: Sequence[Route]) -> str | None:
    """Entries for the routes that need one, or None when none does.

    ChatGPT-subscription and direct OpenAI API routes use the separately pinned
    upstream model catalog, with their Agentplane route identity as the slug. A route
    without an entry keeps the metadata Codex falls back to for an unknown slug.
    """
    root = Runfiles.CreateOrRaise().root()
    upstream = _upstream_models(root)
    entries = []
    for route in sorted(routes, key=lambda route: route.id):
        if route.upstream.provider in (Provider.CHATGPT, Provider.OPENAI):
            if (entry := upstream.get(route.model.id)) is None:
                raise ValueError(f"The pinned deployment catalog has no entry for {route.model.id=}")
            serving_entry = {**entry, "slug": route.id}
            if route.upstream.provider is Provider.OPENAI:
                serving_entry["context_window"] = OPENAI_API_CONTEXT_WINDOW
                if "max_context_window" in serving_entry:
                    serving_entry["max_context_window"] = OPENAI_API_CONTEXT_WINDOW
                serving_entry["auto_compact_token_limit"] = OPENAI_API_AUTO_COMPACT_TOKENS
            entries.append(serving_entry)
    return json.dumps({"models": entries}, indent=2, sort_keys=True) if entries else None
