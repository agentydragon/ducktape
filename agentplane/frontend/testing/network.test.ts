// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { WireType } from "@bufbuild/protobuf/wire";
import { Code, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { EnvironmentService } from "../../controlplane/environments/api/environment_service_pb";
import {
  AppService,
  GetThreadMetadataRequestSchema,
  GetThreadMetadataResponseSchema,
} from "../../app/api/app_service_pb";
import { rpcRoute } from "./connect_fetch";
import { expect, it, vi } from "vitest";
import { liveRpcWatch, publishStreams, rpcWatch } from "./network";

it("publishes deltas only to matching live watches and removes canceled readers", async () => {
  const updates: string[] = [];
  const response = liveRpcWatch(
    AppService.method.watchThreadMetadata,
    [{ updatesConnected: true }],
    () => {
      updates.push("published");
      return [{ frame: { case: "caughtUp" as const, value: {} } }];
    },
    undefined
  );
  const reader = response.frames.getReader();
  expect((await reader.read()).value).toEqual({ updatesConnected: true });
  publishStreams(AppService.method.watchThreadMetadata, "other");
  publishStreams(EnvironmentService.method.watchEnvironments);
  expect(updates).toEqual([]);
  publishStreams(AppService.method.watchThreadMetadata);
  expect((await reader.read()).value).toEqual({ frame: { case: "caughtUp", value: {} } });
  expect(updates).toEqual(["published"]);
  await reader.cancel();
  publishStreams(AppService.method.watchThreadMetadata);
  expect(updates).toEqual(["published"]);
});

it("removes an aborted watch and honors a signal already aborted at construction", async () => {
  for (const alreadyAborted of [false, true]) {
    const stopped = new AbortController();
    let published = false;
    if (alreadyAborted) stopped.abort();
    const response = liveRpcWatch(
      AppService.method.watchThreadMetadata,
      [],
      () => {
        published = true;
        return [];
      },
      stopped.signal
    );
    const reader = response.frames.getReader();
    if (!alreadyAborted) stopped.abort();
    await expect(reader.read()).rejects.toThrow("aborted");
    publishStreams(AppService.method.watchThreadMetadata);
    expect(published).toBe(false);
  }
});

it("drains queued frames before a simulated disconnect", async () => {
  const response = liveRpcWatch(
    AppService.method.watchThreadMetadata,
    [{ updatesConnected: true }, { updatesConnected: false }],
    () => [],
    undefined,
    true
  );
  const reader = response.frames.getReader();
  expect((await reader.read()).value).toEqual({ updatesConnected: true });
  expect((await reader.read()).value).toEqual({ updatesConnected: false });
  await expect(reader.read()).rejects.toMatchObject({ code: Code.Unavailable });
});

it("clears a pending disconnect timer on cancellation and abort", async () => {
  vi.useFakeTimers();
  try {
    for (const stop of ["cancel", "abort"] as const) {
      const controller = new AbortController();
      const response = liveRpcWatch(
        AppService.method.watchThreadMetadata,
        [{ updatesConnected: true }],
        () => [],
        controller.signal,
        true
      );
      const reader = response.frames.getReader();
      await reader.read();
      expect(vi.getTimerCount()).toBe(1);
      if (stop === "cancel") {
        await reader.cancel();
      } else {
        controller.abort();
      }
      expect(vi.getTimerCount()).toBe(0);
    }
  } finally {
    vi.useRealTimers();
  }
});

it("preserves unknown protobuf fields through a visual RPC in both directions", async () => {
  const route = rpcRoute(AppService.method.getThreadMetadata, (request) => {
    const response = create(GetThreadMetadataResponseSchema, { metadata: { threadId: request.threadId } });
    response.$unknown = request.$unknown;
    return response;
  });
  const client = createClient(
    AppService,
    createConnectTransport({
      baseUrl: "http://test/upstream/app",
      useBinaryFormat: true,
      fetch: (input, init) => route.handle(new Request(input, init)),
    })
  );
  const request = create(GetThreadMetadataRequestSchema, { threadId: "test-thread" });
  request.$unknown = [{ no: 100, wireType: WireType.Varint, data: new Uint8Array([42]) }];
  const response = await client.getThreadMetadata(request);
  expect(response.metadata?.threadId).toBe("test-thread");
  expect(response.$unknown).toEqual(request.$unknown);
});

it("serves the selected method’s typed watch frames", async () => {
  const route = rpcRoute(AppService.method.watchThreadMetadata, (_, signal) =>
    liveRpcWatch(
      AppService.method.watchThreadMetadata,
      [{ updatesConnected: true, frame: { case: "caughtUp", value: {} } }],
      () => [],
      signal
    )
  );
  const client = createClient(
    AppService,
    createConnectTransport({
      baseUrl: "http://test/upstream/app",
      useBinaryFormat: true,
      fetch: (input, init) => route.handle(new Request(input, init)),
    })
  );
  const watch = client.watchThreadMetadata({})[Symbol.asyncIterator]();
  try {
    expect((await watch.next()).value).toMatchObject({ updatesConnected: true, frame: { case: "caughtUp" } });
  } finally {
    await watch.return?.();
  }

  // @ts-expect-error A watch method determines its update type.
  liveRpcWatch(AppService.method.watchThreadMetadata, [], () => [{ nextPageToken: "wrong" }], undefined);
  // The following callbacks must fail type checking.
  // @ts-expect-error A name must be a string.
  rpcRoute(AppService.method.getThreadMetadata, () => ({ name: 42 }));
  // @ts-expect-error A server stream must return a stream of frames.
  rpcRoute(AppService.method.watchThreadMetadata, () => ({ updatesConnected: true }));
  const frames = rpcWatch([{ updatesConnected: "yes" }], undefined);
  // @ts-expect-error Each frame must match WatchThreadMetadataResponse.
  rpcRoute(AppService.method.watchThreadMetadata, () => frames);
});
