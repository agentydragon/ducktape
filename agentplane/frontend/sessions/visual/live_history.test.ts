import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { visual, desktop, mobile } from "../../../../testing/frontend_visual/visual_page";
import { RUNNING_SESSION } from "../testing/session_ids";
import type * as fixtures from "../../testing/app_fixtures";

import {
  scrollIntoToolOutput,
  toolCallIn,
  readAt,
  wheel,
  frames,
  historyOf,
  expectHistoryBottom,
  expectReadingAnchor,
  captureReadingAnchor,
  expectProjectedCursor,
  holdingStill,
} from "./history_gestures";

declare global {
  interface Window {
    liveHistoryVisual: typeof fixtures;
  }
}
vi.setConfig({ testTimeout: 90000 });
const smallMobile = { ...mobile, width: 360, height: 650 };
async function appendToolCall(live: LiveControls, name: string) {
  const itemId = `resize-tool-${name}`;
  await live.itemStarted(itemId, "tool", "Bash");
  const args = {
    command: Array.from({ length: 24 }, (_, index) => index)
      .map((number) => `echo command line ${number}`)
      .join("\n"),
    description: `Run tool ${name}`,
  };
  await live.toolArguments(itemId, JSON.stringify(args));
  const output = Array.from({ length: 60 }, (_, index) => index)
    .map((number) => `output line ${number}`)
    .join("\n");
  return await live.toolCompleted(itemId, output, true);
}
async function appendRunAmongRows(page: Page, live: LiveControls, { below }: { below: number }) {
  await appendMessages(
    live,
    "above",
    Array.from({ length: 25 }, (_, index) => index)
  );
  let cursor = 0;
  for (const name of ["a", "b", "c"] as const) {
    cursor = await appendToolCall(live, name);
  }
  if (below) {
    cursor = await appendMessages(
      live,
      "below",
      Array.from({ length: below }, (_, index) => index)
    );
  }
  await expectProjectedCursor(page, cursor);
  await expect(historyOf(page)).toHaveAttribute("data-layout-settled", "true");
}
async function appendMessages(live: LiveControls, prefix: string, numbers: number[]) {
  let cursor = 0;
  for (const number of numbers) {
    const text =
      `Window message ${number.toString().padStart(3, "0")}: ` +
      "measured variable-height text ".repeat((number % 4) + 1);
    cursor = await live.message(`${prefix}-${number.toString().padStart(3, "0")}`, text);
  }
  return cursor;
}
visual(
  "test_streaming_message_taller_than_the_viewport_keeps_its_growing_tail_visible",
  "both",
  async (page, capture) => {
    const live = await openLiveSession(page);
    const history = historyOf(page);
    await live.itemStarted("growing-tail", "assistant");
    for (const number of Array.from({ length: 3 }, (_, index) => index)) {
      const paragraphs = Array.from({ length: 8 }, (_, index) => index)
        .map((_) => "A paragraph in the growing streaming message. ".repeat(16))
        .join("\n\n");
      const marker = `Visible streaming end ${number}.`;
      const cursor = await live.textDelta(
        "growing-tail",
        `

${paragraphs}

${marker}`
      );
      await expectProjectedCursor(page, cursor);
      await expect(history.getByText(marker, { exact: true })).toBeVisible();
      await expect(history).toHaveAttribute("data-layout-settled", "true");
      expect(
        await history
          .locator(".ui-markdown")
          .last()
          .evaluate(
            (message) =>
              message.getBoundingClientRect().height > message.closest('[aria-label="Session history"]')!.clientHeight
          )
      ).toBeTruthy();
      await expectHistoryBottom(page);
    }
    await capture({ label: "Following the end of one tall streaming message" });
  }
);

