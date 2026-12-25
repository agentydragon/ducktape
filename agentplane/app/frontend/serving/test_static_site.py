from __future__ import annotations

import gzip
import re
from pathlib import Path

import brotli
import pytest
import pytest_bazel

from agentplane.app.frontend.serving.static_site import assemble_site

PAGE = "<!doctype html>\n<html>\n  <head>\n    <title>test page</title>\n  </head>\n</html>\n"
BUILD_META = re.compile(r'<meta name="agentplane-build" content="([0-9a-f]{32})" />')


def served_build(site_dir: Path) -> str:
    match = BUILD_META.search((site_dir / "index.html").read_text())
    assert match is not None
    return match[1]


def test_etags_follow_content_not_size(tmp_path: Path) -> None:
    # Bazel gives every build the same mtime, so a same-size rebuild must still change the ETag.
    for build, text in (("old", "console.log(1);"), ("new", "console.log(2);")):
        (tmp_path / build / "dist" / "chunks").mkdir(parents=True)
        (tmp_path / build / "dist" / "main.js").write_text(text)
        (tmp_path / build / "dist" / "chunks" / "a-1.js").write_text("export {};")
        (tmp_path / build / "dist" / "index.html").write_text(PAGE)
    old = {f.uri: f.etag for f in assemble_site([tmp_path / "old" / "dist"], tmp_path / "old-site", "/index.html")}
    new = {f.uri: f.etag for f in assemble_site([tmp_path / "new" / "dist"], tmp_path / "new-site", "/index.html")}

    assert old.keys() == new.keys() == {"/main.js", "/chunks/a-1.js", "/index.html"}
    assert old["/main.js"] != new["/main.js"]
    assert old["/chunks/a-1.js"] == new["/chunks/a-1.js"]
    # The page's own bytes did not change, but a reload would bring new code, so its build ID and ETag move.
    assert served_build(tmp_path / "old-site") != served_build(tmp_path / "new-site")
    assert old["/index.html"] != new["/index.html"]


def test_build_id_repeats_for_the_same_files(tmp_path: Path) -> None:
    (tmp_path / "dist").mkdir()
    (tmp_path / "dist" / "main.js").write_text("console.log(1);")
    (tmp_path / "dist" / "index.html").write_text(PAGE)
    first = assemble_site([tmp_path / "dist"], tmp_path / "first", "/index.html")
    second = assemble_site([tmp_path / "dist"], tmp_path / "second", "/index.html")

    assert first == second
    stamped = (tmp_path / "first" / "index.html").read_text()
    assert len(BUILD_META.findall(stamped)) == 1
    assert stamped.index("agentplane-build") < stamped.index("</head>")


def test_merges_inputs_with_compressed_copies(tmp_path: Path) -> None:
    (tmp_path / "dist").mkdir()
    script = "const value = 'repeated text';\n" * 100
    (tmp_path / "dist" / "main.js").write_text(script)
    (tmp_path / "dist" / "favicon.png").write_bytes(b"\x89PNG" * 100)
    (tmp_path / "dist" / "index.html").write_text(PAGE)
    (tmp_path / "sw.js").write_text("self;")

    site = assemble_site([tmp_path / "dist", tmp_path / "sw.js"], tmp_path / "site", "/index.html")

    assert {f.uri for f in site} == {"/main.js", "/favicon.png", "/index.html", "/sw.js"}
    assert brotli.decompress((tmp_path / "site" / "main.js.br").read_bytes()).decode() == script
    assert gzip.decompress((tmp_path / "site" / "main.js.gz").read_bytes()).decode() == script
    # Not a text format, and compression would grow the five-byte worker.
    for unshrunk in ("favicon.png", "sw.js"):
        assert not (tmp_path / "site" / f"{unshrunk}.br").exists()
        assert not (tmp_path / "site" / f"{unshrunk}.gz").exists()


def test_rejects_two_inputs_for_one_path(tmp_path: Path) -> None:
    (tmp_path / "dist").mkdir()
    (tmp_path / "dist" / "sw.js").write_text("1")
    (tmp_path / "sw.js").write_text("2")
    with pytest.raises(ValueError, match="same path"):
        assemble_site([tmp_path / "dist", tmp_path / "sw.js"], tmp_path / "site", "/index.html")


def test_rejects_paths_the_nginx_map_cannot_hold_unquoted(tmp_path: Path) -> None:
    (tmp_path / "dist").mkdir()
    (tmp_path / "dist" / "it's.js").write_text("1")
    with pytest.raises(ValueError, match="cannot serve"):
        assemble_site([tmp_path / "dist"], tmp_path / "site", "/index.html")


def test_rejects_a_missing_build_id_page(tmp_path: Path) -> None:
    (tmp_path / "dist").mkdir()
    (tmp_path / "dist" / "main.js").write_text("1")
    with pytest.raises(ValueError, match="no input serves"):
        assemble_site([tmp_path / "dist"], tmp_path / "site", "/index.html")


if __name__ == "__main__":
    pytest_bazel.main()
