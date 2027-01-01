import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual } from "../../../../../testing/frontend_visual/visual_page";
import type {} from "./page_audit.fixture";

vi.setConfig({ testTimeout: 60000 });

const screens = [
  ["home", "Sessions"],
  ["sessions", "Sessions"],
  ["session", null],
  ["environments", "Environments"],
  ["environment", "ready-environment"],
  ["identities", "Identities"],
  ["identity", "referenced-identity"],
  ["volumes", "Volumes"],
  ["actions", "Actions"],
  ["action", "Action details"],
  ["threads", "Authored Threads"],
  ["thread", null],
  ["system", "System"],
  ["consent", "Connect to Agentplane Actions"],
  ["mcp", null],
] as const;

const titleChoices = {
  session: "Linked Sessions prefix",
  environment: "Linked Environments prefix",
  identity: "Linked Identities prefix",
  thread: "Linked Threads prefix",
  action: "Action title in the shell header",
  system: "Shared shell title styling",
  consent: "Consent title in the shell header",
} as const;

for (const [screen, title] of screens) {
  visual("test_page_audit_" + screen, "both", async (page, capture, viewport, diagnostics) => {
    await page.evaluate((screen) => window.titleAudit.mountScreen(screen), screen);
    if (title !== null) await expect(page.getByRole("heading", { name: title, exact: true })).toBeVisible();
    if (screen === "session" || screen === "thread") {
      await expect(page.locator(".agentplane-topbar-title").getByRole("heading", { level: 1 })).toBeVisible();
    }
    if (screen === "identity") await expect(page.getByRole("tab", { name: "Policy sets" })).toBeVisible();
    if (screen === "action") await expect(page.getByText("render the test diagram", { exact: true })).toBeVisible();
    if (screen === "consent") await expect(page.locator('select[name="identity"]')).toBeVisible();
    if (screen === "mcp") {
      const dialog = page.getByRole("dialog", { name: "Settings" });
      await expect(dialog.getByRole("tab", { name: "MCP servers" })).toHaveAttribute("aria-selected", "true");
    }
    diagnostics(
      "layout",
      await page.evaluate(() => {
        const measurement = (selector: string) => {
          const element = document.querySelector(selector);
          if (!element) return null;
          const box = element.getBoundingClientRect();
          const style = getComputedStyle(element);
          return { x: box.x, y: box.y, width: box.width, height: box.height, padding: style.padding };
        };
        const headings = Array.from(document.querySelectorAll("h1,h2,h3,h4,h5,h6,[role=heading]"))
          .filter((element) => element.getClientRects().length !== 0)
          .map((element) => ({
            tag: element.tagName,
            level: element.getAttribute("aria-level"),
            text: element.textContent?.trim(),
          }));
        return {
          headings,
          scrollWidth: document.documentElement.scrollWidth,
          topbar: measurement(".agentplane-topbar"),
          content: measurement(".agentplane-shell-main-content"),
          dialog: measurement("[role=dialog]"),
        };
      })
    );
    if (screen in titleChoices) {
      const label = titleChoices[screen as keyof typeof titleChoices];
      await capture({ checkpoint: "01-before", label: "Before — current devel" });
      await page.evaluate((screen) => window.titleAudit.previewTitle(screen), screen);
      await expect(page.locator(".agentplane-topbar-title").getByRole("heading", { level: 1 })).toBeVisible();
      await capture({ checkpoint: "02-after", label: "After — " + label });
    } else {
      await capture();
    }
    if (screen !== "home") return;
    if (viewport.width <= 560) await page.getByRole("button", { name: "Toggle navigation" }).click();
    await page.getByRole("button", { name: "Settings", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Settings" });
    await expect(dialog.getByRole("tab", { name: "OAuth clients" })).toHaveAttribute("aria-selected", "true");
    await capture({ checkpoint: "settings" });
    await dialog.getByRole("tab", { name: "Notifications" }).click();
    await capture({ checkpoint: "settings_notifications" });
    await dialog.getByRole("tab", { name: "Storage" }).click();
    await expect(dialog.getByRole("heading", { name: "Session history cache" })).toBeVisible();
    await capture({ checkpoint: "settings_storage" });
  });
}
