// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { cleanupMounted, renderWithMantine } from "../../../../../util/frontend/testing/react";

import {
  WebPushService,
  type PushSubscriptionSchema,
} from "../../../../action_service/api/web_push/web_push_service_pb";
import { rpcFetch, rpcRoute, RpcStream, type RpcRoute } from "../../testing/connect_fetch";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { PushSettings } from "./settings";

const PUSH_SERVICE = "/upstream/actions/agentplane.action_service.WebPushService/";
const PUSH_CONFIG = `${PUSH_SERVICE}GetPushConfig`;
let restoreServiceWorker: (() => void) | undefined;

afterEach(async () => {
  try {
    await cleanupMounted();
  } finally {
    try {
      vi.unstubAllGlobals();
    } finally {
      restoreServiceWorker?.();
      restoreServiceWorker = undefined;
    }
  }
});

function mountPushSettings(): Promise<HTMLDivElement> {
  return renderWithMantine(<PushSettings />);
}

function stubRpcFetch(routes: readonly RpcRoute[], fallback?: typeof fetch): void {
  vi.stubGlobal("fetch", rpcFetch(routes, fallback));
}

type WatchReply = MessageInitShape<typeof WebPushService.method.watchPushSubscriptions.output>;
function watch(signal: AbortSignal, subscriptions?: MessageInitShape<typeof PushSubscriptionSchema>[]) {
  let controller!: ReadableStreamDefaultController<WatchReply>;
  const response = new RpcStream(
    new ReadableStream<WatchReply>({
      start(c) {
        controller = c;
        signal.addEventListener("abort", () => c.error(signal.reason), { once: true });
      },
    })
  );
  const send = (frame: WatchReply["frame"]) => controller.enqueue({ frame });
  if (subscriptions) {
    send({ case: "snapshot", value: { pushSubscriptions: subscriptions } });
    send({ case: "snapshotComplete", value: {} });
  }
  return { signal, response, send, end: () => controller.close() };
}

it("updates registered browsers from the stream without a refresh button", async () => {
  let stream: ReturnType<typeof watch> | undefined;
  stubRpcFetch([
    rpcRoute("actions", WebPushService.method.watchPushSubscriptions, (_request, signal) => {
      stream = watch(signal, []);
      return stream.response;
    }),
    rpcRoute("actions", WebPushService.method.getPushConfig, () => ({})),
    rpcRoute("actions", WebPushService.method.listPushSubscriptions, () => ({})),
  ]);
  const container = await mountPushSettings();
  expect(container.textContent).not.toContain("Refresh notification settings");
  await act(async () =>
    stream?.send({
      case: "upsert",
      value: {
        endpoint: "https://push.example/other",
        userAgent: "Another browser",
        createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
      },
    })
  );
  expect(container.textContent).toContain("Another browser");
  await act(async () => stream?.send({ case: "removedEndpoint", value: "https://push.example/other" }));
  expect(container.textContent).not.toContain("Another browser");
});

it("lists registered browsers, identifies this browser, and unregisters it locally and remotely", async () => {
  const endpoint = "https://push.example/current";
  const unsubscribe = vi.fn(async () => true);
  const registration = { pushManager: { getSubscription: async () => ({ endpoint, unsubscribe }) } };
  const previous = Object.getOwnPropertyDescriptor(navigator, "serviceWorker");
  restoreServiceWorker = () => {
    if (previous) Object.defineProperty(navigator, "serviceWorker", previous);
    else Reflect.deleteProperty(navigator, "serviceWorker");
  };
  Object.defineProperty(navigator, "serviceWorker", {
    configurable: true,
    value: { getRegistration: async () => registration },
  });
  const browser = {
    endpoint,
    userAgent: "Test browser",
    createdAt: timestampFromDate(new Date("2026-09-09T00:00:00Z")),
  };
  let registered = true;
  const deleted: string[] = [];
  stubRpcFetch([
    rpcRoute(
      "actions",
      WebPushService.method.watchPushSubscriptions,
      (_request, signal) => watch(signal, [browser]).response
    ),
    rpcRoute("actions", WebPushService.method.getPushConfig, () => ({})),
    rpcRoute("actions", WebPushService.method.listPushSubscriptions, () => ({
      pushSubscriptions: registered ? [browser] : [],
    })),
    rpcRoute("actions", WebPushService.method.deletePushSubscription, (request) => {
      registered = false;
      deleted.push(request.endpoint);
      return {};
    }),
  ]);
  const container = await mountPushSettings();
  expect(container.textContent).toContain("Test browser");
  expect(container.textContent).toContain("(this browser)");
  expect(container.textContent).toContain("Browser notifications are not configured on this server");
  expect(
    [...container.querySelectorAll("button")].find((button) => button.textContent === "Register this browser")
  ).toBeUndefined();
  const forget = [...container.querySelectorAll("button")].find((button) => button.textContent === "Forget");
  expect(forget).toBeDefined();
  await act(async () => forget?.click());
  expect(unsubscribe).toHaveBeenCalledOnce();
  expect(container.textContent).not.toContain("Test browser");
  expect(deleted).toEqual([endpoint]);
});

