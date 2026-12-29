import { expect } from "playwright/test";
import type { Page, Locator } from "playwright";
import { vi } from "vitest";
import {
  type Diagnostics,
  visual,
  desktop,
  mobile,
  waitForStable,
} from "../../../../testing/frontend_visual/visual_page";
import { IDLE_SESSION } from "./session_ids";
import type * as fixtures from "../../testing/app_fixtures";

declare global {
  interface Window {
    rolloutsVisual: typeof fixtures;
  }
}
vi.setConfig({ testTimeout: 90000 });
async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.rolloutsVisual.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
}
async function rolloutGeometry(page: Page, diagnostics: Diagnostics, state: string) {
  const geometry = await page.evaluate(() => {
    const box = (element: Element) => {
      const rect = element.getBoundingClientRect();
      const style = getComputedStyle(element);
      return {
        left: rect.left,
        right: rect.right,
        top: rect.top,
        bottom: rect.bottom,
        clientWidth: element.clientWidth,
        scrollWidth: element.scrollWidth,
        scrollLeft: element.scrollLeft,
        paddingLeft: style.paddingLeft,
        paddingRight: style.paddingRight,
      };
    };
    const history = document.querySelector('[aria-label="Session history"]')!;
    return {
      shell: box(document.querySelector(".agentplane-shell-main-content")!),
      history: box(history),
      rows: [...history.querySelectorAll("[data-session-anchor]")].map(box),
    };
  });
  diagnostics("geometry-" + state, geometry);
}
async function inViewport(target: Locator) {
  await expect(target).toBeVisible();
  await expect(target).toBeInViewport({ ratio: 1 });
}
async function reportedRollout(page: Page) {
  await page.evaluate(() => window.rolloutsVisual.reportedRollout());
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator("[aria-label='Session history'][data-layout-settled='true']").first()).toBeAttached();
  return page;
}
async function completedRollout(page: Page) {
  await page.evaluate(() => window.rolloutsVisual.completedRollout());
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.locator("[aria-label='Session history'][data-layout-settled='true']").first()).toBeAttached();
  return page;
}
async function rolloutRun(page: Page, diagnostics: Diagnostics, position: string) {
  await rolloutStart(page, diagnostics);
  await openRun(page);
  const steps = page.locator(".transcript-steps").first();
  if (position === "start") {
    const staticTitle = await steps.locator(".transcript-step-static .transcript-step-title").first().boundingBox();
    const disclosureTitle = await steps
      .locator(".transcript-step-details .transcript-step-title")
      .first()
      .boundingBox();
    if (!staticTitle) throw new Error("Missing staticTitle");
    if (!disclosureTitle) throw new Error("Missing disclosureTitle");
    expect(Math.abs(staticTitle.x - disclosureTitle.x) <= 1).toBeTruthy();
  }
  const target = position === "start" ? steps.locator(":scope > *").first() : steps.locator(":scope > *").last();
  await focus(page, target);
  await target.hover();
  await rolloutGeometry(page, diagnostics, `run-${position}`);
}
async function rolloutStart(page: Page, diagnostics: Diagnostics) {
  const history = page.getByRole("region", { name: "Session history" });
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  await history.evaluate((element) => {
    element.scrollTop = 0;
  });
  await waitForStable(page);
  await rolloutGeometry(page, diagnostics, "overview");
}
async function openRun(page: Page) {
  const run = page
    .locator(".ui-disclosure-summary[aria-expanded='false']")
    .filter({ hasText: new RegExp("tool call", "i") })
    .first();
  await run.click();
  await expect(page.locator(".transcript-step-details").first()).toBeVisible();
}
async function focus(page: Page, target: Locator) {
  await target.evaluate((element) => element.scrollIntoView({ block: "center", inline: "nearest" }));
  await waitForStable(page);
  await inViewport(target);
}
for (const [id0, screen, colorScheme] of [
  ["desktop-light", desktop, "light"],
  ["mobile-light", mobile, "light"],
  ["desktop-dark", desktop, "dark"],
] as const) {
  visual(
    "test_completed_rollout_overview" + "[" + id0 + "]",
    { ...screen, colorScheme },
    async (page, capture, _viewport, diagnostics) => {
      await completedRollout(page);
      await rolloutStart(page, diagnostics);
      await capture();
    }
  );
}

