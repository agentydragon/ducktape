from dataclasses import replace

import pytest
import pytest_bazel

from devinfra.buildbuddy.ci.bes import Output
from devinfra.ci.release_assets import resolve_asset_output

BIN = "bazel-out/k8-fastbuild/bin"


def out(path: str, label: str = "//:a") -> Output:
    return Output(label=label, path=path, uri="u", digest="d", output_group="default")


def test_one_distinct_default_output_after_filtering_aspects() -> None:
    asset = out(f"{BIN}/a.whl")
    by_label = {"//:a": [replace(asset, output_group="_validation"), replace(asset, aspect="mypy"), asset, asset]}
    assert resolve_asset_output(by_label, "//:a", "a.whl") == asset


@pytest.mark.parametrize(
    ("outputs", "error"),
    [
        ([], "not reported"),
        ([replace(out(f"{BIN}/lint.txt"), aspect="mypy")], "not reported"),
        ([out(f"{BIN}/a.whl"), out(f"{BIN}/extra.txt")], "default outputs"),
        ([out(f"{BIN}/renamed.whl")], "filename"),
    ],
    ids=["missing", "aspect-only", "ambiguous", "wrong-name"],
)
def test_asset_resolution_fails_loudly_before_publication(outputs: list[Output], error: str) -> None:
    with pytest.raises(ValueError, match=error):
        resolve_asset_output({"//:a": outputs}, "//:a", "a.whl")


if __name__ == "__main__":
    pytest_bazel.main()
