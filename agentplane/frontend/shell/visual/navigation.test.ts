/// <reference types="node" />
import type {} from "./navigation.fixture";
import { readFileSync } from "node:fs";
import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import {
  appMount,
  visual,
  desktop,
  mobile,
  waitForStable,
  type Capture,
} from "../../../../testing/frontend_visual/visual_page";
import { IDLE_SESSION, RUNNING_SESSION } from "../../sessions/testing/session_ids";

vi.setConfig({ testTimeout: 90000 });
const smallMobile = { ...mobile, width: 360, height: 650 };
const touch = { ...mobile, hasTouch: true };
const readyEnvironment = { name: "ready-environment", uid: "0f9c1d2e-0000-4000-8000-00000000a1b2" };
const mount = appMount((route) => window.navigationVisual.mountApp(route));

async function expectMatchingComposerControls(page: Page) {
  const sizes = [];
  for (const label of ["Drafts", "Interrupt", "Send"] as const) {
    const button = page.getByRole("button", { name: new RegExp(`^${label}\\b`) });
    const box = await button.boundingBox();
    if (!box) throw new Error("Missing box");
    sizes.push(...[Math.round(box.width), Math.round(box.height)]);
  }
  expect(new Set(sizes).size).toEqual(1);
}
async function capturePausedClaudeHarnessPicker(page: Page, capture: Capture, route: string) {
  await page.evaluate(() => window.navigationVisual.modelFlags.set("claudePaused"));
  await mount(page, route);
  await expect(page.locator('[role="option"][data-combobox-disabled]').first()).toBeAttached();
  await page.getByRole("button", { name: "New session", exact: true }).click();
  const harness = page.getByRole("combobox", { name: "Harness" });
  await expect(harness).toHaveValue("Codex");
  await harness.click();
  await expect(page.locator('[role="option"][data-combobox-disabled]')).toBeVisible();
  await capture({ target: page.locator("#app") });
}
async function openPhoneDrawer(page: Page) {
  await mount(page, "/");
  await page.getByRole("button", { name: "Toggle navigation" }).click();
  await expect(page.locator(".agentplane-sidebar-open")).toBeVisible();
  return page;
}
async function openStandaloneReasoning(page: Page) {
  const reasoning = page.locator('[data-session-anchor="20"] .transcript-step-details');
  const summary = reasoning.locator(".ui-disclosure-summary").first();
  await summary.click();
  await expect(summary).toHaveAttribute("aria-expanded", "true");
  await expect(reasoning.locator(".ui-disclosure-panel .ui-markdown")).toBeVisible();
  return reasoning;
}
async function assertPhoneComposerLayout(page: Page) {
  await expect(page.locator(".agentplane-topbar-title .agentplane-session-status-indicator")).toBeVisible();
  const controls = page.locator(".agentplane-composer-controls");
  const buttons = (
    [
      ["Model and effort:", false],
      ["Drafts", false],
      ["Interrupt", true],
      ["Send", true],
    ] as const
  ).map(([name, exact]) => controls.getByRole("button", { name, exact }));
  const centers = [];
  for (const button of buttons) {
    await expect(button).toBeInViewport({ ratio: 1 });
    const box = await button.boundingBox();
    if (!box) throw new Error("Missing box");
    centers.push(box.y + box.height / 2);
  }
  expect(Math.max(...centers) - Math.min(...centers) <= 1).toBeTruthy();
}
async function expectNoticeBadges(page: Page, stale: boolean) {
  const badges = page.getByRole("navigation").locator(".agentplane-sidebar-list-row-notices");
  for (const [state, count] of [
    ["pending", 4],
    ["error", 2],
  ] as const) {
    await expect(badges.and(page.locator(`[data-state="${state}"]`))).toHaveCount(count);
  }
  for (const badge of await badges.all()) {
    await expect(badge).toBeVisible();
    await expect(badge).toHaveCSS("opacity", stale ? "0.5" : "1");
  }
}
async function openPhoneNavigation(page: Page) {
  if (page.viewportSize()! && page.viewportSize()!.width < 600) {
    await page.getByRole("button", { name: "Toggle navigation" }).click();
  }
}

