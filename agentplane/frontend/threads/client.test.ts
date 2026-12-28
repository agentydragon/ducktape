// @vitest-environment happy-dom
import { IDBFactory } from "fake-indexeddb";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, expect, it, vi } from "vitest";

import { SessionDispatcherService } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { ThreadService } from "../../thread_service/api/threads_pb";
import { RpcStream, rpcFetch, rpcRoute } from "../testing/connect_fetch";
import { followMessages } from "./message_sync";
import { pendingThread, setupThread } from "../thread_sessions/attachments";

afterEach(() => {
  vi.unstubAllGlobals();
  sessionStorage.clear();
});

it("retries Thread setup with only the Session Identity UID and the original IDs", async () => {
  const sessionId = "test-session";
  const threadId = "test-thread";
  const identity = { name: "test-agent", uid: "test-uid" };
  const creations: unknown[] = [];
  const subscriptions: unknown[] = [];
  sessionStorage.setItem(pendingThread(sessionId), threadId);
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(SessionDispatcherService.method.getSession, () => ({ session: { sessionId, identity } })),
      rpcRoute(ThreadService.method.createThread, (request) => {
        creations.push(request);
        return { thread: { threadId, agent: identity } };
      }),
      rpcRoute(SessionDispatcherService.method.setupThreadSubscription, (request) => {
        subscriptions.push(request);
        if (subscriptions.length === 1) throw new ConnectError("lost reply", Code.Unavailable);
        return {};
      }),
    ])
  );

  await expect(setupThread(threadId, sessionId)).rejects.toMatchObject({ code: Code.Unavailable });
  expect(sessionStorage.getItem(pendingThread(sessionId))).toBe(threadId);
  await setupThread(threadId, sessionId);
  expect(sessionStorage.getItem(pendingThread(sessionId))).toBeNull();
  const creation = { threadId, agent: { uid: identity.uid, name: "" } };
  const subscription = { sessionId, threadId, expectedIdentityUid: identity.uid };
  expect(creations).toMatchObject([creation, creation]);
  expect(subscriptions).toMatchObject([subscription, subscription]);
});

it("restores only this operator's checkpoint, then replays edits without another history read", async () => {
  const indexedDB = new IDBFactory();
  vi.stubGlobal("navigator", { storageBuckets: { open: async () => ({ indexedDB }) }, onLine: true });
  const threadId = "conversation";
  const message = { messageId: "one", position: 1n, revision: 1n, change: 1n, body: "original" };
  const reads = vi.fn(() => ({ thread: { threadId, lastChange: 1n }, messages: [message] }));
  const cursors: bigint[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(ThreadService.method.readThread, reads),
      rpcRoute(ThreadService.method.watchThread, ({ afterChange }) => {
        cursors.push(afterChange);
        return new RpcStream(
          new ReadableStream({
            start(controller) {
              if (cursors.length === 2)
                controller.enqueue({ message: { ...message, revision: 2n, change: 2n, body: "edited" } });
              controller.enqueue({ thread: { threadId, lastChange: cursors.length === 2 ? 2n : 1n } });
            },
          })
        );
      }),
    ])
  );
  const views: string[] = [];
  const open = (account: string) =>
    followMessages(threadId, account, {
      onFrame: ({ messages, cached }) => views.push((cached ? "saved " : "live ") + messages[0].body),
      onConnection: () => {},
      onReset: () => {},
    });
  let stop = open("alice");
  try {
    await vi.waitFor(() => expect(views).toEqual(["live original"]));
    stop();
    stop = open("alice");
    await vi.waitFor(() => expect(views).toEqual(["live original", "saved original", "live edited"]));
    expect(reads).toHaveBeenCalledTimes(1);
    stop();
    stop = open("bob");
    await vi.waitFor(() => expect(views.at(-1)).toBe("live original"));
    expect(views).toHaveLength(4);
    expect(reads).toHaveBeenCalledTimes(2);
    expect(cursors).toEqual([1n, 1n, 1n]);
  } finally {
    stop();
  }
});
