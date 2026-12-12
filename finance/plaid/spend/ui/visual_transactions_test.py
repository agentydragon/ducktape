"""Render Spend transaction explanations with synthetic ledger data."""

from __future__ import annotations

from typing import Literal

import pytest
import pytest_bazel
from playwright.async_api import Locator, Page, Route, expect

from finance.plaid.spend.allowance import PeriodId, TransactionPeriodId
from finance.plaid.spend.ui.testing.spend_page import expand_accordion, select_spend_page
from finance.plaid.spend.ui.testing.transactions import project_ledger
from testing.frontend_visual.capture import VisualPage

# pytest_plugins loads these by name; Gazelle cannot see the dependencies.
# gazelle:include_dep //util:playwright
# gazelle:include_dep //finance/plaid/spend/ui/testing:spend_page
pytest_plugins = ("util.playwright", "finance.plaid.spend.ui.testing.spend_page")


_TRANSACTION_VIEWPORTS = [(1280, 960), (390, 844), (320, 720)]


async def _serve_ledger(page: Page, period: TransactionPeriodId, transaction_ids: set[str]) -> None:
    payload = project_ledger(period, transaction_ids=transaction_ids).model_dump_json()
    await page.route(
        f"**/api/v2/transactions?period={period}",
        lambda route: route.fulfill(body=payload, content_type="application/json"),
    )


async def _open_transaction_details(page: Page, rows: Locator, width: int, *, row_count: int = 13) -> Locator:
    await page.get_by_text("Credit cycle", exact=True).click()
    await page.get_by_text("Allowance bridge", exact=True).wait_for()
    if width >= 992:
        original = rows.locator("tbody.transaction-rows").filter(
            has_text="UPS · Example Shipping · Example Marketplace"
        )
        await original.locator("tr[data-transaction-row]").click()
        await expect(rows.locator("tbody tr")).to_have_count(row_count + 1)
    else:
        original = rows.locator(".mantine-Accordion-item").filter(
            has_text="UPS · Example Shipping · Example Marketplace"
        )
        await expand_accordion(original.get_by_role("button", name="UPS", exact=False))
    await original.get_by_text("Required document shipping for a synthetic example.").wait_for()
    await expect(original.get_by_text("UPS · Example Shipping · Example Marketplace", exact=True)).to_have_count(1)
    await expect(original.get_by_text("Counterparties:", exact=False)).to_have_count(0)
    await expect(original.get_by_text("Mandatory · outside allowance", exact=False)).to_have_count(1)
    await expect(original.get_by_text("Card statement: Counted in card cycle", exact=False)).to_be_attached()
    return original


async def _open_plaid_fields(row: Locator) -> Locator:
    control = row.get_by_role("button", name="Plaid source fields")
    await expect(control).to_have_attribute("aria-expanded", "false")
    await expand_accordion(control)
    return row.get_by_role("region", name="Plaid source fields")


async def _expect_shipping_plaid_fields(original: Locator) -> Locator:
    await expect(original.get_by_text("Plaid counterparties", exact=True)).to_be_visible()
    counterparties = original.locator(".cm-content")
    await expect(counterparties).to_contain_text('"confidence_level": "HIGH"')
    await expect(counterparties).to_contain_text('"name": "Example Marketplace"')
    await expect(counterparties).to_contain_text('"logo_url": ""')

    panel = await _open_plaid_fields(original)
    await expect(panel.get_by_text("in major currency units", exact=False)).to_be_visible()
    source = panel.get_by_role("textbox")
    for field in (
        '"amount": "18.50"',
        '"original_description": "EXAMPLE SHIPPING PAYMENT"',
        '"reference_number": "synthetic-reference"',
        '"pending_transaction_id": null',
        '"category": []',
    ):
        await expect(source).to_contain_text(field)
    # CodeMirror only renders the lines near the viewport.
    await source.evaluate('editor => editor.scrollIntoView({block: "end"})')
    await expect(source).to_contain_text('"city": "Example City"')
    await expect(source).to_contain_text('"detailed": "TRANSPORTATION_SHIPPING"')
    return panel


