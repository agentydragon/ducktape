import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual } from "../../../../../testing/frontend_visual/visual_page";
import type {} from "./page_audit.fixture";

vi.setConfig({ testTimeout: 60000 });

const screens = [
  ["session", "Sessions", null],
  ["thread", "Authored Threads", null],
  ["environment", "Environments", "ready-environment"],
  ["identity", "Identities", "referenced-identity"],
] as const;

for (const [screen, collection, name] of screens) {
  visual("test_page_audit_" + screen, "both", async (page, capture) => {
    await page.evaluate((screen) => window.titleAudit.mountScreen(screen), screen);
    const header = page.locator(".agentplane-topbar");
    const title = header.getByRole("heading", name === null ? { level: 1 } : { name, level: 1, exact: true });
    await expect(title).toBeVisible();

    await capture({ checkpoint: "01-before-header", target: header, label: "Before — current header" });
    await page.evaluate((screen) => window.titleAudit.previewTitle(screen), screen);
    const bar = header.locator(".agentplane-page-title-bar");
    await expect(bar.locator(":scope > :first-child")).toHaveText(collection);
    await expect(title).toBeVisible();
    await capture({ checkpoint: "02-after-header", target: header, label: "After — collection before the entity" });
  });
}