for (const [id0, screen, resizedViewport] of [
  ["desktop", desktop, { ...desktop, height: smallMobile.height }],
  ["phone", mobile, smallMobile],
] as const) {
  visual(
    "test_session_follows_bottom_until_reader_scrolls_up" + "[" + id0 + "]",
    screen,
    async (page, capture, viewport) => {
      const live = await openLiveSession(page);
      const history = historyOf(page);
      for (const number of Array.from({ length: 52 }, (_, index) => index)) {
        const text =
          `Test earlier message ${number}

` + "A retained paragraph for the reading viewport. ".repeat(8);
        await live.message(`test-scroll-item-${number}`, text);
      }
      await live.itemStarted("test-scroll-tail", "assistant");
      await expectProjectedCursor(page, await live.textDelta("test-scroll-tail", "Test tail seed"));
      await expect(page.getByText("Test tail seed", { exact: true })).toHaveCount(1);
      await page.waitForFunction(() => {
        const area = document.querySelector<HTMLElement>('[aria-label="Session history"]')!;
        return area.scrollHeight > area.clientHeight * 2 && area.scrollHeight - area.clientHeight - area.scrollTop <= 2;
      });
      for (const number of Array.from({ length: 5 }, (_, index) => index)) {
        await live.textDelta(
          "test-scroll-tail",
          `

Test streaming paragraph ${number}`
        );
      }
      await expect(page.getByText("Test streaming paragraph 4", { exact: true })).toHaveCount(1);
      await expectHistoryBottom(page);
      await page.setViewportSize(resizedViewport);
      await expectHistoryBottom(page);
      await history.hover();
      const gesture = await history.evaluateHandle((area) => window.__sessionPage.scrollEnded(area));
      await page.mouse.wheel(0, -600);
      await gesture.evaluate((gesture) => gesture.ended);
      const readingAnchor = await captureReadingAnchor(history);
      await gesture.dispose();
      await expectProjectedCursor(page, await live.textDelta("test-scroll-tail", "\n\nTest output while reading"));
      await expectProjectedCursor(page, await live.message("test-scroll-next", "Test new message while reading"));
      await frames(page);
      await expectReadingAnchor(page, readingAnchor);
      await page.setViewportSize({ ...resizedViewport, height: resizedViewport.height + 50 });
      await frames(page);
      await expectReadingAnchor(page, readingAnchor);
      const previousBottom = await history.evaluate((area) => area.scrollHeight - area.clientHeight);
      await history
        .locator(".ui-markdown")
        .first()
        .evaluate((message) => {
          const area = message.closest('[aria-label="Session history"]')!;
          message.style.minHeight = `${area.scrollHeight}px`;
        });
      await frames(page);
      expect((await history.evaluate((area) => area.scrollTop)) > previousBottom).toBeTruthy();
      await expectReadingAnchor(page, readingAnchor);
      expect(
        (await history.evaluate((area) => area.scrollHeight - area.clientHeight - area.scrollTop)) > 24
      ).toBeTruthy();
      await history.evaluate((area) => {
        area.scrollTo({ top: area.scrollHeight });
        const message = [...area.querySelectorAll<HTMLElement>(".ui-markdown")].at(-1)!;
        message.style.minHeight = `${message.offsetHeight + 240}px`;
      });
      await expectHistoryBottom(page);
      await expectProjectedCursor(page, await live.textDelta("test-scroll-tail", "\n\nTest following again"));
      await expect(page.getByText("Test following again", { exact: true })).toHaveCount(1);
      await expectHistoryBottom(page);
      await page.setViewportSize(viewport);
      await expectHistoryBottom(page);
    }
  );
}

