import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { visual, desktop } from "../../../../testing/frontend_visual/visual_page";
import type * as Controls from "./session_dispatcher_controls";

declare global {
  interface Window {
    dispatcher: typeof Controls;
  }
}
vi.setConfig({ testTimeout: 60000 });

async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.dispatcher.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
}

visual("test_dispatcher_sessions_without_history", desktop, async (page, capture) => {
  await page.evaluate(() => {
    window.dispatcher.seedSession("10000000-0000-4000-8000-000000000031", "WAITING");
    window.dispatcher.seedSession("10000000-0000-4000-8000-000000000032", "FAILED");
  });
  await mount(page, "/");
  const target = page.getByRole("navigation");
  for (const text of ["Waiting for placement", "Session materialization failed"])
    await expect(target.getByText(text, { exact: true })).toBeVisible();
  await capture({ target });
});
visual("test_failed_materialization_without_history", desktop, async (page, capture) => {
  const id = "10000000-0000-4000-8000-000000000032";
  await page.evaluate((id) => window.dispatcher.seedSession(id, "FAILED", "invalid model"), id);
  await mount(page, "/sessions/" + id);
  await expect(page.getByRole("alert").filter({ hasText: "invalid model" })).toBeVisible();
  for (const text of ["Environment no longer exists", "Session sync failed"])
    await expect(page.getByText(text)).toHaveCount(0);
  await capture();
});
for (const retained of [false, true]) {
  visual(`test_unknown_materialization[${retained ? "with" : "without"}-history]`, desktop, async (page, capture) => {
    const id = await page.evaluate((retained) => {
      const id = retained ? window.dispatcher.IDLE_SESSION : "10000000-0000-4000-8000-000000000033";
      window.dispatcher.seedSession(id, "UNKNOWN", "reservation outcome unknown");
      return id;
    }, retained);
    await mount(page, "/sessions/" + id);
    await expect(page.getByRole("alert").filter({ hasText: "reservation outcome unknown" })).toBeVisible();
    await expect(page.getByText("Environment no longer exists")).toHaveCount(0);
    if (retained) await expect(page.getByText("I found the project files and the relevant tests.")).toBeVisible();
    await expect(page.getByRole("textbox", { name: "Message" })).toBeEnabled();
    await expect(page.getByRole("button", { name: "Send", exact: true })).toBeDisabled();
    await capture();
  });
}

visual("test_dispatcher_activity_overrides_history_and_blocks_archive", desktop, async (page, capture) => {
  await page.evaluate(() => window.dispatcher.addDispatcherActivityHost());
  await mount(page, "/");
  for (const [name, state, label] of [
    ["Codex host reports a running turn", "running", "Turn running"],
    ["Codex host reports a dormant harness", "stopped", "Harness not attached"],
    ["Codex host restarting", "unknown", /^Session activity unknown/],
  ] as const) {
    const row = page.locator(".agentplane-sidebar-list-row").filter({ has: page.getByText(name, { exact: true }) });
    const mark = row.locator(".agentplane-session-status-indicator").first();
    await expect(mark).toHaveAttribute("data-status", state);
    await expect(mark).toHaveAttribute("aria-label", label);
    if (state === "unknown") await expect(row.getByRole("button").first()).toBeDisabled();
  }
  await capture({ target: page.getByRole("navigation") });
});
visual("test_closed_session_indicator", desktop, async (page, capture) => {
  const id = await page.evaluate(() => {
    const id = window.dispatcher.IDLE_SESSION;
    window.dispatcher.seedSession(id, "ACCEPTED");
    return id;
  });
  await mount(page, "/sessions/" + id);
  const mark = page.locator(".agentplane-topbar-title .agentplane-session-status-indicator");
  await expect(mark).toHaveAttribute("aria-label", "Session closed · Turn running");
  await expect(mark.locator(".agentplane-session-closed-mark")).toBeVisible();
  await expect(mark.locator(".agentplane-sidebar-list-row-notices")).toHaveText("5");
  await capture({ checkpoint: "closed-session-indicator" });
  await page.getByRole("button", { name: "More", exact: true }).click();
  await expect(page.getByRole("menuitem", { name: "Reopen Session" })).toBeVisible();
  await capture({ checkpoint: "closed-session-menu" });
});
visual("test_dispatcher_restart_activity_recovers_from_watch_update", desktop, async (page, capture) => {
  const id = await page.evaluate(() => {
    window.dispatcher.addDispatcherActivityHost();
    return window.dispatcher.CODEX_ACTIVITY_RESTARTING_SESSION;
  });
  await mount(page, "/sessions/" + id);
  const status = page.locator(".agentplane-topbar-title .agentplane-session-status-indicator");
  await expect(status).toHaveAttribute("data-status", "unknown");
  await capture({ checkpoint: "runtime-restart-unknown" });
  await page.evaluate(() => window.dispatcher.recoverHost());
  await expect(status).toHaveAttribute("data-status", "idle");
  await expect(status).toHaveAttribute("aria-label", "Harness attached · ready for input");
  await page.evaluate(() => window.dispatcher.renameHost());
  await expect(page.getByRole("textbox", { name: "Session name", exact: true })).toHaveValue("Codex host recovered");
  await expect(
    page.locator(".agentplane-sidebar-list-row-name").filter({ hasText: "Codex host recovered" })
  ).toBeVisible();
  await capture({ checkpoint: "runtime-restart-recovered" });
});
