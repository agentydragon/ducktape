// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from "vitest";

import { stubWatchFetch } from "../testing/watch";
import type { StreamConnection } from "../transport/stream_reader";
import { followNotificationWatch } from "./inbox_watch";

let stop: () => void = () => undefined;
afterEach(() => {
  stop();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("keeps a quiet subscription watch open and reconnects when it closes", async () => {
  vi.useFakeTimers();
  const fetch = stubWatchFetch();
  const connections: StreamConnection[] = [];
  stop = followNotificationWatch("test-session", {
    onOpen: () => undefined,
    onFrame: () => undefined,
    onConnection: (connection) => connections.push(connection),
  });
  await vi.advanceTimersByTimeAsync(0);
  const stream = fetch.served[0];
  if (!stream) throw new Error("watch did not open");
  stream.send({ snapshot: {} });
  await vi.advanceTimersByTimeAsync(90_000);
  expect(fetch.served).toHaveLength(1);
  expect(connections.at(-1)?.phase).toBe("live");
  stream.end();
  await vi.advanceTimersByTimeAsync(1_000);
  expect(fetch.served).toHaveLength(2);
});