async def _open_pending_empty_plaid_fields(page: Page) -> Locator:
    control = page.get_by_role("button", name="Example Cafe", exact=False)
    await expand_accordion(control)
    pending = page.locator(".mantine-Accordion-item").filter(has=control)
    await expect(pending.get_by_text("Pending", exact=True)).to_be_visible()
    panel = await _open_plaid_fields(pending)
    await expect(panel.locator(".cm-content")).to_contain_text('"amount": null')
    return pending


async def _capture_details(
    page: Page, view: VisualPage, rows: Locator, width: int, *, theme: Literal["light", "dark"]
) -> None:
    # The full-ledger flow checks the filters and expansion geometry. Render just
    # the two transactions whose disclosure contents reviewers need to compare.
    await _serve_ledger(page, PeriodId.CREDIT_CYCLE, {"shipping", "cafe"})
    original = await _open_transaction_details(page, rows, width, row_count=2)
    # Capture the rule before opening the separate, virtualized source editor.
    await expect(original.locator(".cm-content")).to_contain_text('"name": "Example Marketplace"')
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    await view.capture(
        f"transactions-dark-{width}" if theme == "dark" else f"transactions-expanded-{width}",
        label=f"{width}px {theme} rule explanation",
        target=original,
        animations="disabled",
    )
    if theme == "dark":
        panel = await _expect_shipping_plaid_fields(original)
        # Center the editor so CodeMirror renders the top and bottom together.
        source = panel.get_by_role("textbox")
        await source.evaluate('editor => editor.scrollIntoView({block: "center"})')
        await expect(source).to_contain_text('"amount": "18.50"')
        await expect(source).to_contain_text('"detailed": "TRANSPORTATION_SHIPPING"')
        await view.capture(
            "transactions-shipping-plaid-fields",
            label="Populated shipping source fields",
            target=panel,
            animations="disabled",
        )
        assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    if width == 390:
        pending = await _open_pending_empty_plaid_fields(page)
        await view.capture(
            f"transactions-pending-empty-plaid-fields-{theme}",
            label=f"390px {theme} pending transaction with empty Plaid source fields",
            target=pending,
            animations="disabled",
        )


@pytest.mark.asyncio
async def test_retained_classification_with_incomplete_coverage(
    page: Page, view: VisualPage, dashboard_url: str
) -> None:
    async def incomplete_coverage(route: Route) -> None:
        response = await route.fetch()
        payload = await response.json()
        payload["spending"] = {
            "status": "partial",
            "account_issues": [{"account_label": "Example Checking", "reason": "detached"}],
            "recent": payload["spending"]["recent"],
        }
        await route.fulfill(response=response, json=payload)

    await page.route("**/api/v2/transactions*", incomplete_coverage)
    await page.goto(dashboard_url, wait_until="domcontentloaded")
    await select_spend_page(page, "Transactions")
    await expect(page.get_by_text("Incomplete spending account coverage", exact=True)).to_be_visible()
    await expect(
        page.get_by_text("Example Checking is missing from the latest Plaid account list.", exact=True)
    ).to_be_visible()
    await expect(page.get_by_text("RECORDED ALLOWANCE SPEND", exact=True)).to_be_visible()
    await expect(page.get_by_text("1 · $15", exact=True)).to_be_visible()
    await expect(page.get_by_role("table").get_by_text("Document shipping", exact=True)).to_have_count(2)
    await view.capture("transactions-incomplete-coverage", label="Retained transactions with incomplete coverage")


