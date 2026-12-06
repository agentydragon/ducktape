"""Check the pinned Excalidraw editor and native browser module behavior."""

# gazelle:include_dep //testing/frontend_visual:fixtures

import asyncio
import json
import os
import subprocess
from pathlib import Path, PurePosixPath
from typing import NotRequired, TypedDict

import httpx
import pytest
import pytest_bazel
from playwright.async_api import ConsoleMessage, Error, Playwright, Request as BrowserRequest, Response, expect
from python.runfiles import Runfiles
from starlette.applications import Starlette
from starlette.requests import Request
from starlette.responses import FileResponse
from starlette.routing import Mount, Route
from starlette.staticfiles import StaticFiles

from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.asgi import serve_app_in_loop
from testing.frontend_visual.context import deterministic_browser_context

pytest_plugins = ("testing.frontend_visual.fixtures",)
pytestmark = pytest.mark.asyncio(loop_scope="session")

SCROLL = "packages/excalidraw/scene/scroll.mjs"
FILE_SYSTEM_FAMILIES = ("file-open-", "directory-open-", "file-save-")


class ResolvedMove(TypedDict):
    chunk: str
    owner: str
    units: list[int]
    source: str
    target: str
    members: dict[str, dict[str, str]]


class RandomDraw(TypedDict):
    bits: str
    radix36: str


class BrowserDeployment(TypedDict):
    random: list[RandomDraw]
    now: list[int]
    clipboard: dict[str, bool]
    workerType: str
    platform: str
    userAgent: str


class CoreJSRun(TypedDict):
    end: str
    module: NotRequired[str]
    ordinal: NotRequired[int]
    reason: NotRequired[str]
    evaluated: dict[str, list[int]]
    declarations: dict[str, dict[str, list[str]]]
    output: list[str]
    registrations: list[dict[str, str]]
    calls: list[str]
    removals: list[dict[str, str]]
    listenerArguments: list[dict[str, str | bool]]
    reactRoot: dict[str, bool]
    canvas2d: list[int]
    imageSources: list[str | None]
    imports: list[str]
    randomConsumed: int
    nowConsumed: int
    queuedMicrotasks: int
    messageChannels: dict[str, int]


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


def replay_app(bundle: Path, index: Path, fonts: Path) -> Starlette:
    return Starlette(
        routes=[
            serve_file("", index, headers={"Permissions-Policy": "unload=(self)"}),
            Mount("/fonts", app=StaticFiles(directory=fonts)),
            Mount("/", app=StaticFiles(directory=bundle, follow_symlink=True)),
        ]
    )


@pytest.fixture
def editor_app(runfiles: Runfiles, editor_source: Path) -> Starlette:
    return replay_app(
        editor_source.parent,
        bundled_file(runfiles, "EXCALIDRAW_INPUTS", "chunks") / "index.html",
        resolve(runfiles, os.environ["EXCALIDRAW_PACKAGE"]) / "dist/prod/fonts",
    )


@pytest.fixture(scope="session")
def editor_providers(runfiles: Runfiles, editor_source: Path) -> list[str]:
    metafile = bundled_file(runfiles, "EXCALIDRAW_OUTPUTS", "bundle_metadata.json")
    outputs = json.loads(metafile.read_text())["outputs"]
    (output,) = (path for path in outputs if PurePosixPath(path).name == editor_source.name)
    bundle = PurePosixPath(output).parent
    return [
        PurePosixPath(dependency["path"]).relative_to(bundle).as_posix()
        for dependency in outputs[output]["imports"]
        if dependency["kind"] == "import-statement" and not dependency.get("external")
    ]


