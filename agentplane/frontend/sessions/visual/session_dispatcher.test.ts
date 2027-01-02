import { expect } from "playwright/test";
import { vi } from "vitest";
import { appMount, visual, desktop, mobile } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./session_dispatcher.fixture";

vi.setConfig({ testTimeout: 60000 });

const mount = appMount((route) => window.dispatcher.mountApp(route));

visual("test_session_options", "both", async (page, capture) => {
  const id = await page.evaluate(() => window.dispatcher.seedClosedSessionWithoutOptions());
  await mount(page, `/sessions/${id}`);
  await expect(page.getByRole("region", { name: "Session history" })).toBeVisible();
  const header = page.locator(".agentplane-topbar");
  await expect(header.getByRole("textbox", { name: "Session name" })).toHaveValue("Closed Session without options");
  await expect(page.getByRole("button", { name: "Session options", exact: true })).toHaveCount(0);
  const dialog = page.getByRole("dialog", { name: "Session options", exact: true });
  await expect(dialog).toBeHidden();
  await capture({ target: header, checkpoint: "session-header" });

  const more = header.getByRole("button", { name: "More", exact: true });
  const menu = page.getByRole("menu");
  const options = menu.getByRole("menuitem", { name: "Session options", exact: true });
  await more.click();
  await expect(options).toBeVisible();
  await expect(menu.getByRole("link", { name: "referenced-identity", exact: true })).toBeVisible();
  await capture({ target: header, include: menu, checkpoint: "session-options-menu" });
  await options.click();
  await expect(menu).toBeHidden();
  const editor = dialog.getByRole("textbox", { name: "Options (protobuf JSON)" });
  const save = dialog.getByRole("button", { name: "Save options" });
  await expect(editor).toHaveValue("{}");
  await expect(editor).toBeEditable();
  await capture({ target: dialog, checkpoint: "session-options-open" });

  await editor.fill('{"unknownOption":true}');
  await expect(dialog.getByText(/^Invalid Session options:/)).toBeVisible();
  await expect(save).toBeDisabled();
  await capture({ target: dialog, checkpoint: "validation" });
  await editor.fill("{ }");
  await save.click();
  await expect.poll(() => page.evaluate(() => window.dispatcher.savedOptionsCount())).toBe(1);
  await expect(editor).toHaveValue("{}");
  await dialog.getByRole("button", { name: "Close Session options" }).click();
  await expect(dialog).toBeHidden();
});

visual("mock_session_identity_in_sidebar", desktop, async (page, capture) => {
  const id = await page.evaluate(() => window.dispatcher.seedClosedSessionWithoutOptions());
  await mount(page, `/sessions/${id}`);
  const sidebar = page.getByRole("navigation");
  const row = sidebar.locator(".agentplane-sidebar-list-row").filter({ hasText: "Closed Session without options" });
  await expect(row).toBeVisible();
  const more = page.locator(".agentplane-topbar").getByRole("button", { name: "More", exact: true });
  await more.click();
  const link = page.getByRole("menu").getByRole("link", { name: "referenced-identity", exact: true });
  const handle = await link.elementHandle();
  try {
    // Mock only: show the real UID-keyed link on a second line of the selected sidebar row.
    await row.evaluate((element, identityLink) => {
      const detail = document.createElement("span");
      detail.className = "agentplane-sidebar-list-row-detail";
      detail.append(identityLink.cloneNode(true));
      element.querySelector(".agentplane-sidebar-list-row-text")!.append(detail);
    }, handle);
  } finally {
    await handle.dispose();
  }
  await page.keyboard.press("Escape");
  await expect(row.getByRole("link", { name: "referenced-identity", exact: true })).toBeVisible();
  await capture({ checkpoint: "sidebar-identity-proposal", target: row, clearHover: true });
});