@pytest.mark.asyncio
async def test_copy_transaction_summary(page: Page, dashboard_url: str) -> None:
    await page.goto(dashboard_url, wait_until="domcontentloaded")
    await select_spend_page(page, "Transactions")
    rows = page.get_by_role("table")
    await rows.get_by_text("Example Cafe", exact=True).wait_for()
    await _open_transaction_details(page, rows, 1280)
    await page.evaluate("""() => {
        window.copiedTransaction = '';
        Object.defineProperty(navigator, 'clipboard', {value: {
            writeText: text => { window.copiedTransaction = text; return Promise.resolve(); }
        }, configurable: true});
    }""")
    await rows.get_by_role("button", name="Copy transaction").click()
    await expect(rows.get_by_role("status")).to_have_text("Copied transaction")
    copied = await page.evaluate("window.copiedTransaction")
    assert "Plaid name:" in copied
    assert "Plaid date:" in copied
    assert "Amount:" in copied
    assert "Account:" in copied
    assert "Status:" in copied
    assert "Plaid transaction ID: shipping" in copied
    await page.evaluate("""() => {
        navigator.clipboard.writeText = () => Promise.reject(new Error('Clipboard unavailable'));
    }""")
    await rows.get_by_role("button", name="Copy transaction").click()
    await expect(rows.get_by_role("status")).to_have_text("Could not copy transaction")


