// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from "vitest";

import { SessionDispatcher } from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { stubRpcWatchFetch } from "../testing/rpc_watch";
import { followMailboxEntries } from "./mailbox_watch";

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("retries a rejected entry from the last delivered mailbox cursor", async () => {
  vi.useFakeTimers();
  const { served } = stubRpcWatchFetch("dispatcher", SessionDispatcher.method.watchMailbox);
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
    const first = served[0]!;
    expect(first.request.sessionId).toBe("session/one");
    first.send({ frame: { case: "entry", value: { cursor: 1n } } });
    first.send({ frame: { case: "entry", value: { cursor: 2n } } });
    await vi.advanceTimersByTimeAsync(1_000);
    const retry = served[1]!;
    expect(retry.request.afterCursor).toBe(1n);
    retry.send({ frame: { case: "entry", value: { cursor: 2n } } });
    retry.end();
    await vi.advanceTimersByTimeAsync(1_000);
    expect(delivered).toEqual([1n, 2n]);
    expect(served[2]!.request.afterCursor).toBe(2n);
  } finally {
    stop();
  }
});