visual("test_reported_rollout_overview", desktop, async (page, capture, _viewport, diagnostics) => {
  await reportedRollout(page);
  await rolloutStart(page, diagnostics);
  await capture();
});

for (const position of ["start", "end"] as const) {
  for (const [id1, screen, colorScheme] of [
    ["desktop-light", desktop, "light"],
    ["mobile-light", mobile, "light"],
    ["desktop-dark", desktop, "dark"],
  ] as const) {
    visual(
      "test_completed_rollout_run" + "[" + position + "-" + id1 + "]",
      { ...screen, colorScheme },
      async (page, capture, _viewport, diagnostics) => {
        await completedRollout(page);
        await rolloutRun(page, diagnostics, position);
        await capture();
      }
    );
  }
}

for (const [id0, position] of [
  ["start", "start"],
  ["end", "end"],
] as const) {
  visual("test_reported_rollout_run" + "[" + id0 + "]", desktop, async (page, capture, _viewport, diagnostics) => {
    await reportedRollout(page);
    await rolloutRun(page, diagnostics, position);
    await capture();
  });
}

for (const colorScheme of ["light", "dark"] as const) {
  for (const [id1, expandedOutput, screen] of [
    ["false-desktop", false, desktop],
    ["false-mobile", false, mobile],
    ["true-desktop", true, desktop],
    ["true-mobile", true, mobile],
  ] as const) {
    visual(
      "test_realistic_rollout_call" + "[" + colorScheme + "-" + id1 + "]",
      { ...screen, colorScheme },
      async (page, capture, viewport, diagnostics) => {
        await completedRollout(page);
        await rolloutStart(page, diagnostics);
        await openRun(page);
        const call = page
          .locator(".transcript-steps .transcript-step-details")
          .filter({ has: page.locator(".transcript-step-title:text-is('Shell')") })
          .nth(1);
        await call.locator(".ui-disclosure-summary").first().click();
        const output = call.locator(".ui-clamped-block[data-label='Output']");
        await expect(output).toBeAttached();
        const heading = call.locator(".agentplane-output-disclosure > .ui-disclosure-item > .ui-disclosure-heading");
        const headingBox = await heading.boundingBox();
        const cardBox = await call.locator("xpath=ancestor::*[@data-open][1]").boundingBox();
        if (!headingBox) throw new Error("Missing headingBox");
        if (!cardBox) throw new Error("Missing cardBox");
        expect(headingBox.x >= cardBox.x - 1).toBeTruthy();
        expect(headingBox.x + headingBox.width <= cardBox.x + cardBox.width + 1).toBeTruthy();
        const history = page.getByRole("region", { name: "Session history" });
        const runSteps = page.locator(".transcript-steps").first();
        const runAnchor = await runSteps.evaluate((element) =>
          element.closest("[data-session-anchor]")!.getAttribute("data-session-anchor")!
        );
        const runCard = history.locator(`[data-session-anchor="${runAnchor}"] > .ui-collapsible-card`);
        const runHeading = runCard.locator(":scope > .ui-disclosure > .ui-disclosure-item > .ui-disclosure-heading");
        const callHeading = call.locator(":scope > .ui-disclosure-item > .ui-disclosure-heading");
        const outputHeading = call.locator(
          ".agentplane-output-disclosure > .ui-disclosure-item > .ui-disclosure-heading"
        );
        if (expandedOutput) {
          await focus(page, output);
          await output.getByRole("button", { name: new RegExp("^Show all") }).click();
          await expect(output).toHaveAttribute("data-expanded", "true");
          let historyBox = await history.boundingBox();
          const runBox = await runHeading.boundingBox();
          const callBox = await callHeading.boundingBox();
          const outputBox = await outputHeading.boundingBox();
          if (!historyBox) throw new Error("Missing historyBox");
          if (!runBox) throw new Error("Missing runBox");
          if (!callBox) throw new Error("Missing callBox");
          if (!outputBox) throw new Error("Missing outputBox");
          const outputStackTop = runBox.height + callBox.height;
          await history.evaluate(
            (element, delta) => {
              element.scrollTop += delta;
            },
            outputBox.y - historyBox.y - outputStackTop + 12
          );
          await waitForStable(page);
          historyBox = await history.boundingBox();
          if (!historyBox) throw new Error("Missing historyBox");
          for (const [heading, expectedTop] of [
            [runHeading, 0],
            [callHeading, runBox.height],
            [outputHeading, outputStackTop],
          ] as const) {
            const headingBox = await heading.boundingBox();
            if (!headingBox) throw new Error("Missing headingBox");
            const actualTop = headingBox.y - historyBox.y;
            expect(Math.abs(actualTop - expectedTop) <= 4).toBeTruthy();
          }
          const geometry = await Promise.all(
            [runHeading, callHeading, outputHeading].map(
              async (heading) =>
                await heading.evaluate((element) => {
                  const bounds = element.getBoundingClientRect();
                  const control = element.querySelector(".ui-disclosure-summary")!;
                  const label = element.querySelector(".ui-disclosure-summary-content")!;
                  const chevron = element.querySelector(".mantine-Accordion-chevron")!;
                  const controlBounds = control.getBoundingClientRect();
                  const labelBounds = label.getBoundingClientRect();
                  return {
                    left: labelBounds.left,
                    right: chevron.getBoundingClientRect().right,
                    headingLeft: bounds.left,
                    headingRight: bounds.right,
                    headingHeight: bounds.height,
                    controlHeight: controlBounds.height,
                    labelCenterOffset: labelBounds.top + labelBounds.height / 2 - (bounds.top + bounds.height / 2),
                    size: getComputedStyle(label).fontSize,
                  };
                })
            )
          );
          expect(new Set(geometry.map((item) => item.size)).size).toEqual(1);
          expect(
            Math.max(...geometry.map((item) => item.right)) - Math.min(...geometry.map((item) => item.right)) <= 1
          ).toBeTruthy();
          expect(
            Math.max(...geometry.map((item) => item.headingLeft)) -
              Math.min(...geometry.map((item) => item.headingLeft)) <=
              1
          ).toBeTruthy();
          expect(
            Math.max(...geometry.map((item) => item.headingRight)) -
              Math.min(...geometry.map((item) => item.headingRight)) <=
              1
          ).toBeTruthy();
          const expectedHeaderHeight = viewport.width < 768 ? 44 : 28;
          expect(
            Math.max(...geometry.map((item) => item.headingHeight)) -
              Math.min(...geometry.map((item) => item.headingHeight)) <=
              1
          ).toBeTruthy();
          expect(geometry.every((item) => Math.abs(item.headingHeight - expectedHeaderHeight) <= 1)).toBeTruthy();
          expect(geometry.every((item) => Math.abs(item.controlHeight - item.headingHeight) <= 1)).toBeTruthy();
          expect(geometry.every((item) => Math.abs(item.labelCenterOffset) <= 1)).toBeTruthy();
          const indents = Array.from({ length: 2 }, (_, index) => index).map(
            (index) => geometry[index + 1].left - geometry[index].left
          );
          expect(indents.every((indent) => Math.abs(indent - 5) <= 1)).toBeTruthy();
        } else {
          await focus(page, call.locator(".ui-clamped-block[data-label='Command']"));
        }
        await page.mouse.move(0, 0);
        await capture();
        if (expandedOutput) {
          const showLess = outputHeading.getByRole("button", { name: "Show less Output" });
          await expect(showLess).toBeInViewport({ ratio: 1 });
          await showLess.click();
          await expect(output).toHaveAttribute("data-expanded", "false");
          await expect(output.getByRole("button", { name: new RegExp("^Show all") })).toBeVisible();
          await page.mouse.move(0, 0);
          await capture({ checkpoint: "output_preview" });
          const shellControl = callHeading.getByRole("button").first();
          await expect(shellControl).toBeInViewport({ ratio: 1 });
          await shellControl.click();
          await expect(shellControl).toHaveAttribute("aria-expanded", "false");
          const runControl = runHeading.getByRole("button").first();
          await expect(runControl).toBeInViewport({ ratio: 1 });
          await runControl.click();
          await expect(runControl).toHaveAttribute("aria-expanded", "false");
        }
      }
    );
  }
}
