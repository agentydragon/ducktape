"""PolicySet rule renderer gallery scenes."""

import pytest
import pytest_bazel
from playwright.async_api import expect

from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.viewports import DESKTOP, MOBILE, Viewport

pytestmark = pytest.mark.asyncio(loop_scope="session")

TOOLTIP_WIDTH = Viewport(width=372, height=915)


@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE, TOOLTIP_WIDTH], ids=["desktop", "mobile", "tooltip_340"])
async def test_policy_rule_renderer_gallery(view: VisualPage, viewport: Viewport) -> None:
    await view.page.evaluate("() => window.agentplaneVisual.mountPolicyRuleGallery()")
    page = view.page
    await expect(page.get_by_role("heading", name="PolicySet rule renderer gallery")).to_be_visible()
    groups = page.locator("[data-policy-rule-group]")
    await expect(groups).to_have_count(6)
    group_cases = (
        ("Compact rule previews", 19, "policy_rule_compact_previews"),
        ("Egress and Action rules", 9, "policy_rule_egress_actions"),
        ("Session inbox and environment rules", 4, "policy_rule_sessions_environments"),
        ("Session and storage access", 2, "policy_rule_session_storage"),
        ("Git rules", 3, "policy_rule_git"),
        ("PostgreSQL rules", 1, "policy_rule_postgres"),
    )
    for index, (heading, count, screenshot) in enumerate(group_cases):
        group = groups.nth(index)
        await expect(group.get_by_role("heading", name=heading)).to_be_visible()
        await expect(group.locator("[data-rule-card]")).to_have_count(count)
        await view.capture(target=group, name=f"{screenshot}_{viewport.width}")

    exact_actions = groups.nth(1).locator('[data-rule-card="Exact Actions"]')
    await exact_actions.get_by_role("button", name="Show JSON").click()
    await expect(exact_actions.get_by_role("button", name="Hide JSON")).to_be_visible()
    await expect(exact_actions.locator(".ui-code-block")).to_be_visible()
    await view.capture(target=exact_actions, name=f"policy_rule_exact_actions_json_{viewport.width}")


if __name__ == "__main__":
    pytest_bazel.main()
