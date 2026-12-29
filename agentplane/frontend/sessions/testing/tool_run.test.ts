import { expect } from "playwright/test";
import type { Locator, Page } from "playwright";
import { vi } from "vitest";
import { desktop, mobile, visual, waitForStable } from "../../../../testing/frontend_visual/visual_page";

vi.setConfig({ testTimeout: 30000 });

declare global {
  interface Window {
    mountToolRun(): void;
  }
}

async function mountRun(page: Page) {
  await page.evaluate(() => window.mountToolRun());
  const summary = page.locator(".ui-disclosure-summary").filter({ hasText: "2 tool calls, 1 reasoning step" });
  await expect(summary.getByRole("img", { name: "Streaming" })).toBeVisible();
  return summary;
}

async function openRun(page: Page) {
  const summary = await mountRun(page);
  await waitForStable(page);
  await summary.click();
  await expect(page.locator(".transcript-step-details").first()).toBeVisible();
  await page.mouse.move(0, 0);
  return summary;
}

async function bash(page: Page) {
  await openRun(page);
  const owner = page
    .locator(".ui-collapsible-card.transcript-inspection-owner")
    .filter({ has: page.locator(".transcript-step-title:text-is('Bash')") })
    .first();
  await expect(owner.locator(".transcript-step-title")).toHaveText("Bash");
  return {
    owner,
    details: owner.locator(".transcript-step-details .ui-disclosure-summary"),
    button: owner.locator(".transcript-step-inspect > .transcript-inspection-toggle"),
  };
}

async function inViewport(control: Locator) {
  await expect(control).toBeVisible();
  await expect(control).toBeInViewport({ ratio: 1 });
}

visual(
  "test_bash_evidence_button_reveals_on_tap[mobile-touch]",
  { ...mobile, hasTouch: true },
  async (page, capture) => {
    const { owner, details, button } = await bash(page);
    await details.tap();
    await expect(owner).toHaveAttribute("data-inspection-revealed", "");
    await expect(button).toHaveCSS("opacity", "1");
    await inViewport(button);
    await capture({ target: owner });
    await button.tap();
    await expect(button).toHaveAttribute("aria-expanded", "true");
    await expect(owner.locator("[data-evidence-observation]").first()).toBeVisible();
    await waitForStable(page);
  }
);

async function box(element: Locator) {
  const bounds = await element.boundingBox();
  if (!bounds) throw new Error("Missing bounds for " + element.toString());
  return bounds;
}

async function checkEdges(control: Locator, collapsed: boolean) {
  await inViewport(control);
  const card = control.locator("xpath=ancestor::*[@data-open][1]");
  const outer = await box(card);
  const inner = await box(control);
  // Allow the one-pixel border. Even the padded corners should activate the control.
  expect(Math.abs(inner.x - outer.x)).toBeLessThanOrEqual(1);
  expect(Math.abs(inner.y - outer.y)).toBeLessThanOrEqual(1);
  expect(Math.abs(inner.x + inner.width - outer.x - outer.width)).toBeLessThanOrEqual(1);
  const corners = await control.evaluate((el) => {
    const r = el.getBoundingClientRect();
    const style = getComputedStyle(el);
    return {
      top: parseFloat(style.borderTopLeftRadius),
      bottom: parseFloat(style.borderBottomLeftRadius),
      clickable: [r.x + 5, r.right - 5].every((x) => el.contains(document.elementFromPoint(x, r.y + 2))),
    };
  });
  expect(corners.top).toBeGreaterThan(0);
  if (collapsed) expect(corners.bottom).toBeGreaterThan(0);
  expect(corners.clickable).toBe(true);
  return card;
}

for (const colorScheme of ["light", "dark"] as const) {
  for (const [screen, size] of Object.entries({ desktop, mobile })) {
    const viewport = { ...size, colorScheme };
    for (const state of ["collapsed-hover", "expanded-hover", "tool-hover", "expanded-focus"]) {
      visual(
        `test_disclosure_control_reaches_card_edges[${colorScheme}-${state}-${screen}]`,
        viewport,
        async (page, capture) => {
          const summary = state === "collapsed-hover" ? await mountRun(page) : await openRun(page);
          const control =
            state === "tool-hover"
              ? page
                  .locator(".transcript-step-details .ui-disclosure-summary")
                  .filter({ hasText: "Check local changes" })
              : summary;
          await waitForStable(page);
          const card = await checkEdges(control, state === "collapsed-hover" || state === "tool-hover");
          if (state === "expanded-focus") {
            await control.focus();
            await page.keyboard.press("Tab");
            await page.keyboard.press("Shift+Tab");
            await expect(control).toBeFocused();
            expect(await control.evaluate((el) => el.matches(":focus-visible"))).toBe(true);
          } else {
            await control.hover({ position: { x: 5, y: 2 } });
            expect(await control.evaluate((el) => el.matches(":hover"))).toBe(true);
          }
          await capture({ target: state === "tool-hover" ? card : page.getByTestId("history-row-frame") });
        }
      );
    }
    const variant = `[${colorScheme}-${screen}]`;
    visual("test_run_summary_keeps_horizontal_position" + variant, viewport, async (page, capture) => {
      const summary = await mountRun(page);
      await waitForStable(page);
      const positions = async () =>
        Promise.all(
          [".ui-disclosure-summary-content", ".mantine-Accordion-chevron"].map(
            async (selector) => (await box(summary.locator(selector))).x
          )
        );
      const before = await positions();
      await summary.click();
      await expect(summary).toHaveAttribute("aria-expanded", "true");
      await waitForStable(page);
      const after = await positions();
      before.forEach((x, i) => expect(Math.abs(x - after[i])).toBeLessThanOrEqual(1));
      await capture({ target: page.getByTestId("history-row-frame"), clearHover: true });
    });

    visual("test_bash_evidence_panel" + variant, viewport, async (page, capture) => {
      const { owner, button, details } = await bash(page);
      await details.click();
      await expect(owner.locator(".transcript-step-details .ui-code-block .cm-content").first()).toBeAttached();
      await button.focus();
      await button.press("Enter");
      await expect(button).toHaveAttribute("aria-expanded", "true");
      await button.press("Enter");
      await button.blur();
      await page.mouse.move(0, 0);
      await owner.hover();
      await expect(button).toHaveCSS("opacity", "1");
      const heading = await box(owner.locator(".transcript-step-details .ui-disclosure-heading").first());
      const action = await box(button);
      expect(action.x).toBeGreaterThanOrEqual(heading.x - 1);
      expect(action.x + action.width).toBeLessThanOrEqual(heading.x + heading.width + 1);
      await button.click();
      await expect(button).toHaveAttribute("aria-expanded", "true");
      const frames = owner.locator("[data-evidence-observation]").first();
      await expect(frames).toBeVisible();
      await capture({ target: owner, clearHover: true });
      await frames.getByRole("button", { name: /Observation .* raw frames/ }).click();
      await expect(frames.locator(".ui-code-block")).toBeVisible();
      await capture({ target: owner, clearHover: true, checkpoint: "raw_frames" });
    });
  }
}
