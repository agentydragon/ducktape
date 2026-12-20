import { createClient, type Client } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { AppService, type WatchThreadMetadataResponse } from "../../app_service_pb";
import { fetchWithLogin } from "./client";
import { followFrames, type FrameHandlers } from "./stream_reader";

export const threadMetadataClient: Pick<
  Client<typeof AppService>,
  "listThreadMetadata" | "watchThreadMetadata"
> = createClient(
  AppService,
  createConnectTransport({ baseUrl: "/upstream/app", useBinaryFormat: true, fetch: fetchWithLogin })
);

export function followThreadMetadata(handlers: FrameHandlers<WatchThreadMetadataResponse>): () => void {
  return followFrames<WatchThreadMetadataResponse>(async (signal, deliver) => {
    for await (const frame of threadMetadataClient.watchThreadMetadata({}, { signal })) deliver(frame);
  }, handlers);
}
