"""Exercise the complete Plaid Link page at desktop and phone widths."""

from urllib.parse import urlsplit

import pytest
import pytest_bazel
from playwright.async_api import Playwright, Route, expect
from python.runfiles import Runfiles

from devinfra.testing.output_writer import BoundTestOutputs
from testing.frontend_visual.capture import open_visual_page
from testing.frontend_visual.context import FROZEN_NOW_MS, deterministic_browser_context

# gazelle:include_dep //util:playwright
# gazelle:include_dep //testing/frontend_visual:fixtures
pytest_plugins = ("util.playwright", "testing.frontend_visual.fixtures")

_ASSETS = Runfiles.CreateOrRaise().root() / "ducktape/finance/plaid/link/ui/dist"
_ORIGIN = "https://plaid-link.example.test"
_PLAID_SCRIPT = "https://cdn.plaid.com/link/v2/stable/link-initialize.js"
_LAST_SYNC = "2025-02-01T11:37:15Z"
_LAST_FAILURE = "2025-02-02T10:04:32Z"
_PRODUCTS = ["transactions", "investments", "liabilities"]
# Keep the length and mixed-case shape of real identifiers while using synthetic values.
_ITEM_ID = "v7Q62TnHdN40xaPW5YcVjR8M24UqVf61nDz9s"
_CARD_ID = "sp1hr17dLXj46qn6svwyB4HDKfCBDJaWPaM2g"
_TOKEN_SECRET = f"plaid-{_ITEM_ID.lower()}-access-token"
_LINK = {
    "item_id": _ITEM_ID,
    "institution_id": "ins_example",
    "institution_name": "Example Community Bank",
    "label": "Personal banking",
    "status": "active",
    "products_requested": ["transactions", "liabilities"],
    "products_authorized": ["transactions"],
    "products_billed": ["transactions"],
    "addable_products": ["investments", "liabilities"],
    "transaction_days_requested": 730,
    "observed_transaction_history_days": 509,
    "earliest_transaction_date": "2023-09-12",
    "latest_transaction_date": "2025-02-01",
    "synced_transaction_count": 2936,
    "last_synced_at": _LAST_SYNC,
    "sync_running": False,
    "access_token_secret": _TOKEN_SECRET,
}
_CHECKING = {
    "account_id": "nc1AWbCgM4jjkPkLUyE6ChQx93bpeWfHVg847S",
    "name": "Advantage Checking",
    "official_name": "Example Community Bank Advantage Checking",
    "mask": "1234",
    "type": "depository",
    "subtype": "checking",
    "last_seen_at": "2025-01-26T12:01:30Z",
    "detached_at": "2025-01-27T09:52:37Z",
    "balance_captured_at": "2025-01-26T12:01:30Z",
    "balance_current": "2760.15",
    "balance_available": "2655.00",
    "balance_iso_currency_code": "USD",
    "transaction_count": 1405,
    "investment_transaction_count": 0,
    "earliest_transaction_date": "2023-10-01",
    "latest_transaction_date": "2025-01-24",
}
_CARD = {
    **_CHECKING,
    "account_id": _CARD_ID,
    "name": "Rewards Visa",
    "official_name": "Example Community Bank Rewards Visa",
    "mask": "5678",
    "type": "credit",
    "subtype": "credit card",
    "last_seen_at": _LAST_SYNC,
    "detached_at": None,
    "balance_captured_at": _LAST_SYNC,
    "balance_current": "234.56",
    "balance_available": "3765.44",
    "balance_limit": "4000.00",
    "transaction_count": 1531,
    "latest_transaction_date": "2025-02-01",
}
_RESPONSES = {
    "/api/config": {"transaction_days": 730, "max_transaction_days": 730, "products": _PRODUCTS},
    "/api/links": [_LINK],
    "/api/account-inventory": [
        {
            **_LINK,
            "accounts_observed_at": _LAST_SYNC,
            "last_successful_sync_at": _LAST_SYNC,
            "latest_sync_finished_at": _LAST_FAILURE,
            "latest_sync_status": "failed",
            "accounts": [_CHECKING, _CARD],
        }
    ],
}
_STATIC_ROUTES = {
    "/link": ("index.html", "text/html"),
    "/static/main.css": ("main.css", "text/css"),
    "/static/main.js": ("main.js", "text/javascript"),
}


async def _serve_page(route: Route) -> None:
    url = route.request.url
    if url == _PLAID_SCRIPT:
        # The layout is visible before the user opens Plaid's hosted flow.
        await route.fulfill(content_type="text/javascript", body="")
        return
    assert url.startswith(f"{_ORIGIN}/"), url
    path = urlsplit(url).path
    if path in _STATIC_ROUTES:
        filename, content_type = _STATIC_ROUTES[path]
        await route.fulfill(content_type=content_type, path=_ASSETS / filename)
    else:
        await route.fulfill(json=_RESPONSES[path])


