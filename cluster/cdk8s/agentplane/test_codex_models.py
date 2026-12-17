"""The Codex catalog is read by the Codex the repository pins, with the windows the routes configure."""

import json
import os
import subprocess
from pathlib import Path
from typing import Any

import pytest_bazel
from python.runfiles import Runfiles

from cluster.cdk8s.agentplane.codex_models import codex_catalog
from cluster.cdk8s.agentplane.model_selections import RUNNER_CONTEXT_OVERRIDES, STAGING_APP_MODELS
from cluster.cdk8s.ollama.backend import WYRM2_BACKEND, Backend
from model_catalog.catalog import (
    OPENAI_API_ROUTES,
    TABBYAPI_QWEN_318,
    TABBYAPI_QWEN_ABLITERATED,
    TABBYAPI_QWEN_STOCK,
    Provider,
)


def _codex_reads(catalog: str, directory: Path) -> dict[str, Any]:
    """Slug to entry, as the pinned Codex parses the catalog (it refuses one it cannot use)."""
    path = directory / "catalog.json"
    path.write_text(catalog)
    home = directory / "codex_home"
    home.mkdir()
    result = subprocess.run(
        [
            Runfiles.CreateOrRaise().root() / os.environ["CODEX_BINARY"],
            "-c",
            f"model_catalog_json={json.dumps(str(path))}",
            "debug",
            "models",
        ],
        env={"CODEX_HOME": str(home)},
        capture_output=True,
        text=True,
        check=True,
    )
    return {model["slug"]: model for model in json.loads(result.stdout)["models"]}


def test_pinned_codex_reads_the_catalog(tmp_path: Path) -> None:
    routes = STAGING_APP_MODELS.codex
    catalog = codex_catalog(routes)
    assert catalog is not None
    models = _codex_reads(catalog, tmp_path)

    assert {route.id for route in routes if route.upstream.provider is Provider.CHATGPT} <= models.keys()
    assert {route.id for route in OPENAI_API_ROUTES} <= models.keys()
    astra = models["chatgpt-sub/oai-responses/gpt-6.3-astra"]
    assert astra["context_window"] == 272_000
    assert astra["max_context_window"] == 872_000
    for route in OPENAI_API_ROUTES:
        model = models[route.id]
        assert model["context_window"] == 1_050_000
        assert model["auto_compact_token_limit"] == 829_800
        if "max_context_window" in model:
            assert model["max_context_window"] == 1_050_000
    windows = {route.id: RUNNER_CONTEXT_OVERRIDES[route] for route in routes if route in RUNNER_CONTEXT_OVERRIDES}
    if WYRM2_BACKEND is Backend.BASALT:
        assert not windows
        tabby_ids = {TABBYAPI_QWEN_STOCK.id, TABBYAPI_QWEN_318.id, TABBYAPI_QWEN_ABLITERATED.id}
        assert tabby_ids.isdisjoint({entry["slug"] for entry in json.loads(catalog)["models"]})
    else:
        assert windows
    assert windows.items() <= {slug: model["context_window"] for slug, model in models.items()}.items()


if __name__ == "__main__":
    pytest_bazel.main()
