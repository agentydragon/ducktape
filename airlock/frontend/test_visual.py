"""OAuth consent layout at both widths and color schemes."""

import pytest
import pytest_bazel

from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.viewports import Viewport

pytestmark = pytest.mark.asyncio(loop_scope="session")


@pytest.mark.parametrize("color_scheme", ["light", "dark"])
@pytest.mark.parametrize("viewport", [Viewport(), Viewport(width=375, height=812)], ids=["desktop", "mobile"])
async def test_oauth_consent(view: VisualPage) -> None:
    await view.page.wait_for_selector('form[action^="/oauth/authorize/"] button', state="attached")
    await view.page.wait_for_selector("footer", state="attached")
    await view.capture(target=view.page.locator("#app"))


if __name__ == "__main__":
    pytest_bazel.main()
