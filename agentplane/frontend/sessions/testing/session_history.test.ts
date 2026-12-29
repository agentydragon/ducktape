import { expect } from "playwright/test";
import type { Page, Locator } from "playwright";
import { vi } from "vitest";
import { visual, desktop, mobile, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import { IDLE_SESSION, RUNNING_SESSION, UNNAMED_STOPPED_SESSION } from "./session_ids";
import type * as fixtures from "../../testing/app_fixtures";

declare global {
  interface Window {
    startSwitchProbe(): () => Record<string, number>[];
    sessionHistoryVisual: typeof fixtures;
  }
}
vi.setConfig({ testTimeout: 90000 });
async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.sessionHistoryVisual.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
}
async function expandToolSteps(page: Page) {
  const steps = page.locator(".transcript-step-details");
  await expect(steps.first()).toBeVisible();
  await expect(steps.locator('[aria-busy="true"]')).toHaveCount(0);
  await expect(page.locator("[aria-label='Session history'][data-layout-settled='true']")).toBeAttached();
  const toolSteps = findToolSteps(page);
  const count = await toolSteps.count();
  expect(count > 0).toBeTruthy();
  for (const index of Array.from({ length: count }, (_, index) => index)) {
    const control = toolSteps.nth(index).locator(".ui-disclosure-summary").first();
    if ((await control.getAttribute("aria-expanded")) === "false") {
      await control.click();
    }
  }
  await expect(page.locator(".transcript-step-details .ui-code-block .cm-content").first()).toBeAttached();
  await waitForStable(page);
}
async function openRun(page: Page) {
  const run = page
    .locator(".ui-disclosure-summary[aria-expanded='false']")
    .filter({ hasText: new RegExp("tool call", "i") })
    .first();
  await run.click();
  await expect(page.locator(".transcript-step-details").first()).toBeVisible();
}
async function recoveryTools(page: Page) {
  await page.evaluate((value) => window.sessionHistoryVisual.recovery(value), "tools" as const);
  await mount(page, "/sessions/" + IDLE_SESSION);
  await openRun(page);
  await openDiscardedRecovery(page);
  await expandToolSteps(page);
  const tools = findToolSteps(page);
  await expect(tools).toHaveCount(3);
  await expect(page.getByText("Succeeded, then discarded from context", { exact: true })).toBeVisible();
  await expect(tools.locator(".ui-disclosure-summary[aria-expanded='false']")).toHaveCount(0);
  await expect(page.getByRole("region", { name: "Session history" })).toHaveAttribute("data-layout-settled", "true");
  await page.mouse.move(0, 0);
  return page;
}
async function openDiscardedRecovery(page: Page) {
  const discarded = page.locator(".ui-disclosure-summary").filter({ hasText: "not retained in model context" });
  await expect(discarded).toHaveCount(1);
  await discarded.click();
  await expect(discarded).toHaveAttribute("aria-expanded", "true");
}
async function shellCalls(page: Page) {
  await page.evaluate(() => window.sessionHistoryVisual.shellCalls());
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator(".ui-disclosure-summary").first()).toBeAttached();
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
function findToolSteps(page: Page) {
  return page
    .locator(".transcript-step-details")
    .filter({ hasNot: page.locator(".transcript-step-title:text-is('Reasoning')") });
}
async function openToolRun(page: Page) {
  await openRun(page);
  await expandToolSteps(page);
}
async function focus(page: Page, target: Locator) {
  await target.evaluate((element) => element.scrollIntoView({ block: "center", inline: "nearest" }));
  await waitForStable(page);
  await inViewport(target);
}
async function inViewport(target: Locator) {
  await expect(target).toBeVisible();
  await expect(target).toBeInViewport({ ratio: 1 });
}
for (const [id0, screen] of [["session-switch", { width: 828, height: 866, scale: 1.25 }]] as const) {
  visual("test_switching_to_short_session_keeps_history_compact" + "[" + id0 + "]", screen, async (page, capture) => {
    await page.evaluate(() => window.sessionHistoryVisual.shortSessionSwitchHistory());
    await mount(page, "/sessions/" + UNNAMED_STOPPED_SESSION);
    const warmupHistory = page.getByRole("region", { name: "Session history", exact: true });
    await expect(warmupHistory.locator("[data-history-row-key]")).toHaveCount(7);
    await expect(warmupHistory).toHaveAttribute("data-layout-settled", "true");
    await waitForStable(page);
    const wideWidth = Math.round(await warmupHistory.evaluate((element) => element.clientWidth));
    await warmupHistory.evaluate((element) => {
      (element as HTMLElement).style.overflowY = "scroll";
    });
    await expect(warmupHistory).toHaveAttribute("data-layout-settled", "true");
    await waitForStable(page);
    const narrowWidth = Math.round(await warmupHistory.evaluate((element) => element.clientWidth));
    const warmupRows: { key: string; height: number }[] = await warmupHistory
      .locator("[data-history-row-key]")
      .evaluateAll((rows) =>
        rows.map((row) => {
          const rect = row.getBoundingClientRect();
          return { key: row.getAttribute("data-history-row-key")!, height: rect.height };
        })
      );
    const heights = new Map(warmupRows.map((row: { key: string; height: number }) => [row.key, row.height] as const));
    expect(heights.size).toEqual(7);
    for (const key of ["lifecycle:visual-lifecycle-before", "lifecycle:visual-lifecycle-after"] as const) {
      await page.evaluate((args) => window.sessionHistoryVisual.rememberHistoryRowHeight(...args), [
        IDLE_SESSION,
        wideWidth,
        key,
        heights.get(key)!,
      ] as const);
    }
    for (const [key, height] of heights) {
      await page.evaluate((args) => window.sessionHistoryVisual.rememberHistoryRowHeight(...args), [
        IDLE_SESSION,
        narrowWidth,
        key,
        height,
      ] as const);
    }
    await mount(page, "/sessions/" + RUNNING_SESSION);
    const sessionName = page.getByRole("textbox", { name: "Session name", exact: true });
    await expect(sessionName).toHaveValue("Running session");
    const history = page.getByRole("region", { name: "Session history", exact: true });
    await expect(history).toHaveAttribute("data-layout-settled", "true");
    const probe = await page.evaluateHandle(() => window.startSwitchProbe());
    const targetSession = page
      .locator(".agentplane-sidebar-list-row[role='button']")
      .filter({ hasText: "Short session arriving" });
    await expect(targetSession).toBeVisible();
    await targetSession.click();
    await expect(sessionName).toHaveValue("Short session arriving");
    await expect(history.locator("[data-history-row-key]")).toHaveCount(7);
    await expect(history).toHaveAttribute("data-layout-settled", "true");
    await waitForStable(page);
    const rowKeys: string[] = await history
      .locator("[data-history-row-key]")
      .evaluateAll((rows) => rows.map((row) => row.getAttribute("data-history-row-key")!));
    expect(new Set(rowKeys)).toEqual(new Set(heights.keys()));
    await capture();
    const samples: Record<string, number>[] = await probe.evaluate((stop) => stop());
    const final = samples.at(-1)!;
    expect(samples.some((sample) => sample.rowCount === 0)).toBeTruthy();
    expect(final.contentHeight < final.clientHeight).toBeTruthy();
    expect(final.contentHeight < 450).toBeTruthy();
    const transientGeometry = samples.filter(
      (sample) =>
        sample.rowCount === 7 &&
        (sample.rowSpan > 450 ||
          sample.scrollHeight > sample.clientHeight + 1 ||
          sample.historyScrollTop > 1 ||
          sample.windowScrollY > 1 ||
          sample.documentScrollTop > 1)
    );
    expect(transientGeometry).toHaveLength(0);
  });
}

