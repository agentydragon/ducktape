// @vitest-environment happy-dom
import { Code } from "@connectrpc/connect";
import { act, type JSX } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { cleanupMounted, mountWithMantine, renderWithMantine } from "../../../util/frontend/testing/react";
import { SessionDispatcherService } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { stubRpcWatchFetch, type ServedRpcWatch } from "../testing/rpc_watch";
import { DEGRADED_AFTER_MS, streamRegistry } from "../transport/stream_status";
import { pendingThread } from "../thread_sessions/attachments";
import { useThreadAttachment, useThreadDelivery } from "../thread_sessions/links";
import { useSessionAttachments } from "../thread_sessions/watch";

const SESSION = "session-one";
const THREAD = "thread-one";
const METHOD = SessionDispatcherService.method.watchSubscriptions;
type Watch = ServedRpcWatch<typeof METHOD>;

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(10_000);
});
afterEach(async () => {
  await cleanupMounted();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  sessionStorage.clear();
});

function IndexReader({ session }: { session: string }): JSX.Element {
  const { items, current, status } = useSessionAttachments(session);
  return (
    <output id="index">
      {items?.map((item) => item.version).join(",") ?? "waiting"} {current ? "current" : status?.standing}
    </output>
  );
}

function Inspector({ session }: { session: string }): JSX.Element {
  const attachment = useThreadAttachment(session);
  return (
    <output id="inspector">
      {attachment?.id ?? "no link"}{" "}
      {attachment?.guarded === true ? "guarded" : attachment?.guarded === false ? "direct" : "waiting"}
      {attachment?.failed && " lookup failed"}
    </output>
  );
}

function Messenger({ session }: { session: string }): JSX.Element {
  const { delivery, currentSession, stale } = useThreadDelivery(THREAD, session);
  return (
    <output id="messenger">
      {delivery ?? "no delivery"} {currentSession ?? "no target"} {stale ? "stale" : "current"}
    </output>
  );
}

function upsert(watch: Watch, version: bigint, { cancelled = false, expires = false } = {}): void {
  watch.send({
    frame: {
      case: "upsert",
      value: {
        subscriptionId: "subscription-one",
        sessionId: watch.request.sessionId,
        source: { provider: { case: "threads", value: { threadId: THREAD } } },
        accepted: true,
        cancelled,
        expiresAt: expires ? { seconds: 20n } : undefined,
        version,
      },
    },
  });
}

function caughtUp(watch: Watch): void {
  watch.send({ frame: { case: "caughtUp", value: {} } });
}

async function flush(run: () => void = () => {}, advance = 0): Promise<void> {
  await act(async () => {
    run();
    await vi.advanceTimersByTimeAsync(advance);
  });
}

it("shares one watch across readers and retires it when the last reader unmounts", async () => {
  const { served } = stubRpcWatchFetch(METHOD);
  const { container, rerender, unmount } = await mountWithMantine(
    <MemoryRouter>
      <IndexReader session={SESSION} />
      <Inspector session={SESSION} />
      <Messenger session={SESSION} />
    </MemoryRouter>
  );
  await flush();
  expect(served.map((watch) => watch.request.sessionId)).toEqual([SESSION]);
  expect(streamRegistry.getStatuses().size).toBe(1);
  await flush(() => upsert(served[0]!, 1n));
  expect(container.querySelector("#index")?.textContent).toContain("waiting");
  expect(container.querySelector("#inspector")?.textContent).toBe("no link waiting");
  expect(container.querySelector("#messenger")?.textContent).toBe("no delivery no target stale");
  await flush(() => caughtUp(served[0]!));
  expect(container.querySelector("#index")?.textContent).toBe("1 current");
  expect(container.querySelector("#inspector")?.textContent).toBe(THREAD + " guarded");
  expect(container.querySelector("#messenger")?.textContent).toBe(" " + SESSION + " current");

  await rerender(
    <MemoryRouter>
      <IndexReader session={SESSION} />
      <Inspector session="session-two" />
    </MemoryRouter>
  );
  await flush();
  expect(served.map((watch) => watch.request.sessionId)).toEqual([SESSION, "session-two"]);
  expect(served[0]!.signal.aborted).toBe(false);
  expect(container.querySelector("#index")?.textContent).toBe("1 current");
  expect(container.querySelector("#inspector")?.textContent).toBe("no link waiting");

  await unmount();
  expect(served.every((watch) => watch.signal.aborted)).toBe(true);
  expect(streamRegistry.getStatuses().size).toBe(0);
});

it("retains the complete opening during reconnect, applies cancellation at caught_up, and refreshes on expiry", async () => {
  const { served } = stubRpcWatchFetch(METHOD);
  const container = await renderWithMantine(
    <MemoryRouter>
      <IndexReader session={SESSION} />
      <Inspector session={SESSION} />
      <Messenger session={SESSION} />
    </MemoryRouter>
  );
  await flush();
  await flush(() => {
    upsert(served[0]!, 1n);
    caughtUp(served[0]!);
  });
  await flush(() => served[0]!.drop(), DEGRADED_AFTER_MS);
  expect(served).toHaveLength(2);
  expect(served[1]!.request.afterVersion).toBe(0n);
  await flush(() => upsert(served[1]!, 2n, { cancelled: true }));
  expect(container.querySelector("#index")?.textContent).toBe("1 degraded");
  expect(container.querySelector("#inspector")?.textContent).toBe(THREAD + " guarded");
  expect(container.querySelector("#messenger")?.textContent).toBe(" " + SESSION + " stale");

  await flush(() => caughtUp(served[1]!));
  expect(container.querySelector("#index")?.textContent).toBe("2 current");
  expect(container.querySelector("#inspector")?.textContent).toBe(THREAD + " direct");
  expect(container.querySelector("#messenger")?.textContent).toBe("Delivery stopped no target current");

  await flush(() => upsert(served[1]!, 3n, { expires: true }));
  expect(container.querySelector("#inspector")?.textContent).toBe(THREAD + " guarded");
  await flush(() => {}, 20_000 - Date.now());
  expect(container.querySelector("#inspector")?.textContent).toBe(THREAD + " direct");
  expect(container.querySelector("#messenger")?.textContent).toBe("Delivery stopped no target current");
});

it("honors pending setup and the navigation fallback, then recovers from a failed lookup", async () => {
  const { served } = stubRpcWatchFetch(METHOD);
  sessionStorage.setItem(pendingThread("launching"), "pending-thread");
  const container = await renderWithMantine(
    <MemoryRouter initialEntries={[{ pathname: "/sessions/one", state: { fromThread: "origin-thread" } }]}>
      <div id="selected">
        <Inspector session={SESSION} />
      </div>
      <div id="launching">
        <Inspector session="launching" />
      </div>
    </MemoryRouter>
  );
  await flush();
  expect(container.querySelector("#selected output")?.textContent).toBe("no link waiting");
  expect(container.querySelector("#launching output")?.textContent).toBe("pending-thread guarded");
  const watch = served.find((request) => request.request.sessionId === SESSION)!;
  await flush(() => watch.refuse(Code.Unavailable, "fixture lookup failed"), 2_000);
  expect(container.querySelector("#selected output")?.textContent).toBe("origin-thread guarded lookup failed");
  const retry = served.filter((request) => request.request.sessionId === SESSION).at(-1)!;
  expect(retry).not.toBe(watch);
  await flush(() => caughtUp(retry));
  expect(container.querySelector("#selected output")?.textContent).toBe("no link direct");
});
