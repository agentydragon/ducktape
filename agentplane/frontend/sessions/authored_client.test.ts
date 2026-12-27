// @vitest-environment happy-dom
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, expect, it, vi } from "vitest";

import { SessionDispatcherService } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { ThreadService } from "../../thread_service/api/threads_pb";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import { pendingThread, setupThread } from "./authored_client";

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