async def smoke(
    playwright_driver: Playwright,
    origin: str,
    source: Path,
    providers: list[str],
    *,
    served_files: dict[str, Path] | None = None,
    trace_startup: bool = False,
    replay_deployment: BrowserDeployment | None = None,
) -> dict[str, object]:
    editor = source.name
    async with deterministic_browser_context(
        playwright_driver, viewport={"width": 1280, "height": 800}, frozen_now_ms=None
    ) as context:
        page = await context.new_page()
        if trace_startup:
            await page.add_init_script(
                """(replay => {
                if (globalThis !== globalThis.top) return;
                const rows = globalThis.__debundleStartupRegistrations = [];
                const calls = globalThis.__debundleStartupCalls = [];
                const random = [];
                const now = [];
                const api = navigator.clipboard;
                const clipboard = {
                    available: 'clipboard' in navigator, readText: !!api && 'readText' in api,
                    writeText: !!api && 'writeText' in api, write: !!api && 'write' in api,
                    item: 'ClipboardItem' in window, toBlob: 'toBlob' in HTMLCanvasElement.prototype,
                };
                const deployment = {random, now, clipboard, workerType: typeof Worker,
                    platform: navigator.platform, userAgent: navigator.userAgent};
                const eventTarget = EventTarget.prototype;
                const add = eventTarget.addEventListener;
                const remove = eventTarget.removeEventListener;
                const removals = globalThis.__debundleStartupRemovals = [];
                const images = [];
                const canvases = [];
                const contexts = [];
                const getContext = Object.getOwnPropertyDescriptor(HTMLCanvasElement.prototype, 'getContext');
                Object.defineProperty(HTMLCanvasElement.prototype, 'getContext', {...getContext, value: function(...args) {
                    const result = Reflect.apply(getContext.value, this, args);
                    calls.push('getContext');
                    contexts.push({canvas: canvases.indexOf(this), kind: args[0], filter: !!result && 'filter' in result});
                    return result;
                }});
                const create = Object.getOwnPropertyDescriptor(Document.prototype, 'createElement');
                const getAttribute = Element.prototype.getAttribute;
                Object.defineProperty(Document.prototype, 'createElement', {...create, value: function(...args) {
                    const element = Reflect.apply(create.value, this, args);
                    if (this === document && element instanceof HTMLCanvasElement) canvases.push(element);
                    if (this === document && element instanceof HTMLImageElement) images.push(element);
                    return element;
                }});
                const randomDescriptor = Object.getOwnPropertyDescriptor(Math, 'random');
                const nativeRandom = randomDescriptor.value;
                const numberToString = Number.prototype.toString;
                const apply = Reflect.apply;
                const bytes = new DataView(new ArrayBuffer(8));
                const replayValues = replay?.random.map(({bits}) => {
                    bytes.setBigUint64(0, BigInt('0x' + bits));
                    return bytes.getFloat64(0);
                });
                let recording = true;
                const microtasks = {queued: 0, delivered: 0};
                const queue = Object.getOwnPropertyDescriptor(globalThis, 'queueMicrotask');
                Object.defineProperty(globalThis, 'queueMicrotask', {...queue, value: function(callback) {
                    if (!recording || typeof callback !== 'function') return apply(queue.value, this, arguments);
                    const result = apply(queue.value, this, [function(...args) {
                        if (recording) microtasks.delivered++;
                        return apply(callback, this, args);
                    }]);
                    calls.push('queueMicrotask');
                    microtasks.queued++;
                    return result;
                }});
                const nowDescriptor = Object.getOwnPropertyDescriptor(Date, 'now');
                Object.defineProperty(Date, 'now', {...nowDescriptor, value: function() {
                    if (!recording) return apply(nowDescriptor.value, this, arguments);
                    if (replay && now.length >= replay.now.length) {
                        overran = true;
                        throw new Error('Date.now exhausted the startup input');
                    }
                    const value = replay ? replay.now[now.length] : apply(nowDescriptor.value, this, arguments);
                    calls.push('Date.now');
                    now.push(value);
                    return value;
                }});
                const channelTrace = {created: 0, portReads: [], startedPorts: 0, handlers: [], posts: 0};
                const knownChannels = new WeakSet();
                const knownPorts = new WeakSet();
                const startedPorts = new WeakSet();
                const channelDescriptor = Object.getOwnPropertyDescriptor(globalThis, 'MessageChannel');
                const channelPrototype = MessageChannel.prototype;
                const portPrototype = MessagePort.prototype;
                const portDescriptors = ['port1', 'port2'].map(key => [key,
                    Object.getOwnPropertyDescriptor(channelPrototype, key)]);
                const handlerDescriptor = Object.getOwnPropertyDescriptor(portPrototype, 'onmessage');
                const postDescriptor = Object.getOwnPropertyDescriptor(portPrototype, 'postMessage');
                Object.defineProperty(globalThis, 'MessageChannel', {...channelDescriptor,
                    value: new Proxy(channelDescriptor.value, {construct(target, args, newTarget) {
                        const channel = Reflect.construct(target, args, newTarget);
                        if (recording) {
                            knownChannels.add(channel);
                            calls.push('MessageChannel');
                            channelTrace.created++;
                        }
                        return channel;
                    }})});
                for (const [key, descriptor] of portDescriptors) {
                    Object.defineProperty(channelPrototype, key, {...descriptor, get() {
                        const port = apply(descriptor.get, this, []);
                        if (recording && knownChannels.has(this)) {
                            knownPorts.add(port);
                            calls.push(key);
                            channelTrace.portReads.push(key);
                        }
                        return port;
                    }});
                }
                Object.defineProperty(portPrototype, 'onmessage', {...handlerDescriptor, set(handler) {
                    apply(handlerDescriptor.set, this, arguments);
                    if (recording && knownPorts.has(this)) {
                        calls.push('onmessage');
                        channelTrace.handlers.push(typeof handler);
                        if (!startedPorts.has(this)) {
                            startedPorts.add(this);
                            channelTrace.startedPorts++;
                        }
                    }
                }});
                Object.defineProperty(portPrototype, 'postMessage', {...postDescriptor, value: function() {
                    if (recording && knownPorts.has(this)) {
                        calls.push('postMessage');
                        channelTrace.posts++;
                    }
                    return apply(postDescriptor.value, this, arguments);
                }});
                let overran = false;
                const observedRandom = { random() {
                    if (!recording) return apply(nativeRandom, this, arguments);
                    if (replayValues && random.length >= replayValues.length) {
                        overran = true;
                        throw new Error('Math.random exhausted the startup input');
                    }
                    const value = replayValues ? replayValues[random.length] : apply(nativeRandom, this, arguments);
                    bytes.setFloat64(0, value);
                    calls.push('Math.random');
                    random.push({bits: bytes.getBigUint64(0).toString(16).padStart(16, '0'),
                        radix36: apply(numberToString, value, [36])});
                    return value;
                } }.random;
                Object.defineProperty(Math, 'random', {...randomDescriptor, value: observedRandom});
                globalThis.__stopDebundleStartupTrace = () => {
                    recording = false;
                    eventTarget.addEventListener = add;
                    eventTarget.removeEventListener = remove;
                    Object.defineProperty(globalThis, 'queueMicrotask', queue);
                    globalThis.__debundleStartupMicrotasks = microtasks;
                    if (Object.getOwnPropertyDescriptor(Math, 'random')?.value !== observedRandom) {
                        throw new Error('The startup graph replaced Math.random');
                    }
                    Object.defineProperty(Math, 'random', randomDescriptor);
                    Object.defineProperty(Date, 'now', nowDescriptor);
                    Object.defineProperty(Document.prototype, 'createElement', create);
                    Object.defineProperty(HTMLCanvasElement.prototype, 'getContext', getContext);
                    globalThis.__debundleStartupContexts = contexts;
                    const root = document.getElementById('root');
                    globalThis.__debundleStartupRootChildren = root.childElementCount;
                    const container = '__reactContainer$' + random[0]?.radix36.slice(2);
                    const listening = '_reactListening' + random[1]?.radix36.slice(2);
                    const property = (owner, key) => {
                        const d = Object.getOwnPropertyDescriptor(owner, key);
                        return d?.writable && d.configurable && d.enumerable ? d.value : undefined;
                    };
                    const fiber = property(root, container);
                    globalThis.__debundleStartupReactRoot = {
                        containerObject: fiber !== null && typeof fiber === 'object',
                        rootListening: property(root, listening) === true,
                        documentListening: property(document, listening) === true,
                    };
                    globalThis.__debundleStartupImageSources = images.map(img => apply(getAttribute, img, ['src']));
                    Object.defineProperty(globalThis, 'MessageChannel', channelDescriptor);
                    for (const [key, descriptor] of portDescriptors) {
                        Object.defineProperty(channelPrototype, key, descriptor);
                    }
                    Object.defineProperty(portPrototype, 'onmessage', handlerDescriptor);
                    Object.defineProperty(portPrototype, 'postMessage', postDescriptor);
                    globalThis.__debundleStartupDeployment = deployment;
                    globalThis.__debundleStartupChannels = channelTrace;
                    if (replay && now.length !== replay.now.length) throw new Error('unused Date.now startup inputs');
                    if (overran || (replayValues && random.length !== replayValues.length)) {
                        throw new Error('Math.random did not consume the exact startup input');
                    }
                };
                const wrapListener = (operation, method, entries) => function(type, listener, options) {
                    if (recording) {
                        const root = document.getElementById('root');
                        const target = this === window ? 'window' : this === document ? 'document' :
                            this === root ? 'root' : this instanceof Element ? 'other-element' : 'other-target';
                        // Do not inspect an options object: native listeners may use
                        // accessors or proxies, and reading them here would add effects.
                        const option = arguments.length < 3 ? 'omitted' : options === undefined ? 'undefined' :
                            options === null ? 'null' : typeof options === 'boolean' ? options : typeof options;
                        calls.push(operation);
                        entries.push({target, type: typeof type === 'string' ? type : '<non-string>',
                            listenerKind: typeof listener, option});
                    }
                    return apply(method, this, arguments);
                };
                eventTarget.addEventListener = wrapListener('addEventListener', add, rows);
                eventTarget.removeEventListener = wrapListener('removeEventListener', remove, removals);
            })("""
                + json.dumps(replay_deployment)
                + ");"
            )
        errors: list[str] = []
        responses: dict[str, Response] = {}
        requested_files: list[str] = []

        def on_console(message: ConsoleMessage) -> None:
            if message.type == "error":
                errors.append(message.text)

        def on_page_error(error: Error) -> None:
            errors.append(str(error))

        def on_response(response: Response) -> None:
            responses[response.url] = response

        def on_request(request: BrowserRequest) -> None:
            if request.url.startswith(f"{origin}/"):
                requested_files.append(request.url.removeprefix(f"{origin}/"))

        def on_request_failed(request: BrowserRequest) -> None:
            errors.append(f"{request.url}: {request.failure}")

        page.on("console", on_console)
        page.on("pageerror", on_page_error)
        if trace_startup:
            page.on("request", on_request)
        page.on("response", on_response)
        page.on("requestfailed", on_request_failed)
        await page.goto(origin)
        assert await page.evaluate("location.origin") == origin
        await expect(page.locator(".App-toolbar")).to_be_visible()
        startup = await page.evaluate(
            """async () => ({
                calls: globalThis.__debundleStartupCalls ?? null,
                registrations: globalThis.__debundleStartupRegistrations ?? null,
                removals: globalThis.__debundleStartupRemovals ?? null,
                deployment: globalThis.__debundleStartupDeployment ?? null,
                microtasks: globalThis.__debundleStartupMicrotasks ?? null,
                messageChannels: globalThis.__debundleStartupChannels ?? null,
                reactRoot: globalThis.__debundleStartupReactRoot ?? null,
                contexts: globalThis.__debundleStartupContexts ?? null,
                imageSources: globalThis.__debundleStartupImageSources ?? null,
                mainExports: Object.keys(await import('/main.js')).sort(),
                rootChildrenAtReturn: globalThis.__debundleStartupRootChildren ?? null,
                rootChildrenAfterReady: document.querySelector('#root').childElementCount,
                toolbarControls: [...document.querySelectorAll('.App-toolbar [data-testid]')]
                    .map(node => [node.getAttribute('data-testid'), !!node.disabled]).sort(),
                interactiveCanvasCount: document.querySelectorAll('canvas.excalidraw__canvas.interactive').length,
            })"""
        )

        # Exercise the editor through its normal entry, then call its scroll export.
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

        namespace = await page.evaluate(
            """async (path) => {
                const mod = await import(path);
                return { names: Object.keys(mod).sort(), scroll: mod.Bg({
                    scenePoint: { x: 30, y: 10 },
                    viewportDimensions: { width: 800, height: 600 },
                    zoom: { value: 2 },
                }) };
            }""",
            f"/{editor}",
        )
        assert len(namespace["names"]) == 611
        assert namespace["scroll"] == {"scrollX": 170, "scrollY": 140}
        await page.wait_for_load_state("networkidle")
        assert errors == []
        assert [url for url, response in responses.items() if response.status >= 400] == []
        required_files = {name: source.parent / name for name in ["main.js", editor, *providers]}
        imported_files: dict[str, Path] = {}
        file_system_requests: list[str] = []
        if trace_startup:
            for prefix in FILE_SYSTEM_FAMILIES:
                candidates = list(source.parent.glob(f"{prefix}*.js"))
                assert len(candidates) == 2
                (selected,) = (path for path in candidates if f"{origin}/{path.name}" in responses)
                imported_files[selected.name] = selected
            file_system_requests = [name for name in requested_files if name in imported_files]
            # Network dispatch can reorder independent import() calls. Preserve the
            # raw request order separately and compare fetched routes here.
            startup["fileSystemFetches"] = sorted(file_system_requests)
        expected_files = required_files | imported_files | (served_files or {})
        for name in required_files:
            assert f"{origin}/{name}" in responses, name
        for name, file in expected_files.items():
            if f"{origin}/{name}" not in responses:
                continue
            assert await responses[f"{origin}/{name}"].body() == file.read_bytes(), name
        probe = await page.evaluate(
            """async entry => {
                const editor = await import(entry);
                const rect = {id: "box", type:"rectangle", x:0, y:0, width:100, height:80, angle:0, locked:false};
                const map = new Map([[rect.id, rect]]), zoom = {value:1}, device = {viewport:{isMobile:false}, isTouchScreen:false};
                const handles = editor.Gj(rect, zoom, map, "mouse", {});
                const [x,y,w,h] = handles.nw;
                const at = (state) => editor.Ij([rect], {selectedElementIds:state}, x+w/2,y+h/2,zoom,"mouse",map,device);
                const hit = at({box:true});
                const fromCoords = (sx,sy) => editor.Jj([0,0,100,80],sx,sy,zoom,"mouse",device);
                const same = Object.values(editor);
                return [same.includes(editor.Fj), same.includes(editor.Gj), same.includes(editor.Hj), w,h,
                    hit?.transformHandleType,hit?.element === rect,at({}) === null,fromCoords(x+w/2,y+h/2),
                    fromCoords(50,40),fromCoords(104,40),editor.Ij([rect],{selectedElementIds:{box:true}},104,40,zoom,"mouse",map,device)?.transformHandleType,editor.Hj([rect],{editingLinearElement:false})];
            }""",
            f"/{editor}",
        )
        assert probe == [True, True, True, 8, 8, "nw", True, True, "nw", False, "e", "e", True]
        return {
            "startup": startup,
            "namespace": namespace,
            "probe": probe,
            "fetched": sorted(responses),
            "fileSystemNetworkOrder": file_system_requests,
        }


