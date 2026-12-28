"""App-specific fixtures; browser lifetime and capture identity are shared."""

import pytest
import pytest_asyncio

from agentplane.frontend.testing.app import IDLE_SESSION, AgentplaneFixture, Scene
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.viewports import DESKTOP, MOBILE, Viewport

LINKED_REASONING = (
    "The [projection path](https://example.test/projection) may explain this result. I should **verify it** before "
    "adding a retry or changing client behavior. The latest observations still disagree, so I need to compare the "
    "source payload with its projected row before changing the client."
)

# Case ids name the published screenshots, so these keep the ids every test has used.
DESKTOP_AND_MOBILE = pytest.mark.parametrize("viewport", [DESKTOP, MOBILE], ids=["desktop", "mobile"])
MOBILE_ONLY = pytest.mark.parametrize("viewport", [MOBILE], ids=["mobile"])


def action_presentation_contract(group: str, name: str) -> str:
    if group == "grocy_sf":
        return f"grocy.{name}"
    return f"{group}.{name}" if group in {"gmail", "github", "tana", "google_calendar"} else ""


def routed_width(viewport: Viewport) -> int:
    """Width after the desktop sidebar and before the page gutters; phones use the full width."""
    # shell/sidebar.tsx hides the desktop sidebar at 560px; touch capability does not affect geometry.
    return viewport.width - (0 if viewport.width <= 560 else 240)


def routed_content_width(viewport: Viewport) -> int:
    """Width inside the shell's two 16px gutters and desktop sidebar."""
    return routed_width(viewport) - 32


@pytest.fixture
def viewport() -> Viewport:
    return DESKTOP


@pytest.fixture
def app(view: VisualPage) -> AgentplaneFixture:
    return AgentplaneFixture(view.page)


@pytest_asyncio.fixture(loop_scope="session")
async def completed_rollout(view: VisualPage, app: AgentplaneFixture) -> VisualPage:
    await app.build(Scene.COMPLETED_ROLLOUT)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector("[aria-label='Session history'][data-layout-settled='true']", state="attached")
    await view.check(context="fixture ready")
    return view


@pytest_asyncio.fixture(loop_scope="session")
async def shell_calls(view: VisualPage, app: AgentplaneFixture) -> VisualPage:
    await app.build(Scene.SHELL_CALLS)
    await app.mount_session(IDLE_SESSION)
    await view.page.wait_for_selector(".ui-disclosure-summary", state="attached")
    await view.check(context="fixture ready")
    return view
