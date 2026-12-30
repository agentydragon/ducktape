import type { Locator } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./virtualized_history_scroll.fixture";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

async function waitForSettledLayout(history: Locator): Promise<void> {
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  await history.evaluate(async (element) => {
    let previousHeight = element.scrollHeight;
    let stableFrames = 0;
    for (let frame = 0; frame < 120; frame++) {
      await new Promise(requestAnimationFrame);
      const settled = (element as HTMLElement).dataset.layoutSettled === "true";
      const height = element.scrollHeight;
      stableFrames = settled && height === previousHeight ? stableFrames + 1 : 0;
      previousHeight = height;
      if (stableFrames >= 3) return;
    }
    throw new Error("history layout did not remain settled for three animation frames");
  });
}

const distanceFromBottom = (history: Locator) =>
  history.evaluate((element) => Math.abs(element.scrollHeight - element.clientHeight - element.scrollTop));

async function expectFollowing(history: Locator): Promise<void> {
  await waitForSettledLayout(history);
  await expect(history).toHaveAttribute("data-scroll-mode", "following");
  expect(await distanceFromBottom(history)).toBeLessThanOrEqual(1);
}

visual(
  "upward-wheel-stays-detached-after-expanding-nested-toolsteps",
  { width: 1000, height: 900, scale: 1 },
  async (page, capture) => {
    const history = page.getByRole("region", { name: "Conversation history", exact: true });
    await expectFollowing(history);

    const header = history.locator('[data-history-anchor-key="tool-group-header"]');
    await expect(header).toHaveAccessibleName("Expand near-bottom tool group");
    const position = () =>
      history.evaluate((element) => ({
        scrollTop: element.scrollTop,
        headerTop: element.querySelector("[data-history-anchor-key=tool-group-header]")!.getBoundingClientRect().top,
      }));
    const beforeExpand = await position();
    await header.click();
    await expect(header).toHaveAttribute("aria-expanded", "true");
    await expect(history.locator('[data-history-anchor-key^="tool-step:"]')).toHaveCount(6);
    await waitForSettledLayout(history);
    await expect(history).toHaveAttribute("data-scroll-mode", "reading");
    const afterExpand = await position();
    expect(Math.abs(afterExpand.scrollTop - beforeExpand.scrollTop)).toBeLessThanOrEqual(1);
    expect(Math.abs(afterExpand.headerTop - beforeExpand.headerTop)).toBeLessThanOrEqual(1);

    const jump = history.getByRole("button", { name: "Jump to latest", exact: true });
    await jump.click();
    await expectFollowing(history);
    // The gesture must start with a tool step cut off by the top edge, below its row's start.
    const nestedInset = await history.evaluate((element) => {
      const top = element.getBoundingClientRect().top;
      const nested = [...element.querySelectorAll('[data-history-anchor-key^="tool-step:"]')].find((node) => {
        const rect = node.getBoundingClientRect();
        return rect.top <= top && rect.bottom > top;
      });
      const row = nested?.closest("[data-history-row-key]");
      return nested && row ? nested.getBoundingClientRect().top - row.getBoundingClientRect().top : null;
    });
    expect(nestedInset).toBeGreaterThan(0);

    await history.hover({ position: { x: 40, y: 80 } });
    const start = await history.evaluate((element) => {
      window.scrollTrace = window.startScrollTrace(element as HTMLElement);
      return element.scrollTop;
    });
    const bounds = (await history.boundingBox())!;
    const cdp = await page.context().newCDPSession(page);
    try {
      await cdp.send("Input.synthesizeScrollGesture", {
        x: bounds.x + bounds.width / 2,
        y: bounds.y + bounds.height / 2,
        gestureSourceType: "mouse",
        preventFling: true,
        speed: 180,
        yDistance: 300,
      });
    } finally {
      await cdp.detach();
    }

    await page.evaluate(() => {
      window.scrollTrace.trace.gestureDone = true;
    });
    await page.waitForFunction(() => window.scrollTrace.trace.stable);
    await expect(history).toHaveAttribute("data-layout-settled", "true");
    await expect(history).toHaveAttribute("data-scroll-mode", "reading");
    const trace = await page.evaluate(() => window.scrollTrace.stop());
    const tops = trace.samples.map((sample) => sample.top);
    expect(trace.scrollEnds).toBeGreaterThanOrEqual(1);
    expect(new Set(trace.samples.map((sample) => sample.frame)).size).toBeGreaterThanOrEqual(4);
    expect(Math.min(...tops)).toBeLessThan(start - 100);
    // Never jumps back down.
    expect(tops.filter((top, index) => index > 0 && top > tops[index - 1] + 1)).toEqual([]);
    const finalTop = await history.evaluate((element) => element.scrollTop);
    expect(Math.abs(finalTop - trace.scrollendTop!)).toBeLessThanOrEqual(1);
    await capture({ checkpoint: "reading-after-upward-wheel", target: history });

    await jump.click();
    await expectFollowing(history);
  }
);