visual("test_single_tool_expansion_reserves_height", "both", async (page, capture) => {
  await mount(page, "/sessions/" + RUNNING_SESSION);
  const row = page.locator('[data-session-anchor="7"]');
  const following = page.locator('[data-session-anchor="10"]');
  await expect(row.locator(".ui-disclosure-summary")).toHaveCount(1);
  const control = row
    .locator(".transcript-step-details > .ui-disclosure-item > .ui-disclosure-heading > .ui-disclosure-summary")
    .first();
  await expect(control).toContainText("git branch -d stale");
  await control.scrollIntoViewIfNeeded();
  const before = await row.boundingBox();
  if (!before) throw new Error("Missing before");
  await control.click();
  await expect(control).toHaveAttribute("aria-expanded", "true");
  await expect(row.getByText("fatal: branch 'stale' not found.", { exact: true })).toBeVisible();
  await waitForStable(page);
  const after = await row.boundingBox();
  const nextBox = await following.boundingBox();
  if (!after) throw new Error("Missing after");
  if (!nextBox) throw new Error("Missing nextBox");
  expect(after.height > before.height).toBeTruthy();
  expect(nextBox.y >= after.y + after.height - 1).toBeTruthy();
  await capture({ checkpoint: "single-tool-expanded" });
});

visual("test_recovery_messages_open", "both", async (page, capture) => {
  await page.evaluate((value) => window.sessionHistoryVisual.recovery(value), "messages" as const);
  await mount(page, "/sessions/" + IDLE_SESSION);
  await openDiscardedRecovery(page);
  await expect(page.getByText("Remember the name in the margin", { exact: true })).toBeVisible();
  await expect(page.locator('[aria-label="Not retained in context"]')).toBeVisible();
  await expect(page.locator('[aria-label="Retention unknown"]')).toBeVisible();
  await expect(page.locator(".ui-disclosure-summary[aria-expanded='true']").first()).toBeVisible();
  await capture();
});