async def test_original_editor_replacement_routes(tmp_path: Path) -> None:
    source = tmp_path / "original" / "chunk-HASH.js"
    source.parent.mkdir()
    source.write_text("export const original = true;")
    (source.parent / "provider.js").write_text("export const provider = true;")
    index = tmp_path / "index.html"
    index.write_text("<!doctype html>")
    fonts = tmp_path / "fonts"
    fonts.mkdir()
    certified = tmp_path / "certified"
    (certified / SCROLL).parent.mkdir(parents=True)
    (certified / SCROLL).write_text("export const scroll = true;")
    (certified / source.name).write_text("export const replacement = true;")
    (certified / "provider.js").write_text("export const provider = false;")

    overlay = {name: certified / name for name in (source.name, SCROLL)}
    app = replay_app(source.parent, index, fonts)
    async with serve_app_in_loop(app) as origin, httpx.AsyncClient(base_url=origin, trust_env=False) as client:
        assert (await client.get(f"/{source.name}")).content == source.read_bytes()
        assert (await client.get(f"/{SCROLL}")).status_code == 404
        install_editor_overlay(app, source, overlay)
        for name, file in {
            source.name: certified / source.name,
            SCROLL: certified / SCROLL,
            "provider.js": source.parent / "provider.js",
        }.items():
            response = await client.get(f"/{name}")
            assert str(response.url) == f"{origin}/{name}"
            assert response.status_code == 200
            assert response.content == file.read_bytes()

    existing = source.parent / SCROLL
    existing.parent.mkdir(parents=True)
    existing.write_text("export const original = true;")
    with pytest.raises(ValueError, match="shadows an original public asset"):
        install_editor_overlay(app, source, overlay)


