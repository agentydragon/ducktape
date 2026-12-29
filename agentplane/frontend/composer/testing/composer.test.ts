import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { visual } from "../../../../testing/frontend_visual/visual_page";
import { IDLE_SESSION, RUNNING_SESSION } from "../../sessions/testing/session_ids";
import type * as fixtures from "../../testing/app_fixtures";

declare global {
  interface Window {
    composerVisual: typeof fixtures;
  }
}
vi.setConfig({ testTimeout: 90000 });

async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.composerVisual.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
}
visual("test_composer_drafts", "touch", async (page, capture, viewport) => {
  await page.evaluate(() => window.composerVisual.autosuspendCountdown());
  await mount(page, "/sessions/" + IDLE_SESSION);
  const composer = page.getByRole("textbox", { name: "Message", exact: true });
  const drafts = page.getByRole("button", { name: new RegExp("^Drafts") });
  const settings = page.getByRole("button", { name: new RegExp("^Model and effort: Harness Claude Model") });
  if (viewport.hasTouch) {
    await expect(settings).toBeEnabled();
    await expect(page.getByRole("combobox", { name: "Model", exact: true })).toHaveCount(0);
  } else {
    await expect(page.getByRole("combobox", { name: "Model", exact: true })).toBeEnabled();
  }
  const pencils = page.getByRole("img", { name: "Unsent draft", exact: true });
  await composer.fill("Compare the rollout plans, including a restart mid-deploy.");
  await expect(pencils).toHaveCount(0);
  await expect(drafts).toHaveAccessibleName(new RegExp("^Drafts(?::|$)"));
  await drafts.click();
  await expect(page.getByRole("menuitem", { name: new RegExp("Compare the rollout plans.*Open here") })).toBeVisible();
  await page.getByRole("menuitem", { name: "+ New draft" }).click();
  await composer.fill("Check the staging logs before we merge.");
  await expect(pencils.first()).toBeVisible();
  await expect(drafts).toHaveAccessibleName("Drafts (1)");
  const count = drafts.locator(".mantine-Indicator-indicator").filter({ hasText: "1" });
  await expect(count).toBeVisible();
  expect(
    await count.evaluate((badge) => {
      const bounds = badge.getBoundingClientRect();
      for (let parent = badge.parentElement; parent; parent = parent.parentElement) {
        const style = getComputedStyle(parent);
        const box = parent.getBoundingClientRect();
        if (style.overflowX !== "visible" && (bounds.left < box.left || bounds.right > box.right)) return false;
        if (style.overflowY !== "visible" && (bounds.top < box.top || bounds.bottom > box.bottom)) return false;
      }
      return true;
    })
  ).toBeTruthy();
  const syncedBox = await drafts.boundingBox();
  if (!syncedBox) throw new Error("Missing syncedBox");
  await capture({ checkpoint: "composer" });
  if (viewport.hasTouch) {
    const send = page.getByRole("button", { name: "Send", exact: true });
    for (const control of [settings, drafts, send] as const) {
      await expect(control).toBeInViewport({ ratio: 1 });
    }
    const bounds = await Promise.all([settings, drafts, send].map(async (control) => await control.boundingBox()));
    const field = await composer.boundingBox();
    if (!field) throw new Error("Missing field");
    expect(bounds.every(Boolean)).toBe(true);
    const centers = bounds.filter((box) => box !== null).map((box) => box.y + box.height / 2);
    expect(Math.max(...centers) - Math.min(...centers) <= 1).toBeTruthy();
    expect(centers.every((center) => center > field.y + field.height)).toBeTruthy();
    await settings.tap();
    const dialog = page.getByRole("dialog", { name: "Model and effort" });
    await expect(dialog.getByRole("combobox", { name: "Model", exact: true })).toHaveValue("Harness Claude Model");
    const effort = dialog.getByRole("combobox", { name: "Reasoning effort", exact: true });
    await expect(effort).toBeEnabled();
    await capture({ checkpoint: "model_and_effort" });
    await effort.tap();
    await expect(page.getByRole("option", { name: "low", exact: true })).toBeInViewport({ ratio: 1 });
    const high = page.getByRole("option", { name: "high", exact: true });
    await expect(high).toBeInViewport({ ratio: 1 });
    await capture({ checkpoint: "effort_options" });
    await dialog.getByRole("button", { name: "Close model settings" }).tap();
    await expect(composer).toHaveValue("Check the staging logs before we merge.");
  }
  await drafts.click();
  await expect(page.getByRole("menuitem", { name: new RegExp("Check the staging logs.*Open here") })).toBeVisible();
  await capture({ checkpoint: "picker" });
  await page.getByRole("menuitem", { name: new RegExp("Compare the rollout") }).click();
  await expect(composer).toHaveValue("Compare the rollout plans, including a restart mid-deploy.");
  const syncedEditor = await composer.boundingBox();
  if (!syncedEditor) throw new Error("Missing syncedEditor");
  const offlineStatus = "Draft sync unavailable · Saved on this device · waiting to sync";
  await page.evaluate("Object.defineProperty(navigator, 'onLine', {value: false, configurable: true})");
  try {
    await composer.fill("Preserve this offline edit to the rollout draft.");
    await expect(drafts).toHaveAccessibleName(`Drafts (1): ${offlineStatus}`);
    await expect(drafts).toHaveAttribute("title", offlineStatus);
    const pendingBox = await drafts.boundingBox();
    if (!pendingBox) throw new Error("Missing pendingBox");
    expect(pendingBox.width).toEqual(syncedBox.width);
    const offlineEditor = await composer.boundingBox();
    if (!offlineEditor) throw new Error("Missing offlineEditor");
    expect(Math.abs(offlineEditor.y - syncedEditor.y)).toBeLessThanOrEqual(1);
    await capture({ checkpoint: "offline" });
    await drafts.click();
    await expect(page.getByRole("menu").getByText(offlineStatus, { exact: true })).toBeVisible();
    await capture({ checkpoint: "offline_menu" });
    await page.keyboard.press("Escape");
    await composer.press("Control+A");
    await composer.press("Backspace");
    await expect(composer).toHaveValue("");
    await expect(page.getByText("Draft discarded", { exact: true })).toHaveCount(0);
    await expect(drafts).toHaveAccessibleName(`Drafts (1): ${offlineStatus}`);
    await capture({ checkpoint: "cleared" });
    await composer.press("Control+Z");
    await expect(composer).toHaveValue("Preserve this offline edit to the rollout draft.");
  } finally {
    await page.evaluate("delete navigator.onLine; window.dispatchEvent(new Event('online'))");
  }
  await expect(drafts).toHaveAccessibleName("Drafts (1)");
  await mount(page, "/sessions/" + RUNNING_SESSION);
  await expect(composer).toHaveValue("");
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(composer).toHaveValue("Preserve this offline edit to the rollout draft.");
  await expect(drafts).toHaveAccessibleName("Drafts (1)");
});

