// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { WireType } from "@bufbuild/protobuf/wire";
import { createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { AppService, ListThreadMetadataRequestSchema, ListThreadMetadataResponseSchema } from "../../app_service_pb";
import { rpcRoute } from "./connect_fetch";
import { expect, it } from "vitest";
import { liveRpcWatch, publishStreams, rpcWatch } from "./network";

it("publishes deltas only to matching live watches and removes canceled readers", async () => {
  const updates: string[] = [];
  const response = liveRpcWatch(
    "WatchActionRequests",
    [{ snapshotComplete: {} }],
    () => {
      updates.push("published");
      return [{ upsert: { id: "changed" } }];
    },
    undefined
  );
  const reader = response.frames.getReader();
  expect((await reader.read()).value).toEqual({ snapshotComplete: {} });
  publishStreams("WatchOther");
  expect(updates).toEqual([]);
  publishStreams("WatchActionRequests");
  expect((await reader.read()).value).toEqual({ upsert: { id: "changed" } });
  expect(updates).toEqual(["published"]);
  await reader.cancel();
  publishStreams("WatchActionRequests");
  expect(updates).toEqual(["published"]);
});

it("removes an aborted watch and honors a signal already aborted at construction", async () => {
  for (const alreadyAborted of [false, true]) {
    const stopped = new AbortController();
    let published = false;
    if (alreadyAborted) stopped.abort();
    const response = liveRpcWatch(
      "/WatchAbort",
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
    publishStreams("WatchAbort");
    expect(published).toBe(false);
  }
});

it("preserves unknown protobuf fields through a visual RPC in both directions", async () => {
  const route = rpcRoute("app", AppService.method.listThreadMetadata, (request) => {
    const page = create(ListThreadMetadataResponseSchema, { nextPageToken: request.pageToken });
    page.$unknown = request.$unknown;
    return page;
  });
  const client = createClient(
    AppService,
    createConnectTransport({
      baseUrl: "http://test/upstream/app",
      useBinaryFormat: true,
      fetch: (input, init) => route.handle(new Request(input, init)),
    })
  );
  const request = create(ListThreadMetadataRequestSchema, { pageToken: "page" });
  request.$unknown = [{ no: 100, wireType: WireType.Varint, data: new Uint8Array([42]) }];
  const page = await client.listThreadMetadata(request);
  expect(page.nextPageToken).toBe("page");
  expect(page.$unknown).toEqual(request.$unknown);
});

it("serves the selected method’s typed watch frames", async () => {
  const route = rpcRoute("app", AppService.method.watchThreadMetadata, (_, signal) =>
    liveRpcWatch("watch", [{ updatesConnected: true, changed: {} }], () => [], signal)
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
    expect((await watch.next()).value).toMatchObject({ updatesConnected: true, changed: {} });
  } finally {
    await watch.return?.();
  }

  // The following callbacks must fail type checking.
  // @ts-expect-error A page token must be a string.
  rpcRoute("app", AppService.method.listThreadMetadata, () => ({ nextPageToken: 42 }));
  // @ts-expect-error A server stream must return a stream of frames.
  rpcRoute("app", AppService.method.watchThreadMetadata, () => ({ changed: {} }));
  const frames = rpcWatch([{ updatesConnected: "yes" }], undefined);
  // @ts-expect-error Each frame must match WatchThreadMetadataResponse.
  rpcRoute("app", AppService.method.watchThreadMetadata, () => frames);
});
