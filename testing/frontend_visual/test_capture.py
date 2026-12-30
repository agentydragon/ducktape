"""The capture API preserves health gates without owning the test's interactions."""

import asyncio
import json
import zipfile
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from pathlib import Path
from typing import cast

import pytest
import pytest_asyncio
import pytest_bazel
from PIL import Image
from playwright.async_api import BrowserContext, Page, Playwright, expect
from python.runfiles import Runfiles

from devinfra.testing.output_records import output_key
from devinfra.testing.output_writer import BoundTestOutputs
from testing.frontend_visual.capture import VisualPage, open_visual_page, playwright_trace
from testing.frontend_visual.context import deterministic_browser_context

# gazelle:include_dep //util:playwright
pytest_plugins = ("util.playwright",)


def _records(output_dir: Path) -> list[dict[str, object]]:
    return [json.loads(path.read_text()) for path in (output_dir / "test-outputs" / "records").glob("*.json")]


def _record(output_dir: Path, *, role: str, checkpoint: str | None) -> dict[str, object]:
    return next(
        record for record in _records(output_dir) if record["role"] == role and record.get("checkpoint") == checkpoint
    )


def _payload(output_dir: Path, *, role: str, checkpoint: str | None) -> Path:
    return output_dir / "test-outputs" / str(_record(output_dir, role=role, checkpoint=checkpoint)["path"])


async def _crash_visual_page(page: Page, outputs: BoundTestOutputs, *, fail_test: bool = False) -> None:
    with VisualPage(page, outputs=outputs, title="Example"):
        async with page.expect_event("pageerror"):
            await page.evaluate("() => setTimeout(() => { throw new Error('browser crash') }, 0)")
        if fail_test:
            raise ValueError("original failure")


async def test_visual_page_checks_errors_after_last_capture(page: Page, tmp_path: Path) -> None:
    outputs = BoundTestOutputs(tmp_path, "example::test")
    with pytest.raises(AssertionError, match="browser crash"):
        await _crash_visual_page(page, outputs)


async def test_visual_page_preserves_existing_failure(page: Page, tmp_path: Path) -> None:
    outputs = BoundTestOutputs(tmp_path, "example::test")
    with pytest.raises(ValueError, match="original failure") as caught:
        await _crash_visual_page(page, outputs, fail_test=True)
    assert any("browser crash" in note for note in getattr(caught.value, "__notes__", []))


async def test_open_visual_page_monitors_navigation_and_closes_page(page: Page, tmp_path: Path) -> None:
    outputs = BoundTestOutputs(tmp_path, "example::test")
    captured_page: Page | None = None

    async def navigate_to_crash() -> None:
        nonlocal captured_page
        async with open_visual_page(page.context, outputs, title="Example") as view:
            captured_page = view.page
            async with view.page.expect_event("pageerror"):
                await view.page.goto("data:text/html,<script>throw new Error('load crash')</script>")

    with pytest.raises(AssertionError, match="load crash"):
        await navigate_to_crash()
    assert captured_page is not None
    assert captured_page.is_closed()


@pytest.fixture
def outputs(tmp_path: Path) -> BoundTestOutputs:
    return BoundTestOutputs(tmp_path / "out", "example/test.py::test_case")


_TOGGLE_PAGE = (
    "<style>body { margin: 0 } #shot { width: 100px; height: 40px }</style>"
    "<button onclick=\"document.querySelector('#shot').textContent = 'Opened'\">Open</button>"
    "<div id='shot'>Closed</div>"
)


@asynccontextmanager
async def _toggle_view(
    playwright: Playwright, outputs: BoundTestOutputs, *, device_scale_factor: float = 1
) -> AsyncIterator[VisualPage]:
    async with (
        deterministic_browser_context(
            playwright, viewport={"width": 300, "height": 200}, frozen_now_ms=0, device_scale_factor=device_scale_factor
        ) as context,
        open_visual_page(context, outputs, title="Toggle") as view,
    ):
        await view.page.set_content(_TOGGLE_PAGE)
        yield view


@pytest_asyncio.fixture
async def view(playwright: Playwright, outputs: BoundTestOutputs) -> AsyncIterator[VisualPage]:
    async with _toggle_view(playwright, outputs) as view:
        yield view


