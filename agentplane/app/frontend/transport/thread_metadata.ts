import type { Client } from "@connectrpc/connect";
import { binaryClient } from "./connect";
import { AppService, type WatchThreadMetadataResponse } from "../../app_service_pb";
import { followFrames, type FrameHandlers } from "./stream_reader";

export const threadMetadataClient: Pick<
  Client<typeof AppService>,
  "listThreadMetadata" | "watchThreadMetadata"
> = binaryClient(AppService, "/upstream/app");

export function followThreadMetadata(handlers: FrameHandlers<WatchThreadMetadataResponse>): () => void {
  return followFrames<WatchThreadMetadataResponse>(async (signal, deliver) => {
    for await (const frame of threadMetadataClient.watchThreadMetadata({}, { signal })) deliver(frame);
  }, handlers);
}
