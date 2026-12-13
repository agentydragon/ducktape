"""Check the shared selector context and its named ownership projection."""

import hashlib
import json
import os
from pathlib import Path

import pytest_bazel
from python.runfiles import Runfiles


def test_proposal_fragments(runfiles: Runfiles) -> None:
    def resolve(key: str) -> Path:
        path = runfiles.Rlocation(os.environ[key])
        assert path is not None
        return Path(path)

    canonical_by_chunk = {p["chunk_id"]: p for p in json.loads(resolve("CANONICAL").read_text())["placements"]}
    selected_by_chunk = {p["chunk_id"]: p for p in json.loads(resolve("SELECTED").read_text())["placements"]}
    (chunks,) = (f for f in os.environ["INPUTS"].split() if f.endswith("/chunks"))
    directory = runfiles.Rlocation(chunks)
    assert directory is not None
    expected = {
        "editor": {"linesIntersectAt": "packages/math/line", "triangleIncludesPoint": "packages/math/triangle"},
        "build_environment": {"buildEnvironment": "generated/environment"},
        "locale_en": {"labels": "packages/excalidraw/locales/en"},
        "locale_percentages": {"englishPercentage": "packages/excalidraw/locales/percentages"},
        "package_runtime": {"defineProperty": "generated/package_runtime"},
        "chunk-BLPUKQJE": {"createObject": "generated/esbuild_runtime"},
        "vendor/clsx_lib": {"toVal": "clsx"},
        "vendor/roughjs_lib": {"lineLength": "roughjs/bin/geometry"},
        "main": {
            "calculateContrast": "packages/excalidraw/components/colorpicker/colorpickerutils",
            "getContrastYIQ": "packages/excalidraw/components/colorpicker/colorpickerutils",
        },
    }

    assert set(canonical_by_chunk) == set(selected_by_chunk) == set(expected)
    for chunk, expected_names in expected.items():
        canonical = canonical_by_chunk[chunk]
        selected = selected_by_chunk[chunk]
        digest = hashlib.sha256((Path(directory) / f"{chunk}.js").read_bytes()).hexdigest()
        assert selected["source_sha256"] == canonical["source_sha256"] == digest
        for full, retained in zip(canonical["units"], selected["units"], strict=True):
            assert full["ordinal"] == retained["ordinal"]
            if retained["owner"] is not None:
                assert retained["owner"] == full["owner"]
                assert retained.get("members", {}).items() <= full.get("members", {}).items()

        selected_units = [unit for unit in selected["units"] if unit["owner"] is not None]
        names = {name: unit["owner"] for unit in selected_units for name in unit.get("members", {}).values()}
        assert names == expected_names
        assert len(selected_units) == len(expected_names)

    # The projection drops one member from the same multi-binding selector,
    # and leaves the previously proposed bounds and shape selectors intact.
    editor_names = {
        name: unit["owner"]
        for unit in canonical_by_chunk["editor"]["units"]
        for name in unit.get("members", {}).values()
    }
    assert editor_names["line"] == editor_names["linesIntersectAt"] == "packages/math/line"
    assert (
        editor_names["getVisibleSceneBounds"]
        == editor_names["getBezierValueForT"]
        == "packages/excalidraw/element/bounds"
    )
    assert editor_names["generateRoughOptions"] == "packages/excalidraw/scene/shape"
    assert editor_names["getCurvePathOps"] == "packages/utils/geometry/shape"


if __name__ == "__main__":
    pytest_bazel.main()
