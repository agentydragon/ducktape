import { expect } from "playwright/test";
import type { Page, Locator } from "playwright";

interface ReadingAnchor {
  cursor: string;
  top: number;
  offset: number;
}
interface Timing {
  at: number;
  event: {
    kind: string;
    source?: string;
    direction?: string;
    loading?: boolean;
    following?: boolean;
    rowCount: number;
  };
}
declare global {
  interface Window {
    __sessionPage: {
      settledAnchor(area: Element): Promise<ReadingAnchor>;
      scrollEnded(area: Element): { ended: Promise<void> };
      anchorAtScrollend(area: Element): { anchor: Promise<ReadingAnchor> };
    };
    __sessionViewTiming: { events(): Timing[] };
  }
}
export async function scrollIntoToolOutput(
  page: Page,
  call: Locator,
  showAll: Locator
): Promise<readonly [Locator, Locator]> {
  await showAll.click();
  const collapse = call.locator(".agentplane-output-disclosure .ui-disclosure-summary");
  const outputLine = call
    .locator('.ui-clamped-block[data-label="Output"] .cm-line')
    .filter({ hasText: "output line 45" });
  await wheel(page, 500);
  await expect(outputLine).toBeVisible();
  await readAt(page, outputLine, 0.5);
  await expect(collapse).toBeInViewport();
  return [collapse, outputLine] as const;
}

export function toolCallIn(run: Locator, name: string): readonly [Locator, Locator] {
  const selector = ".transcript-step-details";
  const call = run.locator(selector, { hasText: `Run tool ${name}` });
  const card = call.locator(
    "xpath=ancestor::*[contains(concat(' ', normalize-space(@class), ' '), ' transcript-inspection-owner ')][1]"
  );
  return [call, card] as const;
}

export async function readAt(page: Page, target: Locator, fraction: number): Promise<void> {
  for (let i = 0; i < 40; i++) {
    let distance = await target.evaluateAll((elements, fraction) => {
      const [element] = elements;
      if (!element) return null;
      const area = element.closest('[aria-label="Session history"]')!;
      const bounds = area.getBoundingClientRect();
      const wanted = element.getBoundingClientRect().top - bounds.top - fraction * bounds.height;
      return Math.min(wanted, area.scrollHeight - area.clientHeight - area.scrollTop);
    }, fraction);
    if (distance === null) {
      distance = -400;
    }
    if (Math.abs(distance) <= 20) {
      await frames(page);
      return;
    }
    await wheel(page, distance);
  }
  throw new Error(`scrolling never brought ${target} to ${fraction} of the way down the history`);
}

export async function wheel(page: Page, delta: number): Promise<void> {
  const history = page.getByRole("region", { name: "Session history", exact: true });
  await history.hover();
  const gesture = await history.evaluateHandle((area) => ({
    ended: new Promise<Event>((resolve) => area.addEventListener("scrollend", resolve, { once: true })),
  }));
  await page.mouse.wheel(0, Math.round(delta));
  await gesture.evaluate((gesture) => gesture.ended);
  await gesture.dispose();
}

export async function frames(page: Page): Promise<void> {
  await page.evaluate(
    () => new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve())))
  );
}

export function historyOf(page: Page): Locator {
  return page.getByRole("region", { name: "Session history", exact: true });
}

export async function expectHistoryBottom(page: Page): Promise<void> {
  await page.waitForFunction(() => {
    const area = document.querySelector<HTMLElement>('[aria-label="Session history"]')!;
    return area.scrollHeight - area.clientHeight - area.scrollTop <= 2;
  });
}

export async function expectReadingAnchor(page: Page, anchor: ReadingAnchor): Promise<void> {
  await page.waitForFunction((anchor) => {
    const area = document.querySelector<HTMLElement>('[aria-label="Session history"]')!;
    const item = area.querySelector(`[data-session-anchor="${anchor.cursor}"]`);
    return (
      item !== null &&
      Math.abs(item.getBoundingClientRect().top - area.getBoundingClientRect().top - anchor.offset) <= 2
    );
  }, anchor);
}

export async function captureReadingAnchor(area: Locator): Promise<ReadingAnchor> {
  return await area.evaluate((area) => window.__sessionPage.settledAnchor(area));
}

export async function expectProjectedCursor(page: Page, cursor: number): Promise<void> {
  await page.waitForFunction((cursor) => {
    const value = document.querySelector<HTMLElement>("[data-projection-cursor]")?.dataset.projectionCursor;
    return value !== undefined && BigInt(value) >= BigInt(cursor);
  }, String(cursor));
}
export async function holdingStill(
  page: Page,
  line: Locator,
  act: () => Promise<void>,
  restFirst = true
): Promise<void> {
  const watch = await line.evaluateHandle(
    (element, restFirst) =>
      new Promise<{ drift: number; detached: boolean; stopped: boolean }>((resolve) => {
        const area = document.querySelector<HTMLElement>('[aria-label="Session history"]');
        const state = { drift: 0, detached: false, stopped: false };
        const sample = (start: number) => {
          if (state.stopped) return;
          if (element.isConnected) {
            state.drift = Math.max(state.drift, Math.abs(element.getBoundingClientRect().top - start));
          } else state.detached = true;
          requestAnimationFrame(() => sample(start));
        };
        const begin = () =>
          requestAnimationFrame(() => {
            if (restFirst && area!.dataset.layoutSettled !== "true") return begin();
            sample(element.getBoundingClientRect().top);
            resolve(state);
          });
        begin();
      }),
    restFirst
  );
  try {
    await act();
    await frames(page);
    const outcome = await watch.evaluate((state) => {
      state.stopped = true;
      return state;
    });
    expect(outcome.detached).toBe(false);
    expect(outcome.drift).toBeLessThanOrEqual(2);
  } finally {
    await watch.dispose();
  }
}