it.each(["Forbidden", ""])("shows which configuration read failed (status text: %s)", async (statusText) => {
  const body = { detail: { code: "operator_federation_exchange_failed" } };
  const proxy = vi.fn(async () => Response.json(body, { status: 403, statusText }));
  stubRpcFetch(
    [
      rpcRoute(
        "actions",
        WebPushService.method.watchPushSubscriptions,
        (_request, signal) => watch(signal, []).response
      ),
      rpcRoute("actions", WebPushService.method.listPushSubscriptions, () => ({})),
    ],
    proxy
  );
  const container = await mountPushSettings();
  expect(proxy).toHaveBeenCalledWith(PUSH_CONFIG, expect.anything());
  expect(container.textContent).toContain("Could not load notification configuration:");
  expect(container.textContent).not.toContain(PUSH_CONFIG);
});

it("explains pending settings and a failed load without claiming the server is unconfigured", async () => {
  let failResponse!: () => void;
  const response = new Promise<never>((_, reject) => {
    failResponse = () => reject(new ConnectError("Server unavailable", Code.Unavailable));
  });
  stubRpcFetch([
    rpcRoute("actions", WebPushService.method.watchPushSubscriptions, (_request, signal) => watch(signal, []).response),
    rpcRoute("actions", WebPushService.method.getPushConfig, () => response),
    rpcRoute("actions", WebPushService.method.listPushSubscriptions, () => ({})),
  ]);
  const container = await mountPushSettings();
  expect(container.textContent).toContain("Loading notification settings");
  expect(container.textContent).not.toContain("not configured on this server");
  expect(
    [...container.querySelectorAll("button")].find((button) => button.textContent === "Register this browser")
  ).toBeUndefined();
  await act(async () => failResponse());
  expect(container.textContent).toContain("Could not load notification settings");
  expect(container.textContent).toContain("Server unavailable");
  expect(container.textContent).not.toContain("Loading notification settings");
  expect(container.textContent).not.toContain("not configured on this server");
});

it("keeps the last device list through a reconnect's replay and fails an upsert sent before it completes", async () => {
  const kept = {
    endpoint: "https://push.example/kept",
    userAgent: "Test kept browser",
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
  };
  const early = {
    endpoint: "https://push.example/early",
    userAgent: "Test early browser",
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
  };
  const streams: ReturnType<typeof watch>[] = [];
  stubRpcFetch([
    rpcRoute("actions", WebPushService.method.watchPushSubscriptions, (_request, signal) => {
      const stream = streams.length === 0 ? watch(signal, [kept]) : watch(signal);
      streams.push(stream);
      return stream.response;
    }),
    rpcRoute("actions", WebPushService.method.getPushConfig, () => ({})),
    rpcRoute("actions", WebPushService.method.listPushSubscriptions, () => ({ pushSubscriptions: [kept] })),
  ]);
  const container = await mountPushSettings();
  await act(async () => {
    streams[0].send({ case: "reconnectRequired", value: {} });
    streams[0].end();
    await vi.waitFor(() => expect(streams[0].signal?.aborted).toBe(true));
    // Skip the reconnect backoff.
    window.dispatchEvent(new Event("online"));
    await vi.waitFor(() => expect(streams).toHaveLength(2));
  });
  await act(async () => {
    streams[1].send({ case: "snapshot", value: { pushSubscriptions: [kept] } });
    streams[1].send({ case: "upsert", value: early });
  });
  await vi.waitFor(() => expect(streams[1].signal?.aborted).toBe(true));
  expect(container.textContent).toContain("Test kept browser");
  expect(container.textContent).not.toContain("Test early browser");
});
