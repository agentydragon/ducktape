import { create, toBinary, type MessageInitShape } from "@bufbuild/protobuf";
import {
  ListThreadMetadataResponseSchema,
  WatchThreadMetadataResponseSchema,
  type ThreadMetadata,
} from "../../app_service_pb";
import { connectProtoResponse } from "./connect_proto";
import { ServedWatch } from "./watch";

/** Encode the unary AppService list response used by the real Connect-Web client. */
export function threadMetadataListResponse(threads: readonly ThreadMetadata[]): Response {
  return connectProtoResponse(
    toBinary(ListThreadMetadataResponseSchema, create(ListThreadMetadataResponseSchema, { threads: [...threads] }))
  );
}

/** An open Connect-Web watch that tests can send updates to or drop to exercise reconnects. */
export function threadMetadataWatch(url: string, signal: AbortSignal | undefined): ServedWatch {
  return new ServedWatch(url, signal, {
    contentType: "application/connect+proto",
    encodeMessage: (message) =>
      toBinary(
        WatchThreadMetadataResponseSchema,
        create(WatchThreadMetadataResponseSchema, message as MessageInitShape<typeof WatchThreadMetadataResponseSchema>)
      ),
  });
}