visual("test_storage_settings_preserve_saved_session_totals_on_upgrade", desktop, async (page, capture) => {
  // Chromium's origin-wide estimate varies with unrelated writes; give the site usage a fixed one.
  await page.evaluate(() => {
    navigator.storage.estimate = async () => ({ usage: 1.5 * 2 ** 20, quota: 4 * 2 ** 30 });
  });
  // Seed v1 thread totals before mounting the app triggers the database upgrade.
  await page.evaluate(async () => {
    const { storageBuckets } = navigator as Navigator & {
      storageBuckets: { open(name: string): Promise<{ indexedDB: IDBFactory }> };
    };
    const bucket = await storageBuckets.open("agentplane-history");
    await new Promise<void>((resolve, reject) => {
      const request = bucket.indexedDB.open("agentplane-history-v2", 1);
      request.onupgradeneeded = () => {
        const db = request.result;
        db.createObjectStore("entries", { keyPath: "id" });
        db.createObjectStore("usage", { keyPath: "id" }).createIndex("eviction", "used");
        db.createObjectStore("totals").put({ threads: 2, bytes: 1536 }, "history");
      };
      request.onerror = () => reject(request.error);
      request.onsuccess = () => {
        request.result.close();
        resolve();
      };
    });
  });
  await mount(page, "/environments");
  await page.getByRole("button", { name: "Settings", exact: true }).click();
  await page.getByRole("tab", { name: "Storage", exact: true }).click();
  const storage = page.getByRole("tabpanel", { name: "Storage", exact: true });
  await expect(storage.getByText("2 sessions", { exact: true })).toBeVisible();
  await expect(storage.getByText("1.5 KiB of saved history", { exact: true })).toBeVisible();
  await expect(storage.getByText("1.5 MiB of 4.0 GiB used (estimated)", { exact: true })).toBeVisible();
  await page.evaluate(() => {
    navigator.storage.estimate = async () => ({ usage: 3 * 2 ** 20, quota: 4 * 2 ** 30 });
  });
  await storage.getByRole("button", { name: "Refresh", exact: true }).click();
  await expect(storage.getByText("3.0 MiB of 4.0 GiB used (estimated)", { exact: true })).toBeVisible();
  await capture({ target: page.getByRole("dialog") });
});

visual("test_session_notice_badges", desktop, async (page, capture) => {
  await mount(page, "/");
  await expectNoticeBadges(page, false);
  await capture({ target: page.getByRole("navigation") });
});

visual("test_current_environment_highlight", "both", async (page, capture) => {
  await mount(page, "/environments/ready-environment?tab=status");
  await openPhoneNavigation(page);
  const current = page.locator('.agentplane-sidebar-list-group-link[aria-current="page"]');
  await expect(current.locator(".agentplane-sidebar-list-group-name")).toHaveText("ready-environment");
  const group = current.locator("..");
  await expect(group).toHaveClass(new RegExp("\\bcurrent\\b"));
  const status = group.getByRole("button", { name: "Environment status: Ready" });
  await expect(status.getByRole("img", { name: "Low memory", exact: true })).toBeVisible();
  await expect(status.getByRole("img", { name: "Low disk space", exact: true })).toBeVisible();
  const names = page.locator(".agentplane-sidebar-list-group-name");
  const starts: number[] = await names.evaluateAll((names) => names.map((name) => name.getBoundingClientRect().left));
  expect(starts.length > 1).toBeTruthy();
  expect(Math.max(...starts) - Math.min(...starts) < 1).toBeTruthy();
  await capture({ target: group.locator("..") });
});

