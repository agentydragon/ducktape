import type { Locator, Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";

import { visual, type Viewport } from "../../../../testing/frontend_visual/visual_page";
import type { TransactionPeriodId } from "../types";
import { desktop, expectFitsWidth, narrowPhone, openDisclosure, phone } from "./page_checks";
import type {} from "./transactions.fixture";
import { ledger } from "./transactions_data";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

const text = (scope: Page | Locator, value: string) => scope.getByText(value, { exact: true });

/** Mounts a ledger and returns its rows: a table on desktop, an accordion on phones. */
async function openLedger(
  page: Page,
  scenario: Parameters<typeof ledger>[0],
  period: TransactionPeriodId = "rolling_30d"
): Promise<Locator> {
  await page.evaluate(([ledger, period]) => window.transactions.mountTransactions(ledger, period), [
    ledger(scenario),
    period,
  ] as const);
  const rows = isWide(page) ? page.getByRole("table") : page.locator(".mantine-Accordion-root").first();
  await expect(rows).toBeVisible();
  return rows;
}
const isWide = (page: Page) => page.viewportSize()!.width >= 992;

/** Opens the row named `name` and returns the row with its details. */
async function openRow(page: Page, rows: Locator, name: string): Promise<Locator> {
  if (isWide(page)) {
    const row = page.locator("tr[data-transaction-row]").filter({ hasText: name });
    await row.click();
    return rows.locator("tbody").filter({ has: row });
  }
  const control = page.getByRole("button", { name });
  await openDisclosure(control);
  return rows.locator(".mantine-Accordion-item").filter({ has: control });
}

async function openShipping(page: Page, rows: Locator): Promise<Locator> {
  const shipping = await openRow(page, rows, "UPS");
  await expect(shipping.getByText("Required document shipping for a synthetic example.")).toBeVisible();
  await expect(text(shipping, "UPS · Example Shipping · Example Marketplace")).toHaveCount(1);
  await expect(shipping.getByText("Counterparties:")).toHaveCount(0);
  await expect(shipping.getByText("Mandatory · outside allowance")).toHaveCount(1);
  await expect(shipping.getByText("Card statement: Counted in card cycle")).toBeAttached();
  return shipping;
}

async function openPlaidFields(row: Locator): Promise<Locator> {
  const control = row.getByRole("button", { name: "Plaid source fields" });
  await expect(control).toHaveAttribute("aria-expanded", "false");
  await openDisclosure(control);
  return row.getByRole("region", { name: "Plaid source fields" });
}

// CodeMirror renders only the lines near the viewport.
const scrollEditor = (editor: Locator, block: ScrollLogicalPosition) =>
  editor.evaluate((element, block) => element.scrollIntoView({ block }), block);

async function expectShippingPlaidFields(shipping: Locator): Promise<Locator> {
  await expect(text(shipping, "Plaid counterparties")).toBeVisible();
  const counterparties = shipping.locator(".cm-content");
  await expect(counterparties).toContainText('"confidence_level": "HIGH"');
  await expect(counterparties).toContainText('"name": "Example Marketplace"');
  await expect(counterparties).toContainText('"logo_url": ""');

  const panel = await openPlaidFields(shipping);
  await expect(panel.getByText("in major currency units")).toBeVisible();
  const source = panel.getByRole("textbox");
  for (const field of [
    '"amount": "18.50"',
    '"original_description": "EXAMPLE SHIPPING PAYMENT"',
    '"reference_number": "synthetic-reference"',
    '"pending_transaction_id": null',
    '"category": []',
  ]) {
    await expect(source).toContainText(field);
  }
  await scrollEditor(source, "end");
  await expect(source).toContainText('"city": "Example City"');
  await expect(source).toContainText('"detailed": "TRANSPORTATION_SHIPPING"');
  return panel;
}

for (const viewport of [desktop, phone, narrowPhone]) {
  const { width } = viewport;

  visual(`transactions-${width}`, viewport, async (page, capture) => {
    const app = page.locator("#app");
    const rows = await openLedger(page, "all");
    const filter = page.getByLabel("Transaction filter");
    const clearExclusion = text(page, "Clear exclusion filter");
    const showing = (shown: number, total: number) => expect(text(page, `Showing ${shown} of ${total}`)).toBeVisible();

    await expect(text(rows, "Refund held")).toHaveCount(1);
    await expect(text(rows, "Document shipping")).toHaveCount(2);
    await expect(text(rows, "Holiday travel")).toHaveCount(1);
    await expect(text(rows, "Full reversal")).toHaveCount(2);
    await expect(rows.locator('[data-category-id="travel"]')).toHaveCount(1);
    await expect(text(page, "1 · $15")).toHaveCount(1);
    const transfers = page.getByRole("button", { name: "Filter transactions to Own-account transfers, USD" });
    await expect(text(transfers, "$125.00")).toHaveCount(2);
    await expect(text(transfers, "2")).toHaveCount(1);
    const taxes = page.getByRole("button", { name: "Filter transactions to Taxes, USD" });
    await expect(text(taxes, "$415.00")).toHaveCount(1);
    await expect(text(taxes, "$0.00")).toHaveCount(1);
    await expect(text(taxes, "1 pending")).toHaveCount(1);
    await expect(text(rows, "Other currency")).toHaveCount(1);
    await expect(page.getByText("can still be real cash flows")).toBeVisible();
    if (isWide(page)) await expect(rows.locator("tbody tr")).toHaveCount(14);
    await showing(14, 14);
    await expectFitsWidth(page);
    await capture({ label: `${width}px all rows`, target: app });

    await text(page, "Credit cycle").click();
    await expect(text(page, "Allowance bridge")).toBeVisible();
    const shipping = await openShipping(page, rows);
    if (isWide(page)) await expect(rows.locator("tbody tr")).toHaveCount(14);
    await expectShippingPlaidFields(shipping);
    await expectFitsWidth(page);

    await text(filter, "Review").click();
    await showing(2, 13);
    await expect(text(rows, "UPS")).toHaveCount(0);
    await expect(text(rows, "EXAMPLE OWN ACCOUNT TRANSFER")).toHaveCount(0);
    await expect(
      rows.getByText("Unverified credit; inspect the earlier purchase before netting it.")
    ).not.toBeVisible();
    await capture({ checkpoint: "review", label: `${width}px review filter`, target: rows });

    await text(filter, "All").click();
    await transfers.click();
    await showing(2, 13);
    await expect(text(rows, "EXAMPLE OWN TRANSFER DEBIT")).toHaveCount(1);
    await expect(text(rows, "EXAMPLE OWN TRANSFER CREDIT")).toHaveCount(1);
    await expect(text(rows, "EXAMPLE OWN ACCOUNT TRANSFER")).toHaveCount(0);
    await expect(text(rows, "EXAMPLE OWN ACCOUNT REVERSAL")).toHaveCount(0);
    await expect(text(rows, "EXAMPLE TAX PAYMENT")).toHaveCount(0);
    await expect(clearExclusion).toBeVisible();
    await expectFitsWidth(page);
    await capture({ checkpoint: "excluded-flow", label: `${width}px excluded flow drilldown`, target: app });

    await text(filter, "Allowance effect").click();
    await showing(0, 13);
    await clearExclusion.click();
    await showing(3, 13);
    await text(filter, "All").click();

    await taxes.click();
    await showing(1, 13);
    await expect(text(rows, "EXAMPLE TAX PAYMENT")).toHaveCount(1);
    await expect(text(rows, "EXAMPLE TAX PAYMENT CAD")).toHaveCount(0);
    await text(filter, "Review").click();
    await showing(0, 13);
    await clearExclusion.click();
    await showing(2, 13);
    await expect(text(rows, "EXAMPLE TAX PAYMENT")).toHaveCount(0);

    // Changing the period clears the exclusion filter.
    await text(filter, "All").click();
    await taxes.click();
    await expect(clearExclusion).toBeVisible();
    await text(page, "7 days").click();
    await showing(12, 12);
    await expect(clearExclusion).toHaveCount(0);
    await expect(text(rows, "EXAMPLE TAX PAYMENT")).toHaveCount(1);
    await expectFitsWidth(page);
  });
}

// Two transactions are enough to show what each disclosure contains.
const disclosures: [string, Viewport][] = [
  ["transactions-expanded-1280", desktop],
  ["transactions-expanded-390", phone],
  ["transactions-expanded-320", narrowPhone],
  ["transactions-dark-390", { ...phone, colorScheme: "dark" }],
];
for (const [name, viewport] of disclosures) {
  const { width, colorScheme: theme = "light" } = viewport;

  visual(name, viewport, async (page, capture) => {
    const rows = await openLedger(page, "shipping_and_cafe", "credit_cycle");
    const shipping = await openShipping(page, rows);
    await expect(shipping.locator(".cm-content")).toContainText('"name": "Example Marketplace"');
    await expectFitsWidth(page);
    await capture({ label: `${width}px ${theme} rule explanation`, target: shipping });
    if (theme === "dark") {
      const panel = await expectShippingPlaidFields(shipping);
      // Center the editor so CodeMirror renders the top and bottom together.
      const source = panel.getByRole("textbox");
      await scrollEditor(source, "center");
      await expect(source).toContainText('"amount": "18.50"');
      await expect(source).toContainText('"detailed": "TRANSPORTATION_SHIPPING"');
      await capture({ checkpoint: "plaid-fields", label: "Populated shipping source fields", target: panel });
      await expectFitsWidth(page);
    }
    if (width === phone.width) {
      const pending = await openRow(page, rows, "Example Cafe");
      await expect(text(pending, "Pending")).toBeVisible();
      const panel = await openPlaidFields(pending);
      await expect(panel.locator(".cm-content")).toContainText('"amount": null');
      await capture({
        checkpoint: "pending-empty-plaid-fields",
        label: `390px ${theme} pending transaction with empty Plaid source fields`,
        target: pending,
      });
    }
  });
}

for (const [suffix, viewport] of [
  ["1280", desktop],
  ["390", phone],
  ["390-dark", { ...phone, colorScheme: "dark" }],
] as const) {
  visual(`full-reversal-explanation-${suffix}`, viewport, async (page, capture) => {
    const rows = await openLedger(page, "full_reversal");
    const debit = await openRow(page, rows, "EXAMPLE OWN ACCOUNT TRANSFER");
    const debitPair = debit.getByLabel("Full reversal pair example-full-reversal");
    await expect(text(debitPair, "Original debit")).toBeVisible();
    await expect(debitPair.getByText("Original debit selector:")).toBeVisible();
    await expect(debitPair.getByText("Reversal credit selector:")).toBeVisible();
    await expect(debit.getByText("Classification rule is shown as context")).toBeVisible();
    await expect(debit.getByText("Allowance balance effect: $0")).toBeVisible();
    const panel = await openPlaidFields(debit);
    await expect(panel.locator(".cm-content")).toContainText('"amount": null');
    await capture({ checkpoint: "debit", label: `${viewport.width}px full reversal explanation`, target: debit });

    const credit = await openRow(page, rows, "EXAMPLE OWN ACCOUNT REVERSAL");
    await expect(text(credit.getByLabel("Full reversal pair example-full-reversal"), "Reversal credit")).toBeVisible();
    await expect(credit.getByText("Synthetic rule classification retained as context for the reversal.")).toBeVisible();
    await expect(credit.getByText("Allowance balance effect: $0")).toBeVisible();
    await capture({
      checkpoint: "credit",
      label: `${viewport.width}px full reversal credit explanation`,
      target: credit,
    });
  });
}

visual("transactions-excluded-flows-empty-mobile", phone, async (page, capture) => {
  await openLedger(page, "shipping_and_cafe");
  await expect(text(page, "No policy-excluded flows in this period.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Filter transactions to Taxes, USD" })).toHaveCount(0);
  await expectFitsWidth(page);
  await capture({
    label: "390px empty policy-excluded flows panel",
    target: page
      .locator(".mantine-Paper-root")
      .filter({ has: page.getByRole("heading", { name: "Policy-excluded flows" }) }),
  });
});