async def test_original_editor(
    playwright_driver: Playwright, editor_app: Starlette, editor_source: Path, editor_providers: list[str]
) -> None:
    async with serve_app_in_loop(editor_app) as origin:
        await smoke(playwright_driver, origin, editor_source, editor_providers)


def run_placements(
    editor_source: Path, runfiles: Runfiles, output: Path, command: list[str | Path], *, lower_all: bool
) -> tuple[dict[str, Path], list[ResolvedMove], object]:
    bundle = editor_source.parent
    config = bundled_file(runfiles, "EXCALIDRAW_INPUTS", "config.yaml")
    spec = bundled_file(runfiles, "EXCALIDRAW_SPEC_FILES", "spec/config_template.yaml").parent
    result = subprocess.run(
        [
            *command,
            "--keep-going",
            *(["--lower-all"] if lower_all else []),
            "--host-promise",
            "standard-globals",
            "--host-promise",
            "import-meta-absent-env",
            "--spec-config",
            config,
            "--modules-root",
            spec / "modules",
            "--chunk",
            "main=main.js",
            "--chunk",
            f"editor={editor_source.name}",
            bundle / "main.js",
            output,
        ],
        capture_output=True,
        text=True,
        timeout=180,
        check=False,
    )
    (undeclared_outputs_dir() / f"{output.name}-placement-verdict.json").write_text(result.stdout)
    assert result.returncode in (0, 2), result.stderr
    verdict = json.loads(result.stdout)
    assert (result.returncode, verdict["status"]) in {(0, "accepted"), (2, "partial")}
    moves: list[ResolvedMove] = verdict["moves"]
    fixture = resolve(runfiles, os.environ["EXCALIDRAW_ACCEPTED_PLACEMENTS"])
    expected = {(row["chunk"], row["owner"]): sorted(row["units"]) for row in json.loads(fixture.read_text())}
    actual = {(move["chunk"], move["owner"]): set(move["units"]) for move in moves}
    assert len(moves) == len(actual), "duplicate accepted owner"
    for owner, units in expected.items():
        missing = set(units) - actual.get(owner, set())
        assert not missing, f"CLI skipped previously accepted {owner}: {sorted(missing)}"

    emitted = {file.relative_to(output).as_posix(): file for file in output.rglob("*") if file.is_file()}
    return emitted, moves, verdict.get("certificateStartup")


def build_operations_split(
    editor_source: Path, runfiles: Runfiles, tmp_path: Path, runner: Path, origin: str, deployment: Path
) -> tuple[dict[str, Path], list[ResolvedMove], object]:
    """Check the default CLI's published bytes against the observed fully lowered invocation."""
    operations = resolve(runfiles, os.environ["EXCALIDRAW_OPERATIONS"])
    emitted, moves, _ = run_placements(editor_source, runfiles, tmp_path / "default", [operations], lower_all=False)
    full, full_moves, certificate = run_placements(
        editor_source, runfiles, tmp_path / "full", [runner, "--check-authored", origin, deployment], lower_all=True
    )
    assert moves == full_moves
    assert emitted.keys() == full.keys()
    for name, published in emitted.items():
        assert published.read_bytes() == full[name].read_bytes(), f"lowering mode changed emitted {name}"
    bundle = editor_source.parent
    assert {"main.js", editor_source.name} <= emitted.keys()
    assert emitted[editor_source.name].read_bytes() != editor_source.read_bytes()
    # The CLI publishes a complete graph; unchanged original providers can stay
    # on the original static routes. Every changed route is served from its output.
    overlay = {
        name: file
        for name, file in emitted.items()
        if file.suffix in {".js", ".mjs"}
        and (not (bundle / name).exists() or file.read_bytes() != (bundle / name).read_bytes())
    }
    assert {"main.js", editor_source.name} <= overlay.keys()
    for name in overlay:
        if name not in {"main.js", editor_source.name}:
            assert not (bundle / name).exists(), name
    return overlay, moves, certificate


def save_startup_observations(original: object, split: object) -> None:
    output = undeclared_outputs_dir() / "startup-observations.json"
    output.write_text(json.dumps({"original": original, "split": split}, indent=2) + "\n")


def run_corejs_startup(
    runner: Path, entry: Path, origin: str, deployment: Path, label: str
) -> subprocess.CompletedProcess[str]:
    result = subprocess.run(
        [runner, entry, origin, deployment], capture_output=True, text=True, timeout=90, check=False
    )
    outputs = undeclared_outputs_dir()
    (outputs / f"corejs-{label}.json").write_text(result.stdout)
    if result.stderr:
        (outputs / f"corejs-{label}.stderr").write_text(result.stderr)
    return result


