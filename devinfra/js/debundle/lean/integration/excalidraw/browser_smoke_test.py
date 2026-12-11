"""Check the pinned Excalidraw editor and native browser module behavior."""

# gazelle:include_dep //testing/frontend_visual:fixtures

import asyncio
import json
import os
import re
import subprocess
from pathlib import Path, PurePosixPath
from typing import NotRequired, TypedDict, cast

import httpx
import pytest
import pytest_bazel
import yaml
from playwright.async_api import ConsoleMessage, Error, Page, Playwright, Request as BrowserRequest, Response, expect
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


class Placement(TypedDict):
    moves: list[ResolvedMove]
    renames: dict[tuple[str, str], str]


class RandomDraw(TypedDict):
    bits: str
    radix36: str


class ArraySortObservation(TypedDict):
    property: str
    keys: list[list[int]]
    order: list[int]


class StartupInputs(TypedDict):
    random: list[RandomDraw]
    now: list[int]


class CoreJSRun(TypedDict):
    end: str
    units: int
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


async def subset_in_worker(page: Page, route: str) -> list[str]:
    """Use the published module's own URL and send two jobs to its native worker."""
    async with asyncio.timeout(30), page.expect_worker() as started:
        results: list[str] = await page.evaluate(
            """async route => {
                const {WorkerUrl} = await import(route);
                if (WorkerUrl.href !== new URL(route, location.href).href)
                    throw new Error("unexpected exported worker URL: " + WorkerUrl);
                const response = await fetch("/fonts/Assistant/Assistant-Regular.woff2");
                if (!response.ok) throw new Error("font request failed: " + response.status);
                const font = await response.arrayBuffer();
                const worker = new Worker(WorkerUrl, {type: "module"});
                try {
                    const digests = [];
                    for (const codePoints of [[65, 66], [90]]) {
                        const input = font.slice(0);
                        const result = await new Promise((resolve, reject) => {
                            worker.onerror = event => reject(new Error(event.message));
                            worker.onmessageerror = () => reject(new Error("invalid worker reply"));
                            worker.onmessage = event => resolve(event.data);
                            worker.postMessage({command: "SUBSET", arrayBuffer: input, codePoints}, [input]);
                        });
                        if (input.byteLength || !(result instanceof ArrayBuffer) ||
                            result.byteLength >= font.byteLength ||
                            new TextDecoder().decode(result.slice(0, 4)) !== "wOF2")
                            throw new Error("expected a transferred font and a WOFF2 subset reply");
                        const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", result));
                        digests.push(Array.from(digest, n => n.toString(16).padStart(2, "0")).join(""));
                    }
                    return digests;
                } finally {
                    worker.terminate();
                }
            }""",
            route,
        )
    assert (await started.value).url == page.url.rstrip("/") + route
    assert len(results) == 2
    assert results[0] != results[1], results
    return results


