import type { Client } from "@connectrpc/connect";
import type { MessageInitShape } from "@bufbuild/protobuf";
import {
  HistoryService,
  type WatchSessionSummariesRequestSchema,
  type WatchSessionSummariesResponse,
} from "../../../history_service/api/history/history_service_pb";
import { binaryClient, followConnect } from "./connect";
import type { FrameHandlers } from "./stream_reader";

export const historyServiceClient: Client<typeof HistoryService> = binaryClient(HistoryService, "/upstream/history");

export function followSessionSummaries(
  request: MessageInitShape<typeof WatchSessionSummariesRequestSchema>,
  handlers: FrameHandlers<WatchSessionSummariesResponse> & { onOpen?: () => void }
): () => void {
  return followConnect((options) => historyServiceClient.watchSessionSummaries(request, options), handlers);
}
