// @vitest-environment happy-dom
import { Code, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { AppService } from "../../app_service_pb";
import { expect, it, vi } from "vitest";

import type { RpcRoute } from "./connect_fetch";
import { rpcWatchRoute, type ServedRpcWatch } from "./rpc_watch";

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
  const fixture = rpcWatchRoute("app", AppService.method.watchThreadMetadata, (watch) => {
    watch.send({ updatesConnected: true });
    watch.send({ updatesConnected: false });
    watch.drop();
  });
  const watch = watchClient(fixture.route).watchThreadMetadata({})[Symbol.asyncIterator]();

  expect((await watch.next()).value?.updatesConnected).toBe(true);
  expect((await watch.next()).value?.updatesConnected).toBe(false);
  await expect(watch.next()).rejects.toMatchObject({ code: Code.Unavailable });
});

it("removes an aborted watch and clears its pending disconnect timer on cancellation", async () => {
  vi.useFakeTimers();
  try {
    const stopped = new AbortController();
    let served: ServedRpcWatch<typeof AppService.method.watchThreadMetadata> | undefined;
    const fixture = rpcWatchRoute("app", AppService.method.watchThreadMetadata, (watch) => {
      served = watch;
      watch.send({ updatesConnected: true });
    });
    const watch = watchClient(fixture.route)
      .watchThreadMetadata({}, { signal: stopped.signal })
      [Symbol.asyncIterator]();

    expect((await watch.next()).value?.updatesConnected).toBe(true);
    served?.drop();
    expect(vi.getTimerCount()).toBe(1);
    await watch.return?.();
    expect(vi.getTimerCount()).toBe(0);

    const aborting = new AbortController();
    const abortFixture = rpcWatchRoute("app", AppService.method.watchThreadMetadata, (stream) => {
      stream.send({ updatesConnected: true });
    });
    const abortWatch = watchClient(abortFixture.route)
      .watchThreadMetadata({}, { signal: aborting.signal })
      [Symbol.asyncIterator]();
    expect((await abortWatch.next()).value?.updatesConnected).toBe(true);
    const pending = abortWatch.next();
    aborting.abort();
    await expect(pending).rejects.toThrow("aborted");
    expect(abortFixture.served[0]?.signal.aborted).toBe(true);
    await abortWatch.return?.();
    expect(vi.getTimerCount()).toBe(0);
  } finally {
    vi.useRealTimers();
  }
});
