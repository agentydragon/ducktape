// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { afterEach, expect, it, vi } from "vitest";

import { MailboxSubscriptionSchema } from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { stubWatchFetch } from "../testing/watch";
import {
  dispatcherSubscriptionState,
  followDispatcherSubscriptions,
  PROVIDER_STATUS_IDS,
  providerStatusIds,
} from "./dispatcher_subscriptions";

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("upserts by subscription and resumes after the last version", async () => {
  vi.useFakeTimers();
  const fetch = stubWatchFetch();
  const rows = new Map<string, bigint>();
  const none = vi.fn();
  const stop = followDispatcherSubscriptions(
    "session/one",
    (subscription) => rows.set(subscription.subscriptionId, subscription.version),
    none,
    () => undefined
  );
  try {
    await vi.advanceTimersByTimeAsync(0);
    const first = fetch.served[0]!;
    expect(first.url.pathname).toBe("/upstream/dispatcher/v1/sessions/session%2Fone/subscriptions:watch");
    expect(first.url.searchParams.get("after_version")).toBe("0");
    first.send({ upsert: { subscriptionId: "a", version: "1" } });
    first.send({ upsert: { subscriptionId: "b", version: "2" } });
    first.send({ caughtUp: {} });
    first.send({ upsert: { subscriptionId: "a", version: "3" } });
    first.end();
    await vi.advanceTimersByTimeAsync(1_000);
    expect(rows).toEqual(
      new Map([
        ["a", 3n],
        ["b", 2n],
      ])
    );
    expect(fetch.served[1]!.url.searchParams.get("after_version")).toBe("3");
    expect(none).not.toHaveBeenCalled();
  } finally {
    stop();
  }
});

it("reports no subscriptions while Dispatcher subscription management is disabled", async () => {
  vi.useFakeTimers();
  const fetch = stubWatchFetch();
  const none = vi.fn();
  const stop = followDispatcherSubscriptions(
    "session",
    () => undefined,
    none,
    () => undefined
  );
  try {
    await vi.advanceTimersByTimeAsync(0);
    fetch.served[0]!.write('{"error":{"code":14,"message":"Dispatcher subscription management is disabled"}}\n');
    fetch.served[0]!.end();
    await vi.advanceTimersByTimeAsync(1_000);
    expect(none).toHaveBeenCalledTimes(1);
    expect(fetch.served[1]!.url.searchParams.get("after_version")).toBe("0");
  } finally {
    stop();
  }
});

it.each([
  [{ cancelled: true, accepted: true }, "cancelled"],
  [{ accepted: false }, "rejected"],
  [{ accepted: true, expiresAt: timestampFromMs(1_000) }, "expired"],
  [{ expiresAt: timestampFromMs(1_000) }, "expired"],
  [{ accepted: true, expiresAt: timestampFromMs(3_000) }, "accepted"],
  [{ expiresAt: timestampFromMs(3_000) }, "pending decision"],
] as const)("derives the state of %o at a fixed time", (fields, state) => {
  expect(dispatcherSubscriptionState(create(MailboxSubscriptionSchema, fields), 2_000)).toBe(state);
});

it("follows the provider status of live watches with a set a version bump does not change", () => {
  const watch = (id: string, version: number, fields: object = {}) =>
    create(MailboxSubscriptionSchema, {
      subscriptionId: id,
      version: BigInt(version),
      expiresAt: timestampFromMs(3_000),
      ...fields,
    });
  const held = [
    watch("b", 2, { accepted: true }),
    watch("a", 1),
    watch("cancelled", 3, { cancelled: true }),
    watch("rejected", 4, { accepted: false }),
    watch("expired", 5, { expiresAt: timestampFromMs(1_000) }),
  ];
  expect(providerStatusIds(held, 2_000)).toEqual(["a", "b"]);
  expect(providerStatusIds([watch("b", 9, { accepted: true }), ...held.slice(1)], 2_000)).toEqual(["a", "b"]);
});

it("keeps the newest watches within the provider status limit", () => {
  const held = Array.from({ length: PROVIDER_STATUS_IDS + 1 }, (_, index) =>
    create(MailboxSubscriptionSchema, { subscriptionId: `watch-${index}`, version: BigInt(index + 1) })
  );
  const ids = providerStatusIds(held, 0);
  expect(ids).toHaveLength(PROVIDER_STATUS_IDS);
  expect(ids).not.toContain("watch-0");
});
