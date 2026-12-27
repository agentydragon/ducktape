"""Check browser module behavior that Debundle relies on when it moves code."""

# gazelle:include_dep //testing/frontend_visual:fixtures

import json
import os
import subprocess
from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import Playwright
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


def resolve(runfiles: Runfiles, path: str) -> Path:
    resolved = runfiles.Rlocation(path)
    assert resolved is not None, path
    return Path(resolved)


def serve_file(url: str, file: Path) -> Route:
    assert file.is_file(), file

    async def get(_: Request) -> FileResponse:
        return FileResponse(file)

    return Route(f"/{url}", get)


@pytest.fixture
def bare_import_routes(runfiles: Runfiles, tmp_path: Path) -> list[Route | Mount]:
    name = "@fixture/diagram"
    entry = tmp_path / "entry.mjs"
    entry.write_text(f"var load = () => import({json.dumps(name)}); var render = () => 42; export {{load, render}};")
    target = tmp_path / "target.mjs"
    target.write_text("globalThis.evaluated++; export const value = 7;")
    html = tmp_path / "probe.html"
    html.write_text("<!doctype html>")

    debundle = resolve(runfiles, os.environ["DEBUNDLE"])
    modules = tmp_path / "modules"
    modules.mkdir()
    (modules / "loader.yaml").write_text("members: [{ selector: { binding: { name: load } } }]\nimports: []\n")
    config = tmp_path / "config.yaml"
    layout = """main_chunk_id: loaders
inputs: { root: ., js_list_path: js-files.txt }
chunks:
  loaders:
    file: entry.mjs
    import_order: [loader]
    unassigned_mode: { kind: inline_in_entry }
    imports: [{ module: loader }]
"""
    config.write_text(layout)
    out = tmp_path / "split"
    command: list[str | Path] = [debundle, "--spec-config", config, "--modules-root", modules, entry, out]
    refused = subprocess.run(command, capture_output=True, text=True, check=False)
    assert refused.returncode == 1, (refused.stdout, refused.stderr)
    assert "must stay in its original module" in json.loads(refused.stdout)["reason"]
    assert not out.exists()
    config.write_text(layout + 'host: { modules: ["@fixture/diagram"] }\n')
    accepted = subprocess.run(command, capture_output=True, text=True, check=False)
    assert accepted.returncode == 0, (accepted.stdout, accepted.stderr)
    assert json.loads(accepted.stdout)["hostModules"] == ["@fixture/diagram"]

    return [
        *(serve_file(file.name, file) for file in [html, entry, target]),
        Mount("/split", app=StaticFiles(directory=out)),
    ]


async def test_bare_import(playwright_driver: Playwright, bare_import_routes: list[Route | Mount]) -> None:
    app = Starlette(routes=bare_import_routes)
    name = "@fixture/diagram"
    maps = {
        "empty": {},
        "global": {"imports": {name: "./target.mjs"}},
        # Only the relocated call's referrer is under this scope.
        "scoped": {"scopes": {"./split/loaders/": {name: "./target.mjs"}}},
    }
    async with serve_app_in_loop(app) as origin:
        for mode, import_map in maps.items():
            for module in ["./entry.mjs", "./split/entry.mjs"]:
                mapped = mode == "global" or (mode == "scoped" and module.startswith("./split/"))
                async with deterministic_browser_context(
                    playwright_driver, viewport={"width": 800, "height": 600}, frozen_now_ms=None
                ) as context:
                    page = await context.new_page()
                    await page.goto(origin + "/probe.html")
                    if import_map:
                        await page.add_script_tag(type="importmap", content=json.dumps(import_map))
                    observed = await page.evaluate(
                        """async module => {
                          globalThis.evaluated = 0;
                          const api = await import(module);
                          const mark = globalThis.evaluated;
                          const a = api.load(), b = api.load();
                          const values = await Promise.allSettled([a,b]);
                          const results = values.map(x => x.status === "fulfilled" ? x.value.value : x.reason.name);
                          return [Object.keys(api), mark, a !== b, results, globalThis.evaluated];
                        }""",
                        module,
                    )
                    assert observed == [
                        ["load", "render"],
                        0,
                        True,
                        [7, 7] if mapped else ["TypeError", "TypeError"],
                        int(mapped),
                    ], (mode, module)
                    fetched = await page.evaluate(
                        "url => performance.getEntriesByName(url, 'resource').length", origin + "/target.mjs"
                    )
                    assert fetched == int(mapped), (mode, module)
                    if mode == "empty":
                        # An unhandled rejection exposes the actual promise and its reason.
                        event = await page.evaluate(
                            """async module => {
                              const {load} = await import(module);
                              let pending;
                              const report = new Promise(resolve => addEventListener("unhandledrejection", e => {
                                e.preventDefault(); resolve([e.promise === pending, e.reason.name]);
                              }, {once:true}));
                              pending = load();
                              return report;
                            }""",
                            module,
                        )
                        assert event == [True, "TypeError"]