async def smoke(
    playwright_driver: Playwright,
    origin: str,
    source: Path,
    providers: list[str],
    *,
    served_files: dict[str, Path] | None = None,
    trace_startup: bool = False,
    replay_startup_inputs: StartupInputs | None = None,
) -> dict[str, object]:
    editor = source.name
    async with deterministic_browser_context(
        playwright_driver, viewport={"width": 1280, "height": 800}, frozen_now_ms=None
    ) as context:
        page = await context.new_page()
        if trace_startup:
            await page.add_init_script(
                r"""(replay => {
                if (globalThis !== globalThis.top) return;
                const registrations = globalThis.__debundleStartupRegistrations = [];
                const removals = globalThis.__debundleStartupRemovals = [];
                const apply = Reflect.apply;
                const api = navigator.clipboard;
                if ('clipboard' in navigator && (api === null || typeof api !== 'object' || navigator.clipboard !== api))
                    throw new Error('Expected navigator.clipboard to return a stable object');
                globalThis.__debundleStartupFeatures = {
                    platform: navigator.platform,
                    userAgent: navigator.userAgent,
                    workerType: typeof Worker,
                    clipboard: {
                        available: 'clipboard' in navigator,
                        readText: !!api && 'readText' in api,
                        writeText: !!api && 'writeText' in api,
                        write: !!api && 'write' in api,
                        item: 'ClipboardItem' in window,
                        toBlob: 'toBlob' in HTMLCanvasElement.prototype,
                    },
                };
                const nativeStatics = [[Object, ['setPrototypeOf']], [Math, ['clz32', 'floor', 'log', 'max', 'min', 'random', 'round']],
                    [String, ['fromCharCode']]].flatMap(([owner, keys]) => keys.map(key => {
                        const descriptor = Object.getOwnPropertyDescriptor(owner, key);
                        if (typeof descriptor?.value !== 'function' || !descriptor.writable ||
                            descriptor.enumerable || !descriptor.configurable) {
                            throw new Error('Expected a native static data property for ' + key);
                        }
                        return {owner, key, descriptor};
                    }));
                const randomDescriptor = Object.getOwnPropertyDescriptor(Math, 'random');
                const nowDescriptor = Object.getOwnPropertyDescriptor(Date, 'now');
                const sortDescriptor = Object.getOwnPropertyDescriptor(Array.prototype, 'sort');
                const randomBytes = new DataView(new ArrayBuffer(8));
                const randomValues = [];
                const nowValues = [];
                const arraySorts = [];
                const numberToString = Number.prototype.toString;
                const functionSource = Function.prototype.toString;
                const decodeRandom = bits => {
                    randomBytes.setBigUint64(0, BigInt('0x' + bits));
                    return randomBytes.getFloat64(0);
                };
                const replayRandom = replay?.random.map(draw => decodeRandom(draw.bits));
                let randomOverran = false;
                let nowOverran = false;
                let recording = true;
                const scheduler = [];
                const calls = [];
                const recordScheduler = event => {
                    calls.push(Array.isArray(event) ? event[1] : event);
                    scheduler.push(event);
                };
                const ports = new WeakMap();
                const startedPorts = new Set();
                const restore = [];
                // Observe the native operations without probing ports or running a queued callback early.
                const wrap = (owner, key, member, handler) => {
                    const descriptor = Object.getOwnPropertyDescriptor(owner, key);
                    const proxy = new Proxy(descriptor[member], handler);
                    Object.defineProperty(owner, key, {...descriptor, [member]: proxy});
                    restore.push(() => {
                        // Cached method references must resume native dispatch too.
                        delete handler.apply;
                        delete handler.construct;
                        const current = Object.getOwnPropertyDescriptor(owner, key);
                        if (current?.[member] === proxy) {
                            Object.defineProperty(owner, key, {...current, [member]: descriptor[member]});
                        }
                    });
                    return proxy;
                };
                const canvases = [];
                const contexts = [];
                const images = [];
                const getAttribute = Element.prototype.getAttribute;
                wrap(Document.prototype, 'createElement', 'value', {apply(target, receiver, args) {
                    const element = apply(target, receiver, args);
                    if (receiver === document) {
                        if (element instanceof HTMLCanvasElement) canvases.push(element);
                        if (element instanceof HTMLImageElement) images.push(element);
                    }
                    return element;
                }});
                wrap(HTMLCanvasElement.prototype, 'getContext', 'value', {apply(target, canvas, args) {
                    const result = apply(target, canvas, args);
                    calls.push('getContext');
                    contexts.push({canvas: canvases.indexOf(canvas), kind: args[0],
                        filter: result !== null && 'filter' in result});
                    return result;
                }});
                wrap(globalThis, 'MessageChannel', 'value', {construct(target, args, newTarget) {
                    const channel = Reflect.construct(target, args, newTarget);
                    recordScheduler('MessageChannel');
                    return channel;
                }});
                for (const key of ['port1', 'port2']) {
                    wrap(MessageChannel.prototype, key, 'get', {apply(target, receiver, args) {
                        const port = Reflect.apply(target, receiver, args);
                        ports.set(port, key);
                        recordScheduler(key);
                        return port;
                    }});
                }
                wrap(MessagePort.prototype, 'onmessage', 'set', {apply(target, port, args) {
                    const result = Reflect.apply(target, port, args);
                    startedPorts.add(port);
                    recordScheduler([ports.get(port), 'onmessage', typeof args[0]]);
                    return result;
                }});
                wrap(MessagePort.prototype, 'postMessage', 'value', {apply(target, port, args) {
                    const result = Reflect.apply(target, port, args);
                    recordScheduler([ports.get(port), 'postMessage']);
                    return result;
                }});
                wrap(globalThis, 'queueMicrotask', 'value', {apply(target, receiver, args) {
                    if (typeof args[0] === 'function') {
                        args[0] = new Proxy(args[0], {apply(callback, thisArg, values) {
                            if (recording) recordScheduler('deliverMicrotask');
                            return Reflect.apply(callback, thisArg, values);
                        }});
                    }
                    const result = Reflect.apply(target, receiver, args);
                    recordScheduler('queueMicrotask');
                    return result;
                }});
                // Record only the pinned comparator that projects one own data key
                // from both objects. The browser still receives the original comparator.
                const stringKeyCompare = /^\s*\(\s*(?<left>[\w$]+)\s*,\s*(?<right>[\w$]+)\s*\)\s*=>\s*\k<left>\s*\.\s*(?<key>[\w$]+)\s*>\s*\k<right>\s*\.\s*\k<key>\s*\?\s*1\s*:\s*-\s*1\s*$/;
                const ownData = (owner, key) => Object.getOwnPropertyDescriptor(owner, key)?.value;
                const observedSort = wrap(Array.prototype, 'sort', 'value', {apply(target, array, args) {
                    const comparator = args[0];
                    const property = recording && Array.isArray(array) && typeof comparator === 'function'
                        ? stringKeyCompare.exec(apply(functionSource, comparator, []))?.groups.key : undefined;
                    if (property === undefined) return apply(target, array, args);
                    const size = ownData(array, 'length');
                    const identifiers = new Map();
                    const keys = [];
                    for (let index = 0; index < size; index++) {
                        const item = ownData(array, index);
                        if (item === null || typeof item !== 'object') return apply(target, array, args);
                        const key = ownData(item, property);
                        if (typeof key !== 'string') return apply(target, array, args);
                        identifiers.set(item, index);
                        keys.push(Array.from({length: key.length}, (_, i) => key.charCodeAt(i)));
                    }
                    const result = apply(target, array, args);
                    const order = Array.from({length: size}, (_, index) => identifiers.get(ownData(result, index)));
                    arraySorts.push({property, keys, order});
                    return result;
                }});
                const sameDescriptor = (actual, expected) => actual &&
                    actual.value === expected.value && actual.get === expected.get && actual.set === expected.set &&
                    actual.writable === expected.writable && actual.enumerable === expected.enumerable &&
                    actual.configurable === expected.configurable;
                const observedRandom = wrap(Math, 'random', 'value', {apply(target, receiver, args) {
                    if (!recording) return apply(target, receiver, args);
                    const sample = randomValues.length;
                    if (replayRandom && sample >= replayRandom.length) {
                        randomOverran = true;
                        throw new Error('Math.random exhausted the startup input');
                    }
                    const value = replayRandom ? replayRandom[sample] : apply(target, receiver, args);
                    randomBytes.setFloat64(0, value);
                    calls.push('Math.random');
                    randomValues.push({
                        bits: randomBytes.getBigUint64(0).toString(16).padStart(16, '0'),
                        radix36: apply(numberToString, value, [36]),
                    });
                    return value;
                }});
                const observedNow = wrap(Date, 'now', 'value', {apply(target, receiver, args) {
                    if (!recording) return apply(target, receiver, args);
                    const sample = nowValues.length;
                    if (replay && sample >= replay.now.length) {
                        nowOverran = true;
                        throw new Error('Date.now exhausted the startup input');
                    }
                    const value = replay ? replay.now[sample] : apply(target, receiver, args);
                    if (!Number.isSafeInteger(value)) throw new Error('Date.now returned a non-integer startup input');
                    calls.push('Date.now');
                    nowValues.push(value);
                    return value;
                }});
                const observedRandomDescriptor = {...randomDescriptor, value: observedRandom};
                const observedNowDescriptor = {...nowDescriptor, value: observedNow};
                const observedSortDescriptor = {...sortDescriptor, value: observedSort};
                const listenerDescriptors = ['addEventListener', 'removeEventListener'].map(method =>
                    [method, Object.getOwnPropertyDescriptor(EventTarget.prototype, method)]);
                globalThis.__finishDebundleStartup = () => {
                    recording = false;
                    globalThis.__debundleStartupScheduler = scheduler.slice();
                    globalThis.__debundleStartedPorts = startedPorts.size;
                    globalThis.__debundleStartupCalls = calls.slice();
                    const randomWasIntact = sameDescriptor(
                        Object.getOwnPropertyDescriptor(Math, 'random'), observedRandomDescriptor
                    );
                    const nowWasIntact = sameDescriptor(
                        Object.getOwnPropertyDescriptor(Date, 'now'), observedNowDescriptor
                    );
                    const sortWasIntact = sameDescriptor(
                        Object.getOwnPropertyDescriptor(Array.prototype, 'sort'), observedSortDescriptor
                    );
                    for (const undo of restore) undo();
                    for (const [method, original] of listenerDescriptors) {
                        if (!sameDescriptor(Object.getOwnPropertyDescriptor(EventTarget.prototype, method), original)) {
                            throw new Error(`EventTarget.prototype.${method} descriptor was not restored`);
                        }
                    }
                    Object.defineProperty(Math, 'random', randomDescriptor);
                    Object.defineProperty(Date, 'now', nowDescriptor);
                    if (!sameDescriptor(Object.getOwnPropertyDescriptor(Math, 'random'), randomDescriptor)) {
                        throw new Error('Math.random descriptor was not restored');
                    }
                    if (!sameDescriptor(Object.getOwnPropertyDescriptor(Date, 'now'), nowDescriptor)) {
                        throw new Error('Date.now descriptor was not restored');
                    }
                    if (!sameDescriptor(Object.getOwnPropertyDescriptor(Array.prototype, 'sort'), sortDescriptor)) {
                        throw new Error('Array.prototype.sort descriptor was not restored');
                    }
                    for (const {owner, key, descriptor} of nativeStatics) {
                        if (!sameDescriptor(Object.getOwnPropertyDescriptor(owner, key), descriptor)) {
                            throw new Error('The startup graph changed the native static property ' + key);
                        }
                    }
                    if (!randomWasIntact) throw new Error('The startup graph replaced Math.random');
                    if (!nowWasIntact) throw new Error('The startup graph replaced Date.now');
                    if (!sortWasIntact) throw new Error('The startup graph replaced Array.prototype.sort');
                    if (randomOverran || (replayRandom && randomValues.length !== replayRandom.length)) {
                        throw new Error('Math.random did not consume the exact startup input');
                    }
                    if (nowOverran || (replay && nowValues.length !== replay.now.length)) {
                        throw new Error('Date.now did not consume the exact startup input');
                    }
                    globalThis.__debundleStartupContexts = contexts;
                    globalThis.__debundleStartupImageSources = images.map(image => apply(getAttribute, image, ['src']));
                    globalThis.__debundleStartupInputs = {random: randomValues, now: nowValues};
                    globalThis.__debundleStartupArraySorts = arraySorts;
                    const root = document.getElementById('root');
                    // React DOM derives these two property names from its first two random draws.
                    if (randomValues.length < 2) throw new Error('Missing random inputs for the React root markers');
                    const suffix = index => randomValues[index].radix36.slice(2);
                    const containerKey = '__reactContainer$' + suffix(0);
                    const listeningKey = '_reactListening' + suffix(1);
                    globalThis.__debundleAddedKeys = globalThis.__readDebundleAddedKeys();
                    const marker = (owner, prefix, expected) => {
                        const keys = Object.getOwnPropertyNames(owner).filter(key => key.startsWith(prefix));
                        if (keys.length !== 1 || keys[0] !== expected) return undefined;
                        const d = Object.getOwnPropertyDescriptor(owner, expected);
                        return d?.enumerable && d.configurable && d.writable ? d.value : undefined;
                    };
                    const container = marker(root, '__reactContainer$', containerKey);
                    globalThis.__debundleStartupRoot = {
                        childElements: root.childElementCount,
                        containerObject: container !== null && typeof container === 'object',
                        rootListening: marker(root, '_reactListening', listeningKey) === true,
                        documentListening: marker(document, '_reactListening', listeningKey) === true,
                    };
                };
                const observe = (method, rows) => {
                    wrap(EventTarget.prototype, method, 'value', {apply(native, receiver, args) {
                        const [type, listener, options] = args;
                        const root = document.getElementById('root');
                        const target = receiver === window ? 'window' : receiver === document ? 'document' :
                            receiver === root ? 'root' : receiver instanceof Element ? 'other-element' : 'other-target';
                        // Do not inspect an options object: native listeners may use
                        // accessors or proxies, and reading them here would add effects.
                        const option = args.length < 3 ? 'omitted' : options === undefined ? 'undefined' :
                            options === null ? 'null' : typeof options === 'boolean' ? options : typeof options;
                        const row = {target, type: typeof type === 'string' ? type : '<non-string>',
                            listenerKind: typeof listener, option};
                        // Position each removal among the registrations without duplicating the trace.
                        if (rows === removals) row.registrationsBefore = registrations.length;
                        calls.push(method);
                        rows.push(row);
                        return apply(native, receiver, args);
                    }});
                };
                observe('addEventListener', registrations);
                observe('removeEventListener', removals);
            })("""
                + json.dumps(replay_startup_inputs)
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
        page.on("response", on_response)
        if trace_startup:
            page.on("request", on_request)
        page.on("requestfailed", on_request_failed)
        await page.goto(origin)
        assert await page.evaluate("location.origin") == origin
        await expect(page.locator(".App-toolbar")).to_be_visible()
        startup = await page.evaluate(
            """async () => ({
                calls: globalThis.__debundleStartupCalls ?? null,
                contexts: globalThis.__debundleStartupContexts ?? null,
                imageSources: globalThis.__debundleStartupImageSources ?? null,
                inputs: globalThis.__debundleStartupInputs ?? null,
                features: globalThis.__debundleStartupFeatures ?? null,
                startedPorts: globalThis.__debundleStartedPorts ?? null,
                scheduler: globalThis.__debundleStartupScheduler ?? null,
                reactRootAtReturn: globalThis.__debundleStartupRoot ?? null,
                addedKeys: globalThis.__debundleAddedKeys ?? null,
                registrations: globalThis.__debundleStartupRegistrations ?? null,
                removals: globalThis.__debundleStartupRemovals ?? null,
                arraySorts: globalThis.__debundleStartupArraySorts ?? null,
                mainExports: Object.keys(await import('/main.js')).sort(),
                rootChildren: document.querySelector('#root').childElementCount,
                toolbarControls: [...document.querySelectorAll('.App-toolbar [data-testid]')]
                    .map(node => [node.getAttribute('data-testid'), !!node.disabled]).sort(),
                interactiveCanvasCount: document.querySelectorAll('canvas.excalidraw__canvas.interactive').length,
            })"""
        )

        imported_files: dict[str, Path] = {}
        if trace_startup:
            await page.wait_for_load_state("networkidle")
            # The pinned bundle ships two implementations per operation. Capture the
            # selected routes before the first interaction, in operation order.
            for prefix in FILE_SYSTEM_FAMILIES:
                candidates = list(source.parent.glob(f"{prefix}*.js"))
                assert len(candidates) == 2, (prefix, candidates)
                fetched = [file for file in candidates if f"{origin}/{file.name}" in responses]
                assert len(fetched) == 1, (prefix, fetched)
                (selected,) = fetched
                imported_files[selected.name] = selected
            startup["fileSystemFetches"] = list(imported_files)
            file_system_requests = [name for name in requested_files if name in imported_files]
            assert sorted(file_system_requests) == sorted(imported_files), file_system_requests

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
        required_files = {name: source.parent / name for name in ["main.js", editor, *providers]}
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

        # App writes the space state on keydown and reads it before panning.
        await page.keyboard.down("Space")
        await expect(canvas).to_have_css("cursor", "grab")
        await page.mouse.down()
        await expect(canvas).to_have_css("cursor", "grabbing")
        await page.mouse.up()
        await page.keyboard.up("Space")
        await expect(canvas).not_to_have_css("cursor", "grabbing")
        assert errors == []

        (worker_entry,) = source.parent.glob("subset-worker.chunk-*.js")
        subsets = await subset_in_worker(page, f"/{worker_entry.name}")

        # A paste reaches App's own bare import, separate from the Mermaid dialog.
        async with page.expect_event("pageerror", timeout=5000) as rejection:
            await page.evaluate(
                """() => {
                    const clipboardData = new DataTransfer();
                    clipboardData.setData("text/plain", "graph TD; A-->B");
                    document.activeElement.dispatchEvent(new ClipboardEvent("paste", {bubbles: true, clipboardData}));
                }"""
            )
        error = await rejection.value
        assert error.name == "TypeError"
        assert "Failed to resolve module specifier '@excalidraw/mermaid-to-excalidraw'" in error.message
        assert errors == [str(error)]
        assert [url for url, response in responses.items() if response.status >= 400] == []
        return {
            "startup": startup,
            "namespace": namespace,
            "probe": probe,
            "workerSubsets": subsets,
            "fetched": sorted(responses),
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


def operations_inputs(runfiles: Runfiles) -> tuple[Path, dict[str, str], dict[str, str]]:
    spec = bundled_file(runfiles, "EXCALIDRAW_SPEC_FILES", "spec/config_template.yaml").parent
    module_roots = yaml.safe_load((spec / "config_template.yaml").read_text())["module_roots"]
    js_list = bundled_file(runfiles, "EXCALIDRAW_INPUTS", "js-files.txt")
    source_paths = {}
    for line in js_list.read_text().splitlines():
        staged, _, original = line.partition("\t")
        source_paths[staged.removesuffix(".js")] = original or staged
    return spec, module_roots, {chunk: source_paths[chunk] for chunk in dict.fromkeys(module_roots.values())}


def output_files(tree: Path) -> dict[str, Path]:
    return {file.relative_to(tree).as_posix(): file for file in tree.rglob("*") if file.is_file()}


def operations_overlay(bundle: Path, files: dict[str, Path], replacement_inputs: set[str]) -> dict[str, Path]:
    # Keep unchanged original providers on their static routes.
    overlay = {
        name: file
        for name, file in files.items()
        if file.suffix in {".js", ".mjs"}
        and (not (bundle / name).exists() or file.read_bytes() != (bundle / name).read_bytes())
    }
    assert replacement_inputs <= overlay.keys()
    for name in overlay:
        if name not in replacement_inputs:
            assert not (bundle / name).exists(), name
    return overlay


def build_operations_split(
    editor_source: Path, runfiles: Runfiles, tmp_path: Path, operations: Path, deployment: Path
) -> tuple[dict[str, Path], set[str], Placement, object]:
    """Compare the placement preview with the graph checked for this deployment."""
    bundle = editor_source.parent
    output = tmp_path / "full"
    config = bundled_file(runfiles, "EXCALIDRAW_INPUTS", "config.yaml")
    spec, module_roots, source_paths = operations_inputs(runfiles)
    replacement_inputs = set(source_paths.values())
    result = subprocess.run(
        [
            operations,
            "--deployment",
            deployment,
            "--placement-only",
            "--renames=on",
            "--lower-all",
            "--host-promise",
            "ecmascript",
            "--host-promise",
            "import-meta-absent-env",
            "--host-promise",
            "window-startup",
            "--host-promise",
            "typeof-require-undefined",
            "--host-promise",
            "typeof-undefined:DO_NOT_EXPORT_CRC",
            "--host-promise",
            "typeof-undefined:Buffer",
            "--spec-config",
            config,
            "--modules-root",
            spec / "modules",
            *(arg for chunk, filename in source_paths.items() for arg in ("--chunk", f"{chunk}={filename}")),
            bundle / "main.js",
            output,
        ],
        capture_output=True,
        text=True,
        timeout=180,
        check=False,
    )
    (undeclared_outputs_dir() / "full-placement-verdict.json").write_text(result.stdout)
    assert result.stdout, result.stderr
    verdict = json.loads(result.stdout)
    assert result.returncode == 0, (result.stderr, verdict.get("reason", verdict["status"]))
    assert verdict["status"] == "accepted", verdict

    report = resolve(runfiles, os.environ["EXCALIDRAW_OPERATIONS_REPORT"])
    stock = json.loads(report.read_text())
    assert stock["status"] == "accepted", stock
    moves: list[ResolvedMove] = stock["moves"]
    assert moves == verdict["moves"], "runtime deployment changed the materialized placement"
    renames = {(row["module"], row["binding"]): row["to"] for row in stock["renames"]}
    assert renames == {(row["module"], row["binding"]): row["to"] for row in verdict["renames"]}
    requested_renames = {
        (move["target"], binding): readable
        for move in moves
        for names in move["members"].values()
        for binding, readable in names.items()
        if binding != readable
    }
    assert renames == requested_renames
    actual = {(move["chunk"], move["owner"]): set(move["units"]) for move in moves}
    assert len(actual) == len(moves), "duplicate accepted owner"
    modules = spec / "modules"
    authored = {
        (chunk, module.relative_to(modules / root).with_suffix("").as_posix().lower())
        for root, chunk in module_roots.items()
        for module in (modules / root).rglob("*.yaml")
    }
    assert set(actual) == authored
    fixture = resolve(runfiles, os.environ["EXCALIDRAW_ACCEPTED_PLACEMENTS"])
    pinned = {(row["chunk"], row["owner"]): set(row["units"]) for row in json.loads(fixture.read_text())}
    assert actual == pinned, "update the placement pin for every change to an accepted owner or its source units"

    materialized = output_files(resolve(runfiles, os.environ["EXCALIDRAW_OPERATIONS_TREE"]))
    full = output_files(output)
    assert materialized.keys() == full.keys()
    for name, published in materialized.items():
        assert published.read_bytes() == full[name].read_bytes(), f"runtime deployment changed emitted {name}"
    assert materialized[editor_source.name].read_bytes() != editor_source.read_bytes()
    # Serve the artifacts read back by the deployment startup gate.
    overlay = operations_overlay(bundle, full, replacement_inputs)
    return overlay, replacement_inputs, Placement(moves=moves, renames=renames), verdict["certificateStartup"]


def save_startup_observations(original: object, split: object) -> None:
    output = undeclared_outputs_dir() / "startup-observations.json"
    output.write_text(json.dumps({"original": original, "split": split}, indent=2) + "\n")


def run_corejs_startup(runner: Path, entry: Path, deployment: Path, label: str) -> subprocess.CompletedProcess[str]:
    result = subprocess.run(
        [runner, "--deployment", deployment, entry], capture_output=True, text=True, timeout=90, check=False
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
    assert model["end"] == "normal", (
        f"{label} CoreJS ended with {model['end']} at {model.get('module')}#{model.get('ordinal')}. "
        f"{model.get('reason', '')} See corejs-{label}.json."
    )
    if certificate is not None:
        assert certificate["candidateCertifiedNormal"] is True, "missing certified candidate completion"
        assert certificate["candidateReplayMatched"] is True, "missing candidate replay"
        assert certificate["world"] == "deployment"
        sites = certificate["collectionSites"]
        assert isinstance(sites, dict)
        positions = {}
        for layout in ("original", "candidate"):
            (site,) = (row for row in sites[layout] if row["module"] == "main.js" and row["ordinal"] == 1560)
            assert site["constructor"] == "Map"
            positions[layout] = site["position"]
        assert positions["candidate"] < positions["original"]
        reported = set(certificate) - {
            "world",
            "candidateCertifiedNormal",
            "candidateReplayMatched",
            "collectionSites",
            "expandos",
        }
        diagnostic = dict(model)
        expected = set(diagnostic) - {"reactRoot", "declarations", "evaluated"}
        assert reported == expected
        assert all(certificate[key] == diagnostic[key] for key in expected), (
            "the fully lowered CLI traced a different baseline"
        )
        assert isinstance(startup, dict)
        draws = startup["inputs"]["random"]
        assert certificate["expandos"] == [
            {"owner": "root", "key": "__reactContainer$" + draws[0]["radix36"][2:], "value": "object"},
            {"owner": "root", "key": "_reactListening" + draws[1]["radix36"][2:], "value": {"primitive": "true"}},
            {"owner": "document", "key": "_reactListening" + draws[1]["radix36"][2:], "value": {"primitive": "true"}},
        ]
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
    assert model["reactRoot"] == dict.fromkeys(("containerObject", "rootListening", "documentListening"), True)
    assert startup["reactRootAtReturn"] == {"childElements": 0, **model["reactRoot"]}
    assert startup["scheduler"].count("queueMicrotask") == model["queuedMicrotasks"]
    assert model["imageSources"] == startup["imageSources"]
    assert model["nowConsumed"] == len(startup["inputs"]["now"])
    assert model["randomConsumed"] == len(startup["inputs"]["random"])
    assert model["messageChannels"] == {
        "created": startup["scheduler"].count("MessageChannel"),
        "startedPorts": startup["startedPorts"],
    }
    return model


def install_startup_wrapper(app: Starlette, runfiles: Runfiles, tmp_path: Path) -> None:
    """Check the Error realm before startup and stop the recorder at module return."""
    index = bundled_file(runfiles, "EXCALIDRAW_INPUTS", "chunks") / "index.html"
    html = index.read_text()
    original_script = '<script type="module" src="./main.js"></script>'
    assert html.count(original_script) == 1
    # A classic script observes the realm before the editor's module graph evaluates.
    error_realm_check = """<script>(() => {
        const addedKeys = owner => {
            const before = new Set(Object.getOwnPropertyNames(owner));
            return () => Object.getOwnPropertyNames(owner).filter(key => !before.has(key));
        };
        const rootKeys = addedKeys(document.getElementById("root"));
        const documentKeys = addedKeys(document);
        globalThis.__readDebundleAddedKeys = () => ({root: rootKeys(), document: documentKeys()});
        const fail = (owner, detail) => {
            throw new TypeError(`CoreJS Error realm before editor initialization: ${owner}: ${detail}`);
        };
        const method = Symbol(), getter = Symbol();
        const ownProperties = (owner, object, rows) => {
            const keys = Reflect.ownKeys(object);
            for (const [i, [key, value, writable, enumerable, configurable]] of rows.entries()) {
                const property = `${owner}.${String(key)}`;
                if (keys[i] !== key) {
                    fail(property, `expected own key at index ${i}, found ${String(keys[i])}`);
                }
                const descriptor = Object.getOwnPropertyDescriptor(object, key);
                if (!descriptor) fail(property, "missing descriptor");
                if (descriptor.enumerable !== enumerable) fail(property, `expected enumerable=${enumerable}`);
                if (descriptor.configurable !== configurable) fail(property, `expected configurable=${configurable}`);
                if (value === getter) {
                    if (typeof descriptor.get !== "function" || descriptor.set !== undefined) {
                        fail(property, "expected a getter without a setter");
                    }
                } else {
                    if (value === method ? typeof descriptor.value !== "function" : descriptor.value !== value) {
                        fail(property, "unexpected descriptor value");
                    }
                    if (descriptor.writable !== writable) fail(property, `expected writable=${writable}`);
                }
            }
            if (keys.length > rows.length) fail(owner, `unexpected own key ${String(keys[rows.length])}`);
        };
        const prototype = (owner, object, expected, name) => {
            if (Object.getPrototypeOf(object) !== expected) fail(owner, `expected prototype ${name}`);
        };
        const constructorRows = (name, length, prototype) => [
            ["length", length, false, false, true], ["name", name, false, false, true],
            ["prototype", prototype, false, false, false],
        ];
        const domExceptionCodes = ["INDEX_SIZE_ERR", "DOMSTRING_SIZE_ERR", "HIERARCHY_REQUEST_ERR",
            "WRONG_DOCUMENT_ERR", "INVALID_CHARACTER_ERR", "NO_DATA_ALLOWED_ERR", "NO_MODIFICATION_ALLOWED_ERR",
            "NOT_FOUND_ERR", "NOT_SUPPORTED_ERR", "INUSE_ATTRIBUTE_ERR", "INVALID_STATE_ERR", "SYNTAX_ERR",
            "INVALID_MODIFICATION_ERR", "NAMESPACE_ERR", "INVALID_ACCESS_ERR", "VALIDATION_ERR", "TYPE_MISMATCH_ERR",
            "SECURITY_ERR", "NETWORK_ERR", "ABORT_ERR", "URL_MISMATCH_ERR", "QUOTA_EXCEEDED_ERR", "TIMEOUT_ERR",
            "INVALID_NODE_TYPE_ERR", "DATA_CLONE_ERR"].map((name, i) => [name, i + 1, false, true, false]);

        if (typeof Error !== "function") fail("Error", "expected a constructor function");
        if (typeof DOMException !== "function") fail("DOMException", "expected a constructor function");
        if (window.Error !== Error) fail("window.Error", "expected the global Error constructor");
        if (window.DOMException !== DOMException) fail("window.DOMException", "expected the global DOMException constructor");
        const errorProto = Object.getOwnPropertyDescriptor(Error, "prototype")?.value;
        const domProto = Object.getOwnPropertyDescriptor(DOMException, "prototype")?.value;
        if (!errorProto || typeof errorProto !== "object") fail("Error.prototype", "expected a prototype object");
        if (!domProto || typeof domProto !== "object") fail("DOMException.prototype", "expected a prototype object");

        prototype("Error", Error, Function.prototype, "Function.prototype");
        prototype("Error.prototype", errorProto, Object.prototype, "Object.prototype");
        prototype("DOMException", DOMException, Function.prototype, "Function.prototype");
        prototype("DOMException.prototype", domProto, errorProto, "Error.prototype");
        ownProperties("Error", Error, [...constructorRows("Error", 1, errorProto),
            ["captureStackTrace", method, true, false, true], ["isError", method, true, false, true],
            ["stackTraceLimit", 10, true, true, true]]);
        ownProperties("Error.prototype", errorProto, [["constructor", Error, true, false, true],
            ["name", "Error", true, false, true], ["message", "", true, false, true],
            ["toString", method, true, false, true]]);
        for (const [name, ctor] of [["TypeError", TypeError], ["RangeError", RangeError]]) {
            if (window[name] !== ctor) fail(name, "global binding disagrees with window property");
            prototype(name, ctor, Error, "Error");
            prototype(name + ".prototype", ctor.prototype, errorProto, "Error.prototype");
            ownProperties(name, ctor, constructorRows(name, 1, ctor.prototype));
            ownProperties(name + ".prototype", ctor.prototype, [
                ["constructor", ctor, true, false, true], ["name", name, true, false, true],
                ["message", "", true, false, true]]);
        }
        ownProperties("DOMException", DOMException, [...constructorRows("DOMException", 0, domProto),
            ...domExceptionCodes]);
        ownProperties("DOMException.prototype", domProto, [
            ...["code", "name", "message"].map(key => [key, getter, false, true, true]),
            ...domExceptionCodes, ["constructor", DOMException, true, false, true],
            [Symbol.toStringTag, "DOMException", false, false, true]]);
    })()</script>"""
    deployment_check = """<script>(() => {
        const check = (condition, assumption) => {
            if (!condition) throw new Error("CoreJS editor startup assumption failed: " + assumption);
        };
        const root = document.getElementById("root");
        check(document.querySelectorAll("#root").length === 1 && root.childNodes.length === 0 &&
            root.ownerDocument === document && root.nodeType === 1, "one empty root element in the current document");
        check(typeof document.createElement === "function" &&
            document.createElement === Document.prototype.createElement, "Document.prototype.createElement");
        check(globalThis === self && self === window && window.top === window, "top-level window aliases");
        check(window.EXCALIDRAW_ASSET_PATH === "/" && window.EXCALIDRAW_EXPORT_SOURCE === undefined,
            "editor asset and export globals");
        check([typeof require, typeof DO_NOT_EXPORT_CRC, typeof Buffer, typeof define, typeof exports,
            typeof module, typeof global].every(t => t === "undefined"), "absent module and CRC shims");
        check(!("netscape" in window) && "ResizeObserver" in window && "showOpenFilePicker" in window,
            "Chromium feature probes");
        check(typeof AnimationEvent === "function" && AnimationEvent === window.AnimationEvent &&
            typeof TransitionEvent === "function" && TransitionEvent === window.TransitionEvent &&
            "CompositionEvent" in window && "TextEvent" in window, "Window event interfaces");
        check("oninput" in document && !("ontouchend" in document) && !("documentMode" in document),
            "document input and legacy properties");
        const probedStyle = document.createElement("div").style;
        check(["animation", "transition", "WebkitAnimation", "WebkitTransition"].every(key => key in probedStyle) &&
            ["MozAnimation", "MozTransition"].every(key => !(key in probedStyle)), "inline style properties");
        check(window.devicePixelRatio === 1, "devicePixelRatio");
        check(Set.prototype.constructor === Set && typeof Object.getOwnPropertyDescriptor(Set.prototype, "add")?.value
            === "function" && new Set(["a", "a"]).size === 1, "Set prototype and duplicate keys");
        check(Array.prototype.constructor === Array && Array[Symbol.species] === Array &&
            Array.prototype === Object.getPrototypeOf([]) &&
            typeof Object.getOwnPropertyDescriptor(Array.prototype, "at")?.value === "function", "Array intrinsics");
        check(typeof Element === "function" && Element === window.Element &&
            typeof Object.getOwnPropertyDescriptor(Element.prototype, "replaceChildren")?.value === "function",
            "Element.prototype.replaceChildren");
        for (const [name, fn] of [["Object.assign", Object.assign], ["String.fromCharCode", String.fromCharCode]]) {
            check(typeof fn === "function" && Object.getPrototypeOf(fn) === Function.prototype &&
                !Object.hasOwn(fn, "apply"), name + " inherits Function.prototype.apply");
        }
        check(typeof Object.getOwnPropertyDescriptor(Function.prototype, "apply")?.value === "function",
            "Function.prototype.apply data property");
        check(typeof __REACT_DEVTOOLS_GLOBAL_HOOK__ === "undefined" && typeof setImmediate === "undefined" &&
            typeof MessageChannel === "function" && typeof setTimeout === "function" &&
            typeof clearTimeout === "function", "React scheduler globals");
        for (const key of ["AbortController", "requestAnimationFrame", "Promise", "Map", "Set", "WeakMap", "WeakSet"]) {
            check(typeof Object.getOwnPropertyDescriptor(window, key)?.value === "function", "window." + key);
        }
        check(window.event === undefined && typeof performance === "object" &&
            typeof performance.now === "function", "event and performance before initialization");
        check(typeof Object.getOwnPropertyDescriptor(RegExp.prototype, Symbol.replace)?.value === "function" &&
            Object.getOwnPropertyDescriptor(String.prototype, Symbol.split) === undefined, "string and regexp hooks");
        check(new Uint8Array(new Uint32Array([1]).buffer)[0] === 1, "little-endian typed arrays");
    })()</script>"""
    wrapper = tmp_path / "index.html"
    wrapper.write_text(
        html.replace(
            original_script,
            error_realm_check
            + deployment_check
            + '<script type="module">import "./main.js"; globalThis.__finishDebundleStartup();</script>',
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
    """Replay the combined authored placement and page model in Chromium."""
    runner = resolve(runfiles, os.environ["EDITOR_INIT_RUNNER"])
    install_startup_wrapper(editor_app, runfiles, tmp_path)

    async with serve_app_in_loop(editor_app) as origin:
        original = await smoke(playwright_driver, origin, editor_source, editor_providers, trace_startup=True)
        original_startup = original["startup"]
        assert isinstance(original_startup, dict)
        startup_inputs = original_startup["inputs"]
        assert isinstance(startup_inputs, dict)
        assert isinstance(startup_inputs.get("random"), list)
        for draw in startup_inputs["random"]:
            assert isinstance(draw, dict)
            assert isinstance(draw.get("bits"), str)
            assert len(draw["bits"]) == 16
            assert isinstance(draw.get("radix36"), str)
        assert isinstance(startup_inputs.get("now"), list)
        assert all(isinstance(value, int) for value in startup_inputs["now"])
        startup_inputs = cast(StartupInputs, startup_inputs)
        assert len(startup_inputs["random"]) == 2
        assert startup_inputs["now"], "the pinned input did not call Date.now during startup"
        features = original_startup["features"]
        assert isinstance(features, dict)
        inputs = undeclared_outputs_dir() / "deployment.json"
        container_key = "__reactContainer$" + startup_inputs["random"][0]["radix36"][2:]
        listening_key = "_reactListening" + startup_inputs["random"][1]["radix36"][2:]
        deployment_input = {
            "version": 1,
            "profile": "window",
            "origin": origin,
            "devicePixelRatio": 1,
            "navigator": {"platform": features["platform"], "userAgent": features["userAgent"]},
            "features": {
                "workerType": features["workerType"],
                "clipboard": features["clipboard"],
                "topLevel": True,
                "outsideEvent": True,
                "windowPresence": dict.fromkeys(
                    ("CompositionEvent", "TextEvent", "top", "showOpenFilePicker", "ResizeObserver"), True
                )
                | {"netscape": False},
            },
            "dom": {
                "windowInterfaces": ["Element", "AnimationEvent", "TransitionEvent"],
                "documentPresence": {"oninput": True, "ontouchend": False, "documentMode": False},
                "inlineStylePresence": dict.fromkeys(
                    ("animation", "WebkitAnimation", "transition", "WebkitTransition"), True
                )
                | {"MozAnimation": False, "MozTransition": False},
                "nativeReplaceChildren": True,
            },
            "startup": {
                "rootId": "root",
                "windowStrings": {"EXCALIDRAW_ASSET_PATH": "/"},
                "windowUndefined": ["EXCALIDRAW_EXPORT_SOURCE"],
                "undefinedGlobals": [
                    "define",
                    "exports",
                    "module",
                    "global",
                    "setImmediate",
                    "__REACT_DEVTOOLS_GLOBAL_HOOK__",
                ],
                "expandos": [
                    {"owner": "root", "key": container_key, "kind": "handle"},
                    {"owner": "root", "key": listening_key, "kind": "primitive"},
                    {"owner": "document", "key": listening_key, "kind": "primitive"},
                ],
                "errorRealm": "chromium",
                "recordListenerArguments": True,
                "numericTupleSort": True,
                "random": [draw["bits"] for draw in startup_inputs["random"]],
                "numberFormatting": [
                    {"bits": draw["bits"], "radix": 36, "text": draw["radix36"]} for draw in startup_inputs["random"]
                ],
                "now": startup_inputs["now"],
                "arraySorts": original_startup["arraySorts"],
            },
        }
        inputs.write_text(json.dumps(deployment_input, indent=2) + "\n")
        operations = resolve(runfiles, os.environ["OPERATIONS"])
        overlay, replacements, placement, certificate = await asyncio.to_thread(
            build_operations_split, editor_source, runfiles, tmp_path, operations, inputs
        )
        install_editor_overlay(editor_app, editor_source, overlay, replacements=replacements)
        split = await smoke(
            playwright_driver,
            origin,
            editor_source,
            editor_providers,
            served_files=overlay,
            trace_startup=True,
            replay_startup_inputs=startup_inputs,
        )
    assert split["namespace"] == original["namespace"]
    assert split["probe"] == original["probe"]
    assert split["workerSubsets"] == original["workerSubsets"]
    save_startup_observations(original["startup"], split["startup"])
    startup = original_startup
    array_sorts = startup["arraySorts"]
    assert isinstance(array_sorts, list)
    label_sorts = [
        row
        for row in array_sorts
        if isinstance(row, dict) and row.get("property") == "label" and len(row["keys"]) == 26
    ]
    assert label_sorts, f"Chromium did not cover the 26-label selector sort: {array_sorts!r}"
    for row in label_sorts:
        assert len(row["order"]) == 26
        assert sorted(row["order"]) == list(range(26))
        assert all(type(unit) is int and 0 <= unit <= 0xFFFF for key in row["keys"] for unit in key)
    split_startup = split["startup"]
    assert isinstance(split_startup, dict)
    assert split_startup["inputs"] == startup_inputs
    assert features["userAgent"]
    assert features["workerType"] == "function"
    assert features["clipboard"]["available"]
    assert startup["startedPorts"] == 1
    assert startup["rootChildren"] > 0
    assert startup["contexts"] == [{"canvas": 0, "kind": "2d", "filter": True}]
    sources = startup["imageSources"]
    assert len(sources) == 4
    assert all(isinstance(src, str) and src.startswith("data:image/svg+xml,") for src in sources)
    assert len(set(sources)) == len(sources)
    # In the pinned entry, the two event-option probes surround scheduler setup.
    # React registers the remaining listeners before it queues the first microtask.
    assert startup["calls"] == [
        "Date.now",
        "addEventListener",
        "removeEventListener",
        "getContext",
        "MessageChannel",
        "port2",
        "port1",
        "onmessage",
        "Math.random",
        "addEventListener",
        "removeEventListener",
        "Math.random",
        *(["addEventListener"] * (len(startup["registrations"]) - 2)),
        "queueMicrotask",
    ]
    assert startup["scheduler"] == [
        "MessageChannel",
        "port2",
        "port1",
        ["port1", "onmessage", "function"],
        "queueMicrotask",
    ]
    assert startup["reactRootAtReturn"] == {
        "childElements": 0,
        "containerObject": True,
        "rootListening": True,
        "documentListening": True,
    }
    container = "__reactContainer$" + startup_inputs["random"][0]["radix36"][2:]
    listening = "_reactListening" + startup_inputs["random"][1]["radix36"][2:]
    assert sorted(startup["addedKeys"]["root"]) == sorted((container, listening))
    assert startup["addedKeys"]["document"] == [listening]
    # The pinned editor probes event options twice on window before installing root listeners.
    assert [(row["target"], row["type"], row["registrationsBefore"]) for row in startup["removals"]] == [
        ("window", "test", 1),
        ("window", "test", 2),
    ]
    assert split["startup"] == startup
    # This comparison is evidence about the emitted files, not only a CLI verdict.
    fetched = split["fetched"]
    assert isinstance(fetched, list)
    assert any(f"{origin}/{name}" in fetched for name in overlay if name.endswith(".mjs"))

    original_run = run_corejs_startup(runner, editor_source.parent / "main.js", inputs, "original")
    emitted_run = run_corejs_startup(runner, overlay["main.js"], inputs, "emitted")
    assert isinstance(certificate, dict), "missing the fully lowered CLI's certificate startup"
    source_model = check_corejs_startup(original_run, original_startup, "original", certificate=certificate)
    emitted_model = check_corejs_startup(emitted_run, split["startup"], "emitted")
    assert source_model["units"] == 3531
    assert emitted_model["units"] == source_model["units"]
    assert source_model["output"] == emitted_model["output"]
    assert source_model["imports"] == emitted_model["imports"]
    selected = [name for name in source_model["imports"] if name.startswith(FILE_SYSTEM_FAMILIES)]
    # The model observes import() calls; Playwright observes later network dispatch.
    # Each pinned file-system route is imported once, so route multiplicity is comparable.
    assert sorted(selected) == sorted(original_startup["fileSystemFetches"])
    for move in placement["moves"]:
        source, target = move["source"], move["target"]
        missing = set(move["units"]) - set(source_model["evaluated"].get(source, []))
        assert not missing, f"{move['owner']} did not execute {source} ordinals {sorted(missing)}"
        # Publication keeps the moved units in source order. Imports can shift their target ordinals.
        target_units = emitted_model["evaluated"][target]
        for source_unit, target_unit in zip(sorted(move["units"]), sorted(target_units), strict=True):
            names = source_model["declarations"][source][str(source_unit)]
            assert move["members"].get(str(source_unit), {}).keys() <= set(names)
            expected_names = [placement["renames"].get((target, name), name) for name in names]
            assert emitted_model["declarations"][target][str(target_unit)] == expected_names, (target, source_unit)


# Capture these methods in a fresh Chromium realm, before any application code.
# The thunk performs the original lexical lookup once, including any getter.
_MAP_SITE_PROBE = """(() => {
    const native = Map;
    const own = Object.getOwnPropertyDescriptor;
    const size = own(native.prototype, 'size').get;
    const apply = Reflect.apply;
    const records = [];
    globalThis.__mapSiteRecords = records;
    globalThis.__observeEmptyMap = read => {
        const descriptor = own(globalThis, 'Map');
        const ctor = read();
        const map = new ctor();
        records.push([descriptor?.value === native, ctor === native, ctor === native ? apply(size, map, []) : null]);
        return map;
    };
})()"""


async def test_video_state_map_constructor_site(
    playwright_driver: Playwright, editor_app: Starlette, editor_source: Path, runfiles: Runfiles, tmp_path: Path
) -> None:
    report = json.loads(resolve(runfiles, os.environ["EXCALIDRAW_OPERATIONS_REPORT"]).read_text())
    (move,) = (m for m in report["moves"] if m["chunk"] == "main" and 1560 in m["units"])
    ((original_name, emitted_name),) = move["members"]["1560"].items()
    assert emitted_name == "YOUTUBE_VIDEO_STATES"
    stock = output_files(resolve(runfiles, os.environ["EXCALIDRAW_OPERATIONS_TREE"]))
    _, _, sources = operations_inputs(runfiles)
    split = operations_overlay(editor_source.parent, stock, set(sources.values()))
    records = {}
    async with serve_app_in_loop(editor_app) as origin:
        for label, file, name, overlay in [
            ("original", move["source"], original_name, {}),
            ("split", move["target"], emitted_name, split),
        ]:
            source = overlay.get(file, editor_source.parent / file).read_text()
            pattern = rf"(?<![\w$])({re.escape(name)}\s*=\s*)new\s+Map(?:\s*\(\s*\))?(?=\s*[,;])"
            observed, count = re.subn(pattern, r"\1globalThis.__observeEmptyMap(() => Map)", source)
            assert count == 1, (file, name, count)
            instrumented = tmp_path / f"{label}.js"
            instrumented.write_text(observed)
            install_editor_overlay(
                editor_app, editor_source, {**overlay, file: instrumented}, replacements=set(sources.values())
            )
            async with deterministic_browser_context(
                playwright_driver, viewport={"width": 1280, "height": 800}, frozen_now_ms=None
            ) as context:
                page = await context.new_page()
                await page.add_init_script(_MAP_SITE_PROBE)
                await page.goto(origin)
                await expect(page.locator(".App-toolbar")).to_be_visible()
                records[label] = await page.evaluate("globalThis.__mapSiteRecords")
                assert records[label] == [[True, True, 0]], (label, records[label])
                # Exercise both reasons a lookup at the other site could matter.
                controls = await page.evaluate("""() => {
                    const saved = Object.getOwnPropertyDescriptor(globalThis, 'Map');
                    const native = saved.value;
                    let reads = 0;
                    try {
                        class Replacement {}
                        globalThis.Map = Replacement;
                        const replaced = __observeEmptyMap(() => Map);
                        Object.defineProperty(globalThis, 'Map', {get() { reads++; return native; }});
                        __observeEmptyMap(() => Map);
                        return [replaced instanceof Replacement, reads, __mapSiteRecords.slice(-2)];
                    } finally {
                        Object.defineProperty(globalThis, 'Map', saved);
                    }
                }""")
                assert controls == [True, 1, [[False, False, None], [False, True, 0]]]
    (undeclared_outputs_dir() / "map-site.json").write_text(json.dumps(records) + "\n")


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
