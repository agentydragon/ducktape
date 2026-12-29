"""Agentplane policies visual behavior tests."""

import re

import pytest
import pytest_asyncio
import pytest_bazel
from playwright.async_api import Locator, Page, expect

from agentplane.frontend.testing.app import BOUND_CONNECTION, IDLE_SESSION, AgentplaneFixture, Flag, Scene
from agentplane.frontend.testing.visual_assertions import (
    _focus,
    _in_viewport,
    _mount_code_blocks,
    _open_phone_navigation,
    _open_raw_switches,
    _open_select,
    _open_settings,
    _select_reconnect,
)
from agentplane.frontend.testing.visual_fixtures import DESKTOP_AND_MOBILE, MOBILE_ONLY, action_presentation_contract
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.page_capture import wait_for_stable
from testing.frontend_visual.viewports import DESKTOP, MOBILE, Viewport

pytestmark = pytest.mark.asyncio(loop_scope="session")


# Actions whose closed compact card already shows every argument of the calls below, so it has no expanded version.
CLOSED_CARD_SHOWS_EVERYTHING = frozenset(
    {
        ("kubernetes_admin", "resources_list"),
        ("kubernetes_admin", "pods_get"),
        ("grocy_sf", "products_list"),
        ("grocy_sf", "quantity_units_list"),
        ("sandbox", "create"),
        ("sandbox", "get"),
        ("sandbox", "dispose"),
        ("sandbox", "list"),
        ("tana", "get_or_create_calendar_node"),
    }
)


async def _close_navigation_for_strip(page: Page, viewport: Viewport) -> Locator:
    """Close the desktop sidebar (phones start without it) so the attention strip carries the queue."""
    if viewport == DESKTOP:
        await page.get_by_role("button", name="Toggle navigation").click()
    await expect(page.get_by_role("navigation")).to_be_visible(visible=False)
    return page.locator(".agentplane-actions-attention")


async def _mount_session_sidebar(page: Page, app: AgentplaneFixture) -> Locator:
    await app.mount_session(IDLE_SESSION)
    await _open_phone_navigation(page)
    return page.locator(".agentplane-actions-sidebar")


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize("expanded", [False, True], ids=["collapsed", "expanded"])
async def test_actions_attention_strip_over_session(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport, expanded: bool
) -> None:
    """A queue longer than the strip shows: the first two cards, and the rest behind "Show 2 more"."""
    await app.set_flag(Flag.PENDING_ACTION_OVERFLOW)
    await app.mount_session(IDLE_SESSION)
    page = view.page
    strip = await _close_navigation_for_strip(page, viewport)
    await expect(strip.get_by_role("button", name="Approve inspect running demo pods")).to_be_visible()
    await expect(strip.get_by_role("button", name="Approve read the demo config")).to_be_visible()
    hidden = strip.get_by_text(re.compile("^(echo the test repository handle back|restart the test backup service)$"))
    await expect(hidden).to_have_count(0)
    if expanded:
        await strip.get_by_role("button", name="Show 2 more").click()
        await expect(hidden).to_have_count(2)
        await expect(strip.get_by_role("button", name="Show fewer")).to_have_attribute("aria-expanded", "true")
    # The clicks leave the pointer over whatever moved under it: a card or the top bar's buttons.
    await page.mouse.move(0, 0)
    await expect(page.get_by_label("Message")).to_be_visible()
    await view.check(context="Actions strip over the open session")
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_actions_attention_strip_keeps_expansion_after_decision(
    view: VisualPage, app: AgentplaneFixture, viewport: Viewport
) -> None:
    """Approving on a details page opened from the expanded strip returns to the thread still expanded."""
    await app.set_flag(Flag.PENDING_ACTION_OVERFLOW)
    await app.mount_session(IDLE_SESSION)
    page = view.page
    strip = await _close_navigation_for_strip(page, viewport)
    await strip.get_by_role("button", name="Show 2 more").click()
    await strip.get_by_role("link", name="View details for echo the test repository handle back").click()
    await page.get_by_role("button", name="Approve", exact=True).click()
    await expect(page.get_by_label("Message")).to_be_visible()
    await expect(strip.get_by_role("button", name="Show fewer")).to_have_attribute("aria-expanded", "true")
    await expect(strip.get_by_text("restart the test backup service")).to_be_visible()
    await expect(strip.get_by_text("echo the test repository handle back")).to_have_count(0)
    await page.mouse.move(0, 0)
    await view.check(context="back on the thread after the decision")
    await view.capture()


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize("sidebar_open", [False, True], ids=["sidebar_closed", "sidebar_open"])
@pytest.mark.parametrize(
    "route",
    ["/", f"/sessions/{IDLE_SESSION}", "/environments", "/environments/ready-environment", "/actions"],
    ids=["landing", "session", "environments", "environment", "actions"],
)
async def test_pending_actions_on_every_route(
    view: VisualPage, app: AgentplaneFixture, route: str, sidebar_open: bool, viewport: Viewport
) -> None:
    """Where pending Actions show on each top-level route: the sidebar queue while it is open, the
    strip under the top bar while it is closed, and neither on the Actions page, which is the queue."""
    await app.set_flag(Flag.PENDING_ACTIONS)
    if route.startswith("/sessions/"):
        await app.mount_session(IDLE_SESSION)
    else:
        await app.mount_app(route)
    await view.check(context="fixture ready")
    page = view.page
    sidebar = page.get_by_role("navigation")
    if await sidebar.is_visible() != sidebar_open:
        await page.get_by_role("button", name="Toggle navigation").click()
    await expect(sidebar).to_be_visible(visible=sidebar_open)
    strip = page.locator(".agentplane-actions-attention")
    await expect(strip).to_have_count(0 if sidebar_open or route == "/actions" else 1)
    await expect(page.locator(".agentplane-actions-sidebar")).to_have_count(0 if route == "/actions" else 1)

    if route == f"/sessions/{IDLE_SESSION}" and sidebar_open:
        section = page.locator(".agentplane-actions-sidebar")
        await expect(section.locator(".agentplane-actions-sidebar-toggle")).to_have_attribute("aria-expanded", "true")
        await expect(section.get_by_text("restart the test backup service")).to_be_visible()
        await expect(page.get_by_label("Message")).to_have_count(1)

    if route == "/actions":
        await page.wait_for_selector(".ui-disclosure-summary", state="attached")
        if (viewport == DESKTOP and sidebar_open) or (viewport == MOBILE and not sidebar_open):
            approve = page.get_by_role("button", name="Approve").first
            deny = page.get_by_role("button", name="Deny").first
            await expect(approve).to_be_visible()
            await expect(deny).to_be_visible()
            if viewport == DESKTOP:
                assert await approve.evaluate("element => element.getBoundingClientRect().width") >= 112
                assert await deny.evaluate("element => element.getBoundingClientRect().width") >= 112

    await view.capture(target=page.locator("#app"))


