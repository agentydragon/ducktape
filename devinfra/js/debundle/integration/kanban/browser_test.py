"""Render the published Kanban client and its split in Chromium and compare the pages."""

# gazelle:include_dep //testing/frontend_visual:fixtures

import asyncio
import json
import os
from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import Error, Playwright, Response, expect
from python.runfiles import Runfiles
from starlette.applications import Starlette
from starlette.requests import Request
from starlette.responses import FileResponse
from starlette.routing import Mount, Route
from starlette.staticfiles import StaticFiles

from testing.asgi import serve_app_in_loop
from testing.frontend_visual.context import deterministic_browser_context

pytest_plugins = ("testing.frontend_visual.fixtures",)
pytestmark = pytest.mark.asyncio(loop_scope="session")


def resolve(runfiles: Runfiles, env_var: str) -> Path:
    resolved = runfiles.Rlocation(os.environ[env_var])
    assert resolved is not None, env_var
    return Path(resolved)


def client(web_ui: Path, split: Path | None = None) -> Starlette:
    """The static client without its server. Files in `split` replace or join the published assets."""

    async def index(_: Request) -> FileResponse:
        return FileResponse(web_ui / "index.html")

    async def asset(request: Request) -> FileResponse:
        name = request.path_params["name"]
        emitted = split / name if split is not None else None
        return FileResponse(emitted if emitted is not None and emitted.is_file() else web_ui / "assets" / name)

    return Starlette(
        routes=[
            Route("/", index),
            Route("/assets/{name:path}", asset),
            Mount("/", app=StaticFiles(directory=web_ui, follow_symlink=True)),
        ]
    )


async def render(playwright_driver: Playwright, app: Starlette) -> tuple[str, set[str]]:
    """The settled page's markup and the paths of the scripts it loaded."""
    async with (
        serve_app_in_loop(app) as origin,
        deterministic_browser_context(
            playwright_driver, viewport={"width": 1280, "height": 800}, frozen_now_ms=None
        ) as context,
    ):
        page = await context.new_page()
        errors: list[str] = []
        scripts: set[str] = set()

        def on_page_error(error: Error) -> None:
            errors.append(str(error))

        def on_response(response: Response) -> None:
            if response.ok and response.request.resource_type == "script":
                scripts.add(response.url.removeprefix(f"{origin}/assets/"))

        page.on("pageerror", on_page_error)
        page.on("response", on_response)
        await page.goto(origin)
        # The client's own screen for a missing server: React, the router and the data hooks have all run.
        await expect(page.get_by_text("Disconnected from")).to_be_visible()
        markup = await page.locator("#root").inner_html()
        assert errors == []
        return markup, scripts


async def test_split_renders_the_same_page(playwright_driver: Playwright, runfiles: Runfiles, tmp_path: Path) -> None:
    web_ui = resolve(runfiles, "KANBAN_WEB_UI")
    split = tmp_path / "split"
    report = tmp_path / "report.json"
    process = await asyncio.create_subprocess_exec(resolve(runfiles, "KANBAN_SPLIT"), split, report)
    assert await process.wait() == 0
    result = json.loads(report.read_text())
    assert result["verdict"]["status"] == "accepted", result["verdict"].get("reason")

    published, _ = await render(playwright_driver, client(web_ui))
    emitted, scripts = await render(playwright_driver, client(web_ui, split))
    assert emitted == published
    assert {str(file.relative_to(split)) for file in split.rglob("*.mjs")} <= scripts


if __name__ == "__main__":
    pytest_bazel.main()