visual("test_a_row_resizing_above_an_upward_scroll_keeps_the_readers_place", "both", async (page) => {
  const live = await openLiveSession(page);
  await expectProjectedCursor(
    page,
    await appendMessages(
      live,
      "scroll-resize",
      Array.from({ length: 40 }, (_, index) => index)
    )
  );
  const history = historyOf(page);
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  await wheel(page, -200);
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  const gestureDistance = 120;
  const state = await history.evaluateHandle((area, distance) => {
    const top = area.getBoundingClientRect().top;
    const rows = [...area.querySelectorAll<HTMLElement>("[data-session-anchor]")];
    // Keep the row above the viewport for the entire upward gesture. A nearby row
    // can enter the viewport before its ResizeObserver measurement is delivered.
    const growing = rows.filter((row) => row.getBoundingClientRect().bottom <= top - distance - 2).at(-1)!;
    const anchor = rows.find((row) => row.getBoundingClientRect().bottom > top);
    if (!growing || !anchor) throw new Error("the resize needs mounted rows above the reader");
    const state = {
      area,
      growing,
      anchor,
      top: anchor.getBoundingClientRect().top,
      scrollTop: area.scrollTop,
      events: [] as string[],
      ended: new Promise<void>((resolve) =>
        area.addEventListener("scrollend", () => {
          state.events.push("scrollend");
          if (state.events.includes("resized")) resolve();
        })
      ),
    };
    area.addEventListener("wheel", () => state.events.push("wheel"));
    return state;
  }, gestureDistance);
  const initialTop = await state.evaluate((state) => state.scrollTop);
  const bounds = await history.boundingBox();
  if (!bounds) throw new Error("Missing bounds");
  const cdp = await page.context().newCDPSession(page);
  const gesture = cdp.send("Input.synthesizeScrollGesture", {
    x: bounds.x + bounds.width / 2,
    y: bounds.y + bounds.height / 2,
    gestureSourceType: "mouse",
    preventFling: true,
    speed: 60,
    yDistance: gestureDistance,
  });
  try {
    await page.waitForFunction(
      (initial) => document.querySelector<HTMLElement>('[aria-label="Session history"]')!.scrollTop < initial,
      initialTop
    );
    await state.evaluate((state) => {
      const { area, growing } = state;
      if (growing.getBoundingClientRect().bottom > area.getBoundingClientRect().top)
        throw new Error("the growing row must still be above the viewport");
      const height = growing.getBoundingClientRect().height;
      const observer = new ResizeObserver(() => {
        if (growing.getBoundingClientRect().height < height + 599) return;
        observer.disconnect();
        state.events.push("resized");
      });
      observer.observe(growing);
      growing.style.minHeight = `${height + 600}px`;
    });
  } finally {
    await gesture;
    await cdp.detach();
  }
  await state.evaluate((state) => state.ended);
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  const outcome = await state.evaluate((state) => ({
    events: state.events,
    connected: state.anchor.isConnected,
    movement: state.anchor.getBoundingClientRect().top - state.top,
  }));
  await state.dispose();
  const resized = outcome.events.indexOf("resized");
  expect(outcome.events.slice(0, resized).includes("wheel")).toBeTruthy();
  expect(outcome.events.slice(resized + 1).includes("wheel")).toBeTruthy();
  expect(outcome.events.at(-1)!).toEqual("scrollend");
  expect(outcome.connected).toBeTruthy();
  expect(Math.abs(outcome.movement - gestureDistance) <= 2).toBeTruthy();
});

visual("test_a_reader_can_scroll_up_through_an_unsent_message_taller_than_the_view", desktop, async (page) => {
  const live = await openLiveSession(page);
  await page.evaluate((value) => window.liveHistoryVisual.set(value), "commandAdmissionTimedOut" as const);
  const composer = page.getByRole("textbox", { name: "Message", exact: true });
  await composer.fill(
    Array.from({ length: 100 }, (_, index) => index)
      .map((number) => `Test unsent line ${number}`)
      .join("\n")
  );
  await composer.press("Enter");
  await expect(page.getByRole("button", { name: "Retry", exact: true })).toBeEnabled();
  const history = historyOf(page);
  const unsent = history.getByRole("region", { name: "Input messages", exact: true });
  await expectHistoryBottom(page);
  expect(
    await unsent.evaluate(
      (tail: HTMLElement) => tail.offsetHeight > tail.closest('[aria-label="Session history"]')!.clientHeight + 400
    )
  ).toBeTruthy();
  await wheel(page, -300);
  await expect(history).toHaveAttribute("data-scroll-mode", "reading");
  await expect(history).toHaveAttribute("data-layout-settled", "true");
  expect((await history.evaluate((area) => area.scrollHeight - area.clientHeight - area.scrollTop)) > 24).toBeTruthy();
  const extent = await history.evaluate((area) => area.scrollHeight);
  await holdingStill(page, unsent, async () => {
    await expectProjectedCursor(
      page,
      await appendMessages(
        live,
        "unsent-tail-reader",
        Array.from({ length: 1 }, (_, index) => index)
      )
    );
    await page.waitForFunction(
      (extent) => document.querySelector<HTMLElement>('[aria-label="Session history"]')!.scrollHeight > extent,
      extent
    );
  });
});

