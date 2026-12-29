import { expect } from "playwright/test";
import type { Page, Locator } from "playwright";
import { vi } from "vitest";
import { visual, desktop, mobile } from "../../../../testing/frontend_visual/visual_page";
import { RUNNING_SESSION } from "./session_ids";
import type * as fixtures from "../../testing/app_fixtures";

import {
  wheel,
  frames,
  historyOf,
  expectHistoryBottom,
  expectReadingAnchor,
  captureReadingAnchor,
} from "./history_gestures";

declare global {
  interface Window {
    historyPaginationVisual: typeof fixtures;
  }
}
vi.setConfig({ testTimeout: 90000 });
const touch = { ...mobile, hasTouch: true };
async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.historyPaginationVisual.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
}
async function holdPageAtTheHistoryStart(page: Page, history: Locator) {
  await page.evaluate((value) => window.historyPaginationVisual.holdEarlierHistory(value), true);
  await wheel(page, -20000);
  await expect(history.getByRole("status", { name: "Waiting for Earlier messages", exact: true })).toBeVisible();
  await wheel(page, 160);
  await frames(page);
}
async function expectEarlierRowsCommitted(page: Page, since: number) {
  await page.waitForFunction((since) => {
    const states = window.__sessionViewTiming.events().filter(({ event }) => event.kind === "older-state");
    const before = [...states].reverse().find(({ at }) => at < since);
    return (
      before && states.some(({ at, event }) => at >= since && !event.loading && event.rowCount > before.event.rowCount)
    );
  }, since);
}
async function openPagedHistory(page: Page, earlier: string[]) {
  const latest = Array.from({ length: 100 }, (_, index) => index).map(
    (number) =>
      `Recent message ${number.toString().padStart(3, "0")}: ` +
      "Measured variable-height text. ".repeat((number % 4) + 1)
  );
  await page.evaluate((args) => window.historyPaginationVisual.pagedHistory(...args), [earlier, latest] as const);

  await mount(page, "/sessions/" + RUNNING_SESSION);
  const history = historyOf(page);
  await expect(history.getByText(latest.at(-1)!, { exact: true })).toBeVisible();
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  await expectHistoryBottom(page);
  await history.hover();
  return history;
}
async function wheelAndCaptureAnchorAtScrollend(page: Page, area: Locator, deltaY: number) {
  const gesture = await area.evaluateHandle((area) => window.__sessionPage.anchorAtScrollend(area));
  await page.mouse.wheel(0, deltaY);
  const anchor = await gesture.evaluate((gesture) => gesture.anchor);
  await gesture.dispose();
  return anchor;
}
visual("test_return_to_reading_position", desktop, async (page, capture) => {
  const initial = Array.from({ length: 150 }, (_, index) => index).map((n) => `Message ${n}`);
  await page.evaluate((args) => window.historyPaginationVisual.pagedHistory(...args), [
    [] as string[],
    initial,
  ] as const);
  await mount(page, "/sessions/" + RUNNING_SESSION);
  const history = historyOf(page);
  await expect(history.getByText(initial.at(-1)!, { exact: true })).toBeInViewport();
  await history.hover();
  await wheel(page, -1200);
  await expect(history).toHaveAttribute("data-scroll-mode", "reading");
  await frames(page);
  const message = history.getByText(initial[100], { exact: true });
  await expect(message).toBeInViewport();
  const offset = await message.evaluate((node) => node.getBoundingClientRect().top);
  const route = await page.evaluate(() => location.hash);
  await page.evaluate("location.hash = '/'");
  await expect(history).toHaveCount(0);
  await page.evaluate((args) => window.historyPaginationVisual.pagedHistory(...args), [
    [] as string[],
    initial.concat(Array.from({ length: 500 }, (_, index) => index).map((n) => `New ${n}`)),
  ] as const);
  await page.evaluate((route) => (location.hash = route), route);
  await expect(message).toBeInViewport();
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  expect(Math.abs((await message.evaluate((node) => node.getBoundingClientRect().top)) - offset)).toBeLessThanOrEqual(
    1
  );
  await capture({ checkpoint: "returned-reading" });
  await history.getByRole("button", { name: "Jump to latest" }).click();
  await expect(history.getByText("New 499", { exact: true })).toBeInViewport();
});