visual("test_recovery_quiet_open", desktop, async (page, capture) => {
  await page.evaluate((value) => window.sessionHistoryVisual.recovery(value), "quiet" as const);
  await mount(page, "/sessions/" + IDLE_SESSION);
  await openToolRun(page);
  const tools = findToolSteps(page);
  await expect(tools).toHaveCount(2);
  await expect(tools.locator(".ui-disclosure-summary[aria-expanded='false']")).toHaveCount(0);
  await expect(page.locator(".transcript-step-details .ui-code-block").first()).toBeVisible();
  await capture();
});

visual("test_lifecycle_group_expands_in_order", desktop, async (page, capture) => {
  await page.evaluate(() => window.sessionHistoryVisual.lifecycleGroup());
  await mount(page, "/sessions/" + IDLE_SESSION);
  const group = page
    .locator(".ui-disclosure-summary")
    .filter({ hasText: "Turn started, Harness started, Turn completed" });
  await group.click();
  await expect(group).toHaveAttribute("aria-expanded", "true");
  const labels = page
    .locator('[data-session-anchor="10"] .transcript-inspection-owner')
    .getByText(new RegExp("^(Turn started|Harness started|Turn completed)$"));
  await expect(labels).toHaveText(["Turn started", "Harness started", "Turn completed"]);
  await expect(page.getByText("Harness lost", { exact: true })).toBeVisible();
  await capture();
});

visual("test_session_setup_progress", desktop, async (page, capture) => {
  await page.evaluate(() => window.sessionHistoryVisual.sessionSetupRunning());
  await page.evaluate((args) => window.sessionHistoryVisual.nameSession(...args), [
    IDLE_SESSION,
    "Setting up session",
  ] as const);
  await mount(page, "/sessions/" + IDLE_SESSION);
  const setup = page.locator(".ui-disclosure-summary").filter({ hasText: "Session setup running" });
  await expect(setup.getByText("Cloning into project...")).toBeVisible();
  await expect(setup.getByText("Updating files: 100%")).toBeVisible();
  await expect(setup.getByText("Updating files: 10%")).toHaveCount(0);
  await expect(page.getByRole("textbox", { name: "Message" })).toBeEnabled();
  await expect(page.getByRole("combobox", { name: "Model", exact: true })).toBeEnabled();
  await capture({ checkpoint: "session_setup_live_progress" });
});

visual("test_session_setup_output", desktop, async (page, capture) => {
  await page.evaluate(() => window.sessionHistoryVisual.sessionSetup());
  await mount(page, "/sessions/" + IDLE_SESSION);
  const setup = page.locator(".ui-disclosure-summary").filter({ hasText: "Session setup complete" });
  await setup.click();
  await expect(setup).toHaveAttribute("aria-expanded", "true");
  await expect(page.getByText("Setup stdout")).toBeVisible();
  await expect(page.getByText("Setup stderr", { exact: true }).first()).toBeVisible();
  await capture();
});

visual("test_recovery_tool_lower_states", mobile, async (page, capture) => {
  await recoveryTools(page);
  await inViewport(page.getByText("Failed, still in context", { exact: true }));
  await focus(page, page.locator('[aria-label="Retention unknown"]').last());
  await capture();
});

visual("test_revised_recovery_tool_output", "both", async (page, capture, viewport) => {
  await recoveryTools(page);
  const output = page.locator(".agentplane-output-label").filter({ hasText: "Continuation output" });
  await focus(page, page.getByText("aborted", { exact: true }));
  await inViewport(output);
  if (viewport === desktop) {
    await inViewport(page.getByText("Failed, still in context", { exact: true }));
    await inViewport(page.locator('[aria-label="Retention unknown"]').last());
  }
  await capture();
});

