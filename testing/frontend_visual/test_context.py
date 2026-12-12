"""Verify the Playwright launcher pins Chromium's rendering settings."""

from __future__ import annotations

import json

import pytest
import pytest_bazel
from playwright.async_api import Page, Playwright

from devinfra.testing.output_writer import BoundTestOutputs
from testing.frontend_visual.capture import open_visual_page
from testing.frontend_visual.context import (
    DISABLE_ANIMATIONS_CSS,
    deterministic_browser_context,
    disable_animations_script,
)

# gazelle:include_dep //util:playwright

pytest_plugins = ("util.playwright",)


@pytest.fixture
def los_angeles_process_timezone(monkeypatch: pytest.MonkeyPatch) -> None:
    # Before `playwright` starts the driver, whose environment the browser inherits.
    monkeypatch.setenv("TZ", "America/Los_Angeles")


async def _platform_families(page: Page, selector: str) -> list[str]:
    session = await page.context.new_cdp_session(page)
    await session.send("DOM.enable")
    await session.send("CSS.enable")
    root = (await session.send("DOM.getDocument"))["root"]
    node_id = (await session.send("DOM.querySelector", {"nodeId": root["nodeId"], "selector": selector}))["nodeId"]
    fonts = (await session.send("CSS.getPlatformFontsForNode", {"nodeId": node_id}))["fonts"]
    await session.detach()
    return [font["familyName"] for font in fonts]


async def test_generic_families_are_browser_pinned(playwright: Playwright) -> None:
    async with deterministic_browser_context(
        playwright, viewport={"width": 800, "height": 600}, frozen_now_ms=0
    ) as context:
        page = await context.new_page()
        await page.set_content(
            """
            <style>
              #serif { font-family: serif; }
              #sans { font-family: sans-serif; }
              #mono { font-family: monospace; }
              #system { font-family: system-ui; }
              #explicit { font-family: "Liberation Mono"; }
            </style>
            <div id="serif">Serif sample</div>
            <div id="sans">Sans sample</div>
            <div id="mono">Mono sample</div>
            <div id="system">System sample</div>
            <pre id="pre"><code id="code">const answer = 42;</code></pre>
            <div id="explicit">Explicit sample</div>
            """
        )
        for selector, family in (
            ("#serif", "Liberation Serif"),
            ("#sans", "Liberation Sans"),
            ("#mono", "Liberation Mono"),
            ("#system", "Liberation Sans"),
            ("#pre", "Liberation Mono"),
            ("#code", "Liberation Mono"),
            ("#explicit", "Liberation Mono"),
        ):
            families = await _platform_families(page, selector)
            assert families == [family], f"{selector} used {families}, expected {family}"


async def test_symbol_and_emoji_fallbacks(playwright: Playwright, test_outputs: BoundTestOutputs) -> None:
    generics = ("serif", "sans-serif", "monospace", "system-ui")
    expected = {"arrow": "DejaVu Sans", "fire": "Noto Color Emoji", "thought": "Noto Color Emoji"}
    async with (
        deterministic_browser_context(playwright, viewport={"width": 500, "height": 260}, frozen_now_ms=0) as context,
        open_visual_page(context, test_outputs, title="Symbol and emoji fallback fonts") as view,
    ):
        await view.page.set_content(
            "<style>p { margin: 0; font-size: 28px; line-height: 60px; }</style>"
            + "".join(
                f'<p style="font-family: {family}">{family}: <span id="arrow-{family}">↻</span> in 4d '
                f'<span id="fire-{family}">🔥</span> <span id="thought-{family}">💭</span></p>'
                for family in generics
            )
        )
        families = {
            family: {name: await _platform_families(view.page, f"#{name}-{family}") for name in expected}
            for family in generics
        }
        test_outputs.publish(checkpoint="platform-fonts", role="diagnostics", suffix="json", data=json.dumps(families))
        for family, symbols in families.items():
            for name, fonts in symbols.items():
                assert fonts == [expected[name]], (family, name, fonts)
        await view.capture()


@pytest.mark.usefixtures("los_angeles_process_timezone")
async def test_the_page_timezone_is_utc_whatever_the_process_timezone(playwright: Playwright) -> None:
    async with deterministic_browser_context(
        playwright, viewport={"width": 800, "height": 600}, frozen_now_ms=0
    ) as context:
        page = await context.new_page()
        # July, when Los Angeles is 420 minutes behind UTC.
        timezone = await page.evaluate(
            "[Intl.DateTimeFormat().resolvedOptions().timeZone, new Date(2025, 6, 1).getTimezoneOffset()]"
        )

    assert timezone == ["UTC", 0]


async def test_animations_and_transitions_are_pinned_by_the_css(playwright: Playwright) -> None:
    async with deterministic_browser_context(
        playwright, viewport={"width": 800, "height": 600}, frozen_now_ms=0
    ) as context:
        page = await context.new_page()
        await page.set_content(
            f"""
            <style>
              @keyframes pulse {{ to {{ opacity: 0.5; }} }}
              #animated {{ animation: pulse 1s linear infinite; }}
              #transitioned {{ transition: opacity 5s; }}
              {DISABLE_ANIMATIONS_CSS}
            </style>
            <div id="animated">a</div>
            <div id="transitioned">t</div>
            """
        )

        styles = await page.evaluate(
            """() => ({
                playState: getComputedStyle(document.getElementById("animated")).animationPlayState,
                transition: getComputedStyle(document.getElementById("transitioned")).transitionProperty,
            })"""
        )

    assert styles == {"playState": "paused", "transition": "none"}


async def test_animations_script_pins_a_page_that_mounts_after_it(playwright: Playwright) -> None:
    async with deterministic_browser_context(
        playwright, viewport={"width": 800, "height": 600}, frozen_now_ms=None
    ) as context:
        await context.add_init_script(disable_animations_script())
        page = await context.new_page()
        await page.set_content(
            """
            <style>@keyframes spin { to { transform: rotate(360deg); } }</style>
            <div style="animation: spin 1s linear infinite">spinner</div>
            """
        )

        play_states = await page.evaluate("document.getAnimations().map(animation => animation.playState)")

    assert play_states == ["paused"]


@pytest.mark.parametrize("device_scale_factor", [1, 1.5, 2.625, 3])
async def test_native_and_emulated_device_scales_match(playwright: Playwright, device_scale_factor: float) -> None:
    async with deterministic_browser_context(
        playwright, viewport={"width": 412, "height": 915}, frozen_now_ms=0, device_scale_factor=device_scale_factor
    ) as context:
        page = await context.new_page()
        assert await page.evaluate("window.devicePixelRatio") == device_scale_factor
        session = await context.new_cdp_session(page)
        # A zero deviceScaleFactor exposes the native scale underneath Playwright's
        # emulation. CDP screenshots divide the emulated scale by this native scale.
        await session.send(
            "Emulation.setDeviceMetricsOverride", {"width": 412, "height": 915, "mobile": False, "deviceScaleFactor": 0}
        )
        assert await page.evaluate("window.devicePixelRatio") == device_scale_factor


if __name__ == "__main__":
    pytest_bazel.main()