visual("transactions-incomplete-coverage", desktop, async (page, capture) => {
  const rows = await openLedger(page, "incomplete_coverage");
  await expect(text(page, "Incomplete spending account coverage")).toBeVisible();
  await expect(text(page, "Example Checking is missing from the latest Plaid account list.")).toBeVisible();
  await expect(text(page, "RECORDED ALLOWANCE SPEND")).toBeVisible();
  await expect(text(page, "1 · $15")).toBeVisible();
  await expect(text(rows, "Document shipping")).toHaveCount(2);
  await capture({ label: "Retained transactions with incomplete coverage", target: page.locator("#app") });
});

visual("transactions-copy-summary", desktop, async (page) => {
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  const rows = await openLedger(page, "shipping_and_cafe");
  await openShipping(page, rows);
  const copy = rows.getByRole("button", { name: "Copy transaction" });
  await copy.click();
  await expect(rows.getByRole("status")).toHaveText("Copied transaction");
  const copied = await page.evaluate(() => navigator.clipboard.readText());
  for (const label of ["Plaid name:", "Plaid date:", "Amount:", "Account:", "Status:"]) expect(copied).toContain(label);
  expect(copied).toContain("Plaid transaction ID: shipping");
  await page.evaluate(() => {
    navigator.clipboard.writeText = () => Promise.reject(new Error("Clipboard unavailable"));
  });
  await copy.click();
  await expect(rows.getByRole("status")).toHaveText("Could not copy transaction");
});
