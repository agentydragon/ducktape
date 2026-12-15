"""Historical launch_routine previews at the shell drawer width."""

import sys
from typing import Literal

import pytest
import pytest_bazel
from playwright.async_api import expect

from testing.frontend_visual.capture import VisualHarness
from testing.frontend_visual.viewports import Viewport

pytestmark = pytest.mark.asyncio(loop_scope="session")

# Keep published case IDs and checkpoints stable across the fixture catalog removal.
_ROUTINE = "haku-routine-launch-routine"


@pytest.mark.parametrize("color_scheme", ["light", "dark"])
@pytest.mark.parametrize("variant", ["compact", "detailed"])
@pytest.mark.parametrize(
    ("suffix", "title", "text", "session_url"),
    [
        pytest.param(
            "",
            "Review inbox for replies",
            "Scan Gmail for anything needing a reply, draft responses, and flag time-sensitive items.",
            None,
            id=_ROUTINE,
        ),
        pytest.param("-2", "Launch the default routine", None, None, id=f"{_ROUTINE}-2"),
        pytest.param(
            "-3",
            "Review the incoming queue",
            "Summarize new requests.",
            "https://claude.ai/code/session_example",
            id=f"{_ROUTINE}-3",
        ),
    ],
)
async def test_preview(
    visual: VisualHarness,
    suffix: str,
    title: str,
    text: str | None,
    session_url: str | None,
    variant: str,
    color_scheme: Literal["light", "dark"],
) -> None:
    async with visual.open(
        viewport=Viewport(width=1200, height=900, device_scale_factor=2),
        color_scheme=color_scheme,
        window_globals={"__TITLE__": title, "__TEXT__": text, "__SESSION_URL__": session_url, "__VARIANT__": variant},
    ) as view:
        card = view.page.locator(".haku-preview-card")
        await expect(card).to_contain_text(text or "(routine default)")
        await view.capture(
            f"preview-{_ROUTINE}{suffix}-{variant}-{color_scheme}",
            target=card,
            label=f"haku_routine · launch_routine — {variant} · {color_scheme}",
        )


if __name__ == "__main__":
    pytest_bazel.main([*sys.argv[1:], __file__])
