import { expect } from "playwright/test";
import type { Page, Locator } from "playwright";
import { vi } from "vitest";
import { visual, desktop, mobile, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import type * as Controls from "./connections_controls";

declare global {
  interface Window {
    connections: typeof Controls;
  }
}
vi.setConfig({ testTimeout: 60000 });

async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.connections.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
}
async function openSettings(page: Page) {
  if (page.viewportSize()!.width < 600) await page.getByRole("button", { name: "Toggle navigation" }).click();
  await page.getByRole("button", { name: "Settings" }).click();
}
async function inViewport(target: Locator) {
  await expect(target).toBeVisible();
  await expect(target).toBeInViewport({ ratio: 1 });
}
async function focus(page: Page, target: Locator) {
  await target.evaluate((el) => el.scrollIntoView({ block: "center", inline: "nearest" }));
  await waitForStable(page);
  await inViewport(target);
}
const BOUND_CONNECTION = "10000000-0000-4000-8000-000000000001";
async function reconnect(page: Page) {
  await mount(page, "/connection-enrollments/test-only-opaque-handle");
  await page.locator('select[name="connection"]').selectOption({ index: 1 });
  await page.locator('select[name="identity"]').selectOption({ value: "operator-assistant" });
  await expect(page.locator("[data-reconnect-review]")).toBeVisible();
}
visual("test_external_caller_grants", "both", async (page, capture) => {
  await mount(page, "/");
  await openSettings(page);
  await page.getByRole("button", { name: "View grants", exact: true }).first().click();
  const grants = page.getByRole("region", { name: "Grants for personal" });
  await expect(grants.getByRole("heading", { name: "Bindings", exact: true })).toBeVisible();
  await expect(grants.getByRole("button", { name: "Revoke", exact: true })).toHaveCount(0);
  const policySet = grants.getByRole("button", { name: "kube-reader" });
  await expect(policySet).toBeVisible();
  await policySet.click();
  const details = page.getByRole("dialog", { name: "Policy set: kube-reader" });
  await expect(details).toBeVisible();
  expect(await details.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  await capture({ target: details });
});

visual("test_connections_settings_modal_connections", "both", async (page, capture) => {
  await mount(page, "/");
  await openSettings(page);
  await expect(page.locator("[data-connection-id]").first()).toBeVisible();
  if (page.viewportSize()!.width < 600) {
    expect(await page.locator(".mantine-Modal-content").evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
    expect(await page.locator(".agentplane-connections").evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
    await expect(page.locator(".agentplane-connection-mobile-label").first()).toBeVisible();
  }
  await capture({ target: page.locator("#app") });
});

visual("test_connection_identity_rebind_confirmation", "both", async (page, capture) => {
  await mount(page, "/");
  await openSettings(page);
  const picker = page.getByRole("combobox", { name: "Identity for Claude desktop" });
  await picker.click();
  await page.getByRole("option", { name: "operator-assistant · UID", exact: false }).click();
  await page.getByRole("button", { name: "Apply" }).click();
  const confirm = page.getByRole("button", { name: "Confirm change" });
  await expect(confirm).toBeVisible();
  await expect(page.getByText("Existing client tokens will act as", { exact: false })).toBeVisible();
  const row = page.locator(`[data-connection-id="${BOUND_CONNECTION}"]`);
  await expect(row.getByRole("button", { name: "Confirm change" })).toBeVisible();
  await expect(row.getByRole("button", { name: "Apply" })).toHaveCount(0);
  if (page.viewportSize()!.width < 600) {
    expect(await page.locator(".mantine-Modal-content").evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
    await confirm.scrollIntoViewIfNeeded();
  }
  await capture();
});

visual("test_connection_unlink_confirmation", "both", async (page, capture) => {
  await mount(page, "/");
  await openSettings(page);
  const row = page.locator(`[data-connection-id="${BOUND_CONNECTION}"]`);
  await row.getByRole("button", { name: "Unlink", exact: true }).click();
  const confirm = row.getByRole("button", { name: "Confirm unlink" });
  await expect(confirm).toBeVisible();
  await expect(row.getByText("Work already claimed will continue", { exact: false })).toBeVisible();
  await expect(row.getByRole("button", { name: "Unlink", exact: true })).toHaveCount(0);
  if (page.viewportSize()!.width < 600) {
    expect(await page.locator(".mantine-Modal-content").evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
    await confirm.scrollIntoViewIfNeeded();
  }
  await capture();
});

visual("test_connection_rename_editing", "both", async (page, capture) => {
  await mount(page, "/");
  await openSettings(page);
  const name = page.locator(`[data-connection-id="${BOUND_CONNECTION}"]`).getByRole("textbox", { name: "Client name" });
  await expect(name).toHaveValue("Claude desktop");
  await name.fill("Name being typed");
  await expect(name).toBeFocused();
  if (page.viewportSize()!.width < 600) {
    expect(await page.locator(".mantine-Modal-content").evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  }
  await capture();
});

visual("test_oauth_clients_update_while_settings_stays_open", desktop, async (page, capture) => {
  await mount(page, "/");
  await openSettings(page);
  const name = page.locator(`[data-connection-id="${BOUND_CONNECTION}"]`).getByRole("textbox", { name: "Client name" });
  await expect(name).toHaveValue("Claude desktop");
  await page.evaluate(() => window.connections.publishFlag("connectionRenamed"));
  await expect(name).toHaveValue("Updated OAuth client");
  await capture({ checkpoint: "oauth_clients_live_rename" });
});

visual("test_consent_reconnect_warning_desktop", desktop, async (page, capture) => {
  await reconnect(page);
  await inViewport(page.locator("[data-reconnect-review]").getByText("Replace authorization", { exact: false }));
  await capture({ target: page.locator("#app") });
});

visual("test_consent_reconnect_warning_phone", mobile, async (page, capture) => {
  await reconnect(page);
  await inViewport(page.locator("[data-reconnect-review]").getByText("Replace authorization", { exact: false }));
  await inViewport(page.getByText(/I confirm replacing this Connection/));
  await capture({ target: page.locator("#app") });
});

visual("test_consent_reconnect_decision_phone", mobile, async (page, capture) => {
  await reconnect(page);
  const authorize = page.getByRole("button", { name: "Authorize" });
  await focus(page, authorize);
  await inViewport(page.getByRole("button", { name: "Deny" }));
  await expect(authorize).toBeDisabled();
  await capture({ target: page.locator("#app") });
});

visual("test_consent", "both", async (page, capture) => {
  await mount(page, "/connection-enrollments/test-only-opaque-handle");
  await expect(page.locator('select[name="identity"]')).toBeVisible();
  await capture({ target: page.locator("#app") });
});
