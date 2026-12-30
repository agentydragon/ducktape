import type { Locator, Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual, waitForStable } from "../../../../../testing/frontend_visual/visual_page";
import type {} from "./noisy_session.fixture";
import { height, scrollTranscriptTo, transcript } from "./transcript";
import { BOTH, captureApp, DESKTOP, PHONE } from "./viewports";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

async function ready(page: Page) {
  await expect(page.locator('[data-message-role="assistant"]').first()).toBeAttached();
  await expect(page.locator('[data-fold-kind="notice"]')).toHaveCount(0);
}
async function openNoisy(page: Page) {
  await page.evaluate(() => window.noisySession.mountNoisySession());
  await ready(page);
}
async function openSidebar(page: Page) {
  await page.evaluate(() => window.noisySession.mountManySessions());
  await ready(page);
}

async function showRawEvents(page: Page) {
  await page.getByRole("button", { name: "Show raw event stream" }).click();
  const rows = page.locator("[data-raw-event]");
  await expect(rows.first()).toBeAttached();
  return rows;
}

async function clickRightEdge(page: Page, button: Locator) {
  await scrollTranscriptTo(button);
  await waitForStable(page);
  const { x, y, ...geometry } = await button.evaluate((button) => {
    const box = button.getBoundingClientRect();
    const x = box.right - 2;
    const y = box.top + box.height / 2;
    return {
      x,
      y,
      fillsRow: box.width >= button.parentElement!.getBoundingClientRect().width - 2,
      compact: box.height <= 28,
      clickable: button.contains(document.elementFromPoint(x, y)),
    };
  });
  expect(geometry).toEqual({ fillsRow: true, compact: true, clickable: true });
  await page.mouse.click(x, y);
}

/** Expects every event exactly once, in strips of one line. */
async function findCompactStrips(page: Page) {
  const strips = page.locator("[data-event-strip]");
  await expect(strips.first()).toBeAttached();
  const measured = await strips.evaluateAll((strips) =>
    strips.map((strip) => ({
      sequences: (strip as HTMLElement).dataset.historySequences!.split(" "),
      height: strip.getBoundingClientRect().height,
      dots: strip.querySelectorAll("[data-event-dot]").length,
      overflows: strip.scrollWidth > strip.clientWidth + 1,
    }))
  );
  const sequences = measured.flatMap((strip) => strip.sequences);
  expect(sequences).toHaveLength(await page.evaluate(() => window.noisySession.eventCount));
  expect(new Set(sequences).size).toBe(sequences.length);
  expect(measured.filter((strip) => strip.height > 28 || strip.dots > 12 || strip.overflows)).toEqual([]);
  await expect(page.locator("[data-event-json]")).toHaveCount(0);
  expect(await page.locator('[data-fold-kind="tool-run"]').count()).toBeLessThanOrEqual(3);
  return strips;
}

for (const [id, viewport] of BOTH) {
  visual(`test_noisy_history[${id}]`, viewport, async (page, capture) => {
    await openNoisy(page);
    await captureApp(page, capture);
  });

  visual(`test_hook_filter[${id}]`, viewport, async (page, capture) => {
    await openNoisy(page);
    const rows = await showRawEvents(page);
    await page.getByLabel("Event kind").selectOption("system · hook_response");
    await expect(rows.first()).toBeAttached();
    await expect(rows.filter({ hasNotText: "hook_response" })).toHaveCount(0);
    await rows.first().locator("summary").click();
    await scrollTranscriptTo(rows.first());
    await expect(page.locator("[data-event-json]")).toBeAttached();
    await captureApp(page, capture);
  });

  visual(`test_event_timeline_collapsed[${id}]`, viewport, async (page, capture) => {
    await openNoisy(page);
    const strips = await findCompactStrips(page);
    await scrollTranscriptTo(strips.first());
    await captureApp(page, capture);
  });

  visual(`test_event_timeline_expanded[${id}]`, viewport, async (page, capture) => {
    await openNoisy(page);
    const strip = (await findCompactStrips(page)).first();
    await strip.locator("[data-event-dot]").first().click();
    await strip.locator("[data-raw-event] summary").first().click();
    await expect(strip.locator("[data-event-json]")).toBeAttached();
    await scrollTranscriptTo(strip);
    await captureApp(page, capture);
  });

  visual(`test_activity_disclosures_expanded[${id}]`, viewport, async (page, capture) => {
    await openNoisy(page);
    const group = page.locator('[data-fold-kind="tool-group"]').first();
    await expect(group).toBeAttached();
    expect(await height(group)).toBeLessThanOrEqual(28);
    await expect(group.locator('[data-fold-kind="tool-run"]')).toHaveCount(0);
    await clickRightEdge(page, group.locator("button"));
    await clickRightEdge(page, group.locator('[data-fold-kind="tool-run"] button').first());
    await expect(group.locator("[data-tool-file-preview]")).toBeAttached();
    await scrollTranscriptTo(group);
    await captureApp(page, capture);
  });
}

visual("test_noisy_history_thinking", DESKTOP, async (page, capture) => {
  await openNoisy(page);
  await page.locator('[data-fold-kind="tool-group"] button[aria-expanded="false"]').first().click();
  const thinking = page.locator('[data-fold-kind="thinking"]').first();
  await thinking.locator("summary").click();
  await scrollTranscriptTo(thinking);
  await captureApp(page, capture);
});

visual("test_raw_events", DESKTOP, async (page, capture) => {
  await openNoisy(page);
  const rows = await showRawEvents(page);
  await expect(rows).toHaveCount(await page.evaluate(() => window.noisySession.eventCount));
  await transcript(page).evaluate((area) => {
    area.scrollTop = 0;
  });
  await captureApp(page, capture);
});

visual("test_sidebar_open", DESKTOP, async (page, capture) => {
  await openSidebar(page);
  await expect(page.locator('button[aria-controls="session-sidebar"]')).toHaveAttribute("aria-expanded", "true");
  await captureApp(page, capture);
});

visual("test_sidebar_collapsed", DESKTOP, async (page, capture) => {
  await openSidebar(page);
  const toggle = page.locator('button[aria-controls="session-sidebar"]');
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await captureApp(page, capture);
});

visual("test_sidebar_resized", DESKTOP, async (page, capture) => {
  await openSidebar(page);
  const separator = page.locator("[data-session-sidebar-resizer]");
  await separator.press("End");
  const maximum = await separator.getAttribute("aria-valuemax");
  expect(maximum).not.toBeNull();
  await expect(separator).toHaveAttribute("aria-valuenow", maximum!);
  // Capture the resized layout, not the keyboard focus outline on its drag handle.
  await separator.blur();
  await captureApp(page, capture);
});

visual("test_sidebar_mobile_drawer", PHONE, async (page, capture) => {
  await openSidebar(page);
  await page.locator('button[aria-controls="session-sidebar-mobile"]').press("Enter");
  await expect(page.locator(".mantine-Drawer-root #session-sidebar-mobile")).toBeVisible();
  await expect(page.locator(".mantine-Drawer-content")).toHaveCSS("opacity", "1");
  await expect(page.locator(".mantine-Drawer-close")).toBeFocused();
  await captureApp(page, capture);
});