async def test_actions_sidebar_resize(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.PENDING_ACTIONS)
    await app.mount_session(IDLE_SESSION)
    page = view.page
    section = page.locator(".agentplane-actions-sidebar")
    await expect(section.locator(".agentplane-actions-sidebar-toggle")).to_have_attribute("aria-expanded", "true")
    handle = section.get_by_role("separator", name="Resize Actions area")
    box = await handle.bounding_box()
    if box is None:
        raise AssertionError("Actions resize handle has no layout box")

    initial_height = await section.evaluate("element => element.getBoundingClientRect().height")
    start_x = box["x"] + box["width"] / 2
    start_y = box["y"] + box["height"] / 2
    await page.mouse.move(start_x, start_y)
    await page.mouse.down()
    await page.mouse.move(start_x, start_y - 96, steps=6)
    await page.mouse.up()

    resized_height = await section.evaluate("element => element.getBoundingClientRect().height")
    assert resized_height >= initial_height + 90
    await view.check(context="Actions area resized")
    await view.capture(target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_sidebar_compact_pod_approval(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.COMPACT_POD_ACTION)
    page = view.page
    section = await _mount_session_sidebar(page, app)
    await expect(section.get_by_text("inspect running demo pods")).to_be_visible()
    await expect(section.locator(".agentplane-actions-sidebar-name")).to_contain_text(
        "List pods in namespace test-apps"
    )
    await expect(section.get_by_role("link", name="View details for inspect running demo pods")).to_be_visible()
    await expect(section.get_by_text("kubernetes_admin / pods_list_in_namespace", exact=True)).to_have_count(0)
    summary = section.locator(".agentplane-actions-sidebar-collapsed-preview")
    await expect(summary.get_by_text("app=demo")).to_have_count(0)
    await expect(summary.get_by_text("status.phase=Running")).to_have_count(0)
    await expect(summary.get_by_text("test-apps")).to_have_count(0)
    await expect(section.get_by_text("test-apps", exact=True)).to_have_count(1)
    await expect(section.get_by_text("Requested by", exact=False)).to_have_count(0)
    await expect(section.get_by_text("Check the exact call before approving.", exact=True)).to_have_count(0)
    await expect(section.get_by_role("button", name="Approve inspect running demo pods")).to_be_visible()
    await expect(section.get_by_role("button", name="Deny inspect running demo pods")).to_be_visible()
    await view.capture(target=section)
    await section.get_by_role("button", name="Expand inspect running demo pods").click()
    await expect(section.get_by_text("app=demo")).to_be_visible()
    await expect(section.get_by_text("status.phase=Running")).to_be_visible()


ARGUMENT_LAYOUTS = [
    pytest.param(
        "kubernetes_admin",
        "pods_list_in_namespace",
        {
            "namespace": "test-namespace-" + "n" * 48,
            "labelSelector": "app=" + "demo-" + "d" * 56,
            "fieldSelector": "status.phase=Running," + "x" * 48,
        },
        ["test-namespace-", "label selector", "status.phase=Running"],
        "List pods in namespace",
        id="long-target-and-selectors",
    ),
    pytest.param(
        "gmail",
        "threads_list",
        {"q": "from:deployments@example.com " + "query-" * 12, "maxResults": 23},
        ["Up to 23 threads", "from:deployments@example.com"],
        "from:deployments@example.com",
        id="gmail-query-limit",
    ),
    pytest.param(
        "kubernetes_admin",
        "pods_log",
        {
            "name": "api-" + "pod-" * 12,
            "namespace": "apps",
            "container": "sidecar-" + "container-" * 8,
            "previous": True,
            "tail": -1,
        },
        ["container sidecar-", "previous run", "last 100 lines (default)"],
        "previous run",
        id="previous-pod-logs",
    ),
    pytest.param(
        "kubernetes_admin",
        "resources_list",
        {
            "apiVersion": "v1",
            "kind": "Pod",
            "namespace": "apps",
            "fieldSelector": "status.phase=Running," + "x" * 48,
            "labelSelector": "app=" + "demo-" + "d" * 56,
        },
        ["Field: status.phase=Running", "Label: app=demo-"],
        "List Pod · v1 · in namespace apps",
        id="resource-list-selectors",
    ),
    pytest.param(
        "kubernetes_admin",
        "events_list",
        {"namespace": "apps", "fieldSelector": "type=Warning," + "reason-" * 8},
        ["Show events matching", "type=Warning"],
        "List events in namespace apps",
        id="event-field-selector",
    ),
    pytest.param(
        "github",
        "update_pull_request_branch",
        {
            "owner": "example",
            "repo": "service",
            "pullNumber": 42,
            "expectedHeadSha": "0123456789abcdef" * 2 + "01234567",
        },
        ["Only if the PR head is", "0123456789abcdef" * 2 + "01234567"],
        "If unchanged",
        id="conditional-pull-request-branch",
    ),
    pytest.param(
        "kubernetes_admin",
        "resources_delete",
        {"apiVersion": "v1", "kind": "Pod", "name": "web-0", "namespace": "apps", "gracePeriodSeconds": 0},
        ["Use API version v1", "request a 0s grace period"],
        "Request a 0s grace period",
        id="resource-delete-grace-period",
    ),
    pytest.param(
        "tana",
        "get_or_create_calendar_node",
        {"workspaceId": "workspace-123", "granularity": "week", "date": "2026-10-12"},
        ["For week containing 2026-10-12", "2026-10-12", "workspace-123"],
        "For week containing 2026-10-12",
        id="calendar-context",
    ),
]


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize(
    ("group", "name", "arguments", "visible", "overview", "expanded"),
    [
        pytest.param(*layout.values, expanded, id=f"{layout.id}-{'expanded' if expanded else 'collapsed'}")
        for layout in ARGUMENT_LAYOUTS
        for expanded in ((False,) if tuple(layout.values[:2]) in CLOSED_CARD_SHOWS_EVERYTHING else (False, True))
    ],
)
async def test_action_argument_layouts(
    view: VisualPage,
    app: AgentplaneFixture,
    expanded: bool,
    group: str,
    name: str,
    arguments: dict[str, object],
    visible: list[str],
    overview: str,
) -> None:
    await app.show_action_preview(
        group, name, arguments, presentation_contract=action_presentation_contract(group, name)
    )
    page = view.page
    section = await _mount_session_sidebar(page, app)
    title = "inspect running demo pods" if name == "pods_list_in_namespace" else f"review {name.replace('_', ' ')}"
    disclosure = section.get_by_role("button", name=f"Expand {title}")
    if expanded:
        await disclosure.click()
        for value in visible:
            await expect(section.get_by_text(value, exact=False)).to_be_visible()
    else:
        await expect(section.get_by_text(overview, exact=False)).to_be_visible()
        if name == "update_pull_request_branch":
            await expect(section).not_to_contain_text(str(arguments["expectedHeadSha"]))
        if (group, name) in CLOSED_CARD_SHOWS_EVERYTHING:
            await expect(disclosure).to_have_count(0)
            for value in visible:
                await expect(section.get_by_text(value, exact=False)).to_be_visible()
    await expect(section.get_by_role("button", name=f"Approve {title}")).to_be_visible()
    await expect(section.get_by_role("button", name=f"Deny {title}")).to_be_visible()
    if group == "tana" and name == "get_or_create_calendar_node":
        await expect(section.locator(".agentplane-actions-sidebar-name")).to_contain_text(
            "Get or create Tana calendar node"
        )
        await expect(section.get_by_role("link", name=f"View details for {title}")).to_be_visible()
    await view.capture(target=section)


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize(
    ("group", "name", "arguments", "visible"),
    [
        pytest.param(
            "kubernetes_admin",
            "resources_get",
            {"apiVersion": "apps/v1", "kind": "Deployment", "name": "web"},
            "Read with API version apps/v1",
            id="resource-get",
        ),
        pytest.param(
            "kubernetes_admin",
            "pods_list_in_namespace",
            {"namespace": "apps", "labelSelector": "app=web", "fieldSelector": "status.phase=Running"},
            "status.phase=Running",
            id="pods-in-namespace",
        ),
        pytest.param(
            "kubernetes_admin",
            "resources_list",
            {"apiVersion": "v1", "kind": "Pod", "namespace": "apps", "labelSelector": "app=web"},
            "app=web",
            id="resource-list",
        ),
        pytest.param(
            "kubernetes_admin", "pods_get", {"name": "web-0", "namespace": "apps"}, "Get Pod apps/web-0", id="pod-get"
        ),
        pytest.param(
            "kubernetes_admin",
            "pods_log",
            {"name": "web-0", "previous": True, "tail": -1},
            "Read last 100 lines (default)",
            id="pod-log",
        ),
        pytest.param(
            "kubernetes_admin",
            "resources_delete",
            {"apiVersion": "v1", "kind": "Pod", "name": "web-0", "namespace": "apps", "gracePeriodSeconds": 0},
            "request a 0s grace period",
            id="resource-delete",
        ),
        pytest.param(
            "kubernetes_admin",
            "events_list",
            {"namespace": "apps", "fieldSelector": "type=Warning"},
            "type=Warning",
            id="events-list",
        ),
        pytest.param(
            "github",
            "create_pull_request",
            {
                "owner": "example",
                "repo": "repo",
                "title": "Update docs",
                "head": "docs",
                "base": "devel",
                "draft": True,
                "maintainer_can_modify": False,
                "reviewers": ["reviewer1", "reviewer2"],
            },
            "Update docs",
            id="github-pr",
        ),
        pytest.param(
            "kubernetes_admin",
            "pods_exec",
            {"name": "web-0", "namespace": "apps", "container": "main", "command": ["printenv", "POD_NAME"]},
            "printenv POD_NAME",
            id="pod-exec",
        ),
        pytest.param(
            "gmail",
            "drafts_create",
            {
                "to": ["reviewer@example.com", "owner@example.com"],
                "cc": ["team@example.com"],
                "subject": "Deployment review",
                "body": "Please review.\nConfirm the rollout.\nCheck the deployment notes.\nReply with any blockers.",
                "thread_id": "existing-thread-123",
            },
            "reviewer@example.com",
            id="gmail-draft",
        ),
        pytest.param(
            "gmail",
            "drafts_create",
            {
                "to": ["reviewer@example.com"],
                "cc": ["team@example.com"],
                "subject": "Deployment review",
                "body": "Please review.\nConfirm the rollout.\nCheck the deployment notes.\nReply with any blockers.",
            },
            "reviewer@example.com",
            id="gmail-draft-new",
        ),
        pytest.param(
            "gmail",
            "threads_list",
            {"q": "from:deployments@example.com", "maxResults": 5},
            "from:deployments@example.com",
            id="gmail-search",
        ),
        pytest.param(
            "sandbox",
            "exec",
            {
                "name": "script-environment",
                "script": 'for f in *.txt; do\n  printf "%s\\n" "$f"\ndone',
                "timeout_seconds": 60,
                "max_output_bytes": 4096,
                "cwd": "/workspace",
            },
            "Working directory /workspace",
            id="sandbox-exec",
        ),
        pytest.param(
            "sandbox", "create", {"name": "new-environment", "template": "python"}, "python", id="sandbox-create"
        ),
        pytest.param(
            "sandbox",
            "get",
            {"name": "inspected-environment"},
            "Inspect sandbox inspected-environment",
            id="sandbox-get",
        ),
        pytest.param(
            "sandbox",
            "dispose",
            {"name": "disposed-environment"},
            "Dispose sandbox disposed-environment",
            id="sandbox-dispose",
        ),
        pytest.param("sandbox", "list", {}, "List sandboxes", id="sandbox-list"),
        pytest.param("grocy_sf", "products_list", {"detail": "full"}, "List Grocy products", id="grocy-products"),
        pytest.param("grocy_sf", "quantity_units_list", {}, "List quantity units", id="grocy-units"),
    ],
)
async def test_compact_action_summaries(
    view: VisualPage, app: AgentplaneFixture, group: str, name: str, arguments: dict[str, object], visible: str
) -> None:
    draft = group == "gmail" and name == "drafts_create"
    reply_draft = draft and "thread_id" in arguments
    summaries: dict[str, object] | None = (
        {"gmail-thread-summaries": {"threads": [{"threadId": "existing-thread-123", "subject": "Rollout planning"}]}}
        if reply_draft
        else None
    )
    await app.show_action_preview(
        group, name, arguments, summaries, presentation_contract=action_presentation_contract(group, name)
    )
    section = await _mount_session_sidebar(view.page, app)
    if group == "kubernetes_admin" and name == "pods_list_in_namespace":
        title = "inspect running demo pods"
    else:
        title = f"review {name.replace('_', ' ')}"
    disclosure = section.get_by_role("button", name=f"Expand {title}")
    collapsed_summary = section.locator(".agentplane-actions-sidebar-collapsed-preview")
    if draft:
        await expect(section.locator(".agentplane-actions-sidebar-name")).to_contain_text("Create unsent draft")
        await expect(collapsed_summary.get_by_text("Deployment review", exact=True)).to_be_visible()
        if reply_draft:
            thread_link = collapsed_summary.get_by_role("link", name="Rollout planning", exact=True)
            await expect(thread_link).to_have_attribute(
                "href", "https://mail.google.com/mail/u/0/#all/existing-thread-123"
            )
        await expect(collapsed_summary.get_by_text("Cc team@example.com", exact=True)).to_be_visible()
        await expect(section.get_by_role("button", name=f"Approve {title}")).to_be_visible()
        await expect(section.get_by_role("button", name=f"Deny {title}")).to_be_visible()
        await view.capture("collapsed", target=section)
    if group == "github" and name == "create_pull_request":
        for chip in ("draft", "maintainers cannot edit", "review from reviewer1, reviewer2"):
            await expect(collapsed_summary.get_by_text(chip, exact=True)).to_be_visible()
        await view.capture("collapsed", target=section)
    if (group, name) in CLOSED_CARD_SHOWS_EVERYTHING:
        await expect(disclosure).to_have_count(0)
    else:
        bounds = await disclosure.bounding_box()
        assert bounds is not None
        await disclosure.click(position={"x": bounds["width"] - 4, "y": bounds["height"] - 3})
    await expect(section.get_by_text(visible)).to_be_visible()
    if draft:
        preview = section.locator(".agentplane-actions-sidebar-preview")
        await expect(preview.get_by_text("Reply with any blockers.", exact=False)).to_be_visible()
        await expect(preview.get_by_role("button", name=f"Approve {title}")).to_be_visible()
        await expect(preview.get_by_role("button", name=f"Deny {title}")).to_be_visible()
    if group == "kubernetes_admin" and name == "pods_list_in_namespace":
        await expect(section.locator(".agentplane-actions-sidebar-name")).to_contain_text("List pods in namespace")
    if group == "gmail" and name == "threads_list":
        await expect(section.locator(".agentplane-actions-sidebar-name")).to_contain_text("Gmail: Search threads")
        await expect(collapsed_summary.get_by_text("Up to 5 threads", exact=True)).to_have_count(0)
        await expect(
            section.locator(".agentplane-actions-sidebar-preview").get_by_text("Up to 5 threads")
        ).to_be_visible()
    if group == "grocy_sf":
        expected_label = {
            "products_list": "List Grocy products",
            "quantity_units_list": "List quantity units",
            "get_system_info": "Show Grocy system information",
        }[name]
        await expect(section.locator(".agentplane-actions-sidebar-name")).to_contain_text(expected_label)
    await expect(section.get_by_role("link", name=f"View details for {title}")).to_be_visible()
    if (group, name) in {
        ("kubernetes_admin", "resources_get"),
        ("kubernetes_admin", "pods_list_in_namespace"),
        ("kubernetes_admin", "pods_get"),
        ("kubernetes_admin", "pods_log"),
        ("kubernetes_admin", "resources_delete"),
        ("sandbox", "get"),
        ("sandbox", "dispose"),
        ("sandbox", "list"),
        ("sandbox", "create"),
    }:
        await expect(section.get_by_role("button", name=f"Approve {title}")).to_be_visible()
        await expect(section.get_by_role("button", name=f"Deny {title}")).to_be_visible()
    await view.capture(target=section)


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize("expanded", [False, True], ids=["collapsed", "expanded"])
@pytest.mark.parametrize(
    ("group", "name", "arguments", "token"),
    [
        pytest.param(
            "ssh",
            "exec",
            {
                "host": "archive.example.com",
                "user": "backup",
                "command": "for target in mirror-a mirror-b mirror-c; do rsync --archive --delete --compress "
                "--exclude='*.tmp' --exclude='.cache' /srv/backups/ backup@$target.example.com:/srv/mirror/ "
                '&& echo "synced $target" || echo "failed $target" >&2; done; '
                "tar --create --zstd --file /srv/archive/backups-$(date +%F).tar.zst /srv/backups",
            },
            "keyword",
            id="ssh-exec",
        ),
        pytest.param(
            "kubernetes_admin",
            "pods_exec",
            {
                "name": "web-0",
                "namespace": "apps",
                "command": [
                    "sh",
                    "-c",
                    'for log in /var/log/app/*.log; do gzip --keep --force "$log" && echo "compressed $log"; done; '
                    "find /var/log/app -name '*.gz' -mtime +14 -print -delete; df --human-readable /var/log/app",
                ],
            },
            "string",
            id="pod-exec",
        ),
    ],
)
async def test_compact_exec_long_command(
    view: VisualPage,
    app: AgentplaneFixture,
    group: str,
    name: str,
    arguments: dict[str, object],
    token: str,
    expanded: bool,
) -> None:
    await app.show_action_preview(
        group, name, arguments, presentation_contract=action_presentation_contract(group, name)
    )
    page = view.page
    section = await _mount_session_sidebar(page, app)
    title = f"review {name.replace('_', ' ')}"
    if expanded:
        await section.get_by_role("button", name=f"Expand {title}").click()
        await expect(section.locator(".agentplane-actions-sidebar-preview")).to_be_visible()
        await expect(section.locator(".ui-code-block-placeholder")).to_have_count(0)
    else:
        summary = section.locator(".agentplane-actions-sidebar-collapsed-preview")
        await expect(summary.locator(f".ui-tok-{token}").first).to_be_visible()
        # However narrow the card, a command takes three lines and the rest is cut off. A chip makes
        # its own line a little taller, so a whole fourth line is what this must not reach.
        measured = await summary.evaluate(
            """row => {
                const text = row.firstElementChild;
                return {
                    height: text.getBoundingClientRect().height,
                    lineHeight: parseFloat(getComputedStyle(text).lineHeight),
                    clipped: text.scrollHeight > text.clientHeight,
                };
            }"""
        )
        assert measured["clipped"]
        assert measured["height"] < 4 * measured["lineHeight"]
    await wait_for_stable(page)
    await view.capture(target=section)


@pytest.mark.parametrize(
    ("group", "name"),
    [("ssh", "list_targets"), ("uncatalogued", "unknown_action"), ("kubernetes_admin", "resources_get")],
    ids=["unregistered-action", "unknown-action", "schema-mismatch"],
)
async def test_action_argument_fallbacks_use_json_view(
    view: VisualPage, app: AgentplaneFixture, group: str, name: str
) -> None:
    await app.show_action_preview(
        group, name, {"vendor_field": "fixture"}, presentation_contract=action_presentation_contract(group, name)
    )
    await app.mount_session(IDLE_SESSION)
    page = view.page

    title = f"review {name.replace('_', ' ')}"
    section = page.locator(".agentplane-actions-sidebar")
    await section.get_by_role("button", name=f"Expand {title}").click()
    preview = section.locator(".agentplane-actions-sidebar-preview")
    await expect(preview).to_contain_text('"vendor_field": "fixture"')
    await expect(preview.get_by_text("Details shown as recorded data", exact=True)).to_be_visible()
    await expect(section.get_by_role("button", name=f"Approve {title}")).to_have_count(0)
    await view.capture(target=section)


@DESKTOP_AND_MOBILE
async def test_compact_pr_with_description_offers_card_decisions(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.show_action_preview(
        "github",
        "create_pull_request",
        {
            "owner": "example",
            "repo": "repo",
            "title": "Update docs",
            "head": "docs",
            "base": "devel",
            "body": "Important PR description visible on the compact card.\n"
            "Second paragraph explains the rollout and its verification.\n"
            "Final paragraph lists the remaining review questions.",
        },
        presentation_contract="github.create_pull_request",
    )
    section = await _mount_session_sidebar(view.page, app)
    collapsed_summary = section.locator(".agentplane-actions-sidebar-collapsed-preview")
    await expect(
        collapsed_summary.get_by_text("Important PR description visible on the compact card.", exact=False)
    ).to_be_visible()
    await expect(section.get_by_role("button", name="Approve review create pull request")).to_be_visible()
    await expect(section.get_by_role("button", name="Deny review create pull request")).to_be_visible()
    await view.capture("collapsed", target=section)
    await section.get_by_role("button", name="Expand review create pull request").click()
    await expect(
        section.get_by_text("Important PR description visible on the compact card.", exact=False)
    ).to_be_visible()
    await expect(section.get_by_role("button", name="Approve review create pull request")).to_be_visible()
    await expect(section.get_by_role("button", name="Deny review create pull request")).to_be_visible()
    await expect(section.get_by_role("link", name="View details for review create pull request")).to_be_visible()
    await view.capture(target=section)


@DESKTOP_AND_MOBILE
async def test_compact_pull_request_search_offers_card_decisions(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.show_action_preview(
        "github",
        "search_pull_requests",
        {
            "owner": "example",
            "repo": "repo",
            "query": "is:open label:bug",
            "page": 2,
            "perPage": 10,
            "sort": "updated",
            "order": "desc",
            "fields": ["number", "title", "state", "html_url"],
        },
        presentation_contract="github.search_pull_requests",
    )
    section = await _mount_session_sidebar(view.page, app)
    collapsed_summary = section.locator(".agentplane-actions-sidebar-collapsed-preview")
    await expect(collapsed_summary).to_contain_text("is:open label:bug")
    await expect(collapsed_summary).to_contain_text("example")
    await expect(collapsed_summary).to_contain_text("repo")
    await expect(collapsed_summary).not_to_contain_text("Page 2")
    await expect(collapsed_summary).not_to_contain_text("results per page")
    await expect(collapsed_summary).not_to_contain_text("Sort by")
    await expect(collapsed_summary).not_to_contain_text("Order:")
    await expect(collapsed_summary).not_to_contain_text("Fields:")
    await expect(section.get_by_role("button", name="Approve review search pull requests")).to_be_visible()
    await expect(section.get_by_role("button", name="Deny review search pull requests")).to_be_visible()
    await view.capture("collapsed", target=section)
    await section.get_by_role("button", name="Expand review search pull requests").click()
    opened = section.locator(".agentplane-actions-sidebar-preview")
    await expect(opened.get_by_text("Page 2", exact=True)).to_be_visible()
    await expect(opened.get_by_text("Page size 10", exact=True)).to_be_visible()
    await view.capture("expanded", target=section)


async def capture_long_ssh_preview_scrolled(view: VisualPage, app: AgentplaneFixture) -> None:
    """The fully expanded 55-line SSH preview stays a bounded box that scrolls to its end."""
    await app.set_flag(Flag.PENDING_ACTIONS)
    await app.build(Scene.LONG_PENDING_ACTION)
    await app.mount_session(IDLE_SESSION)
    await view.check(context="fixture ready")
    page = view.page
    await _open_phone_navigation(page)
    section = page.locator(".agentplane-actions-sidebar")
    await section.get_by_role("button", name="Expand restart the test backup service").click()
    preview = section.locator(".agentplane-actions-sidebar-preview").last
    await expect(preview.get_by_role("button", name="Show all 55 lines")).to_be_visible()
    await preview.get_by_role("button", name="Show all 55 lines").click()
    await expect(preview.locator(".agentplane-command-heading")).to_be_attached()
    await expect(preview.get_by_role("button", name="Show less Command")).to_be_visible()
    await preview.evaluate("element => { element.scrollTop = element.scrollHeight; }")
    await wait_for_stable(page)
    assert await preview.evaluate("element => element.scrollTop") > 0
    # The short sidebar preview scrolls independently. Its command label must scroll with the
    # text, leaving no pinned disclosure row for the final lines to peek above.
    heading = preview.locator(".agentplane-command-heading")
    preview_box = await preview.bounding_box()
    heading_box = await heading.bounding_box()
    assert preview_box is not None
    assert heading_box is not None
    assert heading_box["y"] + heading_box["height"] <= preview_box["y"] + 1
    await expect(preview.get_by_role("button", name="Show less Command")).to_be_in_viewport()
    await view.capture(target=section)


async def test_sidebar_long_ssh_preview_is_bounded_desktop(view: VisualPage, app: AgentplaneFixture) -> None:
    await capture_long_ssh_preview_scrolled(view, app)


@MOBILE_ONLY
async def test_sidebar_long_ssh_preview_is_bounded_phone(view: VisualPage, app: AgentplaneFixture) -> None:
    await capture_long_ssh_preview_scrolled(view, app)


async def test_actions_raw_switches(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.PENDING_ACTIONS)
    await app.mount_app("/actions")
    await view.check(context="fixture ready")
    page = view.page
    await _open_raw_switches(page)
    raw_switches = page.locator("label").filter(has_text=re.compile("^Raw$"))
    await _focus(page, raw_switches.last)
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_environment_egress_watch(view: VisualPage, app: AgentplaneFixture, viewport: Viewport) -> None:
    # On a phone the harness refuses the watch: age the outage so its skeleton and caption show.
    await app.age_outage(6000)
    await app.mount_app("/environments/ready-environment?tab=egress_log")
    page = view.page
    await expect(page.get_by_text("Requests made as Identity environment-policy-identity", exact=False)).to_be_visible()
    if viewport == MOBILE:
        await expect(
            page.get_by_role("status", name="Waiting for Egress decisions of Identity environment-policy-identity")
        ).to_be_visible()
        await expect(
            page.get_by_text(re.compile(r"^Waiting for Egress decisions of Identity .* · \d+ s$"))
        ).to_be_visible()
    else:
        await expect(page.get_by_text("example.invalid", exact=False)).to_be_visible()
    await view.check(context="Egress watch has answered")
    await view.capture(target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_environment_status_raw_switches(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments/ready-environment?tab=status")
    await view.check(context="fixture ready")
    page = view.page
    await expect(page.get_by_role("rowheader", name="ServiceAccount", exact=True)).to_have_count(0)
    await _open_raw_switches(page)
    await expect(page.locator(".ui-code-block").first).to_be_visible()
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_external_caller_grants(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    page = view.page
    await _open_settings(page)
    await page.get_by_role("button", name="View grants", exact=True).first.click()
    grants = page.get_by_role("region", name="Grants for personal")
    await expect(grants.get_by_role("heading", name="Bindings", exact=True)).to_be_visible()
    await expect(grants.get_by_role("button", name="Revoke", exact=True)).to_have_count(0)
    policy_set = grants.get_by_role("button", name="kube-reader")
    await expect(policy_set).to_be_visible()
    await policy_set.click()
    details = page.get_by_role("dialog", name="Policy set: kube-reader")
    await expect(details).to_be_visible()
    assert await details.evaluate("el => el.scrollWidth <= el.clientWidth")
    await view.capture(target=details)


@DESKTOP_AND_MOBILE
async def test_connections_settings_modal_connections(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    await _open_settings(page)
    await expect(page.locator("[data-connection-id]").first).to_be_visible()
    if page.viewport_size and page.viewport_size["width"] < 600:
        assert await page.locator(".mantine-Modal-content").evaluate("el => el.scrollWidth <= el.clientWidth")
        assert await page.locator(".agentplane-connections").evaluate("el => el.scrollWidth <= el.clientWidth")
        await expect(page.locator(".agentplane-connection-mobile-label").first).to_be_visible()
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_connection_identity_rebind_confirmation(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    await _open_settings(page)
    picker = page.get_by_role("combobox", name="Identity for Claude desktop")
    await picker.click()
    await page.get_by_role("option", name="operator-assistant · UID", exact=False).click()
    await page.get_by_role("button", name="Apply").click()
    confirm = page.get_by_role("button", name="Confirm change")
    await expect(confirm).to_be_visible()
    await expect(page.get_by_text("Existing client tokens will act as", exact=False)).to_be_visible()
    row = page.locator(f'[data-connection-id="{BOUND_CONNECTION}"]')
    await expect(row.get_by_role("button", name="Confirm change")).to_be_visible()
    await expect(row.get_by_role("button", name="Apply")).to_have_count(0)
    if page.viewport_size and page.viewport_size["width"] < 600:
        assert await page.locator(".mantine-Modal-content").evaluate("el => el.scrollWidth <= el.clientWidth")
        await confirm.scroll_into_view_if_needed()
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_connection_unlink_confirmation(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    await _open_settings(page)
    row = page.locator(f'[data-connection-id="{BOUND_CONNECTION}"]')
    await row.get_by_role("button", name="Unlink", exact=True).click()
    confirm = row.get_by_role("button", name="Confirm unlink")
    await expect(confirm).to_be_visible()
    await expect(row.get_by_text("Work already claimed will continue", exact=False)).to_be_visible()
    await expect(row.get_by_role("button", name="Unlink", exact=True)).to_have_count(0)
    if page.viewport_size and page.viewport_size["width"] < 600:
        assert await page.locator(".mantine-Modal-content").evaluate("el => el.scrollWidth <= el.clientWidth")
        await confirm.scroll_into_view_if_needed()
    await view.capture()


@DESKTOP_AND_MOBILE
async def test_connection_rename_editing(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    await view.check(context="fixture ready")
    page = view.page
    await _open_settings(page)
    name = page.locator(f'[data-connection-id="{BOUND_CONNECTION}"]').get_by_role("textbox", name="Client name")
    await expect(name).to_have_value("Claude desktop")
    await name.fill("Name being typed")
    await expect(name).to_be_focused()
    if page.viewport_size and page.viewport_size["width"] < 600:
        assert await page.locator(".mantine-Modal-content").evaluate("el => el.scrollWidth <= el.clientWidth")
    await view.capture()


async def test_oauth_clients_update_while_settings_stays_open(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/")
    page = view.page
    await _open_settings(page)
    name = page.locator(f'[data-connection-id="{BOUND_CONNECTION}"]').get_by_role("textbox", name="Client name")
    await expect(name).to_have_value("Claude desktop")
    await app.publish(Flag.CONNECTION_RENAMED)
    await expect(name).to_have_value("Updated OAuth client")
    await view.capture(name="oauth_clients_live_rename")


@pytest_asyncio.fixture(loop_scope="session")
async def reconnect_review(view: VisualPage, app: AgentplaneFixture) -> VisualPage:
    """The consent page with an existing Connection picked for reconnecting."""
    await app.mount_app("/connection-enrollments/test-only-opaque-handle")
    await view.check(context="fixture ready")
    await _select_reconnect(view.page)
    return view


async def test_consent_reconnect_warning_desktop(reconnect_review: VisualPage) -> None:
    view = reconnect_review
    page = view.page
    await _in_viewport(page.locator("[data-reconnect-review]").get_by_text("Replace authorization", exact=False))
    await view.capture(target=view.page.locator("#app"))


async def _open_history_receipts(page: Page) -> None:
    await expect(page.get_by_role("button", name="Receipt details", exact=True).first).to_be_attached()
    for control in await page.get_by_role("button", name="Receipt details", exact=True).all():
        if await control.get_attribute("aria-expanded") == "false":
            await control.click()
    # Later scrolling moves content under the clicked spot; whether it then shows hover is timing.
    await page.mouse.move(0, 0)


@MOBILE_ONLY
async def test_pending_actions_waiting(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.ACTIONS_WAITING)
    await app.age_outage(6000)
    await app.mount_app("/actions")
    page = view.page
    await expect(page.get_by_role("status", name="Waiting for Actions")).to_be_visible()
    await expect(page.get_by_text(re.compile(r"^Waiting for Actions · \d+ s$"))).to_be_visible()
    # History has loaded, and its receipts are past the wait for the Action renderers.
    await expect(page.get_by_text("End of action history.", exact=True)).to_be_visible()
    await expect(page.get_by_role("status", name="Waiting for Action renderers", exact=True)).to_have_count(0)
    await view.capture(target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_action_history_summaries(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.PENDING_ACTIONS)
    await app.mount_app("/actions")
    page = view.page
    summary = page.get_by_text("render the test diagram", exact=True)
    card = page.locator('[data-action-receipt="70000000-0000-4000-8000-000000000002"]')
    await expect(card.get_by_role("button", name="Receipt details", exact=True)).to_have_attribute(
        "aria-expanded", "false"
    )
    await expect(page.get_by_role("link", name="View details for render the test diagram")).to_be_visible()
    await _focus(page, summary)
    await view.capture(target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_action_history_receipt(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.PENDING_ACTIONS)
    await app.mount_app("/actions")
    await _open_history_receipts(view.page)
    await view.page.wait_for_selector(".ui-disclosure-summary", state="attached")
    await view.page.wait_for_selector('img[src^="data:image/"]', state="attached")
    await view.check(context="fixture ready")
    await _mount_code_blocks(view.page)
    page = view.page
    receipt = page.get_by_text("list the test backup archive", exact=True)
    await _focus(page, receipt)
    await _in_viewport(page.get_by_text("History", exact=True))
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_gmail_draft_history_keeps_request_and_result_together(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.GMAIL_DRAFT_HISTORY)
    await app.mount_app("/actions")
    page = view.page
    card = page.locator('[data-action-receipt="70000000-0000-4000-8000-000000000010"]')
    overview = card.locator(".agentplane-action-history-compact-overview")
    await expect(overview).to_be_visible()
    await expect(overview.get_by_text("The release is ready.", exact=False)).to_have_count(0)
    await expect(card.get_by_role("button", name="Receipt details", exact=True)).to_have_attribute(
        "aria-expanded", "false"
    )
    await _in_viewport(card)
    await view.check(context="Gmail draft compact history card")
    await view.capture("compact", target=card)

    await _open_history_receipts(page)
    await expect(page.get_by_text("prepare the release email", exact=True)).to_be_visible()
    await expect(page.get_by_role("link", name="Release notes", exact=True)).to_be_visible()
    await expect(page.get_by_text("Please review it before sending.", exact=True)).to_be_visible()
    await expect(card.locator('a[href="https://mail.google.com/mail/u/0/#all/release-thread-123"]')).to_be_visible()
    await expect(page.get_by_text("Result", exact=True)).to_have_count(0)
    await view.check(context="Gmail draft request and result rendered")
    await view.capture(target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_action_history_diagram(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.PENDING_ACTIONS)
    await app.mount_app("/actions")
    await _open_history_receipts(view.page)
    await view.page.wait_for_selector(".ui-disclosure-summary", state="attached")
    await view.page.wait_for_selector('img[src^="data:image/"]', state="attached")
    await view.check(context="fixture ready")
    await _mount_code_blocks(view.page)
    page = view.page
    image = page.locator('img[src^="data:image/"]').first
    await _focus(page, image)
    await _in_viewport(page.get_by_text("render the test diagram", exact=True))
    await view.capture(target=view.page.locator("#app"))


async def test_action_history_raw_receipt(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.PENDING_ACTIONS)
    await app.mount_app("/actions")
    await view.check(context="fixture ready")
    page = view.page
    result = page.get_by_text("Result", exact=True).first
    await _open_raw_switches(page)
    await _focus(page, result)
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_action_history_automatic_paging(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.PAGED_ACTION_HISTORY)
    await app.set_flag(Flag.PENDING_ACTIONS)
    await app.mount_app("/actions")
    page = view.page
    await expect(page.get_by_test_id("action-history-sentinel")).to_be_attached()
    await page.locator(".agentplane-shell-main").evaluate("element => { element.scrollTop = element.scrollHeight; }")
    await expect(page.get_by_text("End of action history.", exact=True)).to_be_attached()
    last_receipt = page.locator("[data-action-receipt]").last
    await last_receipt.scroll_into_view_if_needed()
    await wait_for_stable(page)
    result_sections = last_receipt.get_by_test_id("action-execution-outcome").locator(".agentplane-operation-section")
    await expect(result_sections).to_have_count(1)
    result_section = result_sections.first
    await result_section.scroll_into_view_if_needed()
    await expect(result_section.locator(".ui-code-block-placeholder")).to_have_count(0)
    await expect(result_section.locator(".ui-code-block-container .cm-editor")).to_be_visible()
    await wait_for_stable(page)
    await _focus(page, page.get_by_text("End of action history.", exact=True))
    await view.capture(target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_mcp_servers_linked_and_expired(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/mcp-servers")
    await view.page.wait_for_selector("[data-mcp-server]", state="attached")
    await view.check(context="fixture ready")
    page = view.page
    await _in_viewport(page.locator('[data-mcp-server="linkage:example_docs"]').get_by_text("linked", exact=True))
    await _in_viewport(page.locator('[data-mcp-server="linkage:example_cluster"]').get_by_text("expired", exact=True))
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_mcp_servers_last_seen(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.WATCH_STALE)
    await app.age_outage(90000)
    await app.mount_app("/mcp-servers")
    page = view.page
    await expect(page.get_by_text("Last seen", exact=False).first).to_be_visible()
    docs = page.locator('[data-mcp-server="linkage:example_docs"]')
    await expect(docs.get_by_text("linked", exact=True)).to_be_visible()
    await expect(docs.get_by_role("button", name="Reconnect")).to_be_disabled()
    await view.capture(target=page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_mcp_servers_schema_warning(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/mcp-servers")
    row = view.page.locator('[data-mcp-server="group:example_notes"]')
    await expect(row.get_by_text("Some tool arguments are not validated")).to_be_visible()
    await row.scroll_into_view_if_needed()
    await view.capture(target=row)


async def test_mcp_servers_unknown_linkage_status(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.UNKNOWN_MCP_STATUS)
    await app.mount_app("/mcp-servers")
    page = view.page
    row = page.locator('[data-mcp-server="linkage:example_future"]')
    await expect(row.get_by_text("OAuth link", exact=True)).to_be_visible()
    await expect(row.get_by_text("Connection", exact=True)).to_be_visible()
    await expect(row.get_by_text("unknown (91)", exact=True)).to_have_count(2)
    await expect(row.get_by_text("unknown refresh action (91)", exact=False)).to_be_visible()
    await view.check(context="unknown MCP linkage and health are rendered")
    await row.scroll_into_view_if_needed()
    await _in_viewport(row)
    await view.capture(name="mcp_unknown_linkage_and_health", target=row)

    reason_row = page.locator('[data-mcp-server="group:example_future_reason"]')
    await expect(reason_row.get_by_text("unknown (92)", exact=True)).to_be_visible()
    await reason_row.scroll_into_view_if_needed()
    await _in_viewport(reason_row)
    await view.capture(name="mcp_unknown_health_reason", target=reason_row)


async def test_mcp_servers_linkage_and_health_update_while_open(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/mcp-servers")
    page = view.page
    docs = page.locator('[data-mcp-server="linkage:example_docs"]')
    await expect(docs.get_by_text("linked", exact=True)).to_be_visible()
    await app.publish(Flag.MCP_LINKAGE_CHANGED)
    await expect(docs.get_by_text("expired", exact=True)).to_be_visible()
    await app.publish(Flag.MCP_HEALTH_CHANGED)
    await expect(docs.get_by_text("connect_failed", exact=True)).to_be_visible()
    await view.capture(name="mcp_linkage_and_health_live")


@pytest.mark.parametrize(
    ("focus_key", "focus_state", "other_key", "other_state", "viewport"),
    [
        ("linkage:example_pantry", "unlinked", "linkage:example_calendar", "degraded", MOBILE),
        ("group:example_notes", "available", "group:example_mail", "connect_failed", MOBILE),
    ],
    ids=[
        "linkage:example-pantry-unlinked-linkage:example-calendar-degraded-mobile",
        "group:example-notes-available-group:example-mail-connect-failed-mobile",
    ],
)
async def test_mcp_servers_lower_statuses_mcp_servers_phone(
    view: VisualPage, app: AgentplaneFixture, focus_key: str, focus_state: str, other_key: str, other_state: str
) -> None:
    await app.mount_app("/mcp-servers")
    await view.page.wait_for_selector("[data-mcp-server]", state="attached")
    await view.check(context="fixture ready")
    page = view.page
    focused = page.locator(f'[data-mcp-server="{focus_key}"]').get_by_text(focus_state, exact=True)
    await _focus(page, focused)
    await _in_viewport(page.locator(f'[data-mcp-server="{other_key}"]').get_by_text(other_state, exact=True))
    await view.capture(target=view.page.locator("#app"))


async def test_mcp_servers_lower_statuses_mcp_servers(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/mcp-servers")
    await view.page.wait_for_selector("[data-mcp-server]", state="attached")
    await view.check(context="fixture ready")
    page = view.page
    focused = page.locator('[data-mcp-server="group:example_notes"]').get_by_text("available", exact=True)
    await _focus(page, focused)
    await _in_viewport(page.locator('[data-mcp-server="group:example_mail"]').get_by_text("connect_failed", exact=True))
    # All lower states fit together at desktop width, so one focused image covers them.
    await _in_viewport(page.locator('[data-mcp-server="linkage:example_calendar"]').get_by_text("degraded", exact=True))
    await _in_viewport(page.locator('[data-mcp-server="linkage:example_pantry"]').get_by_text("unlinked", exact=True))
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_consent_reconnect_warning_phone(reconnect_review: VisualPage) -> None:
    view = reconnect_review
    page = view.page
    await _in_viewport(page.locator("[data-reconnect-review]").get_by_text("Replace authorization", exact=False))
    await _in_viewport(page.get_by_text(re.compile("I confirm replacing this Connection")))
    await view.capture(target=view.page.locator("#app"))


@MOBILE_ONLY
async def test_consent_reconnect_decision_phone(reconnect_review: VisualPage) -> None:
    view = reconnect_review
    page = view.page
    authorize = page.get_by_role("button", name="Authorize")
    await _focus(page, authorize)
    await _in_viewport(page.get_by_role("button", name="Deny"))
    await expect(authorize).to_be_disabled()
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_policy_set_selector_hides_picked_option(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments?preset=test-coder")
    await view.page.wait_for_selector('.mantine-Pill-root:has-text("test-basic")', state="attached")
    await view.check(context="fixture ready")
    page = view.page
    await _open_select(page, label="Policy sets", available="pypi", picked="test-basic", press_arrow_down=True)
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_volumes_picker(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments")
    await view.page.get_by_role("button", name="Choose Workspace volume").click()
    picker = view.page.get_by_role("table", name="Available volumes")
    await expect(picker).to_be_visible()
    await expect(picker.get_by_role("button", name="Delete")).to_have_count(0)
    await view.capture(target=view.page.locator("#app"))
    allocation = view.page.locator("details").filter(has=view.page.locator('summary:text-is("Create volume")'))
    await allocation.locator("summary").click()
    await allocation.get_by_role("combobox", name="Storage pool", exact=True).click()
    await view.page.get_by_role("option", name="builds", exact=True).click()
    await view.capture(name="pool-allocation", target=allocation)
    await allocation.get_by_label("Capacity (GiB)", exact=True).fill("42")
    await allocation.locator("button").filter(has_text="Create volume").click()
    await expect(picker.get_by_text("test-storage", exact=True)).to_be_visible()


@MOBILE_ONLY
async def test_volumes_inventory_last_seen(view: VisualPage, app: AgentplaneFixture) -> None:
    """The inventory stays through a volume watch outage, dimmed under Last seen, with every delete held."""
    await app.set_flag(Flag.VOLUME_STREAM_DROPPED)
    await app.age_outage(10000)
    await app.mount_app("/volumes")
    table = view.page.get_by_role("table", name="Retained volumes")
    await expect(table.get_by_role("link", name="ready-environment")).to_be_visible()
    await expect(view.page.get_by_text("Last seen 10 s ago")).to_be_visible()
    uid = "98f6fba0-f271-4533-a721-b15667023ab1"
    await expect(table.get_by_role("button", name=f"Delete volume {uid}", exact=True)).to_be_disabled()
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_volumes_inventory(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/volumes")
    pools = view.page.get_by_role("table", name="Storage pools")
    builds = pools.get_by_role("row").filter(has_text="builds")
    await expect(builds).to_contain_text("Kubernetes · hdd")
    await expect(builds).to_contain_text("100.0 GiB")
    await expect(builds).to_contain_text("200.0 GiB")
    await expect(pools.get_by_role("row").filter(has_text="fast")).to_contain_text("Unlimited")
    await expect(view.page.get_by_text("Available", exact=True)).to_have_count(2)
    table = view.page.get_by_role("table", name="Retained volumes")
    await expect(table.get_by_text("builds", exact=True)).to_be_visible()
    await expect(table.get_by_text("Unpooled", exact=True)).to_be_visible()
    await expect(table.get_by_role("link", name="ready-environment")).to_have_attribute(
        "href", "#/environments/ready-environment"
    )
    uid = "98f6fba0-f271-4533-a721-b15667023ab1"
    delete = table.get_by_role("button", name=f"Delete volume {uid}", exact=True)
    await expect(delete).to_be_visible()
    await expect(table.get_by_role("button", name="Delete")).to_have_count(2)
    await view.capture(target=view.page.locator("#app"))
    await view.page.get_by_role("button", name="Delete unused (2)").click()
    bulk = view.page.get_by_role("dialog", name="Delete 2 unused volumes?")
    await expect(bulk.get_by_text("110.0 GiB total", exact=False)).to_be_visible()
    await expect(bulk.get_by_text("de124a9d", exact=False)).to_have_count(0)
    await view.capture(name="confirm_unused_volumes", target=bulk)
    await bulk.get_by_role("button", name="Cancel").click()
    await expect(bulk).to_have_count(0)
    await delete.click()
    dialog = view.page.get_by_role("dialog", name="Delete retained volume?")
    await expect(dialog.get_by_text(uid)).to_be_visible()
    await view.capture(name="confirm_volume_deletion", target=dialog)
    await dialog.get_by_role("button", name="Cancel").click()
    await expect(dialog).to_have_count(0)
    search = view.page.get_by_role("searchbox", name="Search volumes")
    await search.fill("DirectoryTree")
    await expect(view.page.get_by_role("button", name="Delete matching unused (1)")).to_be_enabled()
    details = table.locator("details").filter(has_text="de124a9d")
    await details.locator("summary").click()
    await delete.click()
    await dialog.get_by_role("button", name="Delete volume", exact=True).click()
    await expect(dialog).to_have_count(0)
    await expect(table.get_by_role("link", name="ready-environment")).to_be_visible()
    await expect(table.get_by_text(uid[:8], exact=True)).to_have_count(0)
    await expect(search).to_have_value("DirectoryTree")
    await expect(details).to_have_js_property("open", True)
    await expect(builds).to_contain_text("0 B")
    await builds.locator("summary").click()
    await expect(builds.get_by_text("Pool UID: test-pool-uid")).to_be_visible()
    await view.capture(name="after_volume_deletion", target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_volumes_session_link_shows_name(view: VisualPage, app: AgentplaneFixture) -> None:
    """A HarnessStore row links to its Session by IconLogs and the Session name, not the raw id."""
    await app.mount_app("/volumes")
    table = view.page.get_by_role("table", name="Retained volumes")
    link = table.get_by_role("link", name="Running session")
    await expect(link).to_be_visible()
    await expect(link).to_have_attribute("href", "#/sessions/5f1c4a2e-0000-4000-8000-000000000002")
    await view.capture(target=link.locator("xpath=ancestor::tr[1]"))


@DESKTOP_AND_MOBILE
async def test_environment_form_test_coder_preset_layout(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments?preset=test-coder")
    await expect(view.page.get_by_role("combobox", name="Launch preset")).to_be_visible()
    workspace = view.page.get_by_role("group", name="Workspace volume")
    await expect(workspace.get_by_role("combobox", name="Storage pool")).to_have_value("builds")
    await expect(workspace.get_by_label("Capacity (GiB)")).to_have_value("20")
    await expect(view.page.get_by_role("textbox", name="Memory limit")).to_have_value("8Gi")
    await expect(
        view.page.get_by_text(
            "Fills the Pod or VM, storage, policy sets, and inbox tags. Session defaults stay in app configuration."
        )
    ).to_be_visible()
    await view.page.wait_for_selector('.mantine-Pill-root:has-text("test-pr-failed-jobs")', state="attached")
    await expect(view.page.locator(".mantine-Pill-root")).to_have_count(14)
    environments = view.page.get_by_role("table").filter(
        has=view.page.get_by_role("columnheader", name="Status", exact=True)
    )
    headers = environments.locator("thead tr th")
    await expect(headers.nth(0)).to_have_text("Status")
    await expect(headers.nth(1)).to_have_text("Name")
    rows = environments.locator("tbody tr")
    await expect(rows).to_have_count(3)
    for row in await rows.all():
        await expect(row.locator("td").nth(0).locator(".agentplane-mark")).to_have_count(1)
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_environment_form_vm(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments?preset=test-coder")
    await expect(view.page.get_by_role("textbox", name="Memory limit")).to_have_value("8Gi")
    await view.page.get_by_text("VM", exact=True).click()
    await expect(view.page.get_by_role("textbox", name="Memory limit")).to_have_count(0)
    await view.capture(target=view.page.get_by_role("group", name="Environment", exact=True))


@DESKTOP_AND_MOBILE
async def test_launch_with_existing_identity(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.bind_environment_identity("ready-environment", "referenced-identity")
    await app.mount_app("/environments?preset=test-coder")
    await view.page.get_by_role("combobox", name="Identity name", exact=True).fill("referenced")
    await view.page.get_by_role("option", name="referenced-identity", exact=True).click()
    await expect(view.page.get_by_role("combobox", name="Policy sets")).to_have_count(0)
    await expect(view.page.get_by_role("textbox", name="Name", exact=True)).to_have_attribute(
        "placeholder", "test-coder-1"
    )
    await view.capture(target=view.page.locator("#app"))


@DESKTOP_AND_MOBILE
async def test_environment_policy_grant_pick_updates_options(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.mount_app("/environments/ready-environment?tab=identity")
    await expect(view.page.get_by_role("link", name="Manage Identity bindings")).to_be_visible()
    await expect(view.page.get_by_text("github: create_issue", exact=True)).to_be_visible()
    await view.capture("environment_identity", target=view.page.locator("#app"))
    await view.page.get_by_role("link", name="Manage Identity bindings").click()
    await expect(view.page.get_by_role("tab", name="Bindings")).to_have_attribute("aria-selected", "true")
    await expect(view.page.get_by_role("region", name="Bindings for environment-policy-identity")).to_be_visible()
    # test_identity_bindings captures the destination on both viewports.
    await view.check(context="Manage Identity bindings opened the Bindings tab")


@DESKTOP_AND_MOBILE
async def test_action_history_filter(view: VisualPage, app: AgentplaneFixture) -> None:
    await app.set_flag(Flag.PENDING_ACTIONS)
    await app.mount_app("/actions")
    page = view.page
    filtered = page.get_by_role("radio", name="Not auto-allowed", exact=True)
    all_actions = page.get_by_role("radio", name="All actions", exact=True)
    auto_allowed = page.get_by_text("search test-repository for auto_allow", exact=True)
    await expect(filtered).to_be_checked()
    await expect(page.get_by_text("list the test backup archive", exact=True)).to_be_visible()
    await expect(auto_allowed).to_have_count(0)
    await _focus(page, page.get_by_text("Not auto-allowed", exact=True))
    await view.capture()
    await page.get_by_text("All actions", exact=True).click()
    await expect(all_actions).to_be_checked()
    await expect(auto_allowed).to_be_visible()
    await _focus(page, page.get_by_text("All actions", exact=True))
    await view.capture("all-actions")
    await page.get_by_text("Not auto-allowed", exact=True).click()
    await expect(auto_allowed).to_have_count(0)


if __name__ == "__main__":
    pytest_bazel.main()


@DESKTOP_AND_MOBILE
async def test_launch_storage_recovery(view: VisualPage, app: AgentplaneFixture) -> None:
    page = view.page
    await app.mount_app("/environments?preset=test-coder")
    store = page.get_by_role("group", name="Harness store")
    await expect(store.get_by_role("combobox", name="Storage pool")).to_have_value("builds")
    await expect(store.get_by_label("Capacity (bytes)")).to_have_value("8000000000")
    await store.get_by_label("Capacity (bytes)").fill("100000000000")
    await page.get_by_role("button", name="New environment", exact=True).click()
    recovery = page.get_by_role("group", name=re.compile("Launch interrupted"))
    await expect(recovery).to_contain_text("Pool capacity exceeded")
    await expect(recovery).to_contain_text("Created · test-storage")
    await expect(recovery).to_contain_text("Unconfirmed")
    await view.capture(target=recovery)
    await recovery.get_by_role("button", name="Edit launch").click()
    await page.get_by_role("button", name="Choose Workspace volume").click()
    picker = page.get_by_role("table", name="Available volumes")
    await picker.get_by_role("row").filter(has_text="test-storage").get_by_role("button").click()
    workspace = page.get_by_role("group", name="Workspace volume")
    await expect(workspace.get_by_role("combobox", name="Storage pool")).to_have_count(0)
    await expect(store.get_by_label("Capacity (bytes)")).to_have_value("100000000000")
    await view.capture(name="reused-workspace", target=workspace)