visual("test_session_view_recorder_in_sidebar_footer", "both", async (page, capture) => {
  await mount(page, "/sessions/" + IDLE_SESSION);
  await openPhoneNavigation(page);
  const sidebar = page.getByRole("navigation");
  const debug = sidebar.locator(".agentplane-sidebar-footer").getByRole("button", { name: "Session view recorder" });
  await expect(debug).toBeVisible();
  await debug.click();
  await expect(page.getByRole("menuitem", { name: "Start recording" })).toBeVisible();
  await capture({ target: page.locator("#app") });
});

visual("test_session_view_recording_contains_session_scope_layouts", desktop, async (page, capture) => {
  await page.evaluate(() => window.navigationVisual.longStandaloneReasoning());
  await mount(page, "/sessions/" + IDLE_SESSION);
  const history = page.getByRole("region", { name: "Session history", exact: true });
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  await page.getByRole("button", { name: "Session view recorder", exact: true }).click();
  await page.getByRole("menuitem", { name: "Start recording", exact: true }).click();
  await page.locator(".agentplane-sidebar-list-row-name", { hasText: "Running session" }).click();
  await expect(page.getByRole("textbox", { name: "Session name", exact: true })).toHaveValue("Running session");
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  await openStandaloneReasoning(page);
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  expect(await history.evaluate((area) => area.scrollHeight > area.clientHeight && area.scrollTop > 0)).toBeTruthy();
  await page.getByRole("button", { name: "Session view recorder (recording)", exact: true }).click();
  const downloaded = page.waitForEvent("download");
  await page.getByRole("menuitem", { name: "Stop and download recording", exact: true }).click();
  const download = await downloaded;
  expect(download.suggestedFilename().startsWith("agentplane-session-view-recording-")).toBeTruthy();
  const path = await download.path();
  if (!path) throw new Error("Missing path");
  const recording = JSON.parse(readFileSync(path, "utf8")) as {
    version: number;
    layouts: {
      phase: string;
      reason: string;
      layout: {
        scopeId: string;
        viewId: string;
        mountedRows: number;
        viewport: { height: number };
        virtualRows: number;
        plannedRows: number;
      };
    }[];
  };
  expect(recording.version).toEqual(4);
  const layouts = recording.layouts;
  expect(new Set(layouts.map((entry) => entry.layout.scopeId))).toEqual(new Set([IDLE_SESSION, RUNNING_SESSION]));
  expect(new Set(layouts.map((entry) => entry.layout.viewId)).size).toEqual(2);
  expect(layouts.some((entry) => entry.phase === "frame")).toBeTruthy();
  expect(layouts.some((entry) => entry.phase === "virtual-change")).toBeTruthy();
  expect(
    layouts.some((entry) => entry.phase === "scroll-after" && entry.reason === "follow-committed-layout")
  ).toBeTruthy();
  const populated = layouts.filter((entry) => entry.layout.mountedRows).map((entry) => entry.layout);
  expect(populated).toBeTruthy();
  expect(populated.every((layout) => layout.viewport.height > 0)).toBeTruthy();
  expect(populated.some((layout) => layout.virtualRows && layout.plannedRows)).toBeTruthy();
  expect(!JSON.stringify(recording).includes("List the repository files.")).toBeTruthy();
  await expect(page.getByRole("button", { name: "Session view recorder", exact: true })).toBeVisible();
  await capture();
});

