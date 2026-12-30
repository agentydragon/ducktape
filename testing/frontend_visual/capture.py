"""Deterministic pages and screenshot publication for ordinary Playwright tests.

Tests own readiness, actions and assertions. Capturing never clicks, scrolls, or parks the pointer.
The page owns health checks and output identity.
"""

from __future__ import annotations

import json
import os
import shutil
import sys
import tempfile
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from pathlib import Path
from types import TracebackType
from typing import Literal, Self

from playwright.async_api import BrowserContext, Locator, Page
from python.runfiles import Runfiles

from devinfra.testing.output_writer import BoundTestOutputs
from testing.frontend_visual.page_capture import PageErrors, repaint, wait_for_stable


def _trace_enabled(case_id: str) -> bool:
    trace_setting = os.environ.get("VISUAL_TRACE", "1")
    if trace_setting not in {"0", "1"}:
        raise ValueError("VISUAL_TRACE must be 0 or 1")
    trace_capture_name = os.environ.get("VISUAL_TRACE_CAPTURE_NAME")
    trace_enabled = trace_setting == "1"
    if trace_capture_name is not None:
        trace_enabled = trace_enabled and trace_capture_name == case_id
    return trace_enabled


@asynccontextmanager
async def playwright_trace(
    context: BrowserContext, outputs: BoundTestOutputs, checkpoint: str | None = None
) -> AsyncIterator[None]:
    """Trace a named visual case under the shared environment and output policy."""
    if not _trace_enabled(outputs.case_id):
        yield
        return
    staging_dir = Path(tempfile.mkdtemp(prefix="visual-trace-"))
    trace_path = staging_dir / "trace.zip"
    retain_raw_trace = False
    try:
        await context.tracing.start(
            title=f"visual capture: {outputs.case_id}", screenshots=True, snapshots=True, sources=False
        )
        try:
            yield
        finally:
            active_error = sys.exception()
            try:
                await context.tracing.stop(path=trace_path)
                outputs.publish_file(source=trace_path, checkpoint=checkpoint, role="trace")
            except Exception as trace_error:
                if active_error is None:
                    raise
                note = (
                    f"Could not save Playwright trace for {outputs.case_id!r}, checkpoint {checkpoint!r}: "
                    f"{trace_error!r}"
                )
                if trace_path.is_file():
                    try:
                        outputs.output_dir.mkdir(parents=True, exist_ok=True)
                        recovery_dir = Path(tempfile.mkdtemp(prefix="trace-recovery-", dir=outputs.output_dir))
                        recovery_path = recovery_dir / "trace.zip"
                        shutil.copyfile(trace_path, recovery_path)
                    except OSError as recovery_error:
                        retain_raw_trace = True
                        note += (
                            f"; could not copy raw trace to test outputs: {recovery_error!r}; raw trace at {trace_path}"
                        )
                    else:
                        note += f"; raw trace retained at {recovery_path}"
                active_error.add_note(note)
    finally:
        if not retain_raw_trace:
            shutil.rmtree(staging_dir)


# Keep the browser-side snapshot in a linted JS file. It records geometry and selection positions,
# never page text, input values, URLs, or accessible names.
_CAPTURE_DIAGNOSTICS_JS = (
    Runfiles.CreateOrRaise().root() / "ducktape/testing/frontend_visual/assets/capture_diagnostics.js"
).read_text(encoding="utf-8")


class VisualPage:
    """An instrumented page; enter before navigation to check errors for its whole lifetime."""

    def __init__(self, page: Page, *, outputs: BoundTestOutputs, title: str) -> None:
        self.page = page
        self.errors = PageErrors(page)
        self.outputs = outputs
        self.title = title

    def __enter__(self) -> Self:
        return self

    def __exit__(
        self, exc_type: type[BaseException] | None, exc: BaseException | None, traceback: TracebackType | None
    ) -> None:
        try:
            self.errors.assert_none(context=self.case_id)
        except AssertionError as page_error:
            if exc is None:
                raise
            exc.add_note(str(page_error))

    @property
    def output_dir(self) -> Path:
        return self.outputs.output_dir

    @property
    def case_id(self) -> str:
        return self.outputs.case_id

    async def check(self, *, context: str) -> None:
        self.errors.assert_none(context=context)
        await wait_for_stable(self.page)
        self.errors.assert_none(context=context)

    async def capture(
        self,
        name: str | None = None,
        *,
        target: Locator | None = None,
        label: str | None = None,
        full_page: bool = False,
        scale: Literal["css", "device"] = "device",
        animations: Literal["allow", "disabled"] = "allow",
    ) -> Path:
        checkpoint = name
        context = f"{self.case_id}::{checkpoint}" if checkpoint is not None else self.case_id
        if target is not None and full_page:
            raise ValueError("choose an element or a full page, not both")
        await self.check(context=context)
        await repaint(self.page)
        sample = (
            await target.evaluate_all(_CAPTURE_DIAGNOSTICS_JS)
            if target is not None
            else await self.page.evaluate(_CAPTURE_DIAGNOSTICS_JS)
        )
        if "targetCount" in sample:
            raise ValueError(
                f"{context}: screenshot target must match exactly one element, got {sample['targetCount']}"
            )
        clip = sample["clip"]
        if clip is not None and (clip["width"] == 0 or clip["height"] == 0):
            raise ValueError(f"{context}: screenshot target has no visible extent: {clip=}")
        screenshot = await self.page.screenshot(
            clip=clip, full_page=full_page or clip is not None, scale=scale, animations=animations
        )
        await self.check(context=context)
        diagnostics = {
            "case_id": self.case_id,
            "checkpoint": checkpoint,
            "sample": "before_screenshot",
            "scale": scale,
            "full_page": full_page,
            **sample["diagnostics"],
        }
        self.outputs.publish(
            checkpoint=checkpoint,
            role="diagnostics",
            data=json.dumps(diagnostics, ensure_ascii=False, separators=(",", ":")),
            suffix="json",
        )
        return self.outputs.publish(
            checkpoint=checkpoint,
            role="screenshot",
            data=screenshot,
            suffix="png",
            label=label or checkpoint or self.case_id,
            title=self.title,
        )


@asynccontextmanager
async def open_visual_page(
    context: BrowserContext, outputs: BoundTestOutputs, *, title: str
) -> AsyncIterator[VisualPage]:
    """Create a monitored page in an existing context, before any navigation.

    The caller owns the browser context and can configure routes, cookies, and other
    app-specific state on the yielded page.
    """
    async with await context.new_page() as page:
        with VisualPage(page, outputs=outputs, title=title) as view:
            yield view
