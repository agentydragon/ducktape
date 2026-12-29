"""Agentplane identities screens: the list, each identity's page, and its delete."""

import pytest
import pytest_bazel
from playwright.async_api import Locator, expect

from agentplane.frontend.testing.app import AgentplaneFixture, Flag
from agentplane.frontend.testing.visual_fixtures import DESKTOP_AND_MOBILE, MOBILE_ONLY, routed_content_width
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.viewports import Viewport

pytestmark = pytest.mark.asyncio(loop_scope="session")


async def _open_identity(view: VisualPage, app: AgentplaneFixture, name: str) -> None:
    await app.mount_app(f"/identities/{name}")
    # The tabs render after the binding and policy set watches have answered.
    await expect(view.page.get_by_role("tab", name="Policy sets")).to_be_visible()
    await expect(view.page.get_by_role("region", name="Delete identity")).to_be_visible()


@DESKTOP_AND_MOBILE
async def test_identity_action_policy(view: VisualPage, app: AgentplaneFixture) -> None:
    await _open_identity(view, app, "environment-policy-identity")
    await view.page.get_by_role("tab", name="Action policy").click()
    panel = view.page.get_by_role("tabpanel", name="Action policy")
    await expect(panel.get_by_text("github: create_issue", exact=True)).to_be_visible()
    await view.capture(target=panel)


