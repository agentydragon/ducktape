"""Differential Window observations on synthetic pages in pinned Chromium."""

# gazelle:include_dep //testing/frontend_visual:fixtures

from collections.abc import AsyncIterator

import pytest
import pytest_asyncio
import pytest_bazel
from playwright.async_api import Page, Playwright

from testing.frontend_visual.context import deterministic_browser_context

pytest_plugins = ("testing.frontend_visual.fixtures",)
pytestmark = pytest.mark.asyncio(loop_scope="session")


# Capture the native accessors in each new realm before the document's first script.
# Comparing descriptors first lets us detect a substitution without invoking it.
_CAPTURE = """
(() => {
    const {getOwnPropertyDescriptor: descriptor, getPrototypeOf} = Object;
    const device = window.navigator;
    const proto = getPrototypeOf(device);
    const accessors = [
        [window, "navigator"], [window, "devicePixelRatio"],
        [proto, "platform"], [proto, "userAgent"]
    ].map(([owner, key]) => {
        const original = descriptor(owner, key);
        return () => {
            const current = descriptor(owner, key);
            return typeof original.get === "function" && current?.get === original.get &&
                current.set === original.set && current.enumerable === original.enumerable &&
                current.configurable === original.configurable;
        };
    });
    document.observeWindow = () => {
        if (!accessors.every(matches => matches()) || getPrototypeOf(device) !== proto ||
            descriptor(device, "platform") || descriptor(device, "userAgent") ||
            navigator !== device || window.navigator !== device) return null;
        return {
            origin: location.origin,
            platform: navigator.platform, agent: navigator.userAgent,
            scale: devicePixelRatio, windowScale: window.devicePixelRatio,
            worker: typeof Worker, topLevel: top === self && window.top === self,
            filePicker: "showOpenFilePicker" in window,
            netscape: "netscape" in window, resize: "ResizeObserver" in window
        };
    };
})();
"""


@pytest_asyncio.fixture(loop_scope="session")
async def page(playwright_driver: Playwright) -> AsyncIterator[Page]:
    async with deterministic_browser_context(
        playwright_driver, viewport={"width": 800, "height": 600}, frozen_now_ms=None
    ) as context:
        tab = await context.new_page()
        await tab.add_init_script(_CAPTURE)
        await tab.route("**/*", lambda route: route.fulfill(content_type="text/html", body="<!doctype html><body>"))
        await tab.goto("http://127.0.0.1/")
        assert await tab.evaluate("document.observeWindow()") is not None
        yield tab


async def test_fresh_realm_and_origin(page: Page) -> None:
    original = await page.evaluate("document.observeWindow()")
    assert original["origin"] == "http://127.0.0.1"
    assert original["platform"] == "Linux x86_64"
    assert "HeadlessChrome/" in original["agent"]
    assert original["scale"] == original["windowScale"] == 1
    assert original["worker"] == "function"
    assert original["topLevel"]
    assert original["filePicker"]
    assert original["resize"]
    assert not original["netscape"]

    await page.goto("http://127.0.0.1:8080/")
    assert await page.evaluate("document.observeWindow()") == {**original, "origin": "http://127.0.0.1:8080"}


@pytest.mark.parametrize(
    ("owner", "key"),
    [
        ("navigator", "platform"),
        ("Navigator.prototype", "platform"),
        ("Navigator.prototype", "userAgent"),
        ("window", "navigator"),
        ("window", "devicePixelRatio"),
    ],
)
async def test_same_value_getter_substitution(page: Page, owner: str, key: str) -> None:
    result = await page.evaluate(
        """([owner, key]) => {
            const receiver = owner === "window" ? window : navigator;
            const target = owner === "Navigator.prototype" ? Navigator.prototype : receiver;
            const value = receiver[key];
            let reads = 0;
            Object.defineProperty(target, key, {
                configurable: true, enumerable: true, get() { reads++; return value; }
            });
            const observed = document.observeWindow();
            const beforeRead = reads;
            return [observed, beforeRead, receiver[key] === value, reads];
        }""",
        [owner, key],
    )
    assert result == [None, 0, True, 1]


async def test_platform_descriptor_is_receiver_specific(page: Page) -> None:
    result = await page.evaluate("""() => {
        const proto = Navigator.prototype;
        const {get, enumerable} = Object.getOwnPropertyDescriptor(proto, "platform");
        const value = get.call(navigator);
        let rejected = false;
        try { get.call(window); } catch (error) { rejected = error instanceof TypeError; }
        // Alter a flag alone: lookup still reaches the same native getter.
        Object.defineProperty(proto, "platform", {enumerable: !enumerable});
        return [rejected, navigator.platform === value, document.observeWindow()];
    }""")
    assert result == [True, True, None]


async def test_same_origin_frame_has_distinct_native_getter(page: Page) -> None:
    result = await page.evaluate("""() => {
        const frame = document.createElement("iframe");
        document.body.append(frame);
        const foreign = frame.contentWindow.Navigator.prototype;
        const local = Navigator.prototype;
        const native = Object.getOwnPropertyDescriptor(local, "platform");
        const other = Object.getOwnPropertyDescriptor(foreign, "platform");
        const original = navigator.platform;
        Object.defineProperty(local, "platform", other);
        return [native.get !== other.get, navigator.platform === original, document.observeWindow()];
    }""")
    assert result == [True, True, None]


if __name__ == "__main__":
    pytest_bazel.main()
