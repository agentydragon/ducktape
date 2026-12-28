import type { WatchSessionMetadataResponse } from "../../app/api/app_service_pb";
import { appServiceClient } from "./app_service_client";
import { followConnect } from "./connect";
import type { FrameHandlers } from "./stream_reader";

export function followSessionMetadata(
  handlers: FrameHandlers<WatchSessionMetadataResponse> & { onOpen: () => void }
): () => void {
  return followConnect((options) => appServiceClient.watchSessionMetadata({}, options), handlers);
}
