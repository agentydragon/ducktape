// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { cleanupMounted, mountWithMantine, renderWithMantine } from "../../../util/frontend/testing/react";

import type { StreamConnection } from "./stream_reader";
import { ConnectionIndicator } from "../shell/connection_indicator";
import { DEGRADED_AFTER_MS, STALE_AFTER_MS, streamRegistry, useStreamStatus } from "./stream_status";

const KEY = Symbol("test stream");

beforeEach(() => vi.useFakeTimers({ now: new Date(2026, 0, 1, 17, 21, 4) }));

afterEach(async () => {
  await cleanupMounted();
  streamRegistry.remove(KEY);
  vi.useRealTimers();
});

function reconnecting(since: number, attempt = 1): StreamConnection {
  return { phase: "reconnecting", since, attempt, lastError: null };
}

function standing(): string | undefined {
  return streamRegistry.getStatuses().get(KEY)?.standing;
}

it("counts a stream degraded once it has been off for the grace without a break, and stale at a minute", () => {
  const since = Date.now();
  streamRegistry.report(KEY, "Test", reconnecting(since), null);
  vi.advanceTimersByTime(DEGRADED_AFTER_MS - 2_000);
  // A later failure of the same outage does not restart its clock.
  streamRegistry.report(KEY, "Test", reconnecting(since, 2), null);
  vi.advanceTimersByTime(1_999);
  expect(standing()).toBe("current");
  vi.advanceTimersByTime(1);
  expect(standing()).toBe("degraded");
  vi.advanceTimersByTime(STALE_AFTER_MS - DEGRADED_AFTER_MS - 1);
  expect(standing()).toBe("degraded");
  vi.advanceTimersByTime(1);
  expect(standing()).toBe("stale");

  streamRegistry.report(KEY, "Test", { phase: "live", since: Date.now() }, null);
  expect(standing()).toBe("current");
});

it("never counts a stream that recovers within the grace, and gives its next drop the whole grace again", () => {
  streamRegistry.report(KEY, "Test", reconnecting(Date.now()), null);
  vi.advanceTimersByTime(DEGRADED_AFTER_MS - 1);
  streamRegistry.report(KEY, "Test", { phase: "live", since: Date.now() }, null);
  // Nothing is left to wake for.
  expect(vi.getTimerCount()).toBe(0);

  streamRegistry.report(KEY, "Test", reconnecting(Date.now()), null);
  vi.advanceTimersByTime(DEGRADED_AFTER_MS - 1);
  expect(standing()).toBe("current");
  vi.advanceTimersByTime(1);
  expect(standing()).toBe("degraded");
});

function Page({ connection, stalled = null }: { connection: StreamConnection; stalled?: string | null }): null {
  useStreamStatus("Actions", connection, stalled);
  return null;
}

it("shows nothing within the grace, then a spinner naming the stream, amber once it is stale", async () => {
  const indicator = await renderWithMantine(<ConnectionIndicator changes={[]} />);
  const page = await mountWithMantine(
    <Page connection={{ phase: "reconnecting", since: Date.now(), attempt: 3, lastError: "HTTP 503" }} />
  );
  expect(indicator.querySelector("[data-connection]")).toBeNull();

  await act(async () => vi.advanceTimersByTime(DEGRADED_AFTER_MS - 1));
  expect(indicator.querySelector("[data-connection]")).toBeNull();
  await act(async () => vi.advanceTimersByTime(1));
  const spinner = indicator.querySelector("[data-connection]");
  expect(spinner?.getAttribute("data-connection")).toBe("degraded");
  expect(spinner?.getAttribute("aria-label")).toMatch(
    /^Actions: reconnecting since 5 s ago \(.+\) · attempt 3 · HTTP 503$/
  );

  await act(async () => vi.advanceTimersByTime(STALE_AFTER_MS - DEGRADED_AFTER_MS));
  expect(indicator.querySelector("[data-connection]")?.getAttribute("data-connection")).toBe("stale");

  // The stream goes with the page that followed it.
  await page.unmount();
  expect(indicator.querySelector("[data-connection]")).toBeNull();
  expect(page.container.textContent).toBe("");
});

it("counts a connected stream stale at once when the server says its watch is failing", async () => {
  const indicator = await renderWithMantine(<ConnectionIndicator changes={[]} />);
  await renderWithMantine(
    <Page
      connection={{ phase: "live", since: Date.now() }}
      stalled="watch failing (pods failing since 2m ago: test-failure)"
    />
  );
  const spinner = indicator.querySelector("[data-connection]");
  expect(spinner?.getAttribute("data-connection")).toBe("stale");
  expect(spinner?.getAttribute("aria-label")).toContain("watch failing (pods failing since 2m ago: test-failure)");
});
