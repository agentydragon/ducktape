"""Check the pinned Excalidraw editor and native browser module behavior."""

# gazelle:include_dep //testing/frontend_visual:fixtures

import json
import os
from pathlib import Path, PurePosixPath
from typing import TypedDict, cast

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

from testing.asgi import serve_app_in_loop
from testing.frontend_visual.context import deterministic_browser_context

pytest_plugins = ("testing.frontend_visual.fixtures",)
pytestmark = pytest.mark.asyncio(loop_scope="session")

SCROLL = "packages/excalidraw/scene/scroll.mjs"
FILE_SYSTEM_FAMILIES = ("file-open-", "directory-open-", "file-save-")


class StartupInputs(TypedDict):
    random: list[str]
    now: list[int]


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
                const registrations = globalThis.__debundleStartupRegistrations = [];
                const removals = globalThis.__debundleStartupRemovals = [];
                const apply = Reflect.apply;
                const randomDescriptor = Object.getOwnPropertyDescriptor(Math, 'random');
                const nowDescriptor = Object.getOwnPropertyDescriptor(Date, 'now');
                const sortDescriptor = Object.getOwnPropertyDescriptor(Array.prototype, 'sort');
                const localeCompareDescriptor = Object.getOwnPropertyDescriptor(String.prototype, 'localeCompare');
                const randomBytes = new DataView(new ArrayBuffer(8));
                const randomValues = [];
                const nowValues = [];
                const localeSorts = [];
                const numberToString = Number.prototype.toString;
                const functionToString = Function.prototype.toString;
                const stringCharCodeAt = String.prototype.charCodeAt;
                const decodeRandom = bits => {
                    randomBytes.setBigUint64(0, BigInt('0x' + bits));
                    return randomBytes.getFloat64(0);
                };
                const replayRandom = replay?.random.map(decodeRandom);
                let randomOverran = false;
                let nowOverran = false;
                let recording = true;
                const scheduler = [];
                const ports = new WeakMap();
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
                const arrayIsArray = Array.isArray;
                const snapshotStringArray = array => {
                    if (!arrayIsArray(array)) return {reason: 'receiver-not-array'};
                    const lengthDescriptor = Object.getOwnPropertyDescriptor(array, 'length');
                    if (!lengthDescriptor || !('value' in lengthDescriptor) ||
                        !Number.isInteger(lengthDescriptor.value) || lengthDescriptor.value < 0 ||
                        lengthDescriptor.value > 64) return {reason: 'unsupported-length'};
                    const values = [];
                    for (let index = 0; index < lengthDescriptor.value; index++) {
                        const descriptor = Object.getOwnPropertyDescriptor(array, String(index));
                        if (!descriptor) return {reason: 'sparse-array'};
                        if (!('value' in descriptor)) return {reason: 'accessor-element'};
                        if (typeof descriptor.value !== 'string') return {reason: 'non-string-element'};
                        values.push(descriptor.value);
                    }
                    return {values};
                };
                const sameValues = (left, right) => left.length === right.length &&
                    left.every((value, index) => value === right[index]);
                const utf16 = value => {
                    const units = [];
                    for (let index = 0; index < value.length; index++) {
                        units.push(apply(stringCharCodeAt, value, [index]));
                    }
                    return units;
                };
                const comparatorShape = comparator => {
                    const source = apply(functionToString, comparator, []);
                    const compact = source.replace(/\s+/g, '');
                    const identifier = '[$A-Z_a-z][$\\w]*';
                    const arrow = new RegExp('^\\((' + identifier + '),(' + identifier + ')\\)=>\\1\\.localeCompare\\(\\2\\)$');
                    const functionBody = new RegExp('^function(?:' + identifier + ')?\\((' + identifier + '),(' + identifier + ')\\)\\{return\\1\\.localeCompare\\(\\2\\);?\\}$');
                    return {source: compact, mentionsLocaleCompare: compact.includes('.localeCompare('),
                        supported: arrow.test(compact) || functionBody.test(compact)};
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
                    contexts.push({canvas: canvases.indexOf(canvas), kind: args[0],
                        filter: result !== null && 'filter' in result});
                    return result;
                }});
                wrap(globalThis, 'MessageChannel', 'value', {construct(target, args, newTarget) {
                    const channel = Reflect.construct(target, args, newTarget);
                    scheduler.push('MessageChannel');
                    return channel;
                }});
                for (const key of ['port1', 'port2']) {
                    wrap(MessageChannel.prototype, key, 'get', {apply(target, receiver, args) {
                        const port = Reflect.apply(target, receiver, args);
                        ports.set(port, key);
                        scheduler.push(key);
                        return port;
                    }});
                }
                wrap(MessagePort.prototype, 'onmessage', 'set', {apply(target, port, args) {
                    const result = Reflect.apply(target, port, args);
                    scheduler.push([ports.get(port), 'onmessage', typeof args[0]]);
                    return result;
                }});
                wrap(MessagePort.prototype, 'postMessage', 'value', {apply(target, port, args) {
                    const result = Reflect.apply(target, port, args);
                    scheduler.push([ports.get(port), 'postMessage']);
                    return result;
                }});
                wrap(globalThis, 'queueMicrotask', 'value', {apply(target, receiver, args) {
                    if (typeof args[0] === 'function') {
                        args[0] = new Proxy(args[0], {apply(callback, thisArg, values) {
                            if (recording) scheduler.push('deliverMicrotask');
                            return Reflect.apply(callback, thisArg, values);
                        }});
                    }
                    const result = Reflect.apply(target, receiver, args);
                    scheduler.push('queueMicrotask');
                    return result;
                }});
                wrap(Array.prototype, 'sort', 'value', {apply(target, receiver, args) {
                    if (!recording || args.length !== 1 || typeof args[0] !== 'function') {
                        return apply(target, receiver, args);
                    }
                    let shape;
                    try {
                        shape = comparatorShape(args[0]);
                    } catch {
                        return apply(target, receiver, args);
                    }
                    if (!shape.mentionsLocaleCompare) return apply(target, receiver, args);
                    if (!arrayIsArray(receiver)) return apply(target, receiver, args);
                    const lengthDescriptor = receiver === null || receiver === undefined ? null :
                        Object.getOwnPropertyDescriptor(receiver, 'length');
                    if (!lengthDescriptor || !('value' in lengthDescriptor) || lengthDescriptor.value !== 26) {
                        return apply(target, receiver, args);
                    }
                    const before = snapshotStringArray(receiver);
                    if (!before.values || !shape.supported ||
                        !localeCompareDescriptor || !('value' in localeCompareDescriptor) ||
                        Object.getOwnPropertyDescriptor(String.prototype, 'localeCompare')?.value !==
                            localeCompareDescriptor.value) {
                        localeSorts.push({supported: false, reason: before.reason ||
                            (!shape.supported ? 'comparator-shape' : 'locale-compare-replaced'),
                            comparator: shape.source, before: before.values ?? null});
                        return apply(target, receiver, args);
                    }
                    let comparisonCount = 0;
                    let mutationDuringCompare = false;
                    let unsupportedComparatorArguments = false;
                    const original = before.values;
                    const comparator = new Proxy(args[0], {apply(compare, thisArg, compareArgs) {
                        comparisonCount++;
                        if (compareArgs.length !== 2 || typeof compareArgs[0] !== 'string' ||
                            typeof compareArgs[1] !== 'string') unsupportedComparatorArguments = true;
                        const current = snapshotStringArray(receiver);
                        if (!current.values || !sameValues(current.values, original)) mutationDuringCompare = true;
                        return apply(compare, thisArg, compareArgs);
                    }});
                    const result = apply(target, receiver, [comparator]);
                    const after = snapshotStringArray(receiver);
                    const unique = new Map(original.map((value, index) => [value, index]));
                    const permutation = after.values && unique.size === original.length ?
                        after.values.map(value => unique.has(value) ? unique.get(value) : -1) : null;
                    const validPermutation = permutation && permutation.length === original.length &&
                        permutation.every(index => index >= 0) && new Set(permutation).size === original.length;
                    const supported = !!after.values && !!validPermutation && comparisonCount > 0 &&
                        !mutationDuringCompare && !unsupportedComparatorArguments;
                    localeSorts.push({
                        supported,
                        reason: supported ? null : after.reason ||
                            (unique.size !== original.length ? 'duplicate-input-values' :
                                (mutationDuringCompare ? 'array-mutated-during-compare' :
                                    (unsupportedComparatorArguments ? 'non-string-comparator-arguments' :
                                        'invalid-permutation'))),
                        comparator: shape.source,
                        input: original,
                        inputUtf16: original.map(utf16),
                        output: after.values ?? null,
                        outputUtf16: after.values?.map(utf16) ?? null,
                        indexPermutation: validPermutation ? permutation : null,
                        comparisonCount,
                    });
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
                    randomValues.push(randomBytes.getBigUint64(0).toString(16).padStart(16, '0'));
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
                    nowValues.push(value);
                    return value;
                }});
                const observedRandomDescriptor = {...randomDescriptor, value: observedRandom};
                const observedNowDescriptor = {...nowDescriptor, value: observedNow};
                const observedSortDescriptor = {...sortDescriptor, value: Array.prototype.sort};
                globalThis.__finishDebundleStartup = () => {
                    recording = false;
                    globalThis.__debundleStartupScheduler = scheduler.slice();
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
                    globalThis.__debundleStartupLocaleSorts = localeSorts;
                    const root = document.getElementById('root');
                    // React DOM derives these two property names from its first two random draws.
                    if (randomValues.length < 2) throw new Error('Missing random inputs for the React root markers');
                    const suffix = index => apply(numberToString, decodeRandom(randomValues[index]), [36]).slice(2);
                    const containerKey = '__reactContainer$' + suffix(0);
                    const listeningKey = '_reactListening' + suffix(1);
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
                    const native = EventTarget.prototype[method];
                    EventTarget.prototype[method] = function(type, listener, options) {
                        if (!recording) return Reflect.apply(native, this, arguments);
                        const root = document.getElementById('root');
                        const target = this === window ? 'window' : this === document ? 'document' :
                            this === root ? 'root' : this instanceof Element ? 'other-element' : 'other-target';
                        // Do not inspect an options object: native listeners may use
                        // accessors or proxies, and reading them here would add effects.
                        const option = arguments.length < 3 ? 'omitted' : options === undefined ? 'undefined' :
                            options === null ? 'null' : typeof options === 'boolean' ? options : typeof options;
                        const row = {target, type: typeof type === 'string' ? type : '<non-string>',
                            listenerKind: typeof listener, option};
                        // Position each removal among the registrations without duplicating the trace.
                        if (rows === removals) row.registrationsBefore = registrations.length;
                        rows.push(row);
                        return Reflect.apply(native, this, arguments);
                    };
                };
                observe('addEventListener', registrations);
                observe('removeEventListener', removals);
            })("""
                + json.dumps(replay_startup_inputs)
                + ");"
            )
        errors: list[str] = []
        responses: dict[str, Response] = {}

        def on_console(message: ConsoleMessage) -> None:
            if message.type == "error":
                errors.append(message.text)

        def on_page_error(error: Error) -> None:
            errors.append(str(error))

        def on_response(response: Response) -> None:
            responses[response.url] = response

        def on_request_failed(request: BrowserRequest) -> None:
            errors.append(f"{request.url}: {request.failure}")

        page.on("console", on_console)
        page.on("pageerror", on_page_error)
        page.on("response", on_response)
        page.on("requestfailed", on_request_failed)
        await page.goto(origin)
        assert await page.evaluate("location.origin") == origin
        await expect(page.locator(".App-toolbar")).to_be_visible()
        startup = await page.evaluate(
            """async () => ({
                contexts: globalThis.__debundleStartupContexts ?? null,
                imageSources: globalThis.__debundleStartupImageSources ?? null,
                inputs: globalThis.__debundleStartupInputs ?? null,
                scheduler: globalThis.__debundleStartupScheduler ?? null,
                reactRootAtReturn: globalThis.__debundleStartupRoot ?? null,
                registrations: globalThis.__debundleStartupRegistrations ?? null,
                removals: globalThis.__debundleStartupRemovals ?? null,
                localeSorts: globalThis.__debundleStartupLocaleSorts ?? null,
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
        return {"startup": startup, "namespace": namespace, "probe": probe, "fetched": sorted(responses)}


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


def operations_overlay(editor_source: Path, runfiles: Runfiles) -> dict[str, Path]:
    """Check the built Operations verdict and collect changed JavaScript routes."""
    bundle = editor_source.parent
    output = resolve(runfiles, os.environ["EXCALIDRAW_OPERATIONS_TREE"])
    report = resolve(runfiles, os.environ["EXCALIDRAW_OPERATIONS_REPORT"])
    verdict = json.loads(report.read_text())
    moves = verdict["moves"]
    actual = {(move["chunk"], move["owner"]): set(move["units"]) for move in moves}
    assert len(actual) == len(moves), "duplicate accepted owner"
    fixture = resolve(runfiles, os.environ["EXCALIDRAW_ACCEPTED_PLACEMENTS"])
    for row in json.loads(fixture.read_text()):
        owner = (row["chunk"], row["owner"])
        missing = set(row["units"]) - actual.get(owner, set())
        assert not missing, f"CLI skipped previously accepted {owner}: {sorted(missing)}"

    emitted = {file.relative_to(output).as_posix(): file for file in output.rglob("*") if file.is_file()}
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
    return overlay


def save_startup_observations(original: object, split: object) -> None:
    output = Path(os.environ["TEST_UNDECLARED_OUTPUTS_DIR"]) / "startup-observations.json"
    output.write_text(json.dumps({"original": original, "split": split}, indent=2) + "\n")


def install_startup_wrapper(app: Starlette, runfiles: Runfiles, tmp_path: Path) -> None:
    """Stop the recorder immediately after main's static import graph evaluates."""
    index = bundled_file(runfiles, "EXCALIDRAW_INPUTS", "chunks") / "index.html"
    html = index.read_text()
    original_script = '<script type="module" src="./main.js"></script>'
    assert html.count(original_script) == 1
    wrapper = tmp_path / "index.html"
    wrapper.write_text(
        html.replace(
            original_script, '<script type="module">import "./main.js"; globalThis.__finishDebundleStartup();</script>'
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
    overlay = operations_overlay(editor_source, runfiles)
    install_startup_wrapper(editor_app, runfiles, tmp_path)

    async with serve_app_in_loop(editor_app) as origin:
        original = await smoke(playwright_driver, origin, editor_source, editor_providers, trace_startup=True)
        original_startup = original["startup"]
        assert isinstance(original_startup, dict)
        startup_inputs = original_startup["inputs"]
        assert isinstance(startup_inputs, dict)
        assert isinstance(startup_inputs.get("random"), list)
        assert all(isinstance(value, str) for value in startup_inputs["random"])
        assert isinstance(startup_inputs.get("now"), list)
        assert all(isinstance(value, int) for value in startup_inputs["now"])
        startup_inputs = cast(StartupInputs, startup_inputs)
        assert startup_inputs["random"], "the pinned input did not call Math.random during startup"
        assert startup_inputs["now"], "the pinned input did not call Date.now during startup"
        install_editor_overlay(editor_app, editor_source, overlay, replacements={"main.js", editor_source.name})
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
    save_startup_observations(original["startup"], split["startup"])
    startup = original_startup
    print("LOCALE_SORT_DEBUG", json.dumps(startup["localeSorts"]))
    locale_sorts = startup["localeSorts"]
    assert isinstance(locale_sorts, list)
    covered_sorts = [
        row
        for row in locale_sorts
        if isinstance(row, dict)
        and row.get("supported") is True
        and isinstance(row.get("input"), list)
        and len(row["input"]) == 26
    ]
    assert covered_sorts, f"Chromium did not cover the 26-key locale selector sort: {locale_sorts!r}"
    for row in covered_sorts:
        inputs = row["input"]
        inputs_utf16 = row["inputUtf16"]
        outputs = row["output"]
        outputs_utf16 = row["outputUtf16"]
        permutation = row["indexPermutation"]
        assert len(set(inputs)) == 26
        assert len(inputs_utf16) == len(outputs_utf16) == len(outputs) == len(permutation) == 26
        assert all(all(type(unit) is int and 0 <= unit <= 0xFFFF for unit in key) for key in inputs_utf16)
        assert sorted(permutation) == list(range(26))
        assert [inputs[index] for index in permutation] == outputs
        assert [inputs_utf16[index] for index in permutation] == outputs_utf16
        assert row["comparisonCount"] > 0
    split_startup = split["startup"]
    assert isinstance(split_startup, dict)
    assert split_startup["inputs"] == startup_inputs
    assert startup["contexts"] == [{"canvas": 0, "kind": "2d", "filter": True}]
    sources = startup["imageSources"]
    assert len(sources) == 4
    assert all(isinstance(src, str) and src.startswith("data:image/svg+xml,") for src in sources)
    assert len(set(sources)) == len(sources)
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
