// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { cleanupMounted, renderWithMantine } from "../../../../../util/frontend/testing/react";

import { connectFetch } from "../../testing/connect_fetch";
import { ServedWatch } from "../../testing/watch";
import { PushSettings } from "./settings";

const PUSH_SERVICE = "/upstream/actions/agentplane.action_service.WebPushService/";
const PUSH_CONFIG = `${PUSH_SERVICE}GetPushConfig`;
const PUSH_SUBSCRIPTIONS = `${PUSH_SERVICE}ListPushSubscriptions`;
const PUSH_WATCH = `${PUSH_SERVICE}WatchPushSubscriptions`;
const PUSH_DELETE = `${PUSH_SERVICE}DeletePushSubscription`;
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

function stubConnectFetch(fetcher: (url: string, options?: RequestInit) => Promise<Response>): void {
  vi.stubGlobal("fetch", connectFetch(fetcher as typeof fetch));
}

function watch(url: string, options?: RequestInit, subscriptions: unknown[] = []): ServedWatch {
  const served = new ServedWatch(url, options?.signal ?? undefined, { request: {} });
  served.send({ snapshot: { pushSubscriptions: subscriptions } });
  served.send({ snapshotComplete: {} });
  return served;
}

it("updates registered browsers from the stream without a refresh button", async () => {
  let stream: ServedWatch | undefined;
  stubConnectFetch(
    vi.fn(async (url: string, options?: RequestInit) => {
      if (url === PUSH_WATCH) {
        stream = watch(url, options);
        return stream.response;
      }
      return Response.json(url === PUSH_CONFIG ? {} : { pushSubscriptions: [] });
    })
  );
  const container = await mountPushSettings();
  expect(container.textContent).not.toContain("Refresh notification settings");
  await act(async () =>
    stream?.send({
      upsert: {
        endpoint: "https://push.example/other",
        userAgent: "Another browser",
        createdAt: "2026-01-01T00:00:00Z",
      },
    })
  );
  expect(container.textContent).toContain("Another browser");
  await act(async () => stream?.send({ removedEndpoint: "https://push.example/other" }));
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
  let registered = true;
  const transport = vi.fn(async (url: string, options?: RequestInit) => {
    if (url === PUSH_WATCH)
      return watch(url, options, [{ endpoint, userAgent: "Test browser", createdAt: "2026-09-09T00:00:00Z" }]).response;
    if (url === PUSH_DELETE) {
      registered = false;
      return Response.json({});
    }
    return Response.json(
      url === PUSH_CONFIG
        ? {}
        : url === PUSH_SUBSCRIPTIONS
          ? {
              pushSubscriptions: registered
                ? [{ endpoint, userAgent: "Test browser", createdAt: "2026-09-09T00:00:00Z" }]
                : [],
            }
          : undefined
    );
  });
  stubConnectFetch(transport);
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
  expect(transport).toHaveBeenCalledWith(
    PUSH_DELETE,
    expect.objectContaining({ method: "POST", body: JSON.stringify({ endpoint }) })
  );
});

it.each(["Forbidden", ""])("shows which configuration read failed (status text: %s)", async (statusText) => {
  const body = { detail: { code: "operator_federation_exchange_failed" } };
  stubConnectFetch(
    vi.fn(async (url: string, options?: RequestInit) =>
      url === PUSH_WATCH
        ? watch(url, options).response
        : url === PUSH_CONFIG
          ? Response.json(body, { status: 403, statusText })
          : Response.json({ pushSubscriptions: [] })
    )
  );
  const container = await mountPushSettings();
  expect(container.textContent).toContain("Could not load notification configuration:");
  expect(container.textContent).not.toContain(PUSH_CONFIG);
});

it("explains pending settings and a failed load without claiming the server is unconfigured", async () => {
  let failResponse!: () => void;
  const response = new Promise<Response>((resolve) => {
    failResponse = () => resolve(Response.json({ detail: "Server unavailable" }, { status: 503 }));
  });
  stubConnectFetch(vi.fn(() => response));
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
    createdAt: "2026-01-01T00:00:00Z",
  };
  const early = {
    endpoint: "https://push.example/early",
    userAgent: "Test early browser",
    createdAt: "2026-01-01T00:00:00Z",
  };
  const streams: ServedWatch[] = [];
  stubConnectFetch(
    vi.fn(async (url: string, options?: RequestInit) => {
      if (url === PUSH_WATCH) {
        const stream =
          streams.length === 0
            ? watch(url, options, [kept])
            : new ServedWatch(url, options?.signal ?? undefined, { request: {} });
        streams.push(stream);
        return stream.response;
      }
      return Response.json(url === PUSH_CONFIG ? {} : { pushSubscriptions: [kept] });
    })
  );
  const container = await mountPushSettings();
  await act(async () => {
    streams[0].send({ reconnectRequired: {} });
    streams[0].end();
    await vi.waitFor(() => expect(streams[0].signal?.aborted).toBe(true));
    // Skip the reconnect backoff.
    window.dispatchEvent(new Event("online"));
    await vi.waitFor(() => expect(streams).toHaveLength(2));
  });
  await act(async () => {
    streams[1].send({ snapshot: { pushSubscriptions: [kept] } });
    streams[1].send({ upsert: early });
  });
  await vi.waitFor(() => expect(streams[1].signal?.aborted).toBe(true));
  expect(container.textContent).toContain("Test kept browser");
  expect(container.textContent).not.toContain("Test early browser");
});
