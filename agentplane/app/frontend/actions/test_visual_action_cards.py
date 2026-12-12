"""Individual production Action cards at the widths used by the routed views."""

import re

import pytest
import pytest_bazel
from playwright.async_api import Locator, Page, expect

from agentplane.app.frontend.testing.visual_assertions import _focus, _open_raw_switches
from agentplane.app.frontend.testing.visual_fixtures import DESKTOP_AND_MOBILE
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.viewports import MOBILE, Viewport

pytestmark = pytest.mark.asyncio(loop_scope="session")


def _card_width(viewport: Viewport) -> int:
    # Desktop leaves room for the sidebar. Both layouts have two 16px gutters.
    return viewport.width - (0 if viewport == MOBILE else 240) - 32


async def _mount_receipt(
    page: Page,
    viewport: Viewport,
    group: str,
    name: str,
    arguments: dict[str, object],
    result: object,
    *,
    compact: bool = True,
) -> Locator:
    action = {"group": group, "name": name, "presentationContract": f"gmail.{name}" if group == "gmail" else ""}
    await page.evaluate(
        "([width, action, args, result, compact]) => window.agentplaneVisual.mountReceipt(width, action, args, result, compact)",
        [_card_width(viewport), action, arguments, result, compact],
    )
    card = page.locator("[data-action-card]")
    if compact:
        details = card.get_by_role("button", name="Receipt details", exact=True)
        # Error receipts already open their details.
        if await details.get_attribute("aria-expanded") == "false":
            await details.click()
        await expect(details).to_have_attribute("aria-expanded", "true")
        await page.mouse.move(0, 0)
    return card


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize(
    ("name", "arguments", "result", "visible"),
    [
        (
            "exec",
            {"name": "timed-out-sandbox", "script": 'echo "$HOME"', "timeout_seconds": 1, "max_output_bytes": 32},
            {
                "exit": {"kind": "timed_out"},
                "stdout": {"truncated_text": "partial output", "total_bytes": 256},
                "stderr": "deadline reached",
                "duration_seconds": 1.01,
            },
            "Timed out",
        ),
        (
            "get",
            {"name": "waiting-sandbox"},
            {
                "name": "waiting-sandbox",
                "template": "python",
                "phase": "Pending",
                "conditions": [
                    {
                        "type": "Ready",
                        "status": "False",
                        "reason": "ContainersNotReady",
                        "message": "Waiting for container startup",
                    }
                ],
                "node_name": "worker-1",
                "pod_ips": ["10.0.0.1"],
            },
            "ContainersNotReady",
        ),
        ("list", {}, {"sandboxes": []}, "No sandboxes."),
        ("dispose", {"name": "absent-sandbox"}, {"name": "absent-sandbox", "existed": False}, "already absent"),
    ],
    ids=["exec-timeout-truncated", "get-not-ready", "list-empty", "dispose-absent"],
)
async def test_sandbox_action_results(
    view: VisualPage,
    viewport: Viewport,
    name: str,
    arguments: dict[str, object],
    result: dict[str, object],
    visible: str,
) -> None:
    card = await _mount_receipt(view.page, viewport, "sandbox", name, arguments, result, compact=False)
    await expect(view.page.get_by_text(visible, exact=False)).to_be_visible()
    await view.capture(target=card)


@DESKTOP_AND_MOBILE
async def test_action_detail_ssh_raw_view(view: VisualPage, viewport: Viewport) -> None:
    page = view.page
    await page.evaluate("width => window.agentplaneVisual.mountSshApproval(width)", _card_width(viewport))
    card = page.locator("[data-action-card]")
    await expect(card.get_by_text("restart the test backup service")).to_be_visible()
    await expect(page.get_by_text("Its last run stopped on a stale lock, which a restart clears.")).to_be_visible()
    await expect(page.get_by_role("button", name=re.compile(r"ready-sandbox ·"))).to_be_visible()
    await expect(page.get_by_role("button", name="Approve")).to_be_visible()
    await expect(page.get_by_role("button", name="Deny")).to_be_visible()
    await expect(page.get_by_text("Exact arguments", exact=True)).to_have_count(0)
    await view.capture(target=card, name=f"action_detail_ssh_pretty_{viewport.width}")
    await _open_raw_switches(page)
    await expect(page.get_by_role("switch", name="Raw")).to_be_checked()
    await expect(page.get_by_text("Exact arguments", exact=True).filter(visible=True)).to_be_visible()
    await expect(page.get_by_text('"command": "systemctl --user restart test-backup.service')).to_be_visible()
    await view.capture(target=card, name=f"action_detail_ssh_raw_{viewport.width}")