visual("test_return_across_history_gap", desktop, async (page, capture) => {
  const initial = Array.from({ length: 100 }, (_, index) => index).map((n) => `Before leaving ${n}`);
  await page.evaluate((args) => window.historyPaginationVisual.pagedHistory(...args), [
    [] as string[],
    initial,
  ] as const);
  await mount(page, "/sessions/" + RUNNING_SESSION);
  const history = historyOf(page);
  await expect(history.getByText(initial.at(-1)!, { exact: true })).toBeInViewport();
  const route = await page.evaluate(() => location.hash);
  await page.evaluate("location.hash = '/'");
  await expect(history).toHaveCount(0);
  const latest = Array.from({ length: 500 }, (_, index) => index).map((n) => `While away ${n}`);
  await page.evaluate((args) => window.historyPaginationVisual.pagedHistory(...args), [
    [] as string[],
    initial.concat(latest),
  ] as const);
  await page.evaluate((route) => (location.hash = route), route);
  await expect(history.getByText(latest.at(-1)!, { exact: true })).toBeInViewport();
  await capture({ checkpoint: "returned-latest" });
  await page.getByRole("button", { name: "Jump to where I left off" }).click();
  await expect(history.getByText(initial.at(-1)!, { exact: true })).toBeInViewport();
  await expect(history.getByText("New since your last visit")).toBeInViewport();
  await history.hover();
  await wheel(page, 240);
  await expect(history.getByText(latest[0], { exact: true })).toBeInViewport();
  await capture({ checkpoint: "returned-previous" });
  await page.getByRole("button", { name: "Jump to latest" }).click();
  await expect(history.getByText(latest.at(-1)!, { exact: true })).toBeInViewport();
  await page.getByRole("button", { name: "Jump to where I left off" }).click();
  await history.hover();
  for (const n of [0, 150] as const) {
    await wheel(page, 240);
    await expect(history.getByText(latest[n], { exact: true })).toBeInViewport();
    await wheel(page, 20000);
    await expect(history.getByText(latest[n + 149], { exact: true })).toBeInViewport();
  }
  await wheel(page, 240);
  await expect(history.getByText(latest[300], { exact: true })).toBeInViewport();
  await wheel(page, 40000);
  await expect(history.getByText(latest.at(-1)!, { exact: true })).toBeInViewport();
});

visual("test_an_older_page_landing_mid_gesture_does_not_move_the_reader", touch, async (page, capture) => {
  const history = await openPagedHistory(
    page,
    Array.from({ length: 100 }, (_, index) => index).map((n) => `Earlier message ${n.toString().padStart(3, "0")}`)
  );
  await holdPageAtTheHistoryStart(page, history);
  const bounds = await history.boundingBox();
  if (!bounds) throw new Error("Missing bounds");
  const x = bounds.x + bounds.width / 2;
  const y = bounds.y + bounds.height / 4;
  const cdp = await page.context().newCDPSession(page);
  const gesture = await history.evaluateHandle((area) => window.__sessionPage.scrollEnded(area));
  const began = await page.evaluate(() => performance.now());
  let anchor: Awaited<ReturnType<typeof captureReadingAnchor>>;
  try {
    await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x: x, y: y }] });
    for (const fraction of [0.1, 0.3, 0.5] as const) {
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchMove",
        touchPoints: [{ x: x, y: y + bounds.height * fraction }],
      });
    }
    await page.waitForFunction(
      () => document.querySelector<HTMLElement>('[aria-label="Session history"]')!.scrollTop === 0
    );
    anchor = await captureReadingAnchor(history);
    await page.evaluate((value) => window.historyPaginationVisual.holdEarlierHistory(value), false);
    await expectEarlierRowsCommitted(page, began);
    await expect(history).toHaveAttribute("data-layout-settled", "true");
    await expectReadingAnchor(page, anchor);
  } finally {
    await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    await cdp.detach();
  }
  await gesture.evaluate((gesture) => gesture.ended);
  await gesture.dispose();
  await expectReadingAnchor(page, anchor);
  const events = await eventsSince(page, began);
  const touched = events
    .filter((entry) => entry.event.kind === "input" && entry.event.source === "touch" && entry.event.direction === "up")
    .map((entry) => entry.at)[0];
  const landed = events
    .filter((entry) => entry.event.kind === "older-state" && !entry.event.loading)
    .map((entry) => entry.at)[0];
  const ended = events.filter((entry) => entry.event.kind === "scrollend").map((entry) => entry.at)[0];
  expect(touched < landed && landed < ended).toBeTruthy();
  await capture({ label: "Reading position after earlier messages arrive" });
});

