import { expect } from "playwright/test";
import type { Page, Locator } from "playwright";
import { vi } from "vitest";
import { visual, desktop, mobile, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import type * as Controls from "./mcp_servers_controls";

declare global {
  interface Window {
    mcp: typeof Controls;
  }
}
vi.setConfig({ testTimeout: 60000 });

async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.mcp.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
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
visual("test_mcp_servers_linked_and_expired", "both", async (page, capture) => {
  await mount(page, "/mcp-servers");
  await expect(page.locator("[data-mcp-server]").first()).toBeAttached();
  await inViewport(page.locator('[data-mcp-server="linkage:example_docs"]').getByText("linked", { exact: true }));
  await inViewport(page.locator('[data-mcp-server="linkage:example_cluster"]').getByText("expired", { exact: true }));
  await capture({ target: page.locator("#app") });
});

visual("test_mcp_servers_last_seen", mobile, async (page, capture) => {
  await page.evaluate(() => window.mcp.setFlag("watchStale"));
  await page.evaluate(() => window.mcp.ageOutage(90000));
  await mount(page, "/mcp-servers");
  await expect(page.getByText("Last seen", { exact: false }).first()).toBeVisible();
  const docs = page.locator('[data-mcp-server="linkage:example_docs"]');
  await expect(docs.getByText("linked", { exact: true })).toBeVisible();
  await expect(docs.getByRole("button", { name: "Reconnect" })).toBeDisabled();
  await capture({ target: page.locator("#app") });
});

visual("test_mcp_servers_schema_warning", "both", async (page, capture) => {
  await mount(page, "/mcp-servers");
  const row = page.locator('[data-mcp-server="group:example_notes"]');
  await expect(row.getByText("Some tool arguments are not validated")).toBeVisible();
  await row.scrollIntoViewIfNeeded();
  await capture({ target: row });
});

visual("test_mcp_servers_unknown_linkage_status", desktop, async (page, capture) => {
  await page.evaluate(() => window.mcp.setFlag("unknownMcpStatus"));
  await mount(page, "/mcp-servers");
  const row = page.locator('[data-mcp-server="linkage:example_future"]');
  await expect(row.getByText("OAuth link", { exact: true })).toBeVisible();
  await expect(row.getByText("Connection", { exact: true })).toBeVisible();
  await expect(row.getByText("unknown (91)", { exact: true })).toHaveCount(2);
  await expect(row.getByText("unknown refresh action (91)", { exact: false })).toBeVisible();
  await row.scrollIntoViewIfNeeded();
  await inViewport(row);
  await capture({ target: row, checkpoint: "mcp_unknown_linkage_and_health" });
  const reasonRow = page.locator('[data-mcp-server="group:example_future_reason"]');
  await expect(reasonRow.getByText("unknown (92)", { exact: true })).toBeVisible();
  await reasonRow.scrollIntoViewIfNeeded();
  await inViewport(reasonRow);
  await capture({ target: reasonRow, checkpoint: "mcp_unknown_health_reason" });
});

visual("test_mcp_servers_linkage_and_health_update_while_open", desktop, async (page, capture) => {
  await mount(page, "/mcp-servers");
  const docs = page.locator('[data-mcp-server="linkage:example_docs"]');
  await expect(docs.getByText("linked", { exact: true })).toBeVisible();
  await page.evaluate(() => window.mcp.publishFlag("mcpLinkageChanged"));
  await expect(docs.getByText("expired", { exact: true })).toBeVisible();
  await page.evaluate(() => window.mcp.publishFlag("mcpHealthChanged"));
  await expect(docs.getByText("connect_failed", { exact: true })).toBeVisible();
  await capture({ checkpoint: "mcp_linkage_and_health_live" });
});

const lowerRows = [
  ["linkage:example_pantry", "unlinked"],
  ["linkage:example_calendar", "degraded"],
  ["group:example_notes", "available"],
  ["group:example_mail", "connect_failed"],
] as const;
for (const [id, screen, rows] of [
  ["", desktop, [lowerRows[2], lowerRows[3], lowerRows[1], lowerRows[0]]],
  [
    "_phone[linkage:example-pantry-unlinked-linkage:example-calendar-degraded-mobile]",
    mobile,
    [lowerRows[0], lowerRows[1]],
  ],
  [
    "_phone[group:example-notes-available-group:example-mail-connect-failed-mobile]",
    mobile,
    [lowerRows[2], lowerRows[3]],
  ],
] as const) {
  visual("test_mcp_servers_lower_statuses_mcp_servers" + id, screen, async (page, capture) => {
    await mount(page, "/mcp-servers");
    await expect(page.locator("[data-mcp-server]").first()).toBeAttached();
    for (const [index, [key, state]] of rows.entries()) {
      const label = page.locator(`[data-mcp-server="${key}"]`).getByText(state, { exact: true });
      if (index === 0) await focus(page, label);
      else await inViewport(label);
    }
    await capture({ target: page.locator("#app") });
  });
}
