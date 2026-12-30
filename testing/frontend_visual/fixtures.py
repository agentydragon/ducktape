"""Pytest plugin sharing one Playwright driver across a session."""

from collections.abc import AsyncIterator

import pytest_asyncio
from playwright.async_api import Playwright, async_playwright, expect

from testing.frontend_visual.page_capture import WAIT_TIMEOUT_MS


@pytest_asyncio.fixture(scope="session", loop_scope="session")
async def playwright_driver() -> AsyncIterator[Playwright]:
    expect.set_options(timeout=WAIT_TIMEOUT_MS)
    async with async_playwright() as playwright:
        yield playwright