@pytest.mark.parametrize("width", [1280, 900, 390], ids=["desktop", "narrow-window", "phone"])
async def test_plaid_link_page_fits_viewport(
    playwright: Playwright, test_outputs: BoundTestOutputs, width: int
) -> None:
    async with (
        deterministic_browser_context(
            playwright, viewport={"width": width, "height": 900}, frozen_now_ms=FROZEN_NOW_MS
        ) as context,
        open_visual_page(context, test_outputs, title="Plaid Link") as view,
    ):
        await context.route("**/*", _serve_page)
        page = view.page
        await page.goto(f"{_ORIGIN}/link")
        item = page.get_by_role("article", name="Personal banking")
        await expect(item).to_have_count(1)
        await expect(item.get_by_role("button", name="Update link")).to_be_visible()
        await expect(item.get_by_role("region", name="Rewards Visa")).to_be_visible()
        await expect(
            item.get_by_role("region", name="Advantage Checking").get_by_text("Detached", exact=True)
        ).to_be_visible()
        await expect(item.get_by_text("Last failure", exact=True)).to_be_visible()
        await expect(item.get_by_text("Last success", exact=True)).to_be_visible()
        await expect(page.get_by_text(_ITEM_ID, exact=True)).to_have_count(0)
        await view.capture("whole-page", full_page=True)
        overflow = await page.locator("html, main, article, article section").evaluate_all(
            "(elements) => elements.map(el => el.scrollWidth - el.clientWidth)"
        )
        assert all(pixels <= 1 for pixels in overflow), f"Horizontal overflow: {overflow}"


async def test_update_link_completes_with_account_selection(playwright: Playwright) -> None:
    async def serve_flow(route: Route) -> None:
        if route.request.url == _PLAID_SCRIPT:
            await route.fulfill(
                content_type="text/javascript",
                body="""window.Plaid = { create(options) { return { open() {
                    window.finishPlaidForTest = () => options.onSuccess("fixture-public-token", {
                      institution: {name: "Example Community Bank"}
                    });
                }}; }};""",
            )
            return
        path = urlsplit(route.request.url).path
        if path == f"/api/links/{_ITEM_ID}/update-link-token":
            await route.fulfill(json={"link_token": "fixture-link-token", "products": ["transactions"]})
        elif path == f"/api/links/{_ITEM_ID}/complete-update":
            await route.fulfill(json=_LINK)
        else:
            await _serve_page(route)

    async with deterministic_browser_context(
        playwright, viewport={"width": 900, "height": 900}, frozen_now_ms=FROZEN_NOW_MS
    ) as context:
        await context.route("**/*", serve_flow)
        page = await context.new_page()
        await page.goto(f"{_ORIGIN}/link")
        await expect(page.get_by_role("button", name="Repair link")).to_have_count(0)
        await expect(page.get_by_role("button", name="Manage shared accounts")).to_have_count(0)
        async with page.expect_request(f"{_ORIGIN}/api/links/{_ITEM_ID}/update-link-token") as create:
            await page.get_by_role("button", name="Update link").click()
        assert (await create.value).post_data_json == {"reason": "select_accounts"}
        await expect(page.get_by_role("status")).to_have_text(
            "In Plaid, select every account you want to share. Unselected accounts will stop syncing."
        )
        await page.wait_for_function("typeof window.finishPlaidForTest === 'function'")
        async with page.expect_request(f"{_ORIGIN}/api/links/{_ITEM_ID}/complete-update") as complete:
            await page.evaluate("window.finishPlaidForTest()")
        assert (await complete.value).post_data_json == {"products": ["transactions"], "sync": True}
        await expect(page.get_by_role("status")).to_have_text("Updated Example Community Bank.")


async def test_short_identifiers_copy_the_full_values(playwright: Playwright) -> None:
    async with deterministic_browser_context(
        playwright, viewport={"width": 390, "height": 900}, frozen_now_ms=FROZEN_NOW_MS
    ) as context:
        await context.grant_permissions(["clipboard-read", "clipboard-write"], origin=_ORIGIN)
        await context.route("**/*", _serve_page)
        page = await context.new_page()
        await page.goto(f"{_ORIGIN}/link")
        item = page.get_by_role("article", name="Personal banking")
        card = item.get_by_role("region", name="Rewards Visa")
        for scope, label, value in (
            (item, "Item ID", _ITEM_ID),
            (item, "Secret name", _TOKEN_SECRET),
            (card, "Account ID", _CARD_ID),
        ):
            await expect(scope.get_by_text(f"{value[:10]}…", exact=True)).to_be_visible()
            await scope.get_by_role("button", name=f"Copy {label}").click()
            await expect(scope.get_by_role("button", name=f"{label} copied")).to_be_visible()
            assert await page.evaluate("navigator.clipboard.readText()") == value


if __name__ == "__main__":
    pytest_bazel.main()
