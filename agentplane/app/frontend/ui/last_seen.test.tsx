// @vitest-environment happy-dom
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { cleanupMounted, mountWithMantine } from "../../../../util/frontend/testing/react";

import { type StreamStatus, streamRegistry } from "../transport/stream_status";
import { LastSeen } from "./last_seen";

const clock = streamRegistry.now;

beforeEach(() => vi.useFakeTimers({ now: new Date(2026, 0, 1, 9, 0, 0) }));

afterEach(async () => {
  await cleanupMounted();
  streamRegistry.now = clock;
  vi.useRealTimers();
});

const LIVE: StreamStatus = {
  name: "Test watch",
  connection: { phase: "live", since: Date.UTC(2026, 0, 1) },
  stalled: null,
  standing: "current",
};

function off(standing: StreamStatus["standing"], since: number): StreamStatus {
  return {
    name: "Test watch",
    connection: { phase: "reconnecting", since, attempt: 2, lastError: "test connection refused" },
    stalled: null,
    standing,
  };
}

it("shows current content as is, and marks it Last seen with its age once the stream is not current", async () => {
  const view = await mountWithMantine(
    <LastSeen status={LIVE}>
      <input aria-label="Kept" defaultValue="" />
    </LastSeen>
  );
  const root = view.container.querySelector(".agentplane-last-seen");
  expect(root?.getAttribute("data-stale")).toBe("false");
  expect(view.container.textContent).not.toContain("Last seen");
  // A reconnect within the grace changes nothing on screen.
  await view.rerender(
    <LastSeen status={off("current", Date.now())}>
      <input aria-label="Kept" defaultValue="" />
    </LastSeen>
  );
  expect(view.container.textContent).not.toContain("Last seen");

  const input = view.container.querySelector("input");
  if (input === null) throw new Error("no input");
  input.value = "typed while connected";
  streamRegistry.now = () => Date.now() + 10_000;
  await view.rerender(
    <LastSeen status={off("degraded", Date.now())}>
      <input aria-label="Kept" defaultValue="" />
    </LastSeen>
  );
  expect(root?.getAttribute("data-stale")).toBe("true");
  expect(view.container.querySelector(".agentplane-last-seen-label")?.textContent).toBe("Last seen 10 s ago");
  // The content is the same element, so it keeps what it held.
  expect(view.container.querySelector("input")).toBe(input);
  expect(input.value).toBe("typed while connected");

  await view.rerender(
    <LastSeen status={LIVE}>
      <input aria-label="Kept" defaultValue="" />
    </LastSeen>
  );
  expect(root?.getAttribute("data-stale")).toBe("false");
  expect(view.container.textContent).not.toContain("Last seen");
});

it.each<[string, StreamStatus]>([
  ["connected but stalled", { ...LIVE, stalled: "test watch unhealthy", standing: "stale" }],
  [
    "still connecting, under content from a cache",
    { ...LIVE, connection: { phase: "connecting", since: Date.now() }, standing: "degraded" },
  ],
])("says Last seen without a time for a stream %s", async (_case, status) => {
  const view = await mountWithMantine(
    <LastSeen status={status}>
      <p>Kept</p>
    </LastSeen>
  );
  expect(view.container.querySelector(".agentplane-last-seen-label")?.textContent).toBe("Last seen");
});