def check_corejs_startup(
    result: subprocess.CompletedProcess[str],
    startup: object,
    label: str,
    *,
    certificate: dict[str, object] | None = None,
) -> CoreJSRun:
    assert result.returncode == 0, f"{label} CoreJS runner failed. See corejs-{label}.stderr."
    model: CoreJSRun = json.loads(result.stdout)
    if certificate is not None:
        trace = certificate.copy()
        candidate_certified_normal = trace.pop("candidateCertifiedNormal", None)
        assert trace == model, "the fully lowered CLI traced a different baseline"
        assert candidate_certified_normal is (True if model["end"] == "normal" else None)
    assert model["end"] == "normal", (
        f"{label} CoreJS ended with {model['end']} at {model.get('module')}#{model.get('ordinal')}. "
        f"{model.get('reason', '')} See corejs-{label}.json."
    )
    assert isinstance(startup, dict)
    registrations = startup["registrations"]
    assert isinstance(registrations, list)
    assert registrations
    assert model["calls"] == startup["calls"]
    assert model["registrations"] == [{"target": row["target"], "type": row["type"]} for row in registrations]
    assert model["removals"] == [{"target": row["target"], "type": row["type"]} for row in startup["removals"]]
    assert model["listenerArguments"] == [
        {"listenerKind": row["listenerKind"], "option": row["option"]} for row in registrations
    ]
    assert startup["contexts"] == [{"canvas": index, "kind": "2d", "filter": True} for index in model["canvas2d"]]
    assert (
        model["reactRoot"]
        == startup["reactRoot"]
        == dict.fromkeys(("containerObject", "rootListening", "documentListening"), True)
    )
    assert startup["microtasks"] == {"queued": model["queuedMicrotasks"], "delivered": 0}
    assert model["imageSources"] == startup["imageSources"]
    assert model["nowConsumed"] == len(startup["deployment"]["now"])
    assert model["randomConsumed"] == len(startup["deployment"]["random"])
    assert model["messageChannels"] == {key: startup["messageChannels"][key] for key in ("created", "startedPorts")}
    return model


def install_startup_wrapper(app: Starlette, runfiles: Runfiles, tmp_path: Path) -> None:
    """Stop the recorder immediately after main's static import graph evaluates."""
    index = bundled_file(runfiles, "EXCALIDRAW_INPUTS", "chunks") / "index.html"
    html = index.read_text()
    original_script = '<script type="module" src="./main.js"></script>'
    assert html.count(original_script) == 1
    # Classic script runs after the template has inserted the root and before ESM evaluation.
    deployment_check = """<script>(() => {
        const ownProperties = (object, rows) => {
            const keys = Reflect.ownKeys(object);
            return keys.length === rows.length && rows.every(([key, value, writable, enumerable, configurable], i) => {
                if (keys[i] !== key) return false;
                const d = Object.getOwnPropertyDescriptor(object, key);
                return d.enumerable === enumerable && d.configurable === configurable &&
                    (value === getter ? typeof d.get === "function" && d.set === undefined :
                        (value === method ? typeof d.value === "function" : d.value === value) && d.writable === writable);
            });
        };
        const method = Symbol(), getter = Symbol();
        const domExceptionCodes = ["INDEX_SIZE_ERR", "DOMSTRING_SIZE_ERR", "HIERARCHY_REQUEST_ERR",
            "WRONG_DOCUMENT_ERR", "INVALID_CHARACTER_ERR", "NO_DATA_ALLOWED_ERR", "NO_MODIFICATION_ALLOWED_ERR",
            "NOT_FOUND_ERR", "NOT_SUPPORTED_ERR", "INUSE_ATTRIBUTE_ERR", "INVALID_STATE_ERR", "SYNTAX_ERR",
            "INVALID_MODIFICATION_ERR", "NAMESPACE_ERR", "INVALID_ACCESS_ERR", "VALIDATION_ERR", "TYPE_MISMATCH_ERR",
            "SECURITY_ERR", "NETWORK_ERR", "ABORT_ERR", "URL_MISMATCH_ERR", "QUOTA_EXCEEDED_ERR", "TIMEOUT_ERR",
            "INVALID_NODE_TYPE_ERR", "DATA_CLONE_ERR"].map((name, i) => [name, i + 1, false, true, false]);
        const constructor = (value, length, name) => [["length", length, false, false, true],
            ["name", name, false, false, true], ["prototype", value.prototype, false, false, false]];
        if (Object.getPrototypeOf(Error) !== Function.prototype || Object.getPrototypeOf(Error.prototype) !== Object.prototype
            || Object.getPrototypeOf(DOMException) !== Function.prototype || Object.getPrototypeOf(DOMException.prototype) !== Error.prototype
            || !ownProperties(Error, [...constructor(Error, 1, "Error"), ["captureStackTrace", method, true, false, true],
                ["isError", method, true, false, true], ["stackTraceLimit", 10, true, true, true]])
            || !ownProperties(Error.prototype, [["constructor", Error, true, false, true], ["name", "Error", true, false, true],
                ["message", "", true, false, true], ["toString", method, true, false, true]])
            || !ownProperties(DOMException, [...constructor(DOMException, 0, "DOMException"), ...domExceptionCodes])
            || !ownProperties(DOMException.prototype, [...["code", "name", "message"].map(key => [key, getter, false, true, true]),
                ...domExceptionCodes, ["constructor", DOMException, true, false, true],
                [Symbol.toStringTag, "DOMException", false, false, true]])) {
            throw new Error("CoreJS Error and DOMException intrinsic descriptors differ before editor initialization");
        }
        const root = document.getElementById("root");
        if (document.querySelectorAll("#root").length !== 1 || root.childNodes.length !== 0
            || root.ownerDocument !== document || root.nodeType !== 1
            || globalThis !== self || self !== window || window.top !== window || window.EXCALIDRAW_ASSET_PATH !== "/"
            || window.EXCALIDRAW_EXPORT_SOURCE !== undefined
            || [typeof require, typeof DO_NOT_EXPORT_CRC, typeof Buffer, typeof define, typeof exports,
                typeof module, typeof global].some(t => t !== "undefined")
            || "netscape" in window || !("ResizeObserver" in window) || !("showOpenFilePicker" in window)
            || window.devicePixelRatio !== 1
            || Set.prototype.constructor !== Set || typeof Object.getOwnPropertyDescriptor(Set.prototype, "add").value !== "function"
            || new Set(["a", "a"]).size !== 1
            || Array.prototype.constructor !== Array || Array[Symbol.species] !== Array
            || typeof Object.assign !== "function" || Object.getPrototypeOf(Object.assign) !== Function.prototype
            || Object.hasOwn(Object.assign, "apply") || typeof Function.prototype.apply !== "function"
            || typeof __REACT_DEVTOOLS_GLOBAL_HOOK__ !== "undefined"
            || typeof setImmediate !== "undefined" || typeof MessageChannel !== "function"
            || typeof setTimeout !== "function" || typeof clearTimeout !== "function"
            || typeof performance !== "object" || typeof performance.now !== "function"
            || Object.getOwnPropertyDescriptor(String.prototype, Symbol.split) !== undefined
            || new Uint8Array(new Uint32Array([1]).buffer)[0] !== 1) {
            throw new Error("CoreJS deployment assumptions differ before editor initialization");
        }
    })()</script>"""
    wrapper = tmp_path / "index.html"
    wrapper.write_text(
        html.replace(
            original_script,
            deployment_check
            + '<script type="module">import "./main.js"; globalThis.__stopDebundleStartupTrace();</script>',
        )
    )
    app.router.routes[0] = serve_file("", wrapper, headers={"Permissions-Policy": "unload=(self)"})


