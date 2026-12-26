import type { WatchThreadMetadataResponse } from "../../app/api/app_service_pb";
import { appServiceClient } from "./app_service_client";
import { followConnect } from "./connect";
import type { FrameHandlers } from "./stream_reader";

export function followThreadMetadata(
  handlers: FrameHandlers<WatchThreadMetadataResponse> & { onOpen: () => void }
): () => void {
  return followConnect((options) => appServiceClient.watchThreadMetadata({}, options), handlers);
}
