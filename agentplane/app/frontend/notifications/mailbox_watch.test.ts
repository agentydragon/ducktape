// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from "vitest";

import { stubWatchFetch } from "../testing/watch";
import { followMailboxEntries } from "./mailbox_watch";

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("retries a rejected entry from the last delivered mailbox cursor", async () => {
  vi.useFakeTimers();
  const fetch = stubWatchFetch();
  const delivered: bigint[] = [];
  let reject = true;
  const stop = followMailboxEntries(
    "session/one",
    0n,
    (entry) => {
      if (entry.cursor === 2n && reject) {
        reject = false;
        throw new Error("entry not applied");
      }
      delivered.push(entry.cursor);
    },
    () => undefined
  );
  try {
    await vi.advanceTimersByTimeAsync(0);
    const first = fetch.served[0]!;
    expect(first.url.pathname).toBe("/upstream/dispatcher/v1/sessions/session%2Fone/mailbox/entries:watch");
    first.send({ entry: { cursor: "1" } });
    first.send({ entry: { cursor: "2" } });
    await vi.advanceTimersByTimeAsync(1_000);
    const retry = fetch.served[1]!;
    expect(retry.url.searchParams.get("after_cursor")).toBe("1");
    retry.send({ entry: { cursor: "2" } });
    retry.end();
    await vi.advanceTimersByTimeAsync(1_000);
    expect(delivered).toEqual([1n, 2n]);
    expect(fetch.served[2]!.url.searchParams.get("after_cursor")).toBe("2");
  } finally {
    stop();
  }
});
