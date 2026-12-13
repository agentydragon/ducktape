"""Check the pinned Excalidraw editor and native browser module behavior."""

# gazelle:include_dep //testing/frontend_visual:fixtures

import json
import os
import subprocess
from pathlib import Path

import httpx
import pytest
import pytest_bazel
from playwright.async_api import ConsoleMessage, Error, Page, Playwright, Request as BrowserRequest, Response, expect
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


def bundled_file(runfiles: Runfiles, env_var: str, name: str) -> Path:
    (path,) = (path for path in os.environ[env_var].split() if path.endswith(f"/{name}"))
    return resolve(runfiles, path)


@pytest.fixture(scope="session")
def editor_source(runfiles: Runfiles) -> Path:
    bundle = bundled_file(runfiles, "EXCALIDRAW_OUTPUTS", "bundle")
    roster = bundled_file(runfiles, "EXCALIDRAW_INPUTS", "js-files.txt")
    (name,) = (line.split("\t")[1] for line in roster.read_text().splitlines() if line.startswith("editor.js\t"))
    return bundle / name


def serve_file(url: str, file: Path, *, headers: dict[str, str] | None = None) -> Route:
    assert file.is_file(), file

    async def get(_: Request) -> FileResponse:
        return FileResponse(file, headers=headers)

    return Route(f"/{url}", get)


def install_editor_overlay(
    app: Starlette, source: Path, files: dict[str, Path], *, replacements: set[str] | None = None
) -> None:
    replacements = replacements or {source.name}
    for name in files:
        if name not in replacements and (source.parent / name).exists(follow_symlinks=False):
            raise ValueError(f"the emitted route shadows an original public asset ({name})")
    app.router.routes[:0] = [serve_file(name, path) for name, path in files.items()]


def editor_routes(bundle: Path, index: Path, fonts: Path) -> Starlette:
    return Starlette(
        routes=[
            serve_file("", index, headers={"Permissions-Policy": "unload=(self)"}),
            Mount("/fonts", app=StaticFiles(directory=fonts)),
            Mount("/", app=StaticFiles(directory=bundle, follow_symlink=True)),
        ]
    )


# Capture in the new document, before its first script. Browser getters have
# different identities in every realm, including the initial about:blank.
# Clock identity is a refusal check only. No time samples enter the deployment.
_WINDOW_GUARD = """
(() => {
    const {getOwnPropertyDescriptor: descriptor, getPrototypeOf} = Object;
    const device = window.navigator;
    const proto = getPrototypeOf(device);
    const navigatorGetter = descriptor(window, "navigator").get;
    const scaleGetter = descriptor(window, "devicePixelRatio").get;
    const clock = window.Date, now = clock.now;
    const logger = window.console, log = logger.log;
    const unchanged = key => {
        const getter = descriptor(proto, key).get;
        return () => !descriptor(device, key) && descriptor(proto, key)?.get === getter;
    };
    const platform = unchanged("platform"), userAgent = unchanged("userAgent");
    Object.defineProperty(document, "__checkWindowDeployment", {value: () => {
        return descriptor(window, "navigator")?.get === navigatorGetter &&
            window.navigator === device && navigator === device && getPrototypeOf(device) === proto &&
            platform() && userAgent() && descriptor(window, "devicePixelRatio")?.get === scaleGetter &&
            descriptor(window, "console")?.value === logger && console === logger &&
            descriptor(logger, "log")?.value === log &&
            descriptor(window, "Date")?.value === clock && Date === clock && descriptor(clock, "now")?.value === now;
    }});
})();
"""


async def check_window_deployment(page: Page, deployment: dict) -> None:
    observed = await page.evaluate("""() => {
        if (!document.__checkWindowDeployment()) return null;
        return {
            origin: location.origin,
            devicePixelRatio,
            windowScale: window.devicePixelRatio,
            navigator: {platform: navigator.platform, userAgent: navigator.userAgent},
            features: {
                workerType: typeof Worker,
                topLevel: "top" in window && window.top === self && top === self,
                openFilePicker: "showOpenFilePicker" in window,
                windowPresence: {netscape: "netscape" in window, ResizeObserver: "ResizeObserver" in window}
            }
        };
    }""")
    assert observed is not None, "Window lookup changed"
    assert observed.pop("windowScale") == observed["devicePixelRatio"]
    for key, value in observed.items():
        assert deployment[key] == value, key