@pytest.mark.asyncio
@pytest.mark.parametrize(("width", "height"), _TRANSACTION_VIEWPORTS)
async def test_transaction_explanations_render(
    page: Page, view: VisualPage, dashboard_url: str, width: int, height: int
) -> None:
    await page.set_viewport_size({"width": width, "height": height})
    await page.goto(dashboard_url, wait_until="domcontentloaded")
    await select_spend_page(page, "Transactions")
    rows = page.get_by_role("table") if width >= 992 else page.locator(".mantine-Accordion-root").first
    await rows.get_by_text("Example Cafe", exact=True).wait_for()
    await expect(page.get_by_role("heading", name="Transactions", level=1)).to_have_count(1)
    await expect(rows.get_by_text("Refund held", exact=True)).to_have_count(1)
    await expect(rows.get_by_text("Document shipping", exact=True)).to_have_count(2)
    await expect(rows.get_by_text("Holiday travel", exact=True)).to_have_count(1)
    await expect(rows.get_by_text("Full reversal", exact=True)).to_have_count(2)
    await expect(rows.locator('[data-category-id="travel"]')).to_have_count(1)
    await expect(page.get_by_text("1 · $15", exact=True)).to_have_count(1)
    transfer_flow = page.get_by_role("button", name="Filter transactions to Own-account transfers, USD")
    await expect(transfer_flow.get_by_text("$125.00", exact=True)).to_have_count(2)
    await expect(transfer_flow.get_by_text("2", exact=True)).to_have_count(1)
    tax_flow = page.get_by_role("button", name="Filter transactions to Taxes, USD")
    await expect(tax_flow.get_by_text("$415.00", exact=True)).to_have_count(1)
    await expect(tax_flow.get_by_text("$0.00", exact=True)).to_have_count(1)
    await expect(tax_flow.get_by_text("1 pending", exact=True)).to_have_count(1)
    await expect(rows.get_by_text("Other currency", exact=True)).to_have_count(1)
    await expect(page.get_by_text("can still be real cash flows", exact=False)).to_be_visible()
    if width >= 992:
        await expect(rows.locator("tbody tr")).to_have_count(14)
    await page.get_by_text("Showing 14 of 14", exact=True).wait_for()
    view.errors.assert_none(context="Spend")
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    image = f"transactions-{width}.png"
    await view.capture(image.removesuffix(".png"), label=f"{width}px all rows", full_page=True, animations="disabled")
    await _expect_shipping_plaid_fields(await _open_transaction_details(page, rows, width))
    view.errors.assert_none(context="Spend")
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    await page.get_by_label("Transaction filter").get_by_text("Review", exact=True).click()
    await page.get_by_text("Showing 2 of 13", exact=True).wait_for()
    await expect(rows.get_by_text("UPS", exact=True)).to_have_count(0)
    await expect(rows.get_by_text("EXAMPLE OWN ACCOUNT TRANSFER", exact=True)).to_have_count(0)
    await expect(
        rows.get_by_text("Unverified credit; inspect the earlier purchase before netting it.")
    ).not_to_be_visible()
    view.errors.assert_none(context="Spend")
    review = f"transactions-review-{width}.png"
    await view.capture(
        review.removesuffix(".png"), label=f"{width}px review filter", target=rows, animations="disabled"
    )

    await page.get_by_label("Transaction filter").get_by_text("All", exact=True).click()
    await transfer_flow.click()
    await page.get_by_text("Showing 2 of 13", exact=True).wait_for()
    await expect(rows.get_by_text("EXAMPLE OWN TRANSFER DEBIT", exact=True)).to_have_count(1)
    await expect(rows.get_by_text("EXAMPLE OWN TRANSFER CREDIT", exact=True)).to_have_count(1)
    await expect(rows.get_by_text("EXAMPLE OWN ACCOUNT TRANSFER", exact=True)).to_have_count(0)
    await expect(rows.get_by_text("EXAMPLE OWN ACCOUNT REVERSAL", exact=True)).to_have_count(0)
    await expect(rows.get_by_text("EXAMPLE TAX PAYMENT", exact=True)).to_have_count(0)
    await expect(page.get_by_text("Clear exclusion filter", exact=True)).to_be_visible()
    view.errors.assert_none(context="Spend")
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    await view.capture(
        f"transactions-excluded-flow-selected-{width}",
        label=f"{width}px excluded flow drilldown",
        full_page=True,
        animations="disabled",
    )

    await page.get_by_label("Transaction filter").get_by_text("Allowance effect", exact=True).click()
    await page.get_by_text("Showing 0 of 13", exact=True).wait_for()
    await page.get_by_text("Clear exclusion filter", exact=True).click()
    await page.get_by_text("Showing 3 of 13", exact=True).wait_for()
    await page.get_by_label("Transaction filter").get_by_text("All", exact=True).click()

    await tax_flow.click()
    await page.get_by_text("Showing 1 of 13", exact=True).wait_for()
    await expect(rows.get_by_text("EXAMPLE TAX PAYMENT", exact=True)).to_have_count(1)
    await expect(rows.get_by_text("EXAMPLE TAX PAYMENT CAD", exact=True)).to_have_count(0)
    await page.get_by_label("Transaction filter").get_by_text("Review", exact=True).click()
    await page.get_by_text("Showing 0 of 13", exact=True).wait_for()
    await page.get_by_text("Clear exclusion filter", exact=True).click()
    await page.get_by_text("Showing 2 of 13", exact=True).wait_for()
    await expect(rows.get_by_text("EXAMPLE TAX PAYMENT", exact=True)).to_have_count(0)

    await page.get_by_label("Transaction filter").get_by_text("All", exact=True).click()
    await page.get_by_role("button", name="Filter transactions to Taxes, USD").click()
    await page.get_by_text("Clear exclusion filter", exact=True).wait_for()
    await page.get_by_text("7 days", exact=True).click()
    await page.get_by_text("Showing 12 of 12", exact=True).wait_for()
    await expect(page.get_by_text("Clear exclusion filter", exact=True)).to_have_count(0)
    await expect(rows.get_by_text("EXAMPLE TAX PAYMENT", exact=True)).to_have_count(1)
    view.errors.assert_none(context="Spend")
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    await _capture_details(page, view, rows, width, theme="light")


@pytest.mark.asyncio
async def test_empty_policy_excluded_flows_render(page: Page, view: VisualPage, dashboard_url: str) -> None:
    await page.set_viewport_size({"width": 390, "height": 844})

    await _serve_ledger(page, PeriodId.ROLLING_30D, {"shipping", "cafe"})
    await page.goto(dashboard_url, wait_until="domcontentloaded")
    await select_spend_page(page, "Transactions")
    await page.get_by_text("No policy-excluded flows in this period.", exact=True).wait_for()
    await expect(page.get_by_role("button", name="Filter transactions to Taxes, USD")).to_have_count(0)
    view.errors.assert_none(context="Spend")
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    await view.capture(
        "transactions-excluded-flows-empty-mobile",
        label="390px empty policy-excluded flows panel",
        target=page.locator(".mantine-Paper-root").filter(
            has=page.get_by_role("heading", name="Policy-excluded flows")
        ),
        animations="disabled",
    )


