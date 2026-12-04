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

_ASSETS = Runfiles.CreateOrRaise().root() / "ducktape/finance/plaid/link"
_ORIGIN = "https://plaid-link.example.test"
_LAST_SYNC = "2025-02-01T11:37:15Z"
_PRODUCTS = ["transactions", "investments", "liabilities"]
# Keep the length and mixed-case shape of real identifiers while using synthetic values.
_ITEM_ID = "v7Q62TnHdN40xaPW5YcVjR8M24UqVf61nDz9s"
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
    "access_token_secret": f"plaid-{_ITEM_ID.lower()}-access-token",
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
    "earliest_transaction_date": "2023-10-01",
    "latest_transaction_date": "2025-01-24",
}
_CARD = {
    **_CHECKING,
    "account_id": "sp1hr17dLXj46qn6svwyB4HDKfCBDJaWPaM2g",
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
            "latest_sync_finished_at": _LAST_SYNC,
            "latest_sync_status": "succeeded",
            "accounts": [_CHECKING, _CARD],
        }
    ],
}
_STATIC_ROUTES = {
    "/link": ("link.html", "text/html"),
    "/static/link.css": ("link.css", "text/css"),
    "/static/link.js": ("link.js", "text/javascript"),
}


async def _serve_page(route: Route) -> None:
    url = route.request.url
    if url == "https://cdn.plaid.com/link/v2/stable/link-initialize.js":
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
        await expect(page.get_by_role("button", name="Manage shared accounts")).to_be_visible()
        await expect(page.get_by_text("Rewards Visa", exact=False).first).to_be_visible()
        await view.capture("whole-page", full_page=True)
        overflow = await page.locator("html, .table-wrap").evaluate_all(
            "(elements) => elements.map(el => el.scrollWidth - el.clientWidth)"
        )
        assert all(pixels <= 1 for pixels in overflow), f"Horizontal overflow (page, links, inventory): {overflow}"
        action_rows = await page.locator("#links .actions button").evaluate_all(
            "(buttons) => new Set(buttons.map(button => button.offsetTop)).size"
        )
        assert action_rows > 1


if __name__ == "__main__":
    pytest_bazel.main()
