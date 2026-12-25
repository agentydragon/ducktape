import { afterEach, expect, it, vi } from "vitest";

import install from "./example";

function site() {
  const client = Object.assign(new EventTarget(), {
    apiBase: "https://api.example.test/",
    verificationRequired: false,
    fetch: vi.fn(async (_request: Request) => Response.json({ id: "alice" })),
  });
  vi.stubGlobal("application", { getClient: async () => client });
  return client;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

it("uses the same client for observation and requests, even after restarting observation", async () => {
  const client = site();
  const controller = new AbortController();
  const installation = await install({ signal: controller.signal });
  const first = installation.observeSession()[Symbol.asyncIterator]();
  expect((await first.next()).value).toEqual({ state: "ready", accountId: "alice", metadata: { id: "alice" } });
  await first.return?.();

  // Changing the site global must leave this installation bound to its original client.
  const other = site();
  const request = new Request("https://api.example.test/items");
  await installation.fetch?.(request);
  expect(client.fetch.mock.lastCall?.[0]).toBe(request);
  expect(other.fetch).not.toHaveBeenCalled();

  const second = installation.observeSession()[Symbol.asyncIterator]();
  client.fetch.mockResolvedValueOnce(new Response(null, { status: 401 }));
  expect((await second.next()).value).toEqual({ state: "sign_in_needed" });
  const next = second.next();
  controller.abort();
  expect((await next).done).toBe(true);
});

it("reports a challenge even if a stale account read ignores cancellation", async () => {
  const client = site();
  const controller = new AbortController();
  const installation = await install({ signal: controller.signal });
  const stream = installation.observeSession()[Symbol.asyncIterator]();
  client.fetch.mockImplementationOnce(async () => {
    client.verificationRequired = true;
    client.dispatchEvent(new Event("sessionchange"));
    return Response.json({ id: "stale" });
  });
  expect((await stream.next()).value).toEqual({ state: "challenge_required" });
  expect(client.fetch.mock.calls[0][0].signal.aborted).toBe(true);
  client.verificationRequired = false;
  client.dispatchEvent(new Event("sessionchange"));
  expect((await stream.next()).value).toEqual({ state: "ready", accountId: "alice", metadata: { id: "alice" } });
  controller.abort();
  expect((await stream.next()).done).toBe(true);
});

it("ends observation when retirement aborts an in-flight read", async () => {
  const client = site();
  const controller = new AbortController();
  const installation = await install({ signal: controller.signal });
  client.fetch.mockImplementationOnce(
    ({ signal }) =>
      new Promise<Response>((_, reject) => {
        signal.addEventListener("abort", () => reject(signal.reason), { once: true });
      })
  );
  const pending = installation.observeSession()[Symbol.asyncIterator]().next();
  expect(client.fetch).toHaveBeenCalledOnce();
  controller.abort();
  expect((await pending).done).toBe(true);
});
