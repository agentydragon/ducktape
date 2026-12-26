// @vitest-environment happy-dom
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { followResponse, STREAM_FRAME_REJECTED, type StreamConnection } from "./stream_reader";
import { type HttpStream, stubHttpStreams } from "./http_stream_fixture";

let fetchMock: ReturnType<typeof stubHttpStreams>;
let frames: string[] = [];
let connections: StreamConnection[] = [];
let stop: () => void = () => undefined;

beforeEach(() => {
  vi.useFakeTimers();
  fetchMock = stubHttpStreams();
});

afterEach(() => {
  stop();
  frames = [];
  connections = [];
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

/** Follows a test stream whose every chunk of text is one frame. */
function follow(): void {
  stop = followResponse("/test/stream", {
    accept: "text/plain",
    frames: (body) => body,
    onFrame: (frame) => frames.push(frame),
    onConnection: (connection) => connections.push(connection),
  });
}

async function settle(): Promise<void> {
  await vi.advanceTimersByTimeAsync(0);
}

function served(index: number): HttpStream {
  const stream = fetchMock.served[index];
  if (stream === undefined) throw new Error(`request ${index} was not made`);
  return stream;
}

it("reports when the stream stopped being live and how often it has failed since", async () => {
  const start = Date.now();
  follow();
  await settle();
  await vi.advanceTimersByTimeAsync(1_000);
  served(0).drop();
  await settle();
  // The backoff after a first failure is under a second.
  await vi.advanceTimersByTimeAsync(1_000);
  served(1).write("frame");
  await settle();
  await vi.advanceTimersByTimeAsync(2_000);
  served(1).end();
  await settle();
  await vi.advanceTimersByTimeAsync(1_000);
  served(2).drop();
  await settle();

  expect(connections).toEqual([
    { phase: "connecting", since: start },
    // A first connection that fails is down from when it began.
    { phase: "reconnecting", since: start, attempt: 1, lastError: "test stream dropped" },
    { phase: "live", since: expect.any(Number) },
    // A body the server ended carries no error.
    { phase: "reconnecting", since: expect.any(Number), attempt: 1, lastError: null },
    { phase: "reconnecting", since: connections[3]?.since, attempt: 2, lastError: "test stream dropped" },
  ]);
  expect(frames).toEqual(["frame"]);
});

it("reconnects when a watch never sends its first frame, then leaves a live watch open", async () => {
  stop = followResponse("/test/stream", {
    accept: "text/plain",
    frames: (body) => body,
    initialFrameTimeoutMs: 5_000,
    onFrame: (frame) => frames.push(frame),
    onConnection: (connection) => connections.push(connection),
  });
  await settle();
  await vi.advanceTimersByTimeAsync(5_000);
  expect(served(0).signal?.aborted).toBe(true);
  expect(connections.at(-1)).toMatchObject({
    phase: "reconnecting",
    lastError: "stream did not send an initial frame",
  });
  await vi.advanceTimersByTimeAsync(1_000);
  served(1).write("snapshot");
  await settle();
  await vi.advanceTimersByTimeAsync(5_000);
  expect(served(1).signal?.aborted).toBe(false);
  expect(frames).toEqual(["snapshot"]);
});

it("reconnects after an established stream stops sending frames, resetting the deadline on each frame", async () => {
  stop = followResponse("/test/stream", {
    accept: "text/plain",
    frames: (body) => body,
    idleTimeoutMs: 5_000,
    onFrame: (frame) => frames.push(frame),
    onConnection: (connection) => connections.push(connection),
  });
  await settle();
  served(0).write("snapshot");
  await settle();
  await vi.advanceTimersByTimeAsync(4_000);
  served(0).write("heartbeat");
  await settle();
  await vi.advanceTimersByTimeAsync(4_000);
  expect(served(0).signal?.aborted).toBe(false);
  await vi.advanceTimersByTimeAsync(1_000);
  expect(served(0).signal?.aborted).toBe(true);
  expect(connections.at(-1)).toMatchObject({ phase: "reconnecting", lastError: "stream stopped sending frames" });
});

it("sends the browser to log in when the login has expired, and connects no more", async () => {
  const replace = vi.fn();
  vi.stubGlobal("location", { pathname: "/", hash: "#/actions", replace });
  fetchMock.fetch.mockResolvedValue(Response.json({ detail: "test session expired" }, { status: 401 }));
  follow();
  await vi.advanceTimersByTimeAsync(60_000);

  expect(replace.mock.calls).toEqual([["/auth/login"]]);
  expect(fetchMock.fetch).toHaveBeenCalledOnce();
  expect(connections.map(({ phase }) => phase)).toEqual(["connecting"]);
});

it("reports why a request was refused, and retries after a backoff that doubles until a connection goes live", async () => {
  // The first four connections are refused, the fifth answered.
  for (let refused = 0; refused < 4; refused++)
    fetchMock.fetch.mockImplementationOnce(() => Promise.resolve(new Response("test refusal", { status: 503 })));
  // The longest jitter, so each delay is its whole ceiling.
  vi.spyOn(Math, "random").mockReturnValue(1);
  follow();
  await settle();
  expect(connections.at(-1)).toMatchObject({ phase: "reconnecting", lastError: expect.stringContaining("503") });
  for (const ceiling of [1_000, 2_000, 4_000, 8_000]) {
    const made = fetchMock.fetch.mock.calls.length;
    await vi.advanceTimersByTimeAsync(ceiling - 1);
    expect(fetchMock.fetch).toHaveBeenCalledTimes(made);
    await vi.advanceTimersByTimeAsync(1);
    expect(fetchMock.fetch).toHaveBeenCalledTimes(made + 1);
  }

  served(0).write("frame");
  await settle();
  expect(connections.at(-1)?.phase).toBe("live");
  served(0).end();
  await settle();
  // A connection that went live starts the backoff over.
  await vi.advanceTimersByTimeAsync(1_000);
  expect(fetchMock.fetch).toHaveBeenCalledTimes(6);
});

it("keeps doubling the backoff while a frame's consumer throws, though frames arrive, and says so", async () => {
  let readable = false;
  const rejections = vi.fn();
  const listening = new AbortController();
  window.addEventListener(STREAM_FRAME_REJECTED, rejections, { signal: listening.signal });
  vi.spyOn(Math, "random").mockReturnValue(1);
  stop = followResponse("/test/stream", {
    accept: "text/plain",
    frames: (body) => body,
    onFrame: (frame) => {
      // As a tab from before a rollout reads a frame shape it does not know.
      if (!readable) throw new Error("test frame this build cannot read");
      frames.push(frame);
    },
    onConnection: (connection) => connections.push(connection),
  });
  await settle();
  for (const [index, ceiling] of [1_000, 2_000, 4_000, 8_000].entries()) {
    served(index).write("unreadable frame");
    await settle();
    await vi.advanceTimersByTimeAsync(ceiling - 1);
    expect(fetchMock.fetch).toHaveBeenCalledTimes(index + 1);
    await vi.advanceTimersByTimeAsync(1);
    expect(fetchMock.fetch).toHaveBeenCalledTimes(index + 2);
  }
  expect(rejections).toHaveBeenCalledTimes(4);

  // A connection whose frames are handled starts the backoff over.
  readable = true;
  served(4).write("frame");
  await settle();
  served(4).end();
  await settle();
  await vi.advanceTimersByTimeAsync(1_000);
  expect(fetchMock.fetch).toHaveBeenCalledTimes(6);
  expect(frames).toEqual(["frame"]);
  expect(rejections).toHaveBeenCalledTimes(4);
  listening.abort();
});

it("connects again at once when the browser is back online or the page back in view", async () => {
  const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
  follow();
  await settle();
  // A connection in flight is not doubled.
  window.dispatchEvent(new Event("online"));
  await settle();
  expect(fetchMock.fetch).toHaveBeenCalledTimes(1);

  served(0).end();
  await settle();
  window.dispatchEvent(new Event("online"));
  await settle();
  expect(fetchMock.fetch).toHaveBeenCalledTimes(2);

  served(1).end();
  await settle();
  document.dispatchEvent(new Event("visibilitychange"));
  await settle();
  expect(fetchMock.fetch).toHaveBeenCalledTimes(2);
  visibility.mockReturnValue("visible");
  document.dispatchEvent(new Event("visibilitychange"));
  await settle();
  expect(fetchMock.fetch).toHaveBeenCalledTimes(3);

  // Nor do the backoffs those cut short connect again later.
  await vi.advanceTimersByTimeAsync(60_000);
  expect(fetchMock.fetch).toHaveBeenCalledTimes(3);
});

it("ends the connection when a frame's consumer throws, and reconnects", async () => {
  stop = followResponse("/test/stream", {
    accept: "text/plain",
    frames: (body) => body,
    onFrame: () => {
      throw new Error("test consumer failure");
    },
    onConnection: (connection) => connections.push(connection),
  });
  await settle();
  served(0).write("frame");
  await settle();

  expect(served(0).signal?.aborted).toBe(true);
  expect(connections.at(-1)).toMatchObject({ phase: "reconnecting", lastError: "test consumer failure" });
  await vi.advanceTimersByTimeAsync(1_000);
  expect(fetchMock.fetch).toHaveBeenCalledTimes(2);
});

it("aborts the request in flight when stopped, and connects nothing more", async () => {
  follow();
  await settle();
  stop();
  window.dispatchEvent(new Event("online"));
  await vi.advanceTimersByTimeAsync(60_000);

  expect(served(0).signal?.aborted).toBe(true);
  expect(fetchMock.fetch).toHaveBeenCalledOnce();
});
