from __future__ import annotations

import gzip
from pathlib import Path

import pytest
import pytest_bazel

from agentplane.app.frontend.serving.static_site import assemble_site


def test_etags_follow_content_not_size(tmp_path: Path) -> None:
    # Bazel gives every build the same mtime, so a same-size rebuild must still change the ETag.
    for build, text in (("old", "console.log(1);"), ("new", "console.log(2);")):
        (tmp_path / build / "dist" / "chunks").mkdir(parents=True)
        (tmp_path / build / "dist" / "main.js").write_text(text)
        (tmp_path / build / "dist" / "chunks" / "a-1.js").write_text("export {};")
    old = {f.uri: f.etag for f in assemble_site([tmp_path / "old" / "dist"], tmp_path / "old-site")}
    new = {f.uri: f.etag for f in assemble_site([tmp_path / "new" / "dist"], tmp_path / "new-site")}

    assert old.keys() == new.keys() == {"/main.js", "/chunks/a-1.js"}
    assert old["/main.js"] != new["/main.js"]
    assert old["/chunks/a-1.js"] == new["/chunks/a-1.js"]


def test_merges_inputs_with_gzip_copies(tmp_path: Path) -> None:
    (tmp_path / "dist").mkdir()
    script = "const value = 'repeated text';\n" * 100
    (tmp_path / "dist" / "main.js").write_text(script)
    (tmp_path / "dist" / "favicon.png").write_bytes(b"\x89PNG" * 100)
    (tmp_path / "sw.js").write_text("self;")

    site = assemble_site([tmp_path / "dist", tmp_path / "sw.js"], tmp_path / "site")

    assert {f.uri for f in site} == {"/main.js", "/favicon.png", "/sw.js"}
    assert gzip.decompress((tmp_path / "site" / "main.js.gz").read_bytes()).decode() == script
    # Not a text format, and gzip would grow the five-byte worker.
    assert not (tmp_path / "site" / "favicon.png.gz").exists()
    assert not (tmp_path / "site" / "sw.js.gz").exists()


def test_rejects_two_inputs_for_one_path(tmp_path: Path) -> None:
    (tmp_path / "dist").mkdir()
    (tmp_path / "dist" / "sw.js").write_text("1")
    (tmp_path / "sw.js").write_text("2")
    with pytest.raises(ValueError, match="same path"):
        assemble_site([tmp_path / "dist", tmp_path / "sw.js"], tmp_path / "site")


def test_rejects_paths_the_nginx_map_cannot_hold_unquoted(tmp_path: Path) -> None:
    (tmp_path / "dist").mkdir()
    (tmp_path / "dist" / "it's.js").write_text("1")
    with pytest.raises(ValueError, match="cannot serve"):
        assemble_site([tmp_path / "dist"], tmp_path / "site")


if __name__ == "__main__":
    pytest_bazel.main()
