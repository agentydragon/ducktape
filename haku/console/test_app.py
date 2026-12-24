"""Haku Console API, response headers and local browser routes."""

from __future__ import annotations

from pathlib import Path

import pytest
import pytest_bazel

from haku.console import app


def test_healthz(client) -> None:
    assert client.get("/healthz").json() == {"status": "ok"}


def test_config_launch_routine_none_when_unconfigured(client) -> None:
    data = client.get("/api/config").json()
    assert data["launch_routine_url"] is None  # no launch capability configured
    assert data["haku_ui_url"] == "https://haku-ui.test"  # required → always present


def test_config_haku_ui_url_surfaced_and_csp_allows_framing_it(make_operator_client) -> None:
    ui = "https://haku-ui.example.test"
    auth_origin = "https://auth.example.test"
    with make_operator_client(haku_ui_url=ui, auth_origin=auth_origin) as c:
        resp = c.get("/api/config")
        assert resp.json()["haku_ui_url"] == ui
        csp = resp.headers["content-security-policy"]
        assert f"frame-src 'self' {ui} {auth_origin}" in csp
        assert "frame-ancestors 'none'" in csp
        assert resp.headers["referrer-policy"] == "no-referrer"
        # Geolocation and screen capture are scoped to the shell origin — never delegated to the
        # framed haku-ui.
        assert resp.headers["permissions-policy"] == "geolocation=(self), display-capture=(self)"


def test_deployment_metadata_comes_from_runtime_image_tags(make_operator_client, monkeypatch) -> None:
    monkeypatch.setenv("HAKU_CONSOLE__IMAGE_TAG", "devel-20260713014452-83da566")
    monkeypatch.setenv("HAKU_CONSOLE__STATIC_IMAGE_TAG", "devel-20260713015518-bfad4bf")

    with make_operator_client() as c:
        assert c.get("/api/deployment").json() == {
            "server": {
                "image_tag": "devel-20260713014452-83da566",
                "source_commit": "83da566",
                "source_commit_url": "https://github.com/agentydragon/ducktape/commit/83da566",
            },
            "frontend": {
                "image_tag": "devel-20260713015518-bfad4bf",
                "source_commit": "bfad4bf",
                "source_commit_url": "https://github.com/agentydragon/ducktape/commit/bfad4bf",
            },
        }


@pytest.fixture
def static_dir(tmp_path: Path) -> Path:
    dist = tmp_path / "dist"
    dist.mkdir()
    (dist / "index.html").write_text("<!doctype html><div id='root'></div>")
    return dist


def test_only_successful_asset_responses_are_immutable(make_operator_client, static_dir: Path) -> None:
    chunks = static_dir / "chunks"
    chunks.mkdir()
    bundle = chunks / "main-abcdef123456.js"
    bundle.write_text("console.log('haku')")
    path = f"/_console/chunks/{bundle.name}"

    with make_operator_client(static_dir=static_dir) as c:
        asset = c.get(path)
        partial = c.get(path, headers={"Range": "bytes=0-6"})
        unchanged = c.get(path, headers={"If-None-Match": asset.headers["etag"]})
        assert asset.status_code == 200
        assert partial.status_code == 206
        assert unchanged.status_code == 304
        for response in (asset, partial, unchanged):
            assert response.headers["cache-control"] == "public, max-age=31536000, immutable"
        assert c.get("/api/config").headers["cache-control"] == "no-store"
        assert c.get("/healthz").headers["cache-control"] == "no-store"


@pytest.mark.parametrize("has_chunks_dir", [False, True])
def test_missing_assets_never_fall_through_to_the_shell(make_client, static_dir: Path, has_chunks_dir: bool) -> None:
    if has_chunks_dir:
        (static_dir / "chunks").mkdir()
    with make_client(static_dir=static_dir) as c:
        missing = c.get("/_console/chunks/main-abcdef123456.js")
        assert missing.status_code == 404
        assert missing.headers["cache-control"] == "no-store"


def test_metrics_not_swallowed_by_spa_fallback(make_client, static_dir: Path) -> None:
    with make_client(static_dir=static_dir) as c:
        assert "process_start_time_seconds" in c.get("/metrics").text


def test_local_shell_serves_console_and_mirrored_routes_without_validators(make_client, static_dir: Path) -> None:
    body = (static_dir / "index.html").read_bytes()
    stale = {"If-None-Match": '"old-shell"', "If-Modified-Since": "Wed, 21 Oct 2099 07:28:00 GMT"}
    with make_client(static_dir=static_dir) as c:
        for path in ("/", "/_console/settings", "/garden/a.md"):
            for shell in (c.get(path), c.get(path, headers=stale)):
                assert shell.status_code == 200
                assert shell.content == body
                assert shell.headers["cache-control"] == "no-store"
                assert "etag" not in shell.headers
                assert "last-modified" not in shell.headers


def test_image_command_dispatches_migration_without_starting_the_api(monkeypatch: pytest.MonkeyPatch) -> None:
    called: list[str] = []
    monkeypatch.setattr(app, "migration_main", lambda: called.append("migrate"))
    monkeypatch.setattr(app, "main", lambda: called.append("serve"))

    app.run_command(["migrate"])

    assert called == ["migrate"]


def test_server_startup_checks_schema_without_applying_migrations(monkeypatch: pytest.MonkeyPatch) -> None:
    class DatabaseUrl:
        @staticmethod
        def get_secret_value() -> str:
            return "postgresql+asyncpg://haku_console:secret@db.example/haku_console"

    class TestSettings:
        database_url = DatabaseUrl()

    checked: list[str] = []

    async def serve_without_binding(_app: object) -> None:
        pass

    monkeypatch.setattr(app, "Settings", TestSettings)
    monkeypatch.setattr(app, "verify_schema", checked.append)
    monkeypatch.setattr(app, "create_app", lambda settings: object())
    # The schema check under test runs before main() serves; stub the serve step so the test
    # neither binds a port nor enters the event loop.
    monkeypatch.setattr(app, "_serve", serve_without_binding)

    app.main()

    assert checked == ["postgresql+asyncpg://haku_console:secret@db.example/haku_console"]


def test_image_command_rejects_unknown_modes() -> None:
    with pytest.raises(SystemExit):
        app.run_command(["unknown"])


if __name__ == "__main__":
    pytest_bazel.main()
