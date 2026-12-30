import type { Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual, waitForStable } from "../../../../../testing/frontend_visual/visual_page";
import type {} from "./session_history.fixture";
import { scrollTranscriptTo, transcript } from "./transcript";
import { captureApp, DESKTOP } from "./viewports";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

async function openAtTail(page: Page) {
  await page.evaluate(() => window.sessionHistory.mountPagedHistory());
  await expect(page.locator('[data-history-sequences~="17"]').first()).toBeInViewport();
  await expect
    .poll(() =>
      transcript(page).evaluate(
        (area) =>
          area.scrollHeight > area.clientHeight && Math.abs(area.scrollHeight - area.scrollTop - area.clientHeight) <= 1
      )
    )
    .toBe(true);
}

visual("test_history_opens_at_tail", DESKTOP, async (page, capture) => {
  await openAtTail(page);
  await captureApp(page, capture);
});

visual("test_loading_older_history_preserves_anchor", DESKTOP, async (page, capture) => {
  await openAtTail(page);
  const thinking = page.locator('details[aria-label="Thinking"]');
  await expect(thinking).toBeAttached();
  await scrollTranscriptTo(thinking, 100);
  await thinking.locator("summary").click();
  await waitForStable(page);
  const original = await thinking.elementHandle();
  const top = () => thinking.evaluate((element) => element.getBoundingClientRect().top);
  const before = await top();
  const loadOlder = page.getByRole("button", { name: "Load older events" });
  // Loading older history must not scroll the reader to the off-screen load control.
  await loadOlder.dispatchEvent("click");
  await expect(page.locator('[data-history-sequences~="1"]').first()).toBeAttached();
  await waitForStable(page);
  expect(await thinking.evaluate((element, original) => element === original, original)).toBe(true);
  await expect(thinking).toHaveAttribute("open", "");
  await expect(loadOlder).toHaveCount(0);
  expect(Math.abs((await top()) - before)).toBeLessThanOrEqual(1.5);
  await captureApp(page, capture);
});