@pytest.mark.parametrize(
    "case",
    [
        "clean",
        "own",
        "inherited",
        "other-realm",
        "port",
        "scale",
        "clock",
        "clock-getter",
        "clock-global",
        "console",
        "console-getter",
        "log",
        "log-getter",
    ],
)
async def test_window_deployment(playwright_driver: Playwright, runfiles: Runfiles, case: str) -> None:
    deployment = json.loads(bundled_file(runfiles, "SPEC_INPUTS", "spec/deployment.json").read_text())
    async with deterministic_browser_context(
        playwright_driver, viewport={"width": 1280, "height": 800}, frozen_now_ms=None
    ) as context:
        page = await context.new_page()
        await page.add_init_script(_WINDOW_GUARD)
        html = "<!doctype html>"
        patches = {
            "scale": 'Object.defineProperty(window, "devicePixelRatio", {get() { reads++; return scale; }});',
            "clock": "Date.now = () => 0;",
            "clock-getter": 'Object.defineProperty(Date, "now", {get() { reads++; return original; }});',
            "clock-global": "window.Date = class extends Date {};",
            "console": "window.console = {log: console.log};",
            "console-getter": 'Object.defineProperty(window, "console", {get() { reads++; return logger; }});',
            "log": 'console.log = () => { throw Error("substituted"); };',
            "log-getter": 'Object.defineProperty(console, "log", {get() { reads++; return log; }});',
        }
        if case in patches:
            html += f"""<script>
                let reads = 0;
                const original = Date.now, scale = devicePixelRatio, logger = console, log = logger.log;
                function install() {{ {patches[case]} }}
                install();
            </script>"""
        if case in {"own", "inherited"}:
            target = "navigator" if case == "own" else "Navigator.prototype"
            html += f"""<script>
                const value = navigator.platform;
                let reads = 0;
                Object.defineProperty({target}, "platform", {{
                    configurable: true, enumerable: true,
                    get() {{ if (reads++) throw Error("changed lookup"); return value; }}
                }});
            </script>"""
        await page.route("**/*", lambda route: route.fulfill(content_type="text/html", body=html))
        await page.goto("http://127.0.0.1:8080/" if case == "port" else "http://127.0.0.1/")
        if case == "clean":
            await check_window_deployment(page, deployment)
        elif case == "port":
            with pytest.raises(AssertionError, match="origin"):
                await check_window_deployment(page, deployment)
        elif case == "other-realm":
            # A same-origin frame has distinct native getters, even when both
            # Navigator objects report exactly the same platform.
            assert await page.evaluate("""() => {
                const frame = document.createElement("iframe");
                document.body.append(frame);
                const foreign = frame.contentWindow.Navigator.prototype;
                const descriptor = Object.getOwnPropertyDescriptor(foreign, "platform");
                const original = navigator.platform;
                Object.defineProperty(Navigator.prototype, "platform", descriptor);
                return navigator.platform === original;
            }""")
            with pytest.raises(AssertionError, match="Window lookup changed"):
                await check_window_deployment(page, deployment)
        else:
            with pytest.raises(AssertionError, match="Window lookup changed"):
                await check_window_deployment(page, deployment)
            assert await page.evaluate("reads") == 0


@pytest.fixture
def editor_app(runfiles: Runfiles, editor_source: Path) -> Starlette:
    return editor_routes(
        editor_source.parent,
        bundled_file(runfiles, "EXCALIDRAW_INPUTS", "chunks") / "index.html",
        resolve(runfiles, os.environ["EXCALIDRAW_PACKAGE"]) / "dist/prod/fonts",
    )


async def check_split_scripts(responses: list[Response], targets: dict[str, Path]) -> None:
    loaded = False
    for response in responses:
        if response.ok and response.request.resource_type == "script" and response.url in targets:
            assert await response.body() == targets[response.url].read_bytes(), f"stale split script: {response.url}"
            loaded = True
    assert loaded, "no split module loaded as a script"


