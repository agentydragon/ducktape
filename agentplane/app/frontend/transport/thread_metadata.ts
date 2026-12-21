import type { Client } from "@connectrpc/connect";
import { binaryClient, followConnect } from "./connect";
import { AppService, type WatchThreadMetadataResponse } from "../../app_service_pb";
import type { FrameHandlers } from "./stream_reader";

export const threadMetadataClient: Pick<
  Client<typeof AppService>,
  "listThreadMetadata" | "watchThreadMetadata"
> = binaryClient(AppService, "/upstream/app");

export function followThreadMetadata(handlers: FrameHandlers<WatchThreadMetadataResponse>): () => void {
  return followConnect((options) => threadMetadataClient.watchThreadMetadata({}, options), handlers);
}