visual("test_system_status_page", "both", async (page, capture, viewport) => {
  await page.evaluate((value) => window.navigationVisual.ageOutage(value), 10000);
  await mount(page, "/");
  await openPhoneNavigation(page);
  await page.getByRole("button", { name: "System status" }).click();
  const heading = page.getByRole("heading", { name: "System", exact: true, level: 1 });
  await expect(page.locator(".agentplane-topbar").getByRole("heading", { name: "System", level: 1 })).toBeInViewport();
  await expect(heading).toHaveCount(1);
  const sampler = page.getByRole("region", { name: "Sampler" });
  await expect(sampler).toContainText("1.5 KiB on disk");
  await expect(sampler.getByRole("table", { name: "Sampler background migrations" })).toContainText("running_rewrite");
  await expect(sampler.getByRole("table", { name: "Sampler background migrations" })).toContainText("Finished");
  const history = page.getByRole("region", { name: "History Service" });
  await expect(history.getByRole("table", { name: "History background migrations" })).toContainText("running_backfill");
  await expect(history.getByText("Last seen 10 s ago")).toBeVisible();
  await expect(sampler.getByText(new RegExp("Last seen"))).toHaveCount(0);
  const rows = page.locator(".agentplane-system-status-table > tbody > tr");
  const healthy = rows.filter({ hasText: new RegExp("Sampler") });
  const down = rows.filter({ hasText: new RegExp("History Service") });
  await expect(healthy.getByText("ok", { exact: true })).toBeVisible();
  await expect(down.getByText("down", { exact: true })).toBeVisible();
  await expect(down).toContainText("UNAVAILABLE: connection refused");
  if (viewport.width <= 560) {
    await expect(down).toHaveCSS("display", "grid");
    const table = page.locator(".agentplane-system-status-table");
    expect(await table.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBeTruthy();
    const migration = sampler.getByRole("row").filter({ hasText: "running_rewrite" });
    const position = migration.getByRole("cell", { name: /Position:.*first_cursor/ });
    const count = migration.getByRole("cell", { name: /Rows updated:/ });
    await expect(position).toBeVisible();
    const [rowBox, positionBox, countBox] = await Promise.all(
      [migration, position, count].map((item) => item.boundingBox())
    );
    expect(positionBox!.width).toEqual(rowBox!.width);
    expect(positionBox!.y).toBeGreaterThan(countBox!.y + countBox!.height);
  }
  await capture({ target: page.locator("#app") });
});

visual("test_system_status_waiting", mobile, async (page, capture) => {
  await page.evaluate(() => window.navigationVisual.systemFlags.set("healthChecksWaiting"));
  await page.evaluate((value) => window.navigationVisual.ageOutage(value), 10000);
  await mount(page, "/system");
  await expect(page.getByRole("status", { name: "Waiting for Health checks" })).toContainText(
    "Waiting for Health checks · 10 s"
  );
  await capture({ target: page.locator("#app") });
});

visual("test_new_version_notice", "both", async (page, capture) => {
  await page.evaluate(() => window.navigationVisual.serveNewBuild());
  await mount(page, "/");
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  const notice = page.getByRole("region", { name: "New version" });
  await expect(notice.getByRole("button", { name: "Reload" })).toBeVisible();
  await capture();
});

for (const [id0, screen] of [
  ["small-mobile", smallMobile],
  ["mobile-touch", touch],
] as const) {
  visual("test_mobile_navigation_toggle_same_spot" + "[" + id0 + "]", screen, async (page, capture) => {
    await mount(page, "/");
    const initialUrl = page.url();
    const toggle = page.getByRole("button", { name: "Toggle navigation" });
    const box = await toggle.boundingBox();
    if (!box) throw new Error("Missing box");
    const [x, y] = [box.x + box.width / 2, box.y + box.height / 2];
    await page.mouse.click(x, y);
    const drawer = page.locator(".agentplane-sidebar-open");
    await expect(drawer).toBeVisible();
    const newSession = drawer.getByRole("button", { name: "New session (via Environments)" });
    const newBox = await newSession.boundingBox();
    if (!page.viewportSize()!) throw new Error("Missing page.viewportSize()!");
    if (!newBox) throw new Error("Missing newBox");
    expect(newBox.x > page.viewportSize()!.width / 2).toBeTruthy();
    await capture();
    await page.mouse.click(x, y);
    await expect(drawer).toHaveCount(0);
    expect(page.url()).toEqual(initialUrl);
  });
}

visual("test_mobile_navigation_drawer_sessions_phone_drawer", mobile, async (page, capture) => {
  await openPhoneDrawer(page);
  const drawer = page.locator(".agentplane-sidebar-open");
  const groupNames = drawer.locator("a.agentplane-sidebar-list-group-link .agentplane-sidebar-list-group-name");
  await expect(groupNames.first()).toBeVisible();
  await capture({ target: page.locator("#app") });
});

visual("test_mobile_navigation_drawer_sessions_failed_turn_phone_drawer", mobile, async (page, capture) => {
  await page.evaluate((value) => window.navigationVisual.failedTurn(value), false);
  await openPhoneDrawer(page);
  await expect(page.locator('.agentplane-session-status-indicator[data-status="turn_error"]').first()).toBeVisible();
  await capture({ target: page.locator("#app") });
});

visual("test_mobile_navigation_drawer_sessions_provisioning_phone", mobile, async (page, capture) => {
  await page.evaluate(() => window.navigationVisual.addProvisioningEnvironment());
  await openPhoneDrawer(page);
  await expect(page.locator('.agentplane-sidebar-open a[href="#/environments/test-provisioning"]')).toBeVisible();
  await capture({ target: page.locator("#app") });
});

visual("test_mobile_navigation_drawer_sessions_disconnected_phone", mobile, async (page, capture) => {
  await page.evaluate(() => window.navigationVisual.sessionFlags.set("sessionStreamDropped"));
  await page.evaluate(() => window.navigationVisual.notificationFlags.set("notificationStreamDropped"));
  await page.evaluate((value) => window.navigationVisual.ageOutage(value), 10000);
  await openPhoneDrawer(page);
  await expect(page.locator('[data-connection="degraded"]').first()).toBeVisible();
  await expectNoticeBadges(page, true);
  await capture({ target: page.locator("#app") });
});

visual("test_mobile_drawer_covers_session_controls", mobile, async (page, capture) => {
  await page.evaluate(() => window.navigationVisual.longStandaloneReasoning());
  await mount(page, "/sessions/" + IDLE_SESSION);
  await openStandaloneReasoning(page);
  const history = page.locator("[aria-label='Session history']");
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  await history.evaluate((element) => {
    element.scrollTop = element.scrollHeight / 2;
  });
  await waitForStable(page);
  await page.getByRole("button", { name: "Toggle navigation" }).click();
  const drawer = page.locator(".agentplane-sidebar-open");
  await expect(drawer).toBeVisible();
  expect(
    await page.evaluate(() => {
      const drawer = document.querySelector(".agentplane-sidebar-open");
      const main = document.querySelector(".agentplane-shell-main");
      if (!drawer || !main) return false;
      return (
        getComputedStyle(main).zIndex === "0" &&
        getComputedStyle(drawer).zIndex === "30" &&
        document.elementFromPoint(innerWidth / 2, innerHeight / 2)?.closest(".agentplane-sidebar") === drawer
      );
    })
  ).toBeTruthy();
  await capture({ target: page.locator("#app") });
});

visual("test_mobile_drawer_covers_jump_to_latest", mobile, async (page, capture) => {
  await page.evaluate(() => window.navigationVisual.streamingInterleaved());
  await mount(page, "/sessions/" + RUNNING_SESSION);
  await expect(page.locator("[aria-label='Session history'][data-layout-settled='true']").first()).toBeAttached();
  const history = page.locator("[aria-label='Session history']");
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  await history.locator(".ui-disclosure-summary").filter({ hasText: "32 tool calls" }).first().click();
  await history.hover();
  await page.mouse.wheel(0, -2500);
  const jump = page.getByRole("button", { name: "Jump to latest" });
  await expect(jump).toBeVisible();
  const point = await jump.boundingBox();
  if (!point) throw new Error("Missing point");
  await page.getByRole("button", { name: "Toggle navigation" }).click();
  await expect(page.locator(".agentplane-sidebar-open")).toBeVisible();
  await expectNoticeBadges(page, false);
  expect(
    await page.evaluate((point) => {
      const top = document.elementFromPoint(point.x + point.width / 2, point.y + point.height / 2);
      return top?.closest(".agentplane-sidebar-open") === document.querySelector(".agentplane-sidebar-open");
    }, point)
  ).toBeTruthy();
  await capture();
});

visual("test_disconnected_sessions_tooltip", "both", async (page, capture) => {
  await page.evaluate(() => window.navigationVisual.sessionFlags.set("sessionStreamDropped"));
  await page.evaluate((value) => window.navigationVisual.ageOutage(value), 10000);
  await mount(page, "/");
  const indicator = page.locator('[data-connection][aria-label*="reconnecting"]');
  const spinnerBox = await indicator.boundingBox();
  const actionsBox = await page.locator(".agentplane-topbar-actions").boundingBox();
  if (!spinnerBox) throw new Error("Missing spinnerBox");
  if (!actionsBox) throw new Error("Missing actionsBox");
  expect(spinnerBox.x + spinnerBox.width <= actionsBox.x).toBeTruthy();
  await indicator.focus();
  const tooltip = page.getByText(new RegExp("Sessions: reconnecting since"));
  await expect(tooltip).toBeVisible();
  expect((await tooltip.innerText()).split("the harness dropped this stream").length - 1).toEqual(1);
  await capture();
});

visual("test_paused_claude_in_environment_details", desktop, async (page, capture) => {
  await capturePausedClaudeHarnessPicker(page, capture, "/environments/ready-environment");
});

visual("test_phone_composer_controls_fit", smallMobile, async (page, capture) => {
  await mount(page, "/sessions/" + IDLE_SESSION);
  await assertPhoneComposerLayout(page);
  await expectMatchingComposerControls(page);
  await capture();
});

visual("test_composer_more_menu", "both", async (page, capture) => {
  await mount(page, "/sessions/" + IDLE_SESSION);
  await page.getByRole("button", { name: "More", exact: true }).click();
  await expect(page.getByRole("menuitem", { name: "Debug history" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Session traces Grafana" })).toBeVisible();
  await expect(page.getByRole("menu")).toBeVisible();
  await expect(page.locator('[data-session-anchor="34"]')).toBeAttached();
  await capture();
});

visual("test_session_menu_waits_for_environment_inventory", mobile, async (page, capture) => {
  await page.evaluate(() => window.navigationVisual.modelFlags.set("centralSamplerEnabled"));
  await page.evaluate(() => window.navigationVisual.environmentFlags.set("inventoryWaiting"));
  await page.evaluate(() => window.navigationVisual.ageOutage(1000));
  await page.evaluate((args) => window.navigationVisual.centralSamplerOnEnvironment(...args), [
    IDLE_SESSION,
    readyEnvironment.name,
  ] as const);
  await mount(page, "/sessions/" + IDLE_SESSION);
  await page.getByRole("button", { name: "More", exact: true }).click();
  const menu = page.getByRole("menu");
  await expect(menu.getByRole("status", { name: "Waiting for Environments", exact: true })).toBeVisible();
  await expect(menu.getByRole("link", { name: readyEnvironment.name })).toHaveCount(0);
  await capture({ target: menu });
});

visual("test_long_session_name_environment_label", "both", async (page, capture) => {
  await page.evaluate((args) => window.navigationVisual.nameSession(...args), [
    IDLE_SESSION,
    "Idle session whose long name leaves its Environment no room in a phone topbar",
  ] as const);
  await mount(page, "/sessions/" + IDLE_SESSION);
  const label = page.locator(".agentplane-page-title-details:visible");
  if (page.viewportSize()!.width < 768) {
    await expect(label).toHaveCount(0);
  } else {
    await expect(label).toContainText("ready-environment");
    await expect(label).toBeInViewport();
  }
  await capture({ target: page.locator(".agentplane-topbar"), checkpoint: "topbar" });
  await page.getByRole("button", { name: "More", exact: true }).click();
  await expect(page.getByRole("menu")).toContainText("Environment: ready-environment");
  await expect(page.getByRole("menu")).toContainText("Harness: Claude");
  await capture();
});