@DESKTOP_AND_MOBILE
@pytest.mark.parametrize("kind", ["text", "json", "email", "manifest"])
async def test_long_action_text(view: VisualPage, viewport: Viewport, kind: str) -> None:
    # Exceed the preview clamp, but fit the expanded editor in both viewports.
    # CodeMirror only paints lines near the visible portion of the editor.
    line_count = 32 if kind in {"json", "manifest"} else 48
    text = "\n".join(f"Long action content line {index + 1}" for index in range(line_count))
    group, name = "example_docs", "long_text"
    arguments: dict[str, object] = {"lines": text.splitlines()}
    result: object = {"content": [{"type": "text", "text": text}]}
    if kind == "json":
        result = {"content": [], "structuredContent": {"lines": text.splitlines()}}
    elif kind == "email":
        group, name = "gmail", "drafts_create"
        arguments = {"to": ["reader@example.com"], "subject": "Long email body", "body": text}
        result = {"content": [], "structuredContent": {"id": "long-draft"}}
    elif kind == "manifest":
        group, name = "kubernetes_admin", "resources_create_or_update"
        arguments = {
            "resource": "apiVersion: v1\nkind: ConfigMap\ndata:\n"
            + "\n".join(f"  line{index}: Long manifest content" for index in range(line_count))
        }
        result = {"content": []}
    card = await _mount_receipt(view.page, viewport, group, name, arguments, result)
    page = view.page
    await expect(page.get_by_text("Long action text", exact=True)).to_be_visible()
    if kind == "json":
        await expect(page.get_by_text("Structured content", exact=True)).to_be_visible()
    elif kind == "manifest":
        await expect(page.get_by_text("Apply ConfigMap", exact=True)).to_be_visible()

    if kind in {"text", "json"}:
        block = page.get_by_test_id("action-execution-outcome").locator(".ui-clamped-block")
        expand_label: str | re.Pattern[str] = "Show more"
        collapse_label: str | re.Pattern[str] = "Payload"
    elif kind == "email":
        block = page.locator(".ui-clamped-block:has([data-operation-heading])").filter(has_text="Message body")
        expand_label = "Show more"
        collapse_label = "Message body"
    else:
        block = page.locator(".ui-clamped-block:has([data-operation-heading])").filter(has_text="Manifest")
        expand_label = re.compile(r"Show all \d+ lines")
        collapse_label = re.compile(r"^Manifest(?:$| ·)")
    await expect(block).to_have_count(1)
    await expect(block).to_be_visible()
    await expect(block.locator('[data-clamped="true"]')).to_be_visible()
    await _focus(page, block)
    await view.capture(target=block)
    await block.get_by_role("button", name=expand_label, exact=isinstance(expand_label, str)).click()
    await expect(block).to_have_attribute("data-expanded", "true")
    await expect(block.locator('[data-clamped="true"]')).to_have_count(0)
    await _focus(page, block)
    last_line = (
        f"line{line_count - 1}: Long manifest content"
        if kind == "manifest"
        else f"Long action content line {line_count}"
    )
    lines = block.locator(".cm-line")
    await expect(lines.filter(has_text=last_line)).to_be_in_viewport()
    # A sticky heading can cover the first line even when the entire block fits.
    collapse = block.get_by_role("button", name=collapse_label, exact=isinstance(collapse_label, str))
    heading = await collapse.bounding_box()
    first = await lines.first.bounding_box()
    assert heading is not None
    assert first is not None
    assert first["y"] >= heading["y"] + heading["height"] - 1
    await view.capture("expanded", target=block)
    await collapse.click()
    await expect(block).to_have_attribute("data-expanded", "false")
    if kind == "email":
        await _open_raw_switches(page)
        await expect(page.get_by_text("Exact arguments", exact=True).filter(visible=True)).to_be_visible()
        await expect(page.locator('[data-clamped="true"]').first).to_be_visible()
        await view.capture("raw", target=card)


@DESKTOP_AND_MOBILE
async def test_kubernetes_applied_manifest_receipt(view: VisualPage, viewport: Viewport) -> None:
    card = await _mount_receipt(
        view.page,
        viewport,
        "kubernetes_admin",
        "resources_create_or_update",
        {
            "resource": "{apiVersion: v1, kind: ConfigMap, metadata: {name: settings, namespace: apps}, data: {mode: safe}}"
        },
        {
            "content": [
                {
                    "type": "text",
                    "text": "- apiVersion: v1\n  kind: ConfigMap\n  metadata:\n    name: settings\n    namespace: apps\n  data:\n    mode: safe\n- apiVersion: v1\n  kind: Secret\n  metadata:\n    name: token\n    namespace: apps\n",
                }
            ],
            "isError": False,
        },
    )
    page = view.page
    await expect(page.get_by_text("Apply ConfigMap apps/settings", exact=True)).to_be_visible()
    await expect(page.locator('[data-operation-heading="Manifest · ConfigMap apps/settings"]:visible')).to_be_visible()
    receipt = page.get_by_role("region", name="Receipt details")
    await expect(receipt.get_by_text("ConfigMap apps/settings", exact=True)).to_be_visible()
    await expect(receipt.get_by_text("Secret apps/token", exact=True)).to_be_visible()
    await receipt.get_by_role("button", name="Resource YAML").click()
    await expect(receipt.locator(".cm-editor").last).to_be_visible()
    await view.check(context="Kubernetes apply summary with formatted manifest and returned resources")
    await view.capture(target=card)