async def test_operations_split_editor(
    playwright_driver: Playwright,
    editor_app: Starlette,
    editor_source: Path,
    editor_providers: list[str],
    runfiles: Runfiles,
    tmp_path: Path,
) -> None:
    """Compare the actual 25-owner CLI output with the original on one origin."""
    runner = resolve(runfiles, os.environ["EDITOR_INIT_RUNNER"])
    install_startup_wrapper(editor_app, runfiles, tmp_path)

    async with serve_app_in_loop(editor_app) as origin:
        original = await smoke(playwright_driver, origin, editor_source, editor_providers, trace_startup=True)
        original_startup = original["startup"]
        assert isinstance(original_startup, dict)
        assert original_startup["messageChannels"] == {
            "created": 1,
            "portReads": ["port2", "port1"],
            "startedPorts": 1,
            "handlers": ["function"],
            "posts": 0,
        }
        assert (
            original_startup["removals"]
            == [{"target": "window", "type": "test", "listenerKind": "object", "option": "object"}] * 2
        )
        assert original_startup["microtasks"] == {"queued": 1, "delivered": 0}
        assert original_startup["rootChildrenAtReturn"] == 0
        assert original_startup["rootChildrenAfterReady"] > 0
        deployment: BrowserDeployment = original_startup["deployment"]
        # React DOM samples once for its internal property keys and once for the root listener marker.
        assert len(deployment["random"]) == 2
        inputs = undeclared_outputs_dir() / "deployment.json"
        inputs.write_text(json.dumps(deployment, indent=2) + "\n")
        overlay, moves, certificate = await asyncio.to_thread(
            build_operations_split, editor_source, runfiles, tmp_path, runner, origin, inputs
        )
        install_editor_overlay(editor_app, editor_source, overlay, replacements={"main.js", editor_source.name})
        split = await smoke(
            playwright_driver,
            origin,
            editor_source,
            editor_providers,
            served_files=overlay,
            trace_startup=True,
            replay_deployment=deployment,
        )
    assert split["namespace"] == original["namespace"]
    assert split["probe"] == original["probe"]
    save_startup_observations(original["startup"], split["startup"])
    (undeclared_outputs_dir() / "file-system-network-order.json").write_text(
        json.dumps({"original": original["fileSystemNetworkOrder"], "split": split["fileSystemNetworkOrder"]}, indent=2)
        + "\n"
    )
    assert split["startup"] == original["startup"]
    # This comparison is evidence about the emitted files, not only a CLI verdict.
    fetched = split["fetched"]
    assert isinstance(fetched, list)
    assert any(f"{origin}/{name}" in fetched for name in overlay if name.endswith(".mjs"))

    original_run = run_corejs_startup(runner, editor_source.parent / "main.js", origin, inputs, "original")
    emitted_run = run_corejs_startup(runner, overlay["main.js"], origin, inputs, "emitted")
    assert isinstance(certificate, dict), "missing the fully lowered CLI's certificate startup"
    source_model = check_corejs_startup(original_run, original_startup, "original", certificate=certificate)
    emitted_model = check_corejs_startup(emitted_run, split["startup"], "emitted")
    assert source_model["output"] == emitted_model["output"]
    assert source_model["imports"] == emitted_model["imports"]
    selected = [name for name in source_model["imports"] if name.startswith(FILE_SYSTEM_FAMILIES)]
    # The model observes import() calls; Playwright observes later network dispatch.
    # Each pinned file-system route is imported once, so route multiplicity is comparable.
    assert sorted(selected) == original_startup["fileSystemFetches"]
    for move in moves:
        source = move["source"]
        missing = set(move["units"]) - set(source_model["evaluated"].get(source, []))
        assert not missing, f"{move['owner']} did not execute {source} ordinals {sorted(missing)}"
        target = move["target"]
        assert len(emitted_model["evaluated"].get(target, [])) == len(move["units"]), target
        source_declarations = source_model["declarations"][source]
        target_declarations = emitted_model["declarations"][target]
        for ordinal, renames in move["members"].items():
            assert set(renames) <= set(source_declarations[ordinal]), (source, ordinal, renames)
            assert any(set(renames.values()) <= set(names) for names in target_declarations.values()), (target, renames)


async def test_pinned_dom_style_helper(
    playwright_driver: Playwright, editor_app: Starlette, editor_source: Path, runfiles: Runfiles, tmp_path: Path
) -> None:
    """Run React's unchanged pinned style probe in CoreJS and native Chromium."""
    main = (editor_source.parent / "main.js").read_text()
    begin_marker = "function bs(e,t)"
    end_marker = 'RL=Ps("transitionend")'
    assert main.count(begin_marker) == 1
    begin = main.index(begin_marker)
    end = main.index(end_marker, begin) + len(end_marker)
    helper = main[begin:end]
    event_type = 'IL+"|"+NL+"|"+LL+"|"+aV+"|"+nV+"|"+iV+"|"+RL'
    entry = tmp_path / "pinned-style-probe.mjs"
    entry.write_text(f"var Vr=true;{helper};window.addEventListener({event_type},()=>{{}});")
    runner = resolve(runfiles, os.environ["EDITOR_INIT_RUNNER"])
    process = await asyncio.create_subprocess_exec(
        str(runner), str(entry), stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.PIPE
    )
    stdout, stderr = await process.communicate()
    assert process.returncode == 0, stderr.decode()
    modeled = json.loads(stdout)
    async with (
        serve_app_in_loop(editor_app) as origin,
        deterministic_browser_context(
            playwright_driver, viewport={"width": 1280, "height": 800}, frozen_now_ms=None
        ) as context,
    ):
        await context.add_init_script(f"var Vr=true;{helper};window.__pinnedStyleProbe={event_type};")
        page = await context.new_page()
        await page.goto(origin)
        actual = await page.evaluate("window.__pinnedStyleProbe")
    assert modeled["end"] == "normal", modeled.get("reason", modeled)
    assert modeled["registrations"] == [{"target": "window", "type": actual}]
    assert actual == (
        "animationend|animationiteration|animationstart|transitionrun|transitionstart|transitioncancel|transitionend"
    )