@DESKTOP_AND_MOBILE
async def test_environment_heading_identity_labels(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.bind_environment_identity("ready-environment", "docs")
    await app.bind_environment_identity("pending-environment", "documentation-and-release-automation-service-account")
    await app.bind_environment_identity("suspended-environment", "suspended-environment")
    await app.mount_app("/")
    await expect(view.page.get_by_role("link", name="Identity: docs", exact=True).last).to_be_visible()
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_two_environments_using_one_identity(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.bind_environment_identity("ready-environment", "referenced-identity")
    await app.bind_environment_identity("suspended-environment", "referenced-identity")
    await _open_identity(view, app, "referenced-identity")
    section = view.page.get_by_role("region", name="Environments using this identity")
    for name in ["ready-environment", "suspended-environment"]:
        await expect(section.get_by_role("link", name=name)).to_have_attribute("href", f"/#/environments/{name}")
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_identities_list(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/identities")
    table = view.page.get_by_role("table", name="Identities")
    await expect(table.get_by_role("button", name="referenced-identity", exact=True)).to_be_visible()
    # The expiring binding's set reaches a ServiceAccount through a credential the egress watch resolves;
    # a phone shows the copy folded under the name, a desktop the one in its own column.
    await expect(table.get_by_text("agentplane-visual/kube-reader").filter(visible=True)).to_be_visible()
    await view.check(context="identities, bindings and credentials loaded")
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_identities_list_last_seen(view: VisualPage, app: AgentplaneFixture) -> None:
    """The list stays through an identity watch outage, dimmed under Last seen, with every delete held."""
    await app.set_flag(Flag.IDENTITY_STREAM_DROPPED)
    await app.age_outage(10000)
    await app.mount_app("/identities")
    table = view.page.get_by_role("table", name="Identities")
    await expect(table.get_by_role("button", name="referenced-identity", exact=True)).to_be_visible()
    await expect(view.page.get_by_text("Last seen 10 s ago")).to_be_visible()
    await expect(table.get_by_role("button", name="Delete referenced-identity")).to_be_disabled()
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize("name", ["unreferenced-identity", "git-origin-identity", "identity-with-an-expiring-binding"])
async def test_identity_page(view: VisualPage, app: AgentplaneFixture, name: str) -> None:
    await _open_identity(view, app, name)
    await view.check(context="identity page loaded")
    await view.capture(target=view.page.locator("#app"))


@pytest.mark.parametrize(
    ("name", "reference"),
    [
        ("referenced-identity", "PolicyBinding referenced-identity-operator-grant"),
        # The page sees no referencing binding; only the Policy Controller sees the WorkloadCredential.
        ("credential-referenced-identity", "WorkloadCredential agentplane-visual/standing-agent"),
    ],
)
async def test_delete_dialog_shows_the_dry_run_refusal(
    view: VisualPage, app: AgentplaneFixture, name: str, reference: str
) -> None:
    await _open_identity(view, app, name)
    await view.page.get_by_role("button", name="Delete identity").click()
    dialog = view.page.get_by_role("dialog", name=f"Delete {name}?")
    refusal = dialog.get_by_role("alert").filter(has_text="The Policy Controller refuses this delete")
    await expect(refusal.get_by_role("list", name="References to this identity")).to_have_text(reference)
    await expect(dialog.get_by_role("button", name="Delete", exact=True)).to_be_disabled()
    await view.check(context="the Policy Controller's dry-run refusal is shown")
    await view.capture(target=dialog)


@DESKTOP_AND_MOBILE
async def test_session_form_shows_the_selected_environment_identity(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.bind_environment_identity("ready-environment", "environment-policy-identity")
    await app.mount_app("/environments/ready-environment")
    await view.page.get_by_role("button", name="New session", exact=True).click()
    form = view.page.get_by_role("group", name="New session")
    settings = form.get_by_role("region", name="Session settings")
    for field in ("Harness", "Model", "Reasoning effort"):
        await expect(settings.get_by_role("combobox", name=field, exact=True)).to_be_visible()
    identity = form.get_by_role("region", name="Environment identity")
    await expect(identity).to_be_visible()
    await expect(identity.get_by_text("environment-policy-identity ·")).to_be_visible()
    sets = identity.get_by_role("list", name="Effective policy sets")
    await expect(sets.get_by_role("listitem").filter(has_text="harness-push").locator("time")).to_have_text("3 h")
    await expect(sets.get_by_role("listitem").filter(has_text="github-public")).to_have_text("github-public")
    reviews = sets.get_by_role("listitem").filter(has_text="harness-reviews")
    await expect(reviews).to_have_count(1)
    await expect(reviews).to_have_text("harness-reviews")
    await expect(sets.get_by_text("pypi", exact=True)).to_have_count(0)
    await expect(sets.get_by_text("harness-release", exact=True)).to_have_count(0)
    await identity.scroll_into_view_if_needed()
    await expect(identity).to_be_in_viewport(ratio=1)
    await view.capture(target=identity)
    policy_set = sets.get_by_role("button", name="github-public")
    await settings.get_by_role("combobox", name="Harness", exact=True).focus()
    for _ in range(32):
        await view.page.keyboard.press("Tab")
        if await policy_set.evaluate("(element) => element === document.activeElement"):
            break
    else:
        raise AssertionError("The PolicySet preview button was not reachable by keyboard navigation")
    await expect(policy_set).to_be_focused()
    assert await policy_set.evaluate("(element) => element.matches(':focus-visible')")
    preview = view.page.get_by_role("tooltip")
    await expect(preview).to_contain_text("api.github.com")
    await expect(preview).to_contain_text("ready-environment-github-public")
    await expect(preview).to_be_in_viewport(ratio=1)
    await view.capture("session-form-policy-set-preview", target=sets, include=preview)
    directory = form.get_by_role("textbox", name="Working directory")
    await directory.fill("/state/draft-workspace")
    await policy_set.press("Enter")
    details = view.page.get_by_role("dialog", name="Policy set: github-public")
    await expect(details).to_contain_text("api.github.com")
    await expect(details).to_contain_text("resolves for egress")
    await view.capture("session-form-policy-set-details", target=details)
    await view.page.keyboard.press("Escape")
    await expect(details).to_have_count(0)
    await expect(directory).to_have_value("/state/draft-workspace")
    await policy_set.click()
    await details.get_by_role("link", name="ready-environment-github-public").click()
    bindings = view.page.get_by_role("region", name="Bindings for environment-policy-identity")
    binding = bindings.get_by_role("row").filter(has_text="ready-environment-github-public")
    await expect(binding).to_be_focused()
    await expect(bindings.get_by_text("ready-environment-push-afternoon", exact=True)).to_be_visible()
    await expect(bindings.get_by_role("button", name="Grant policy sets")).to_be_visible()
    await expect(binding.get_by_role("button", name="Revoke")).to_have_attribute("data-disabled", "true")
    await view.page.get_by_role("tab", name="Policy sets").click()
    panel = view.page.get_by_role("tabpanel", name="Policy sets")
    await expect(panel.get_by_role("list", name="Effective policy sets")).to_be_visible()
    await panel.scroll_into_view_if_needed()
    await view.capture("identity_policy_sets", target=panel)


async def _mount_identity(app: AgentplaneFixture, viewport: Viewport, name: str | None) -> Locator:
    await app.mount_environment_identity(name, width=routed_content_width(viewport))
    return app.page.get_by_role("region", name="Environment identity")


@DESKTOP_AND_MOBILE
async def test_session_form_shows_when_the_environment_has_no_identity(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    identity = await _mount_identity(app, viewport, None)
    await expect(identity.get_by_text("No identity is assigned to this environment.")).to_be_visible()
    await view.capture(target=identity)


@DESKTOP_AND_MOBILE
async def test_session_form_reports_a_missing_environment_identity(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    identity = await _mount_identity(app, viewport, "missing-visual-identity")
    await expect(identity.get_by_role("alert", name="Environment identity is missing")).to_contain_text(
        "missing-visual-identity"
    )
    await view.capture(target=identity)


@DESKTOP_AND_MOBILE
async def test_session_form_waits_for_a_failing_identity_watch(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    await app.set_flag(Flag.IDENTITY_WATCH_UNAVAILABLE)
    await app.age_outage(10000)
    identity = await _mount_identity(app, viewport, "environment-policy-identity")
    await expect(identity.get_by_role("status", name="Waiting for Identities")).to_contain_text(
        "Waiting for Identities · 10 s"
    )
    await view.capture(target=identity)


@DESKTOP_AND_MOBILE
async def test_session_form_waits_for_a_failing_bindings_watch(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    await app.set_flag(Flag.IDENTITY_BINDINGS_UNAVAILABLE)
    await app.age_outage(10000)
    identity = await _mount_identity(app, viewport, "environment-policy-identity")
    await expect(identity.get_by_role("status", name="Waiting for Policy bindings")).to_contain_text(
        "Waiting for Policy bindings · 10 s"
    )
    await view.capture(target=identity)


async def test_deleting_an_unreferenced_identity_returns_to_the_list(view: VisualPage, app: AgentplaneFixture) -> None:
    await _open_identity(view, app, "unreferenced-identity")
    await view.page.get_by_role("button", name="Delete identity").click()
    await (
        view.page.get_by_role("dialog", name="Delete unreferenced-identity?")
        .get_by_role("button", name="Delete", exact=True)
        .click()
    )
    table = view.page.get_by_role("table", name="Identities")
    await expect(table.get_by_role("button", name="referenced-identity", exact=True)).to_be_visible()
    await expect(table.get_by_role("button", name="unreferenced-identity", exact=True)).to_have_count(0)
    await view.check(context="back on the list after the delete")


async def test_environment_page_delete_offers_independent_identity_cleanup(
    view: VisualPage, app: AgentplaneFixture
) -> None:
    await app.bind_environment_identity("suspended-environment", "unreferenced-identity")
    await app.mount_app("/environments/suspended-environment")
    await view.page.get_by_role("button", name="More Environment actions").click()
    await view.page.get_by_role("menuitem", name="Delete").click()
    dialog = view.page.get_by_role("dialog", name="Delete suspended-environment?")
    cleanup = dialog.get_by_role("checkbox", name="Delete identity unreferenced-identity too")
    await expect(cleanup).to_be_enabled()
    await expect(cleanup).not_to_be_checked()
    await view.check(context="Environment page identity cleanup choice loaded")
    await view.capture(target=dialog)


async def test_environment_list_delete_shows_identity_cleanup(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.bind_environment_identity("suspended-environment", "unreferenced-identity")
    await app.mount_app("/environments")
    await view.page.get_by_role("button", name="More actions for suspended-environment").click()
    await view.page.get_by_role("menuitem", name="Delete").click()
    dialog = view.page.get_by_role("dialog", name="Delete suspended-environment?")
    await expect(dialog.get_by_role("checkbox", name="Delete identity unreferenced-identity too")).to_be_enabled()
    await view.check(context="Environment list identity cleanup choice loaded")
    await view.capture(target=dialog)


async def test_environment_delete_requires_closed_sessions(view: VisualPage, app: AgentplaneFixture) -> None:
    session_id = "11454df8-b8fd-4d4f-b6ee-dbf0e1b25aa5"
    await app.add_session(
        {
            "sessionId": session_id,
            "placement": {"centralSamplerV1": {"executorEnvironmentUid": "0f9c1d2e-0000-4000-8000-00000000e5f6"}},
            "status": {"admission": "ADMISSION_OPEN"},
        }
    )
    await app.mount_app("/environments/suspended-environment")
    await view.page.get_by_role("button", name="More Environment actions").click()
    await view.page.get_by_role("menuitem", name="Delete").click()
    dialog = view.page.get_by_role("dialog", name="Delete suspended-environment?")
    await expect(dialog.get_by_role("link", name=session_id)).to_be_visible()
    await expect(dialog.get_by_role("button", name="Delete", exact=True)).to_be_disabled()
    await view.capture(target=dialog)


async def test_environment_delete_refuses_referenced_identity_cleanup(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.bind_environment_identity("suspended-environment", "referenced-identity")
    await app.mount_app("/environments/suspended-environment")
    await view.page.get_by_role("button", name="More Environment actions").click()
    await view.page.get_by_role("menuitem", name="Delete").click()
    dialog = view.page.get_by_role("dialog", name="Delete suspended-environment?")
    await expect(dialog.get_by_role("checkbox", name="Delete identity referenced-identity too")).to_be_disabled()
    await expect(dialog.get_by_text("PolicyBinding referenced-identity-operator-grant")).to_be_visible()
    await expect(dialog.get_by_role("button", name="Delete", exact=True)).to_be_enabled()
    await view.check(context="Environment delete offers no cleanup for a referenced identity")
    await view.capture(target=dialog)


async def test_environment_delete_reports_missing_identity(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.bind_environment_identity("suspended-environment", "removed-identity")
    await app.mount_app("/environments/suspended-environment")
    await view.page.get_by_role("button", name="More Environment actions").click()
    await view.page.get_by_role("menuitem", name="Delete").click()
    dialog = view.page.get_by_role("dialog", name="Delete suspended-environment?")
    await expect(dialog.get_by_role("checkbox", name="Delete identity removed-identity too")).to_be_disabled()
    await expect(dialog.get_by_text("The bound Identity incarnation is unavailable.")).to_be_visible()
    await view.check(context="Environment deletion explains missing Identity without blocking Environment deletion")
    await view.capture(target=dialog)


async def test_environment_delete_identity_cleanup_waits_for_controller(
    view: VisualPage, app: AgentplaneFixture
) -> None:
    await app.bind_environment_identity("suspended-environment", "unreferenced-identity")
    await app.mount_app("/environments/suspended-environment")
    await view.page.get_by_role("button", name="More Environment actions").click()
    await view.page.get_by_role("menuitem", name="Delete").click()
    dialog = view.page.get_by_role("dialog", name="Delete suspended-environment?")
    await dialog.get_by_role("checkbox", name="Delete identity unreferenced-identity too").check()
    await dialog.get_by_role("button", name="Delete", exact=True).click()
    await expect(
        dialog.get_by_text("Environment deletion was requested. The identity remains", exact=False)
    ).to_be_visible()
    await expect(dialog.get_by_role("button", name="Retry identity deletion")).to_be_enabled()
    await view.check(context="asynchronous Environment removal leaves an explicit identity cleanup retry")
    await view.capture(target=dialog)


if __name__ == "__main__":
    pytest_bazel.main()