visual(
  "test_scrolling_up_continuously_through_a_landing_older_page_does_not_jump_to_the_bottom",
  desktop,
  async (page) => {
    const history = await openPagedHistory(
      page,
      Array.from({ length: 180 }, (_, index) => index).map((n) => `Earlier message ${n.toString().padStart(3, "0")}`)
    );
    await holdPageAtTheHistoryStart(page, history);
    const initialTop = await history.evaluate((area) => area.scrollTop);
    const bounds = await history.boundingBox();
    if (!bounds) throw new Error("Missing bounds");
    const began = await page.evaluate(() => performance.now());
    const cdp = await page.context().newCDPSession(page);
    const gesture = cdp.send("Input.synthesizeScrollGesture", {
      x: bounds.x + bounds.width / 2,
      y: bounds.y + bounds.height / 2,
      gestureSourceType: "mouse",
      preventFling: true,
      speed: 180,
      yDistance: 700,
    });
    try {
      await page.waitForFunction(
        (before) => document.querySelector<HTMLElement>('[aria-label="Session history"]')!.scrollTop < before,
        initialTop
      );
      await page.evaluate((value) => window.historyPaginationVisual.holdEarlierHistory(value), false);
      await expectEarlierRowsCommitted(page, began);
    } finally {
      await gesture;
      await cdp.detach();
    }
    await expect(history).toHaveAttribute("data-layout-settled", "true");
    await expect(history).toHaveAttribute("data-scroll-mode", "reading");
    expect(
      (await history.evaluate((area) => area.scrollHeight - area.clientHeight - area.scrollTop)) > 24
    ).toBeTruthy();
    const events = await eventsSince(page, began);
    const landed = events
      .filter((entry) => entry.event.kind === "older-state" && !entry.event.loading)
      .map((entry) => entry.at)[0];
    const wheels = events
      .filter(
        (entry) => entry.event.kind === "input" && entry.event.source === "wheel" && entry.event.direction === "up"
      )
      .map((entry) => entry.at);
    expect(wheels[0] < landed && landed < wheels.at(-1)!).toBeTruthy();
    expect(!events.some((entry) => entry.event.kind === "follow" && entry.event.following)).toBeTruthy();
  }
);

visual(
  "test_repeated_pagination_through_wildly_uneven_row_heights_keeps_the_reader_s_place",
  desktop,
  async (page, capture) => {
    const earlier = Array.from({ length: 1200 }, (_, index) => index).map((n) =>
      n % 3
        ? `Short ${n.toString().padStart(3, "0")}`
        : `Tall message ${n.toString().padStart(3, "0")}

` + Array<string>(3).fill("A much longer measured paragraph of reading text. ".repeat(20)).join("\n\n")
    );
    const history = await openPagedHistory(page, earlier);
    const loading = history.getByRole("status", { name: "Waiting for Earlier messages", exact: true });
    for (let cycle = 0; cycle < 6; cycle++) {
      await page.evaluate((value) => window.historyPaginationVisual.holdEarlierHistory(value), true);
      const began = await page.evaluate(() => performance.now());
      const distance = await history.evaluate((area) => area.scrollHeight);
      const anchor = await wheelAndCaptureAnchorAtScrollend(page, history, -distance);
      await expect(loading).toBeVisible();
      await page.evaluate((value) => window.historyPaginationVisual.holdEarlierHistory(value), false);
      await expectEarlierRowsCommitted(page, began);
      await expect(loading).toHaveCount(0);
      await expect(history).toHaveAttribute("data-layout-settled", "true");
      await expectReadingAnchor(page, anchor);
    }
    await capture({ label: "Reader anchored among uneven earlier messages" });
  }
);
async function eventsSince(page: Page, since: number) {
  return page.evaluate((since) => window.__sessionViewTiming.events().filter((entry) => entry.at >= since), since);
}