async def test_pinned_react_root_expandos(
    playwright_driver: Playwright, editor_app: Starlette, runfiles: Runfiles, tmp_path: Path
) -> None:
    install_startup_wrapper(editor_app, runfiles, tmp_path)
    wrapper = tmp_path / "index.html"
    html = wrapper.read_text()
    entry = '<script type="module">import "./main.js"; globalThis.__stopDebundleStartupTrace();</script>'
    assert html.count(entry) == 1
    before = """<script>(() => {
        const ids = new WeakMap();
        let next = 1;
        const describe = (target) => Object.fromEntries(Reflect.ownKeys(target)
            .filter(key => typeof key === "string")
            .map(key => {
                const d = Object.getOwnPropertyDescriptor(target, key);
                const kind = Object.hasOwn(d, "value") ? "data" : "accessor";
                const v = d.value;
                const type = kind === "data" ? typeof v : null;
                let id = null;
                if (v !== null && (type === "object" || type === "function")) {
                    if (!ids.has(v)) ids.set(v, next++);
                    id = ids.get(v);
                }
                return [key, {kind, enumerable: d.enumerable, configurable: d.configurable,
                    writable: kind === "data" ? d.writable : null, valueType: type,
                    value: type === "string" || type === "number" || type === "boolean" ? v : null,
                    valueId: id}];
            }));
        window.__expandoSnapshot = () => ({root: describe(document.getElementById("root")),
            document: describe(document)});
        window.__expandoBefore = window.__expandoSnapshot();
    })()</script>"""
    after = '<script type="module">import "./main.js"; globalThis.__expandoProbe = {before: window.__expandoBefore, after: window.__expandoSnapshot()}; globalThis.__stopDebundleStartupTrace();</script>'
    wrapper.write_text(html.replace(entry, before + after))
    async with (
        serve_app_in_loop(editor_app) as origin,
        deterministic_browser_context(
            playwright_driver, viewport={"width": 1280, "height": 800}, frozen_now_ms=None
        ) as context,
    ):
        page = await context.new_page()
        await page.goto(origin)
        observed = await page.evaluate("window.__expandoProbe")
    assert observed is not None
    before_root = observed["before"]["root"]
    after_root = observed["after"]["root"]
    before_document = observed["before"]["document"]
    after_document = observed["after"]["document"]
    assert before_root == {}
    added_root = set(after_root) - set(before_root)
    added_document = set(after_document) - set(before_document)
    (container_key,) = (key for key in added_root if key.startswith("__reactContainer$"))
    (listening_key,) = (key for key in added_root if key.startswith("_reactListening"))
    assert added_root == {container_key, listening_key}
    assert added_document == {listening_key}
    assert after_root[container_key] == {
        "kind": "data",
        "enumerable": True,
        "configurable": True,
        "writable": True,
        "valueType": "object",
        "value": None,
        "valueId": after_root[container_key]["valueId"],
    }
    assert isinstance(after_root[container_key]["valueId"], int)
    listening = {
        "kind": "data",
        "enumerable": True,
        "configurable": True,
        "writable": True,
        "valueType": "boolean",
        "value": True,
        "valueId": None,
    }
    assert after_root[listening_key] == listening
    assert after_document[listening_key] == listening
    (undeclared_outputs_dir() / "expando-before-after.json").write_text(json.dumps(observed, indent=2))


@pytest.fixture
def react_startup_overlay(
    editor_app: Starlette, editor_source: Path, runfiles: Runfiles, tmp_path: Path
) -> tuple[Starlette, str, Path]:
    """Copy only the pinned React and ReactDOM client modules into an entry."""
    source = editor_source.read_text()
    main = (editor_source.parent / "main.js").read_text()
    helper = editor_source.parent / "chunk-BLPUKQJE.js"
    assert source.count("var po=") == source.count("var mo=") == source.count("var oU=") == 1
    assert main.count("var V_=") == main.count("var Q9=") == main.count("});var ig=") == 1
    assert main.count('RegExp("^[:A-Z_a-z') == 1
    regexp_start = main.index('RegExp("^[:A-Z_a-z')
    regexp = main[regexp_start : main.index("),v7={}", regexp_start) + 1]
    regexp_probe = tmp_path / "react-regexp.mjs"
    regexp_probe.write_text(
        "const regexp = " + regexp + '; window.addEventListener(regexp.source + ":" + regexp.flags, () => {});\n'
    )
    react = tmp_path / "react.mjs"
    react.write_text(
        'import{b as Ve}from"./chunk-BLPUKQJE.mjs";'
        + source[source.index("var po=") : source.index("var oU=")]
        + "export{mo as R};\n"
    )
    startup = tmp_path / "react-startup.mjs"
    startup.write_text(
        'import{R}from"./react.mjs";import{b as kn,c as T}from"./chunk-BLPUKQJE.mjs";'
        + main[main.index("var V_=") : main.index("});var ig=", main.index("var Q9=")) + 3]
        + '\nvar kS=T(R()),W9=T(Q9());var root=globalThis.document.getElementById("root");'
        + 'W9.createRoot(root).render(kS.createElement("div",{id:"probe"},"hello"));'
        + "globalThis.__reactProbe={rootKeys:Object.keys(root),documentKeys:Object.keys(document),"
        + "rendered:root.innerHTML};\n"
    )
    (tmp_path / "chunk-BLPUKQJE.mjs").write_text(helper.read_text())
    index = bundled_file(runfiles, "EXCALIDRAW_INPUTS", "chunks") / "index.html"
    html = index.read_text()
    entry = '<script type="module" src="./main.js"></script>'
    assert html.count(entry) == 1
    wrapper = tmp_path / "react-startup.html"
    wrapper.write_text(html.replace(entry, '<script type="module" src="./react-startup.mjs"></script>'))
    for file in [react, startup, tmp_path / "chunk-BLPUKQJE.mjs"]:
        editor_app.router.routes.insert(0, serve_file(file.name, file))
    editor_app.router.routes.insert(0, serve_file("", wrapper))
    return editor_app, regexp, regexp_probe


