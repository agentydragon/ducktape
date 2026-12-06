"""Cross-language consumers receive generated projections of canonical selections."""

import json

import pytest_bazel
from python.runfiles import Runfiles

from model_catalog.nix import ATLAS_OUTPUT_PATH, OUTPUT_PATH, atlas_opencode_models, claude_wrapper_models


def test_wrapper_projection_matches_committed_json() -> None:
    assert claude_wrapper_models() == json.loads(
        (Runfiles.CreateOrRaise().root() / f"ducktape/{OUTPUT_PATH}").read_text()
    )


def test_atlas_projection_matches_committed_json() -> None:
    assert atlas_opencode_models() == json.loads(
        (Runfiles.CreateOrRaise().root() / f"ducktape/{ATLAS_OUTPUT_PATH}").read_text()
    )


if __name__ == "__main__":
    pytest_bazel.main()
