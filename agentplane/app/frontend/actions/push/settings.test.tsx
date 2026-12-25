// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { QueryClientProvider } from "@tanstack/react-query";
import { cleanupMounted, renderWithMantine } from "../../../../../util/frontend/testing/react";

import {
  WebPushService,
  type PushSubscriptionSchema,
} from "../../../../action_service/api/web_push/web_push_service_pb";
import { rpcFetch, rpcRoute, type RpcRoute } from "../../testing/connect_fetch";
import { rpcWatchRoute } from "../../testing/rpc_watch";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { createAppQueryClient } from "../../transport/query";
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
  return renderWithMantine(
    <QueryClientProvider client={createAppQueryClient()}>
      <PushSettings />
    </QueryClientProvider>
  );
}

function stubRpcFetch(routes: readonly RpcRoute[], fallback?: typeof fetch): void {
  vi.stubGlobal("fetch", rpcFetch(routes, fallback));
}

function subscriptions(initial: MessageInitShape<typeof PushSubscriptionSchema>[] = []) {
  const watches = rpcWatchRoute(WebPushService.method.watchPushSubscriptions, (watch) => {
    // A reconnect test controls the replacement snapshot itself.
    if (watches.served.length > 1) return;
    for (const value of initial) watch.send({ frame: { case: "upsert", value } });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  return watches;
}

it("updates registered browsers from the stream without a refresh button", async () => {
  const { route, served: streams } = subscriptions();
  stubRpcFetch([
    route,
    rpcRoute(WebPushService.method.getPushConfig, () => ({})),
    rpcRoute(WebPushService.method.listPushSubscriptions, () => ({})),
  ]);
  const container = await mountPushSettings();
  expect(container.textContent).not.toContain("Refresh notification settings");
  await act(async () =>
    streams[0].send({
      frame: {
        case: "upsert",
        value: {
          endpoint: "https://push.example/other",
          userAgent: "Another browser",
          createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
        },
      },
    })
  );
  expect(container.textContent).toContain("Another browser");
  await act(async () => streams[0].send({ frame: { case: "removedEndpoint", value: "https://push.example/other" } }));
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
    subscriptions([browser]).route,
    rpcRoute(WebPushService.method.getPushConfig, () => ({})),
    rpcRoute(WebPushService.method.listPushSubscriptions, () => ({
      pushSubscriptions: registered ? [browser] : [],
    })),
    rpcRoute(WebPushService.method.deletePushSubscription, (request) => {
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

it("holds and reports only the browser being forgotten", async () => {
  const browsers = ["first", "second"].map((name) => ({
    endpoint: `https://push.example/${name}`,
    userAgent: `Test ${name} browser`,
    createdAt: timestampFromDate(new Date("2026-09-09T00:00:00Z")),
  }));
  let refuse!: () => void;
  const refused = new Promise<never>((_answer, reject) => {
    refuse = () => reject(new ConnectError("test forget refused", Code.Unavailable));
  });
  stubRpcFetch([
    subscriptions(browsers).route,
    rpcRoute(WebPushService.method.getPushConfig, () => ({})),
    rpcRoute(WebPushService.method.listPushSubscriptions, () => ({ pushSubscriptions: browsers })),
    rpcRoute(WebPushService.method.deletePushSubscription, () => refused),
  ]);
  const container = await mountPushSettings();
  await vi.waitFor(() => expect(container.textContent).toContain("Test second browser"));
  const row = (name: string): HTMLElement => {
    const found = [...container.querySelectorAll<HTMLElement>(".mantine-Paper-root")].find((candidate) =>
      candidate.textContent?.includes(`Test ${name} browser`)
    );
    if (!found) throw new Error(`missing the ${name} browser`);
    return found;
  };
  const forget = (name: string): HTMLButtonElement => {
    const found = row(name).querySelector("button");
    if (!found) throw new Error(`missing Forget for the ${name} browser`);
    return found;
  };

  await act(async () => forget("first").click());
  await vi.waitFor(() => expect(forget("first").dataset.loading).toBe("true"));
  expect(forget("second").dataset.loading).toBeUndefined();

  await act(async () => refuse());
  await vi.waitFor(() => expect(row("first").textContent).toContain("test forget refused"));
  expect(row("second").textContent).not.toContain("test forget refused");
  expect(forget("first").dataset.loading).toBeUndefined();
});

it.each(["Forbidden", ""])("shows which configuration read failed (status text: %s)", async (statusText) => {
  const body = { detail: { code: "operator_federation_exchange_failed" } };
  const proxy = vi.fn(async () => Response.json(body, { status: 403, statusText }));
  stubRpcFetch([subscriptions().route, rpcRoute(WebPushService.method.listPushSubscriptions, () => ({}))], proxy);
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
    subscriptions().route,
    rpcRoute(WebPushService.method.getPushConfig, () => response),
    rpcRoute(WebPushService.method.listPushSubscriptions, () => ({})),
  ]);
  const container = await mountPushSettings();
  const waiting = () => container.querySelector('[role="status"][aria-label="Waiting for notification settings"]');
  expect(waiting()).not.toBeNull();
  expect(container.textContent).not.toContain("not configured on this server");
  expect(
    [...container.querySelectorAll("button")].find((button) => button.textContent === "Register this browser")
  ).toBeUndefined();
  await act(async () => failResponse());
  expect(container.textContent).toContain("Could not load notification settings");
  expect(container.textContent).toContain("Server unavailable");
  expect(waiting()).toBeNull();
  expect(container.textContent).not.toContain("not configured on this server");
});

it("keeps the last device list through a reconnect's replay, holding Forget, until its caughtUp", async () => {
  const kept = {
    endpoint: "https://push.example/kept",
    userAgent: "Test kept browser",
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
  };
  const added = {
    endpoint: "https://push.example/added",
    userAgent: "Test added browser",
    createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
  };
  const { route, served: streams } = subscriptions([kept]);
  stubRpcFetch([
    route,
    rpcRoute(WebPushService.method.getPushConfig, () => ({})),
    rpcRoute(WebPushService.method.listPushSubscriptions, () => ({ pushSubscriptions: [kept] })),
  ]);
  const container = await mountPushSettings();
  await act(async () => {
    streams[0].send({ frame: { case: "reconnectRequired", value: {} } });
    streams[0].end();
    await vi.waitFor(() => expect(streams[0].signal?.aborted).toBe(true));
    // Skip the reconnect backoff.
    window.dispatchEvent(new Event("online"));
    await vi.waitFor(() => expect(streams).toHaveLength(2));
  });
  const forget = () =>
    [...container.querySelectorAll("button")].find((button) => button.textContent === "Forget") as HTMLButtonElement;
  // The replay opens with upserts, which show only at its caughtUp; Forget waits for it.
  await act(async () => {
    streams[1].send({ frame: { case: "upsert", value: added } });
  });
  expect(container.textContent).toContain("Test kept browser");
  expect(container.textContent).not.toContain("Test added browser");
  expect(forget().disabled).toBe(true);
  await act(async () => {
    streams[1].send({ frame: { case: "caughtUp", value: {} } });
  });
  expect(container.textContent).toContain("Test added browser");
  expect(container.textContent).not.toContain("Test kept browser");
  expect(forget().disabled).toBe(false);
});