@DESKTOP_AND_MOBILE
async def test_kubernetes_yaml_result_receipt(view: VisualPage, viewport: Viewport) -> None:
    resource = {
        "apiVersion": "v1",
        "kind": "ConfigMap",
        "metadata": {"name": "settings", "namespace": "apps"},
        "data": {"mode": "safe"},
    }
    card = await _mount_receipt(
        view.page,
        viewport,
        "kubernetes_admin",
        "resources_get",
        {"apiVersion": "v1", "kind": "ConfigMap", "name": "settings", "namespace": "apps"},
        {
            "content": [
                {
                    "type": "text",
                    "text": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n  namespace: apps\ndata:\n  mode: safe",
                }
            ],
            "structuredContent": resource,
            "isError": False,
        },
    )
    page = view.page
    receipt = page.get_by_role("region", name="Receipt details")
    await expect(receipt.get_by_text("ConfigMap apps/settings", exact=True)).to_have_count(1)
    await receipt.get_by_role("button", name="Resource YAML").click()
    await expect(receipt.locator(".cm-editor")).to_be_visible()
    await expect(page.get_by_text("Structured content", exact=True)).to_have_count(0)
    await view.check(context="Kubernetes YAML and its equivalent structured result shown once")
    await view.capture(target=card)


@DESKTOP_AND_MOBILE
async def test_kubernetes_delete_success_receipt(view: VisualPage, viewport: Viewport) -> None:
    card = await _mount_receipt(
        view.page,
        viewport,
        "kubernetes_admin",
        "resources_delete",
        {"apiVersion": "v1", "kind": "Pod", "name": "web-0", "namespace": "apps"},
        {"content": [{"type": "text", "text": "Resource deleted successfully"}], "isError": False},
    )
    page = view.page
    await expect(page.get_by_text("Delete Pod apps/web-0", exact=True)).to_be_visible()
    await expect(page.get_by_text("Deletion accepted", exact=True)).to_be_visible()
    await expect(page.get_by_text("Result", exact=True)).to_have_count(0)
    await view.check(context="successful Kubernetes delete shown beside its target")
    await view.capture(target=card)


@DESKTOP_AND_MOBILE
async def test_kubernetes_pods_delete_success_receipt(view: VisualPage, viewport: Viewport) -> None:
    card = await _mount_receipt(
        view.page,
        viewport,
        "kubernetes_admin",
        "pods_delete",
        {"name": "web-0", "namespace": "apps"},
        {"content": [{"type": "text", "text": "Pod deleted successfully"}], "isError": False},
    )
    page = view.page
    await expect(page.get_by_text("Delete Pod apps/web-0", exact=True)).to_be_visible()
    await expect(page.get_by_text("Deletion accepted", exact=True)).to_be_visible()
    await expect(page.get_by_text("Result", exact=True)).to_have_count(0)
    await expect(page.get_by_text("Exact arguments", exact=True)).to_have_count(0)
    await expect(page.get_by_text("matching Services and OpenShift Routes", exact=False)).to_be_visible()
    await view.check(context="successful pod deletion shown as an accepted request")
    await view.capture(target=card, name=f"pods_delete_pretty_{viewport.width}")

    await _open_raw_switches(page)
    await expect(page.get_by_text("Exact arguments", exact=True).filter(visible=True)).to_be_visible()
    await expect(page.get_by_text('"name": "web-0"', exact=False)).to_be_visible()
    await expect(page.get_by_text('"Pod deleted successfully"', exact=False)).to_be_visible()
    await view.capture(target=card, name=f"pods_delete_raw_{viewport.width}")


@DESKTOP_AND_MOBILE
async def test_kubernetes_pods_delete_error_receipt(view: VisualPage, viewport: Viewport) -> None:
    card = await _mount_receipt(
        view.page,
        viewport,
        "kubernetes_admin",
        "pods_delete",
        {"name": "web-0", "namespace": "apps"},
        {"content": [{"type": "text", "text": "Pod deleted successfully"}], "isError": True},
    )
    page = view.page
    await expect(page.get_by_text("Delete Pod apps/web-0", exact=True)).to_be_visible()
    await expect(page.get_by_text("Tool error", exact=True).first).to_be_visible()
    await expect(page.get_by_text("Deletion accepted", exact=True)).to_have_count(0)
    await expect(page.get_by_text("Result", exact=True)).to_be_visible()
    await expect(page.get_by_text("Pod deleted successfully", exact=True)).to_be_visible()
    await view.check(context="error envelope is retained instead of a success receipt")
    await view.capture(target=card)


if __name__ == "__main__":
    pytest_bazel.main()