async def test_pinned_react_startup_isolated(
    playwright_driver: Playwright, react_startup_overlay: tuple[Starlette, str, Path], runfiles: Runfiles
) -> None:
    """Run the real pinned createRoot/render path in Chromium."""
    app, regexp, regexp_probe = react_startup_overlay
    async with (
        serve_app_in_loop(app) as origin,
        deterministic_browser_context(
            playwright_driver, viewport={"width": 1280, "height": 800}, frozen_now_ms=None
        ) as context,
    ):
        page = await context.new_page()
        errors: list[str] = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        await page.add_init_script("""(() => {
            const random = [];
            const native = Math.random;
            const bytes = new DataView(new ArrayBuffer(8));
            Math.random = function() {
                const value = Reflect.apply(native, this, arguments);
                bytes.setFloat64(0, value);
                random.push({bits: bytes.getBigUint64(0).toString(16).padStart(16, '0'),
                    radix36: value.toString(36)});
                return value;
            };
            const host = Object.fromEntries(['Promise', 'WeakSet', 'requestAnimationFrame', 'event',
                'CompositionEvent', 'TextEvent'].map(key => {
                const descriptor = Object.getOwnPropertyDescriptor(window, key);
                return [key, {present: key in window,
                    ownKind: !descriptor ? 'absent' : 'value' in descriptor ? 'data' : 'accessor',
                    dataType: descriptor && 'value' in descriptor ? typeof descriptor.value : null}];
            }));
            globalThis.__reactProbeInput = {random, host, documentMode: 'documentMode' in document,
                documentModeType: typeof document.documentMode,
                documentOnInput: 'oninput' in document,
                hookType: typeof __REACT_DEVTOOLS_GLOBAL_HOOK__,
                platform: navigator.platform, userAgent: navigator.userAgent};
        })()""")
        await page.goto(origin)
        await expect(page.locator("#probe")).to_have_text("hello")
        observed = await page.evaluate("({input: window.__reactProbeInput, sync: window.__reactProbe})")
        native_regexp = await page.evaluate(
            """expression => {
                const regexp = eval(expression);
                const samples = ['', 'div', '1div', ':svg', '-foo', 'a-b', 'a:b', 'a.b',
                    'a b', 'é', '💯', 'a\\n', 'a\\nb', 'a\\r\\n', 'a-', 'a\\u00B7'];
                return {source: regexp.source, flags: regexp.flags,
                    samples: samples.map(value => [value, regexp.test(value)])};
            }""",
            regexp,
        )
    await asyncio.to_thread(
        (undeclared_outputs_dir() / "react-startup-regexp.json").write_text, json.dumps(native_regexp, indent=2)
    )
    await asyncio.to_thread(
        (undeclared_outputs_dir() / "react-startup-host.json").write_text, json.dumps(observed["input"], indent=2)
    )
    assert not errors, errors
    assert observed["input"]["hookType"] == "undefined"
    assert observed["input"]["host"] == {
        key: {"present": True, "ownKind": "data", "dataType": "function"}
        for key in ("Promise", "WeakSet", "requestAnimationFrame")
    } | {
        "event": {"present": True, "ownKind": "accessor", "dataType": None},
        "CompositionEvent": {"present": True, "ownKind": "data", "dataType": "function"},
        "TextEvent": {"present": True, "ownKind": "data", "dataType": "function"},
    }
    assert observed["input"]["documentMode"] is False
    assert observed["input"]["documentModeType"] == "undefined"
    assert observed["input"]["documentOnInput"] is True
    assert len(observed["input"]["random"]) == 2
    assert observed["sync"]["rendered"] == ""
    assert len([key for key in observed["sync"]["rootKeys"] if key.startswith("__reactContainer$")]) == 1
    assert len([key for key in observed["sync"]["rootKeys"] if key.startswith("_reactListening")]) == 1
    assert observed["sync"]["rootKeys"][1] in observed["sync"]["documentKeys"]
    assert native_regexp["flags"] == ""
    assert [result for _, result in native_regexp["samples"]] == [
        False,
        True,
        False,
        True,
        False,
        True,
        True,
        True,
        False,
        True,
        False,
        False,
        False,
        False,
        True,
        True,
    ]
    runner = resolve(runfiles, os.environ["EDITOR_INIT_RUNNER"])
    modeled = json.loads(
        await asyncio.to_thread(lambda: subprocess.check_output([runner, regexp_probe, origin], text=True, timeout=90))
    )
    assert modeled["end"] == "normal", modeled
    assert modeled["registrations"] == [
        {"target": "window", "type": native_regexp["source"] + ":" + native_regexp["flags"]}
    ]
    await asyncio.to_thread(
        (undeclared_outputs_dir() / "react-startup-native.json").write_text, json.dumps(observed, indent=2)
    )


async def test_bare_import(playwright_driver: Playwright, editor_app: Starlette, tmp_path: Path) -> None:
    name = "@fixture/diagram"
    entry = tmp_path / "entry.mjs"
    entry.write_text(f"var load = () => import({json.dumps(name)}); var render = () => 42; export {{load, render}};")
    target = tmp_path / "target.mjs"
    target.write_text("globalThis.evaluated++; export const value = 7;")
    html = tmp_path / "probe.html"
    html.write_text("<!doctype html>")
    for file in [html, entry, target]:
        editor_app.router.routes.insert(0, serve_file(file.name, file))
    async with serve_app_in_loop(editor_app) as origin:
        for mapped in [False, True]:
            async with deterministic_browser_context(
                playwright_driver, viewport={"width": 800, "height": 600}, frozen_now_ms=None
            ) as context:
                page = await context.new_page()
                await page.goto(origin + "/" + html.name)
                if mapped:
                    await page.add_script_tag(type="importmap", content=json.dumps({"imports": {name: "./target.mjs"}}))
                observed = await page.evaluate("""async () => {
                  globalThis.evaluated = 0;
                  const api = await import("./entry.mjs");
                  const mark = globalThis.evaluated;
                  const a = api.load(), b = api.load();
                  const values = await Promise.allSettled([a,b]);
                  const results = values.map(x => x.status === "fulfilled" ? x.value.value : x.reason.name);
                  return [Object.keys(api), mark, a !== b, results, globalThis.evaluated];
                }""")
                assert observed == [
                    ["load", "render"],
                    0,
                    True,
                    [7, 7] if mapped else ["TypeError", "TypeError"],
                    int(mapped),
                ]
                fetched = await page.evaluate(
                    "url => performance.getEntriesByName(url, 'resource').length", origin + "/" + target.name
                )
                assert fetched == int(mapped)
                if not mapped:
                    # A caller that leaves the rejection unhandled exposes the reason
                    # and the actual promise through the browser rejection event.
                    event = await page.evaluate("""async () => {
                      const {load} = await import("./entry.mjs");
                      let pending;
                      const report = new Promise(resolve => addEventListener("unhandledrejection", e => {
                        e.preventDefault(); resolve([e.promise === pending, e.reason.name]);
                      }, {once:true}));
                      pending = load();
                      return report;
                    }""")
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
