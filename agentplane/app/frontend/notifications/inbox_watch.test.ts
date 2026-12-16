// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from "vitest";

import type { Subscription } from "../../../notification_service/api/notifications/notifications_pb";
import { stubWatchFetch } from "../testing/watch";
import type { StreamConnection } from "../transport/stream_reader";
import type { DeltaCollectionFrame } from "../transport/watch_collection";
import { followNotificationWatch, followProviderSubscriptionStatus } from "./inbox_watch";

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

it("asks the provider for each Dispatcher subscription and decodes its snapshot and changes", async () => {
  vi.useFakeTimers();
  const fetch = stubWatchFetch();
  const frames: DeltaCollectionFrame<Subscription>[] = [];
  stop = followProviderSubscriptionStatus(["test-id-a", "test-id-b"], {
    onOpen: () => undefined,
    onFrame: (frame) => frames.push(frame),
    onConnection: () => undefined,
  });
  await vi.advanceTimersByTimeAsync(0);
  const stream = fetch.served[0]!;
  expect(stream.url.pathname).toBe("/upstream/notifications/v1/providerSubscriptions:watch");
  expect(stream.url.searchParams.getAll("subscription_ids")).toEqual(["test-id-a", "test-id-b"]);
  stream.send({ snapshot: { subscriptions: [{ id: "test-id-a" }] } });
  stream.send({ delta: { upserted: [{ id: "test-id-b" }], removedIds: ["test-id-a"] } });
  await vi.advanceTimersByTimeAsync(0);
  expect(frames.map((frame) => frame.case)).toEqual(["snapshot", "delta"]);
  expect(frames[1]).toMatchObject({ value: { removed: ["test-id-a"], upserted: [{ id: "test-id-b" }] } });
});