for (const colorScheme of ["light", "dark"] as const) {
  for (const screen of [desktop, mobile]) {
    visual(
      "test_reasoning_heading_sticks_at_history_bottom" + "[" + colorScheme + "-" + screen.width + "]",
      { ...screen, colorScheme },
      async (page, capture) => {
        await page.evaluate(() => window.sessionHistoryVisual.longStandaloneReasoning());
        await mount(page, "/sessions/" + IDLE_SESSION);
        const reasoning = await openStandaloneReasoning(page);
        const history = page.locator("[aria-label='Session history']");
        await expect(history).toHaveAttribute("data-layout-settled", "true");
        await history.evaluate((element) => {
          element.scrollTop = element.scrollHeight;
        });
        await waitForStable(page);
        const control = reasoning.locator(".ui-disclosure-summary").first();
        await expect(control).toHaveAttribute("aria-expanded", "true");
        const titleSize = await reasoning
          .locator(".transcript-step-title")
          .evaluate((el) => getComputedStyle(el).fontSize);
        const previewSize = await reasoning
          .locator(".ui-markdown--single-line")
          .evaluate((el) => getComputedStyle(el).fontSize);
        expect(titleSize).toEqual(previewSize);
        await page.mouse.move(0, 0);
        await capture({ target: page.locator("#app") });
        await expect(control).toBeInViewport({ ratio: 1 });
        await control.click();
        await expect(control).toHaveAttribute("aria-expanded", "false");
        await page.mouse.move(0, 0);
        await capture({ target: page.locator("#app"), checkpoint: "collapsed" });
      }
    );
  }
}

visual("test_open_tool_calls_and_output_session_tool_payloads", "both", async (page, capture) => {
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator(".ui-disclosure-summary").first()).toBeAttached();
  await openToolRun(page);
  await expect(
    page.locator(".agentplane-output-disclosure .ui-disclosure-summary[aria-expanded='true']").first()
  ).toBeAttached();
  await capture({ target: page.locator("#app") });
});

visual("test_open_tool_calls_and_output_session_shell_calls_open", "both", async (page, capture) => {
  await shellCalls(page);
  await openToolRun(page);
  const history = page.getByRole("region", { name: "Session history" });
  const call = page.locator(".transcript-step-details").filter({ hasText: "step 16" });
  const outputControl = call.locator(".agentplane-output-disclosure .ui-disclosure-summary[aria-expanded='true']");
  const output = call.locator(".agentplane-output-disclosure .ui-code-block");
  await inViewport(outputControl);
  await expect(output).toContainText("step 16");
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  await focus(page, output);
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  await history.evaluate((element) => {
    element.scrollTop = element.scrollHeight;
  });
  await waitForStable(page);
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  await expect(history).toHaveAttribute("data-scroll-mode", "following");
  await inViewport(outputControl);
  await inViewport(output);
  const scroll: Record<string, number> = await history.evaluate((element) => ({
    scrollTop: element.scrollTop,
    scrollHeight: element.scrollHeight,
    clientHeight: element.clientHeight,
  }));
  expect(Math.abs(scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight) <= 1).toBeTruthy();
  await page.mouse.move(0, 0);
  await capture({ target: page.locator("#app") });
});

visual("test_expanded_shell_output_sticks_while_scrolling", "both", async (page, capture) => {
  await shellCalls(page);
  await openToolRun(page);
  const output = page.locator(".agentplane-output-disclosure .ui-disclosure-summary[aria-expanded='true']");
  await expect(output.first()).toBeAttached();
  await expect(page.locator(".ui-clamped-block[data-label='Command']").first()).toBeAttached();
  await expect(page.locator(".ui-clamped-block[data-label='Arguments']").first()).toBeAttached();
  await expect(page.locator(".ui-clamped-block[data-label='Output']").first()).toBeAttached();
  await expect(page.locator(".transcript-step-details [aria-busy='true']")).toHaveCount(0);
  await expect(page.locator("[aria-label='Session history'][data-layout-settled='true']")).toBeAttached();
  const controls = page.locator(".ui-clamped-block button[aria-expanded='false']");
  const count = await controls.count();
  expect(count > 0).toBeTruthy();
  for (let i = 0; i < count; i++) {
    await controls.first().click();
    await waitForStable(page);
  }
  await expect(controls).toHaveCount(0);
  await expect(page.locator("[aria-label='Session history'][data-layout-settled='true']")).toBeAttached();
  await page.locator("[aria-label='Session history']").evaluate((element) => {
    element.scrollTop = element.scrollHeight;
  });
  await waitForStable(page);
  await capture();
});