visual("test_session_sidebar_context_menu", desktop, async (page, capture) => {
  const id = await page.evaluate(() => window.dispatcher.IDLE_SESSION);
  await mount(page, `/sessions/${id}`);
  const row = page.getByRole("navigation").locator(".agentplane-sidebar-list-row").filter({ hasText: "Idle session" });
  await row.click({ button: "right" });
  const menu = page.getByRole("menu");
  await expect(menu.getByRole("menuitem", { name: "Archive", exact: true })).toBeEnabled();
  await expect(menu.getByRole("menuitem", { name: "Close Session", exact: true })).toBeVisible();
  await capture({ target: menu });
  await page.keyboard.press("Escape");
  await expect(menu).not.toBeVisible();
  await row.press("Shift+F10");
  await menu.getByRole("menuitem", { name: "Delivery history", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "Delivery history" })).toBeVisible();
});

visual("test_session_sidebar_touch_menu", mobile, async (page, capture) => {
  await mount(page, "/");
  await page.getByRole("button", { name: "Toggle navigation" }).click();
  const row = page.getByRole("navigation").locator(".agentplane-sidebar-list-row").filter({ hasText: "Idle session" });
  await expect(row).toBeVisible();
  await page.clock.install();
  const touch = { pointerType: "touch", pointerId: 1, isPrimary: true, clientX: 100, clientY: 160 };
  await row.dispatchEvent("pointerdown", touch);
  await row.dispatchEvent("pointermove", { ...touch, clientY: 195 });
  await page.clock.fastForward(600);
  const menu = page.getByRole("menu");
  await expect(menu).not.toBeVisible();
  await row.dispatchEvent("pointerup", touch);
  await row.dispatchEvent("pointerdown", touch);
  await page.clock.fastForward(600);
  await row.dispatchEvent("pointerup", touch);
  await row.dispatchEvent("click");
  await page.clock.fastForward(250);
  await expect(menu.getByRole("menuitem", { name: "Archive", exact: true })).toBeVisible();
  await expect(row).toBeVisible();
  await capture({ target: menu });
});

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
  await page.getByRole("button", { name: "More", exact: true }).click();
  await expect(page.getByRole("menuitem", { name: "Archive", exact: true })).toBeEnabled();
  await capture({ checkpoint: "archive-before-history" });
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

visual("test_dispatcher_activity_overrides_history", desktop, async (page, capture) => {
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
  await expect(page.getByRole("menuitem", { name: "Archive", exact: true })).toBeEnabled();
  await capture({ checkpoint: "closed-session-menu" });
});

visual("test_archive_from_session_menu", "both", async (page, capture) => {
  const id = await page.evaluate(() => window.dispatcher.IDLE_SESSION);
  await mount(page, `/sessions/${id}`);
  await expect(page.getByRole("region", { name: "Session history" })).toBeVisible();
  await page.getByRole("button", { name: "More", exact: true }).click();
  const archive = page.getByRole("menuitem", { name: "Archive", exact: true });
  await expect(archive).toBeEnabled();
  await capture();
  await archive.click();
  await expect(archive).toBeDisabled(); // The fixture holds ArchiveSession in flight.
});

visual("test_unarchive_from_session_menu", "both", async (page, capture) => {
  const id = await page.evaluate(() => window.dispatcher.ARCHIVED_SESSION);
  await mount(page, `/sessions/${id}`);
  await expect(page.getByText("Session archived.", { exact: false })).toBeVisible();
  await page.getByRole("button", { name: "More", exact: true }).click();
  await expect(page.getByRole("menuitem", { name: "Unarchive", exact: true })).toBeEnabled();
  await capture();
});

visual("test_archive_from_historical_session_menu", desktop, async (page, capture) => {
  const id = await page.evaluate(() => {
    const { DELETED_ENVIRONMENT_SESSION: id, setHistoricalSession } = window.dispatcher;
    setHistoricalSession(id, false);
    return id;
  });
  await mount(page, `/sessions/${id}`);
  await expect(page.getByRole("region", { name: "Session history" })).toBeVisible();
  await page.getByRole("button", { name: "More", exact: true }).click();
  const menu = page.getByRole("menu");
  await expect(menu).toContainText("Historical record · no live Session");
  await expect(menu.getByRole("menuitem", { name: "Archive", exact: true })).toBeEnabled();
  await capture();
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