visual("test_small_upward_scroll_stays_detached_when_tail_streams", desktop, async (page) => {
  const live = await openLiveSession(page);
  let cursor = 0;
  for (const number of Array.from({ length: 18 }, (_, index) => index)) {
    cursor = await live.message(
      `slow-scroll-item-${number}`,
      `Earlier message ${number}. ` + "A retained paragraph. ".repeat(8)
    );
  }
  await expectProjectedCursor(page, cursor);
  await live.itemStarted("slow-scroll-tail", "assistant");
  await expectProjectedCursor(page, await live.textDelta("slow-scroll-tail", "Tail seed"));
  const history = historyOf(page);
  await expectHistoryBottom(page);
  await frames(page);
  const initialScrollTop = await history.evaluate((area) => area.scrollTop);
  const gesture = await history.evaluateHandle((area) => {
    const state = {
      events: [] as string[],
      ended: new Promise<void>((resolve) => {
        area.addEventListener(
          "scrollend",
          () => {
            state.events.push("scrollend");
            resolve();
          },
          { once: true }
        );
      }),
    };
    const observer = new MutationObserver(() => {
      if (area.textContent.includes("Small-scroll stream update")) {
        observer.disconnect();
        requestAnimationFrame(() => state.events.push("stream-rendered"));
      }
    });
    observer.observe(area, { subtree: true, childList: true, characterData: true });
    return state;
  });
  const bounds = await history.boundingBox();
  if (!bounds) throw new Error("Missing bounds");
  const cdp = await page.context().newCDPSession(page);
  const scrollGesture = cdp.send("Input.synthesizeScrollGesture", {
    x: bounds.x + bounds.width / 2,
    y: bounds.y + bounds.height / 2,
    gestureSourceType: "mouse",
    preventFling: true,
    speed: 10,
    yDistance: 20,
  });
  try {
    await page.waitForFunction((initial) => {
      const area = document.querySelector<HTMLElement>('[aria-label="Session history"]')!;
      const gap = area.scrollHeight - area.scrollTop - area.clientHeight;
      return area.scrollTop < initial && gap > 0 && gap < 24;
    }, initialScrollTop);
    const tailMarkdown = history.locator(".ui-markdown").last();
    const previousHeight = await tailMarkdown.evaluate((message) => message.getBoundingClientRect().height);
    const updated = await live.textDelta(
      "slow-scroll-tail",
      "\n\nSmall-scroll stream update\n\n" + "Streaming continuation. ".repeat(240)
    );
    await expectProjectedCursor(page, updated);
    await expect(page.getByText("Small-scroll stream update", { exact: true })).toHaveCount(1);
    await page.waitForFunction((previous) => {
      const messages = document.querySelectorAll('[aria-label="Session history"] .ui-markdown');
      return messages.length > 0 && messages[messages.length - 1].getBoundingClientRect().height > previous + 24;
    }, previousHeight);
    await frames(page);
  } finally {
    await scrollGesture;
    await cdp.detach();
  }
  await gesture.evaluate((state) => state.ended);
  const eventsAfterScrollend = await gesture.evaluate((state) => state.events);
  expect(eventsAfterScrollend.indexOf("stream-rendered") < eventsAfterScrollend.indexOf("scrollend")).toBeTruthy();
  await frames(page);
  const bottomGap = await history.evaluate((area) => area.scrollHeight - area.scrollTop - area.clientHeight);
  expect(bottomGap > 24).toBeTruthy();
  await gesture.dispose();
});

visual("test_opening_a_call_while_output_streams_in_keeps_it_collapsible", desktop, async (page) => {
  const live = await openLiveSession(page);
  await appendRunAmongRows(page, live, { below: 40 });
  const run = historyOf(page).locator("[data-session-anchor]").filter({ hasText: "3 tool calls" });
  await readAt(page, run, 0.1);
  const [call, card] = toolCallIn(run, "a");
  const showAll = call.getByRole("button", { name: "Show all 60 lines" });
  const delivered = await streamOutput(page, async (threeDelivered) => {
    await holdingStill(
      page,
      run,
      async () => {
        await run.locator(".ui-disclosure-summary").first().click();
        await expect(call).toBeVisible();
      },
      false
    );
    await holdingStill(
      page,
      card,
      async () => {
        await call.locator(".ui-disclosure-summary").first().click();
        await expect(showAll).toBeVisible();
      },
      false
    );
    await threeDelivered;
    await readAt(page, showAll, 0.3);
    const [collapse, _] = await scrollIntoToolOutput(page, call, showAll);
    await collapse.click();
    await expect(collapse).toHaveAttribute("aria-expanded", "false");
  });
  expect(delivered.length >= 3).toBeTruthy();
});

