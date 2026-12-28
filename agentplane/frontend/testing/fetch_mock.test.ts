// @vitest-environment happy-dom
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { afterEach, expect, it, vi } from "vitest";
import { deferred } from "../../../util/frontend/testing/deferred";
import { AppService } from "../../app/api/app_service_pb";
import { rpcFetch, RpcStream } from "./connect_fetch";
import { clearRoutes, ledger, registerRoutes, rpcRoute, UNANSWERED } from "./fetch_mock";

afterEach(() => {
  clearRoutes();
  ledger.violations.length = 0;
});

it("tracks each fetch until its handler resolves or rejects, even for identical URLs", async () => {
  const first = deferred<Response>();
  const second = deferred<Response>();
  const handle = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
  registerRoutes({ path: "/rpc", handle });
  const a = window.fetch("/rpc", { method: "POST" });
  const b = window.fetch("/rpc", { method: "POST" });
  expect(ledger.pending).toEqual(["POST /rpc", "POST /rpc"]);
  second.resolve(new Response());
  await b;
  expect(ledger.pending).toEqual(["POST /rpc"]);
  first.reject(new Error("offline"));
  await expect(a).rejects.toThrow("offline");
  expect(ledger.violations).toEqual(["fixture failed for POST /rpc: Error: offline"]);
  expect(ledger.pending).toEqual([]);
});

it("lets an explicitly unanswered command stay open without settling a sibling on abort", async () => {
  const started = deferred<void>();
  const route = rpcRoute(AppService.method.getSessionMetadata, () => {
    started.resolve();
    return UNANSWERED;
  });
  registerRoutes(route);
  const abort = new AbortController();
  const call = window.fetch(route.path, {
    method: "POST",
    headers: { "Content-Type": "application/proto", "Connect-Protocol-Version": "1" },
    body: new Uint8Array(),
    signal: abort.signal,
  });
  await started.promise;
  await vi.waitFor(() => expect(ledger.pending).toEqual([]));
  const other = deferred<Response>();
  registerRoutes({ path: "/other", handle: () => other.promise });
  const sibling = window.fetch("/other", { method: "POST" });
  abort.abort();
  await Promise.allSettled([call]);
  expect(ledger.pending).toEqual(["POST /other"]);
  other.resolve(new Response());
  await sibling;
  expect(ledger.violations).toEqual([]);
  expect(ledger.pending).toEqual([]);
});

it("matches only exact POST paths and leaves unmatched request bodies for fallback", async () => {
  const route = { path: "/rpc", handle: async (request: Request) => new Response(await request.text()) };
  const fetch = rpcFetch(
    [route],
    async (input, init) => new Response("fallback " + (await new Request(input, init).text()))
  );
  const request = new Request("http://test/rpc?query=1", { method: "POST", body: "matched" });
  expect(await (await fetch(request)).text()).toBe("matched");
  expect(await (await fetch("http://test/rpc", { method: "PUT", body: "put" })).text()).toBe("fallback put");
  expect(await (await fetch(new Request("http://test/rpc/other", { method: "POST", body: "other" }))).text()).toBe(
    "fallback other"
  );
});

const client = createClient(
  AppService,
  createConnectTransport({
    baseUrl: "http://test/upstream/app",
    fetch: (input, init) => window.fetch(input, init),
    useBinaryFormat: true,
  })
);

it("reports a broken unary fixture even when the client catches the RPC error", async () => {
  const route = rpcRoute(AppService.method.getSessionMetadata, () => {
    throw new Error("invalid fixture");
  });
  registerRoutes(route);
  await expect(client.getSessionMetadata({})).rejects.toMatchObject({ code: Code.Internal });
  expect(ledger.violations).toEqual([`fixture failed for POST ${route.path}: Error: invalid fixture`]);
});

it("reports failures from a watch body after fetch has settled", async () => {
  const route = rpcRoute(
    AppService.method.watchSessionMetadata,
    () =>
      new RpcStream(
        new ReadableStream<never>({
          start(controller) {
            controller.error(new Error("bad frame"));
          },
        })
      )
  );
  registerRoutes(route);
  const watch = client.watchSessionMetadata({})[Symbol.asyncIterator]();
  await expect(watch.next()).rejects.toMatchObject({ code: Code.Internal });
  expect(ledger.violations).toEqual([`fixture failed for POST ${route.path}: Error: bad frame`]);
});

it("allows intentional service errors", async () => {
  registerRoutes(
    rpcRoute(AppService.method.getSessionMetadata, () => {
      throw new ConnectError("offline", Code.Unavailable);
    })
  );
  await expect(client.getSessionMetadata({})).rejects.toMatchObject({ code: Code.Unavailable });
  expect(ledger.violations).toEqual([]);
});

it("rejects duplicate RPC paths even when their handlers differ", () => {
  const method = AppService.method.getSessionMetadata;
  const route = rpcRoute(method, () => ({}));
  registerRoutes(route);
  expect(() => registerRoutes(rpcRoute(method, () => ({ metadata: { name: "other" } })))).toThrow(
    `Duplicate fixture route: POST ${route.path}`
  );
});

it("distinguishes HTTP verbs but rejects duplicate patterns", () => {
  registerRoutes(["GET", /^\/sync$/, () => "read"], ["POST", /^\/sync$/, () => "write"]);
  expect(() => registerRoutes(["GET", /^\/sync$/, () => "duplicate"])).toThrow("Duplicate fixture route: GET");
});