async def smoke(playwright_driver: Playwright, origin: str, targets: dict[str, Path] | None = None) -> set[str]:
    async with deterministic_browser_context(
        playwright_driver, viewport={"width": 1280, "height": 800}, frozen_now_ms=None
    ) as context:
        page = await context.new_page()
        errors: list[str] = []
        responses: list[Response] = []

        def on_response(response: Response) -> None:
            if response.status >= 400:
                errors.append(f"{response.status}: {response.url}")
            responses.append(response)

        def on_console(message: ConsoleMessage) -> None:
            if message.type == "error":
                errors.append(message.text)

        def on_page_error(error: Error) -> None:
            errors.append(str(error))

        def on_request_failed(request: BrowserRequest) -> None:
            errors.append(f"{request.url}: {request.failure}")

        page.on("console", on_console)
        page.on("pageerror", on_page_error)
        page.on("response", on_response)
        page.on("requestfailed", on_request_failed)
        await page.goto(origin)
        assert await page.evaluate("location.origin") == origin
        await expect(page.locator(".App-toolbar")).to_be_visible()
        rectangle = page.get_by_test_id("toolbar-rectangle")
        await page.locator("label", has=rectangle).click()
        canvas = page.locator("canvas.excalidraw__canvas.interactive")
        box = await canvas.bounding_box()
        assert box is not None
        await canvas.hover(position={"x": 400, "y": 300})
        await page.mouse.down()
        await page.mouse.move(box["x"] + 600, box["y"] + 450, steps=5)
        await page.mouse.up()
        await expect(page.get_by_test_id("button-undo")).to_be_enabled()

        await page.wait_for_load_state("networkidle")
        assert errors == []
        if targets is not None:
            await check_split_scripts(responses, targets)
        return {response.url for response in responses if response.ok and response.request.resource_type == "script"}


@pytest.mark.parametrize("case", ["script", "fetch", "stale"])
async def test_split_script(playwright_driver: Playwright, tmp_path: Path, case: str) -> None:
    source = tmp_path / "entry.js"
    index = tmp_path / "index.html"
    index.write_text('<script type="module" src="/entry.js"></script>')
    source.write_text('await fetch("./part.js");' if case == "fetch" else 'import "./part.js";')
    emitted = tmp_path / "emitted.js"
    emitted.write_text("export const value = 1;")
    stale = tmp_path / "stale.js"
    stale.write_text("export const value = 2;")
    app = Starlette(routes=[serve_file("", index)])
    install_editor_overlay(app, source, {source.name: source, "part.js": stale if case == "stale" else emitted})
    async with (
        serve_app_in_loop(app) as origin,
        deterministic_browser_context(
            playwright_driver, viewport={"width": 800, "height": 600}, frozen_now_ms=None
        ) as context,
    ):
        page = await context.new_page()
        responses: list[Response] = []

        def collect(response: Response) -> None:
            responses.append(response)

        page.on("response", collect)
        await page.goto(origin, wait_until="networkidle")
        url = f"{origin}/part.js"
        assert url in {response.url for response in responses if response.ok}
        targets = {url: emitted}
        if case == "script":
            await check_split_scripts(responses, targets)
        else:
            reason = "stale split script" if case == "stale" else "no split module loaded as a script"
            with pytest.raises(AssertionError, match=reason):
                await check_split_scripts(responses, targets)


