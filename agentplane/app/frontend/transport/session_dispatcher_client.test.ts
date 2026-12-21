// @vitest-environment happy-dom
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { followSessions, followHistoricalThreads } from "./session_dispatcher_client";
import { stubWatchFetch } from "../testing/watch";

let fetchMock: ReturnType<typeof stubWatchFetch>;
let stop: () => void = () => undefined;
const opened = vi.fn();
const applied = vi.fn();

beforeEach(() => {
  vi.useFakeTimers();
  fetchMock = stubWatchFetch();
});

afterEach(() => {
  stop();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

function follow(watch: "watchSessions" | "watchHistoricalThreads" = "watchSessions"): void {
  stop = (watch === "watchSessions" ? followSessions : followHistoricalThreads)({
    onOpen: opened,
    onFrame: applied,
    onConnection: () => undefined,
  });
}

async function settle(): Promise<void> {
  await vi.advanceTimersByTimeAsync(0);
}

it("resumes from the last applied token and keeps partial snapshots across disconnects", async () => {
  follow();
  await settle();
  const first = fetchMock.served[0]!;
  expect(first.url.pathname).toBe(
    "/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcher/WatchSessions"
  );
  expect(first.request.resumeToken).toBeUndefined();
  first.send({ session: { sessionId: "test-first-session" }, resumeToken: "test-first-token" });
  await settle();
  first.drop();
  await vi.advanceTimersByTimeAsync(1_000);
  const resumed = fetchMock.served[1]!;
  expect(resumed.request.resumeToken).toBe("test-first-token");
  resumed.send({ caughtUp: {}, resumeToken: "test-caught-up-token" });
  await settle();
  expect(opened.mock.calls).toEqual([[true], [false]]);
  expect(applied.mock.calls.map(([frame]) => frame.frame.case)).toEqual(["session", "caughtUp"]);
  resumed.send({ reconnectRequired: {}, resumeToken: "test-caught-up-token" });
  resumed.end();
  await vi.advanceTimersByTimeAsync(1_000);
  expect(fetchMock.served[2]!.request.resumeToken).toBe("test-caught-up-token");
});

it("clears a resume token rejected with INVALID_ARGUMENT", async () => {
  follow();
  await settle();
  fetchMock.served[0]!.send({ caughtUp: {}, resumeToken: "test-rejected-token" });
  await settle();
  fetchMock.served[0]!.refuse(3, "test token scope changed");
  await vi.advanceTimersByTimeAsync(3_000);
  const latest = fetchMock.served.at(-1)!;
  expect(latest.request.resumeToken).toBeUndefined();
  expect(opened.mock.calls.at(-1)).toEqual([true]);
});

it.each(["watchSessions", "watchHistoricalThreads"] as const)(
  "%s retries from the last applied checkpoint after a consumer failure",
  async (watch) => {
    follow(watch);
    await settle();
    const first = fetchMock.served[0]!;
    first.send({ caughtUp: {}, resumeToken: "test-applied-token" });
    await settle();
    applied.mockImplementationOnce(() => {
      throw new Error("test local apply failed");
    });
    const row = watch === "watchSessions" ? { session: { sessionId: "s" } } : { thread: { sessionId: "s" } };
    first.send({ ...row, resumeToken: "test-unapplied-token" });
    await vi.advanceTimersByTimeAsync(1_000);
    expect(applied).toHaveBeenCalledTimes(2);
    expect(fetchMock.served[1]!.request.resumeToken).toBe("test-applied-token");
  }
);

it("resumes historical Threads after a drop but replaces the snapshot on lease renewal", async () => {
  follow("watchHistoricalThreads");
  await settle();
  const first = fetchMock.served[0]!;
  expect(first.url.pathname).toBe(
    "/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcher/WatchHistoricalThreads"
  );
  first.send({ thread: { sessionId: "s", archived: true }, resumeToken: "partial+snapshot" });
  await settle();
  first.drop();
  await vi.advanceTimersByTimeAsync(1_000);
  const resumed = fetchMock.served[1]!;
  expect(resumed.request.resumeToken).toBe("partial+snapshot");
  resumed.send({ caughtUp: {}, resumeToken: "current" });
  resumed.send({ reconnectRequired: {}, resumeToken: "current" });
  resumed.end();
  await vi.advanceTimersByTimeAsync(1_000);
  expect(applied.mock.calls.map(([frame]) => frame.frame.case)).toEqual(["thread", "caughtUp", "reconnectRequired"]);
  expect(fetchMock.served[2]!.request.resumeToken).toBeUndefined();
  expect(opened.mock.calls).toEqual([[true], [false], [true]]);
});

it("starts a new watch without a previous browser lifetime's token", async () => {
  follow();
  await settle();
  fetchMock.served[0]!.send({ caughtUp: {}, resumeToken: "test-previous-lifetime-token" });
  await settle();
  stop();
  follow();
  await settle();
  expect(fetchMock.served[1]!.request.resumeToken).toBeUndefined();
});
