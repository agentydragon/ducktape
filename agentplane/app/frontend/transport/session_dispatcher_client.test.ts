// @vitest-environment happy-dom
import { Code } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { SessionDispatcher } from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { type ServedRpcWatch, stubRpcWatchFetch } from "../testing/rpc_watch";
import { followSessions, followHistoricalThreads } from "./session_dispatcher_client";

type SessionsWatch = ServedRpcWatch<typeof SessionDispatcher.method.watchSessions>;
type HistoricalThreadsWatch = ServedRpcWatch<typeof SessionDispatcher.method.watchHistoricalThreads>;
let sessionsWatches: SessionsWatch[] = [];
let historicalThreadsWatches: HistoricalThreadsWatch[] = [];
let stop: () => void = () => undefined;
const opened = vi.fn();
const applied = vi.fn();

beforeEach(() => {
  vi.useFakeTimers();
  sessionsWatches = [];
  historicalThreadsWatches = [];
});

afterEach(() => {
  stop();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

function follow(watch: "watchSessions" | "watchHistoricalThreads" = "watchSessions"): void {
  if (watch === "watchSessions") {
    stubRpcWatchFetch("dispatcher", SessionDispatcher.method.watchSessions, (stream) => sessionsWatches.push(stream));
  } else {
    stubRpcWatchFetch("dispatcher", SessionDispatcher.method.watchHistoricalThreads, (stream) =>
      historicalThreadsWatches.push(stream)
    );
  }
  stop = (watch === "watchSessions" ? followSessions : followHistoricalThreads)({
    onOpen: opened,
    onFrame: applied,
    onConnection: () => undefined,
  });
}

function sessionWatch(index: number): SessionsWatch {
  const stream = sessionsWatches[index];
  if (stream === undefined) throw new Error(`watch ${index} was not opened`);
  return stream;
}

function historicalThreadsWatch(index: number): HistoricalThreadsWatch {
  const stream = historicalThreadsWatches[index];
  if (stream === undefined) throw new Error(`watch ${index} was not opened`);
  return stream;
}

async function settle(): Promise<void> {
  await vi.advanceTimersByTimeAsync(0);
}

it("resumes from the last applied token and keeps partial snapshots across disconnects", async () => {
  follow();
  await settle();
  const first = sessionWatch(0);
  expect(first.request.resumeToken).toBe("");
  first.send({
    frame: { case: "session", value: { sessionId: "test-first-session" } },
    resumeToken: "test-first-token",
  });
  await settle();
  first.drop();
  await vi.advanceTimersByTimeAsync(1_000);
  const resumed = sessionWatch(1);
  expect(resumed.request.resumeToken).toBe("test-first-token");
  resumed.send({ frame: { case: "caughtUp", value: {} }, resumeToken: "test-caught-up-token" });
  await settle();
  expect(opened.mock.calls).toEqual([[true], [false]]);
  expect(applied.mock.calls.map(([frame]) => frame.frame.case)).toEqual(["session", "caughtUp"]);
  resumed.send({ frame: { case: "reconnectRequired", value: {} }, resumeToken: "test-caught-up-token" });
  resumed.end();
  await vi.advanceTimersByTimeAsync(1_000);
  expect(sessionWatch(2).request.resumeToken).toBe("test-caught-up-token");
});

it("clears a resume token rejected with INVALID_ARGUMENT", async () => {
  follow();
  await settle();
  sessionWatch(0).send({ frame: { case: "caughtUp", value: {} }, resumeToken: "test-rejected-token" });
  await settle();
  sessionWatch(0).refuse(Code.InvalidArgument, "test token scope changed");
  await vi.advanceTimersByTimeAsync(3_000);
  const latest = sessionWatch(sessionsWatches.length - 1);
  expect(latest.request.resumeToken).toBe("");
  expect(opened.mock.calls.at(-1)).toEqual([true]);
});

it.each(["watchSessions", "watchHistoricalThreads"] as const)(
  "%s retries from the last applied checkpoint after a consumer failure",
  async (watch) => {
    follow(watch);
    await settle();
    if (watch === "watchSessions") {
      sessionWatch(0).send({ frame: { case: "caughtUp", value: {} }, resumeToken: "test-applied-token" });
    } else {
      historicalThreadsWatch(0).send({ frame: { case: "caughtUp", value: {} }, resumeToken: "test-applied-token" });
    }
    await settle();
    applied.mockImplementationOnce(() => {
      throw new Error("test local apply failed");
    });
    if (watch === "watchSessions") {
      sessionWatch(0).send({
        frame: { case: "session", value: { sessionId: "s" } },
        resumeToken: "test-unapplied-token",
      });
    } else {
      historicalThreadsWatch(0).send({
        frame: { case: "thread", value: { sessionId: "s" } },
        resumeToken: "test-unapplied-token",
      });
    }
    await vi.advanceTimersByTimeAsync(1_000);
    expect(applied).toHaveBeenCalledTimes(2);
    const resumed = watch === "watchSessions" ? sessionWatch(1) : historicalThreadsWatch(1);
    expect(resumed.request.resumeToken).toBe("test-applied-token");
  }
);

it("resumes historical Threads after a drop but replaces the snapshot on lease renewal", async () => {
  follow("watchHistoricalThreads");
  await settle();
  const first = historicalThreadsWatch(0);
  first.send({ frame: { case: "thread", value: { sessionId: "s", archived: true } }, resumeToken: "partial+snapshot" });
  await settle();
  first.drop();
  await vi.advanceTimersByTimeAsync(1_000);
  const resumed = historicalThreadsWatch(1);
  expect(resumed.request.resumeToken).toBe("partial+snapshot");
  resumed.send({ frame: { case: "caughtUp", value: {} }, resumeToken: "current" });
  resumed.send({ frame: { case: "reconnectRequired", value: {} }, resumeToken: "current" });
  resumed.end();
  await vi.advanceTimersByTimeAsync(1_000);
  expect(applied.mock.calls.map(([frame]) => frame.frame.case)).toEqual(["thread", "caughtUp", "reconnectRequired"]);
  expect(historicalThreadsWatch(2).request.resumeToken).toBe("");
  expect(opened.mock.calls).toEqual([[true], [false], [true]]);
});

it("starts a new watch without a previous browser lifetime's token", async () => {
  follow();
  await settle();
  sessionWatch(0).send({ frame: { case: "caughtUp", value: {} }, resumeToken: "test-previous-lifetime-token" });
  await settle();
  stop();
  follow();
  await settle();
  expect(sessionWatch(1).request.resumeToken).toBe("");
});
