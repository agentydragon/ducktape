// @vitest-environment happy-dom
import { Code, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { AppService } from "../../app/api/app_service_pb";
import { expect, it, vi } from "vitest";

import type { RpcRoute } from "./connect_fetch";
import { rpcWatchRoute } from "./rpc_watch";

function watchClient(route: RpcRoute) {
  return createClient(
    AppService,
    createConnectTransport({
      baseUrl: "http://test/upstream/app",
      useBinaryFormat: true,
      fetch: (input, init) => route.handle(new Request(input, init)),
    })
  );
}

it("delivers queued frames before reporting a dropped watch", async () => {
  const fixture = rpcWatchRoute(AppService.method.watchSessionMetadata, (watch) => {
    watch.send({ updatesConnected: true });
    watch.send({ updatesConnected: false });
    watch.drop();
  });
  const watch = watchClient(fixture.route).watchSessionMetadata({})[Symbol.asyncIterator]();

  expect((await watch.next()).value?.updatesConnected).toBe(true);
  expect((await watch.next()).value?.updatesConnected).toBe(false);
  await expect(watch.next()).rejects.toMatchObject({ code: Code.Unavailable });
});

it("disconnects an idle watch without advancing the clock", async () => {
  vi.useFakeTimers();
  try {
    const fixture = rpcWatchRoute(AppService.method.watchSessionMetadata, (watch) => {
      watch.send({ updatesConnected: true });
    });
    const watch = watchClient(fixture.route).watchSessionMetadata({})[Symbol.asyncIterator]();
    expect((await watch.next()).value?.updatesConnected).toBe(true);
    fixture.served[0]!.drop();
    expect(vi.getTimerCount()).toBe(0);
    await expect(watch.next()).rejects.toMatchObject({ code: Code.Unavailable });
  } finally {
    vi.useRealTimers();
  }
});

it("aborts a pending read when the client leaves", async () => {
  const aborting = new AbortController();
  const fixture = rpcWatchRoute(AppService.method.watchSessionMetadata, (watch) => {
    watch.send({ updatesConnected: true });
  });
  const frames = watchClient(fixture.route).watchSessionMetadata({}, { signal: aborting.signal });
  const watch = frames[Symbol.asyncIterator]();
  expect((await watch.next()).value?.updatesConnected).toBe(true);
  const pending = watch.next();
  aborting.abort();
  await expect(pending).rejects.toThrow("aborted");
  expect(fixture.served[0]?.signal.aborted).toBe(true);
});
