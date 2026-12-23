import os
from email.utils import formatdate
from pathlib import Path

import pytest
import pytest_bazel
from starlette.applications import Starlette
from starlette.testclient import TestClient

from util.vite_bundle_files import ViteBundleFiles

# starlette.testclient imports httpx2 at runtime.
# gazelle:include_dep @pypi//httpx2

# Bazel gives every output the same mtime.
MTIME = 1_672_560_000


def _write(path: Path, content: str) -> None:
    path.parent.mkdir(exist_ok=True)
    path.write_text(content, encoding="utf-8")
    os.utime(path, (MTIME, MTIME))


@pytest.fixture
def client(tmp_path: Path) -> TestClient:
    _write(tmp_path / "index.html", '<script src="/chunks/vendor-aaaa.js">')
    _write(tmp_path / "main.js", 'import "./chunks/vendor-aaaa.js"')
    _write(tmp_path / "chunks" / "vendor-aaaa.js", "// vendor")
    app = Starlette()
    app.mount("/static", ViteBundleFiles(directory=tmp_path, html=True))
    return TestClient(app)


@pytest.mark.parametrize("name", ["index.html", "main.js"])
def test_same_size_rebuild_is_picked_up(client: TestClient, tmp_path: Path, name: str) -> None:
    first = client.get(f"/static/{name}")
    validator = {"If-None-Match": first.headers["etag"]}
    unchanged = client.get(f"/static/{name}", headers=validator)
    assert (first.status_code, unchanged.status_code) == (200, 304)
    assert first.headers["cache-control"] == unchanged.headers["cache-control"] == "no-cache"

    _write(tmp_path / name, first.text.replace("aaaa", "bbbb"))
    assert "vendor-bbbb" in client.get(f"/static/{name}", headers=validator).text


def test_mtime_never_validates(client: TestClient) -> None:
    """Browsers hold a Last-Modified date from the plain StaticFiles that served these apps before."""
    response = client.get("/static/main.js", headers={"If-Modified-Since": formatdate(MTIME, usegmt=True)})
    assert response.status_code == 200
    assert "last-modified" not in response.headers


def test_directory_page_is_revalidated(client: TestClient) -> None:
    assert client.get("/static/").headers["cache-control"] == "no-cache"


def test_hashed_chunks_are_cached_for_good_but_a_missing_one_is_not(client: TestClient) -> None:
    assert "immutable" in client.get("/static/chunks/vendor-aaaa.js").headers["cache-control"]
    missing = client.get("/static/chunks/vendor-gone.js")
    assert missing.status_code == 404
    assert "cache-control" not in missing.headers


if __name__ == "__main__":
    pytest_bazel.main()