async def test_test_owns_interaction_and_capture(view: VisualPage) -> None:
    await expect(view.page.locator("#shot")).to_have_text("Closed")
    await view.page.get_by_role("button", name="Open").click()
    await expect(view.page.locator("#shot")).to_have_text("Opened")
    path = await view.capture(target=view.page.locator("#shot"), label="Opened panel")
    assert path.suffix == ".png"
    assert path == _payload(view.output_dir, role="screenshot", checkpoint=None)
    assert _record(view.output_dir, role="screenshot", checkpoint=None)["label"] == "Opened panel"


async def test_page_outputs_publish_additional_role_under_capture_case(view: VisualPage) -> None:
    assert view.outputs.output_dir == view.output_dir
    assert view.outputs.case_id == view.case_id
    extra = view.outputs.publish(
        checkpoint="layout", role="geometry", data='{"width":100}', suffix="json", label="Layout geometry"
    )
    screenshot = await view.capture("layout")
    with pytest.raises(FileExistsError):
        view.outputs.publish(checkpoint="layout", role="geometry", data="duplicate", suffix="json")

    assert extra.read_text() == '{"width":100}'
    assert screenshot == _payload(view.output_dir, role="screenshot", checkpoint="layout")
    assert _payload(view.output_dir, role="diagnostics", checkpoint="layout").is_file()
    assert {(record["case_id"], record["checkpoint"], record["role"]) for record in _records(view.output_dir)} == {
        (view.case_id, "layout", "geometry"),
        (view.case_id, "layout", "diagnostics"),
        (view.case_id, "layout", "screenshot"),
    }
    assert _record(view.output_dir, role="geometry", checkpoint="layout")["label"] == "Layout geometry"


async def test_multiple_checkpoints_have_distinct_outputs(view: VisualPage) -> None:
    first = await view.capture(target=view.page.locator("#shot"))
    await view.page.get_by_role("button", name="Open").click()
    second = await view.capture("opened", target=view.page.locator("#shot"))
    assert first.read_bytes() != second.read_bytes()
    with pytest.raises(FileExistsError):
        await view.capture()
    assert first.read_bytes() != second.read_bytes()