@pytest.fixture
def window_replacement_routes(runfiles: Runfiles, tmp_path: Path) -> list[Route | Mount]:
    entry = tmp_path / "entry.mjs"
    entry.write_text("""
        const saved = Array;
        window.Array = 12345;
        const fresh = Array;
        const alias = self.Array;
        const kind = typeof Array;
        globalThis.Array = saved;
        if (fresh !== 12345 || alias !== fresh || kind !== "number" || Array !== saved) throw 1;
        export const result = [saved(3).length, fresh, alias, kind, Array === saved];
    """)
    modules = tmp_path / "modules"
    modules.mkdir()
    (modules / "constructor.yaml").write_text("members: [{ selector: { binding: { name: saved } } }]\nimports: []\n")
    config = tmp_path / "config.yaml"
    config.write_text("""main_chunk_id: main
inputs: { root: ., js_list_path: js-files.txt }
host: { builtins: [ecmascript, window] }
chunks:
  main:
    file: entry.mjs
    import_order: [constructor]
    unassigned_mode: { kind: inline_in_entry }
    imports: [{ module: constructor }]
""")
    out = tmp_path / "split"
    debundle = resolve(runfiles, os.environ["DEBUNDLE"])
    run = subprocess.run(
        [debundle, "--spec-config", config, "--modules-root", modules, entry, out],
        capture_output=True,
        text=True,
        check=False,
    )
    assert run.returncode == 0, (run.stdout, run.stderr)
    assert json.loads(run.stdout)["certificateStartup"]["candidateCertifiedNormal"]
    index = tmp_path / "index.html"
    index.write_text("<!doctype html>")
    return [serve_file("", index), serve_file(entry.name, entry), Mount("/split", app=StaticFiles(directory=out))]


async def test_window_replacement(
    playwright_driver: Playwright, window_replacement_routes: list[Route | Mount]
) -> None:
    app = Starlette(routes=window_replacement_routes)
    async with serve_app_in_loop(app) as origin:
        for url in ["/entry.mjs", "/split/entry.mjs"]:
            async with deterministic_browser_context(
                playwright_driver, viewport={"width": 800, "height": 600}, frozen_now_ms=None
            ) as context:
                page = await context.new_page()
                await page.goto(origin)
                result = await page.evaluate("async url => (await import(url)).result", url)
                assert result == [3, 12345, 12345, "number", True]


async def test_native_metadata_preset(playwright_driver: Playwright, tmp_path: Path) -> None:
    index = tmp_path / "index.html"
    index.write_text("<!doctype html>")
    source = tmp_path / "record.mjs"
    source.write_text(
        "var read = () => import.meta.env.MODE; var meta = () => import.meta; "
        "var render = () => 42; export { read, meta, render };"
    )
    app = Starlette(routes=[serve_file("", index), serve_file(source.name, source)])
    async with (
        serve_app_in_loop(app) as origin,
        deterministic_browser_context(
            playwright_driver, viewport={"width": 800, "height": 600}, frozen_now_ms=None
        ) as context,
    ):
        page = await context.new_page()
        await page.goto(origin)
        observation = await page.evaluate("""async () => {
                const api = await import("/record.mjs");
                const m = api.meta();
                const desc = x => Object.values(Object.getOwnPropertyDescriptors(x)).map(
                    d => [typeof d.value, d.writable, d.enumerable, d.configurable]);
                const initial = [Object.keys(m), desc(m), Object.getPrototypeOf(m) === null,
                    m.url, m.resolve.name, m.resolve.length, m.resolve("./asset.js")];
                let current = {}, calls = 0;
                Object.defineProperty(m, "env", {get() {
                    if (this !== m) throw new Error("wrong getter receiver");
                    calls++; return {MODE: current};
                }});
                const first = api.read(); current = {}; const second = api.read();
                return [Object.keys(api), api.render(), initial, first !== second, second === current, calls];
            }""")
        assert observation == [
            ["meta", "read", "render"],
            42,
            [
                ["url", "resolve"],
                [["string", True, True, True], ["function", True, True, True]],
                True,
                origin + "/record.mjs",
                "resolve",
                1,
                origin + "/asset.js",
            ],
            True,
            True,
            2,
        ]


if __name__ == "__main__":
    pytest_bazel.main()