for (const leaving of ["opening a row", "scrolling up"] as const) {
  visual(
    "test_a_reader_away_from_the_end_of_a_live_session_can_jump_back_to_it" + "[" + leaving + "]",
    "both",
    async (page) => {
      const live = await openLiveSession(page);
      await appendRunAmongRows(page, live, { below: 8 });
      const history = historyOf(page);
      const jump = page.getByRole("button", { name: "Jump to latest" });
      await expectHistoryBottom(page);
      await expect(jump).toHaveCount(0);
      if (leaving === "opening a row") {
        await history
          .locator("[data-session-anchor]")
          .filter({ hasText: "3 tool calls" })
          .locator(".ui-disclosure-summary")
          .first()
          .click();
      } else {
        await wheel(page, -1500);
      }
      await expect(jump).toBeVisible();
      await expectProjectedCursor(
        page,
        await appendMessages(
          live,
          "arriving",
          Array.from({ length: 3 }, (_, index) => index)
        )
      );
      expect(
        (await history.evaluate((area) => area.scrollHeight - area.clientHeight - area.scrollTop)) > 24
      ).toBeTruthy();
      await jump.click();
      await expectHistoryBottom(page);
      await expect(jump).toHaveCount(0);
      await expectProjectedCursor(
        page,
        await appendMessages(
          live,
          "following-again",
          Array.from({ length: 6 - 3 }, (_, index) => index + 3)
        )
      );
      await expectHistoryBottom(page);
    }
  );
}

type LiveControls = Awaited<ReturnType<typeof openLiveSession>>;
async function openLiveSession(page: Page) {
  await page.evaluate(() => window.liveHistoryVisual.liveSession());
  const live = {
    itemStarted: (id: string, kind: "assistant" | "tool", tool = "") =>
      page.evaluate(({ id, kind, tool }) => window.liveHistoryVisual.startItem(id, kind, tool), { id, kind, tool }),
    textDelta: (id: string, text: string) =>
      page.evaluate(({ id, text }) => window.liveHistoryVisual.live().textDelta(id, text), { id, text }),
    toolArguments: (id: string, text: string) =>
      page.evaluate(({ id, text }) => window.liveHistoryVisual.live().toolArguments(id, text), { id, text }),
    toolCompleted: (id: string, text: string, ok: boolean) =>
      page.evaluate(({ id, text, ok }) => window.liveHistoryVisual.live().toolCompleted(id, text, ok), {
        id,
        text,
        ok,
      }),
    message: async (id: string, text: string) => {
      await live.itemStarted(id, "assistant");
      return page.evaluate(({ id, text }) => window.liveHistoryVisual.live().textCompleted(id, text), { id, text });
    },
  };
  await live.message("retained-prefix", "Test retained prefix");
  await page.evaluate((id) => window.liveHistoryVisual.mountApp("/sessions/" + id), RUNNING_SESSION);
  await expect(page.getByText("Test retained prefix", { exact: true })).toBeVisible();
  return live;
}
async function streamOutput(page: Page, act: (ready: Promise<void>) => Promise<void>) {
  await page.evaluate(() => {
    const api = window.liveHistoryVisual;
    api.startItem("resize-live", "tool", "Bash");
    api.live().toolArguments("resize-live", JSON.stringify({ command: "tail -f /var/log/test.log" }));
  });
  const delivered: number[] = [];
  let stop = false;
  let ready!: () => void;
  const three = new Promise<void>((resolve) => {
    ready = resolve;
  });
  const streaming = (async () => {
    while (!stop) {
      const cursor = await page.evaluate(
        (count) => window.liveHistoryVisual.live().toolOutputDelta("resize-live", "streamed line " + count + "\n"),
        delivered.length
      );
      await expectProjectedCursor(page, cursor);
      delivered.push(cursor);
      if (delivered.length === 3) ready();
    }
  })();
  try {
    await Promise.race([act(three), streaming]);
  } finally {
    stop = true;
    await streaming;
  }
  return delivered;
}