@pytest.mark.asyncio
@pytest.mark.parametrize(("width", "height", "theme"), [(1280, 960, "light"), (390, 844, "light"), (390, 844, "dark")])
async def test_full_reversal_transaction_explanation(
    page: Page, view: VisualPage, dashboard_url: str, width: int, height: int, theme: Literal["light", "dark"]
) -> None:
    await page.emulate_media(color_scheme=theme)
    dark_suffix = "-dark" if theme == "dark" else ""
    await page.set_viewport_size({"width": width, "height": height})
    await _serve_ledger(page, PeriodId.ROLLING_30D, {"reversed-original", "reversal"})
    await page.goto(dashboard_url, wait_until="domcontentloaded")
    await select_spend_page(page, "Transactions")
    rows = page.get_by_role("table") if width >= 992 else page.locator(".mantine-Accordion-root").first

    async def open_transaction(name: str) -> Locator:
        if width >= 992:
            control = page.locator("tr[data-transaction-row]").filter(has_text=name)
            await control.click()
            return rows.locator("tbody").filter(has=control)
        control = page.get_by_role("button", name=name, exact=False)
        await expand_accordion(control)
        return rows.locator(".mantine-Accordion-item").filter(has=control)

    original_details = await open_transaction("EXAMPLE OWN ACCOUNT TRANSFER")
    original = original_details.get_by_label("Full reversal pair example-full-reversal")
    await expect(original).to_be_visible()
    await expect(original.get_by_text("Original debit", exact=True)).to_be_visible()
    await expect(original.get_by_text("Original debit selector:", exact=False)).to_be_visible()
    await expect(original.get_by_text("Reversal credit selector:", exact=False)).to_be_visible()
    await expect(original_details.get_by_text("Classification rule is shown as context", exact=False)).to_be_visible()
    await expect(original_details.get_by_text("Allowance balance effect: $0", exact=False)).to_be_visible()
    panel = await _open_plaid_fields(original_details)
    await expect(panel.locator(".cm-content")).to_contain_text('"amount": null')
    await view.capture(
        f"full-reversal-transaction-explanation-{width}{dark_suffix}",
        label=f"{width}px full reversal explanation",
        target=original_details,
        animations="disabled",
    )

    reversal_details = await open_transaction("EXAMPLE OWN ACCOUNT REVERSAL")
    reversal = reversal_details.get_by_label("Full reversal pair example-full-reversal")
    await expect(reversal).to_be_visible()
    await expect(reversal.get_by_text("Reversal credit", exact=True)).to_be_visible()
    await expect(
        reversal_details.get_by_text("Synthetic rule classification retained as context for the reversal.")
    ).to_be_visible()
    await expect(reversal_details.get_by_text("Allowance balance effect: $0", exact=False)).to_be_visible()
    await view.capture(
        f"full-reversal-credit-explanation-{width}{dark_suffix}",
        label=f"{width}px full reversal credit explanation",
        target=reversal_details,
        animations="disabled",
    )


@pytest.mark.asyncio
async def test_transaction_explanations_dark_theme(page: Page, view: VisualPage, dashboard_url: str) -> None:
    await page.emulate_media(color_scheme="dark")
    await page.set_viewport_size({"width": 390, "height": 844})
    await page.goto(dashboard_url, wait_until="domcontentloaded")
    await select_spend_page(page, "Transactions")
    rows = page.locator(".mantine-Accordion-root").first
    await rows.get_by_text("Example Cafe", exact=True).wait_for()
    await _capture_details(page, view, rows, 390, theme="dark")


if __name__ == "__main__":
    pytest_bazel.main()