async def test_trace_default_opt_out_selection_and_failure_retention(
    view: VisualPage, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.delenv("VISUAL_TRACE", raising=False)
    monkeypatch.delenv("VISUAL_TRACE_CAPTURE_NAME", raising=False)
    async with playwright_trace(view.page.context, view.outputs, "default"):
        pass
    assert zipfile.is_zipfile(_payload(view.output_dir, role="trace", checkpoint="default"))

    monkeypatch.setenv("VISUAL_TRACE", "0")
    async with playwright_trace(view.page.context, view.outputs, "disabled"):
        pass
    assert not any(r.get("checkpoint") == "disabled" for r in _records(view.output_dir))

    monkeypatch.setenv("VISUAL_TRACE", "1")
    monkeypatch.setenv("VISUAL_TRACE_CAPTURE_NAME", "another/case.py::test_other")
    async with playwright_trace(view.page.context, view.outputs, "unmatched"):
        pass
    assert not any(r.get("checkpoint") == "unmatched" for r in _records(view.output_dir))

    monkeypatch.setenv("VISUAL_TRACE_CAPTURE_NAME", view.case_id)
    async with playwright_trace(view.page.context, view.outputs, "selected"):
        await view.page.get_by_role("button", name="Open").click()
    assert zipfile.is_zipfile(_payload(view.output_dir, role="trace", checkpoint="selected"))

    with pytest.raises(RuntimeError, match="trace this failure"):
        async with playwright_trace(view.page.context, view.outputs, "failing"):
            raise RuntimeError("trace this failure")
    assert zipfile.is_zipfile(_payload(view.output_dir, role="trace", checkpoint="failing"))

    monkeypatch.setenv("VISUAL_TRACE", "invalid")
    with pytest.raises(ValueError, match="VISUAL_TRACE must be 0 or 1"):
        async with playwright_trace(view.page.context, view.outputs):
            pass


async def test_duplicate_trace_keeps_first_record(view: VisualPage, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("VISUAL_TRACE", "1")
    async with playwright_trace(view.page.context, view.outputs, "repeated"):
        pass
    first_trace = _payload(view.output_dir, role="trace", checkpoint="repeated")
    original = first_trace.read_bytes()

    with pytest.raises(FileExistsError, match="identity already claimed"):
        async with playwright_trace(view.page.context, view.outputs, "repeated"):
            pass

    assert first_trace.read_bytes() == original
    assert zipfile.is_zipfile(first_trace)
    assert len(_records(view.output_dir)) == 1
    assert not list(view.output_dir.glob("trace-recovery-*"))


async def test_failed_case_retains_raw_trace_if_identity_is_claimed(
    view: VisualPage, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("VISUAL_TRACE", "1")
    async with playwright_trace(view.page.context, view.outputs, "repeated"):
        pass
    first_trace = _payload(view.output_dir, role="trace", checkpoint="repeated")
    original = first_trace.read_bytes()

    with pytest.raises(RuntimeError, match="original failure") as caught:
        async with playwright_trace(view.page.context, view.outputs, "repeated"):
            raise RuntimeError("original failure")

    assert first_trace.read_bytes() == original
    assert len(_records(view.output_dir)) == 1
    notes = getattr(caught.value, "__notes__", [])
    assert len(notes) == 1
    assert "FileExistsError" in notes[0]
    raw_trace = Path(notes[0].split("raw trace retained at ", maxsplit=1)[1])
    assert zipfile.is_zipfile(raw_trace)
    assert raw_trace.parent.parent == view.output_dir


async def test_concurrent_traces_claim_identity_once(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("VISUAL_TRACE", "1")
    monkeypatch.delenv("VISUAL_TRACE_CAPTURE_NAME", raising=False)
    outputs = BoundTestOutputs(tmp_path / "out", "visual/test.py::test_same_case")
    both_stopped = asyncio.Event()
    staging_paths: list[Path] = []

    class FakeTracing:
        def __init__(self, payload: bytes) -> None:
            self.payload = payload

        async def start(self, **options: object) -> None:
            assert options == {
                "title": f"visual capture: {outputs.case_id}",
                "screenshots": True,
                "snapshots": True,
                "sources": False,
            }

        async def stop(self, *, path: Path) -> None:
            staging_paths.append(path)
            if len(staging_paths) == 2:
                both_stopped.set()
            await both_stopped.wait()
            await asyncio.to_thread(path.write_bytes, self.payload)

    class FakeContext:
        def __init__(self, payload: bytes) -> None:
            self.tracing = FakeTracing(payload)

    async def write_trace(payload: bytes) -> None:
        async with playwright_trace(cast(BrowserContext, FakeContext(payload)), outputs, "shared"):
            pass

    async with asyncio.timeout(10):
        results = await asyncio.gather(
            write_trace(b"first trace"), write_trace(b"second trace"), return_exceptions=True
        )
    failures = [result for result in results if isinstance(result, BaseException)]
    assert len(failures) == 1
    assert isinstance(failures[0], FileExistsError)
    assert len(staging_paths) == 2
    assert staging_paths[0] != staging_paths[1]
    assert all(not path.is_relative_to(outputs.output_dir) for path in staging_paths)
    assert all(not path.exists() for path in staging_paths)
    assert not list(outputs.output_dir.glob("trace-recovery-*"))
    assert _records(outputs.output_dir) == [
        {
            "schema": "ducktape.test-output.v1",
            "case_id": outputs.case_id,
            "checkpoint": "shared",
            "role": "trace",
            "path": f"files/{output_key(outputs.case_id, 'shared', 'trace')}.zip",
        }
    ]
    assert _payload(outputs.output_dir, role="trace", checkpoint="shared").read_bytes() in {
        b"first trace",
        b"second trace",
    }


async def test_capture_diagnostics_cover_viewport_and_crop_without_page_text(
    playwright: Playwright, outputs: BoundTestOutputs
) -> None:
    async with _toggle_view(playwright, outputs, device_scale_factor=2) as view:
        fixture = (
            Runfiles.CreateOrRaise().root() / "ducktape/testing/frontend_visual/assets/capture_diagnostics_fixture.js"
        ).read_text(encoding="utf-8")
        await view.page.evaluate(fixture)
        await view.capture("viewport", scale="css")
        await view.capture("cropped", target=view.page.locator(".entry"), scale="css")

    viewport = json.loads(_payload(outputs.output_dir, role="diagnostics", checkpoint="viewport").read_text())
    assert viewport["case_id"] == outputs.case_id
    assert viewport["checkpoint"] == "viewport"
    assert viewport["sample"] == "before_screenshot"
    assert viewport["scale"] == "css"
    assert viewport["viewport"] == {"width": 300, "height": 200, "deviceScaleFactor": 2, "scrollX": 0, "scrollY": 50}
    assert viewport["focus"]["inputSelection"] == {"start": 2, "end": 9, "direction": "forward"}
    assert viewport["target"] is None
    assert {
        "rect": {"x": 110, "y": -30, "width": 80, "height": 40},
        "computedCssWidth": "80px",
        "computedCssHeight": "40px",
        "bitmapWidth": 160,
        "bitmapHeight": 80,
    } in viewport["canvases"]

    cropped = json.loads(_payload(outputs.output_dir, role="diagnostics", checkpoint="cropped").read_text())
    assert cropped["checkpoint"] == "cropped"
    assert cropped["full_page"] is False
    assert cropped["target"]["rect"]["x"] == 10.25
    assert cropped["target"]["scrollHeight"] == 300
    history = cropped["targetScrollAncestors"][0]
    assert history["classes"] == ["history"]
    assert history["scrollTop"] == 17
    assert history["scrollHeight"] > history["clientHeight"]
    assert history["data-layout-settled"] == "true"
    assert history["data-scroll-mode"] == "virtualized"
    assert cropped["scrollables"][0]["data-scroll-mode"] == "virtualized"
    assert "sensitive-selection" not in json.dumps([viewport, cropped])
    assert {
        _record(outputs.output_dir, role="screenshot", checkpoint=name)["label"] for name in ("viewport", "cropped")
    } == {"viewport", "cropped"}


@pytest.mark.parametrize(
    ("selector", "error"),
    [
        ("#absent", "screenshot target must match exactly one element, got 0"),
        ("div", "screenshot target must match exactly one element, got 2"),
        ("#empty", "screenshot target has no visible extent"),
    ],
)
async def test_invalid_crop_fails_before_publication(page: Page, tmp_path: Path, selector: str, error: str) -> None:
    outputs = BoundTestOutputs(tmp_path / "out", "example::test")
    with VisualPage(page, outputs=outputs, title="Example") as view:
        await page.set_content("<div>present</div><div id='empty'></div>")
        with pytest.raises(ValueError, match=f"example::test::crop: {error}"):
            await view.capture("crop", target=page.locator(selector))
    assert not outputs.output_dir.exists()


@pytest.mark.parametrize(("css_height", "rows"), [("40.4px", 40), ("40.5px", 41), ("2000px", 2000)])
async def test_crop_rounds_to_the_nearest_pixel_and_takes_the_whole_element(
    page: Page, tmp_path: Path, css_height: str, rows: int
) -> None:
    outputs = BoundTestOutputs(tmp_path, "example::test")
    with VisualPage(page, outputs=outputs, title="Example") as view:
        await page.set_viewport_size({"width": 300, "height": 200})
        await page.set_content(
            f"<body style='margin: 0; padding: 80px 0 240px'>"
            f"<div id='crop' style='width: 100px; height: {css_height}; background: blue'></div>"
        )
        await page.evaluate("window.scrollTo(0, 70)")
        path = await view.capture(target=page.locator("#crop"), scale="css")
        assert await page.evaluate("window.scrollY") == 70
    with Image.open(path) as image:
        assert image.size == (100, rows)
        assert image.convert("RGB").getpixel((0, 0)) == (0, 0, 255)


async def test_pixels_repeat_across_browsers(playwright: Playwright, outputs: BoundTestOutputs) -> None:
    async with _toggle_view(playwright, outputs) as view:
        first = await view.capture("first", target=view.page.locator("#shot"))
    async with _toggle_view(playwright, outputs) as view:
        second = await view.capture("second", target=view.page.locator("#shot"))
    assert first.read_bytes() == second.read_bytes()


async def test_capture_modes_are_mutually_exclusive(view: VisualPage) -> None:
    with pytest.raises(ValueError, match="not both"):
        await view.capture("invalid", target=view.page.locator("#shot"), full_page=True)
    assert not view.output_dir.exists()


if __name__ == "__main__":
    pytest_bazel.main()