async def test_original_editor_replacement_routes(tmp_path: Path) -> None:
    module = "split/helper.mjs"
    source = tmp_path / "original" / "chunk-HASH.js"
    source.parent.mkdir()
    source.write_text("export const original = true;")
    (source.parent / "provider.js").write_text("export const provider = true;")
    index = tmp_path / "index.html"
    index.write_text("<!doctype html>")
    fonts = tmp_path / "fonts"
    fonts.mkdir()
    certified = tmp_path / "certified"
    (certified / module).parent.mkdir(parents=True)
    (certified / module).write_text("export const scroll = true;")
    (certified / source.name).write_text("export const replacement = true;")
    (certified / "provider.js").write_text("export const provider = false;")

    overlay = {name: certified / name for name in (source.name, module)}
    app = editor_routes(source.parent, index, fonts)
    async with serve_app_in_loop(app) as origin, httpx.AsyncClient(base_url=origin, trust_env=False) as client:
        assert (await client.get(f"/{source.name}")).content == source.read_bytes()
        assert (await client.get(f"/{module}")).status_code == 404
        install_editor_overlay(app, source, overlay)
        for name, file in {
            source.name: certified / source.name,
            module: certified / module,
            "provider.js": source.parent / "provider.js",
        }.items():
            response = await client.get(f"/{name}")
            assert str(response.url) == f"{origin}/{name}"
            assert response.status_code == 200
            assert response.content == file.read_bytes()

    existing = source.parent / module
    existing.parent.mkdir(parents=True)
    existing.write_text("export const original = true;")
    with pytest.raises(ValueError, match="shadows an original public asset"):
        install_editor_overlay(app, source, overlay)


async def test_original_editor(playwright_driver: Playwright, editor_app: Starlette) -> None:
    async with serve_app_in_loop(editor_app) as origin:
        await smoke(playwright_driver, origin)


async def test_operations_split_editor(
    playwright_driver: Playwright, editor_app: Starlette, editor_source: Path, runfiles: Runfiles
) -> None:
    """Serve the placement preview over the stock app and exercise the actual split."""
    report = json.loads(resolve(runfiles, os.environ["EXCALIDRAW_OPERATIONS_REPORT"]).read_text())
    assert report["status"] == "accepted", report
    assert report["mode"] == "placement-only"
    tree = resolve(runfiles, os.environ["EXCALIDRAW_OPERATIONS_TREE"])
    replacements = {move["source"] for move in report["moves"]}
    targets = {move["target"] for move in report["moves"]}
    overlay = {name: tree / name for name in replacements | targets}
    install_editor_overlay(editor_app, editor_source, overlay, replacements=replacements)
    async with serve_app_in_loop(editor_app) as origin:
        scripts = await smoke(playwright_driver, origin, {f"{origin}/{name}": overlay[name] for name in targets})
        assert f"{origin}/{editor_source.name}" in scripts


@pytest.fixture
def bare_import_routes(runfiles: Runfiles, tmp_path: Path) -> list[Route | Mount]:
    name = "@fixture/diagram"
    entry = tmp_path / "entry.mjs"
    entry.write_text(f"var load = () => import({json.dumps(name)}); var render = () => 42; export {{load, render}};")
    target = tmp_path / "target.mjs"
    target.write_text("globalThis.evaluated++; export const value = 7;")
    html = tmp_path / "probe.html"
    html.write_text("<!doctype html>")

    operations = resolve(runfiles, os.environ["OPERATIONS"])
    log = tmp_path / "operations.json"
    log.write_text(json.dumps([{"source": entry.name, "target": "loaders/loader.mjs", "units": [0]}]))
    out = tmp_path / "split"
    refused = subprocess.run([operations, entry, log, out], capture_output=True, text=True, check=False)
    assert refused.returncode == 1, (refused.stdout, refused.stderr)
    assert "must stay in its original module" in json.loads(refused.stdout)["reason"]
    assert not out.exists()
    accepted = subprocess.run(
        [operations, "--browser-empty-import-map", entry, log, out], capture_output=True, text=True, check=False
    )
    assert accepted.returncode == 0, (accepted.stdout, accepted.stderr)
    assert json.loads(accepted.stdout)["browserEmptyImportMap"] is True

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


async def test_native_metadata_preset(playwright_driver: Playwright, editor_app: Starlette, tmp_path: Path) -> None:
    source = tmp_path / "record.mjs"
    source.write_text(
        "var read = () => import.meta.env.MODE; var meta = () => import.meta; "
        "var render = () => 42; export { read, meta, render };"
    )
    editor_app.router.routes.insert(0, serve_file(source.name, source))
    async with (
        serve_app_in_loop(editor_app) as origin,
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