visual("test_composer_autosuspend_countdown", "both", async (page, capture) => {
  await page.evaluate(() => window.composerVisual.autosuspendCountdown());
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator("[aria-label='Session history'][data-layout-settled='true']").first()).toBeAttached();
  const autosuspend = page.locator(
    ".agentplane-composer-autosuspend:visible, .agentplane-session-tail-autosuspend:visible"
  );
  const activity = page.locator(
    ".agentplane-composer-model-activity:visible, .agentplane-session-tail-model-activity:visible"
  );
  await expect(autosuspend).toBeVisible();
  await expect(autosuspend).toHaveText("Environment autosuspends in ~12m");
  await expect(activity).toBeVisible();
  await expect(activity).toContainText("Model activity: 13 min ago · Idle");
  await capture();
});

visual("test_composer_autosuspend_busy", "both", async (page, capture) => {
  await page.evaluate(() => window.composerVisual.autosuspendBusy());
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator("[aria-label='Session history'][data-layout-settled='true']").first()).toBeAttached();
  const hint = page.locator(".agentplane-composer-autosuspend:visible, .agentplane-session-tail-autosuspend:visible");
  await expect(hint).toHaveText("Environment in active use by Session running a turn · Details");
  await expect(hint.getByRole("link", { name: "Session running a turn" })).toHaveAttribute(
    "href",
    `#/sessions/${RUNNING_SESSION}`
  );
  await capture();
  await hint.getByRole("button", { name: "Show autosuspend blockers" }).click();
  const details = page.getByRole("dialog", { name: "Show autosuspend blockers" });
  await expect(details).toBeVisible();
  await expect(details.getByRole("link", { name: "Session running a turn", exact: true })).toBeVisible();
  await expect(details.getByRole("link", { name: "Session running setup", exact: true })).toBeVisible();
  await expect(details).toContainText("Command being admitted");
  await capture({ checkpoint: "blockers" });
});

visual("test_composer_autosuspend_starting", "both", async (page, capture) => {
  await page.evaluate(() => window.composerVisual.autosuspendStarting());
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator("[aria-label='Session history'][data-layout-settled='true']").first()).toBeAttached();
  const hint = page.locator(".agentplane-composer-autosuspend:visible, .agentplane-session-tail-autosuspend:visible");
  await expect(hint).toHaveText("Autosuspend waiting: Environment starting");
  await expect(page.getByText("Continue when the Environment is ready.", { exact: true })).toBeVisible();
  await capture();
});
