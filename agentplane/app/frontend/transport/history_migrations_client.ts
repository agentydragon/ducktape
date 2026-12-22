import type { Client } from "@connectrpc/connect";
import { MigrationService, type WatchMigrationsResponse } from "../../../proto/migrations_pb";
import { binaryClient, followConnect } from "./connect";
import type { FrameHandlers } from "./stream_reader";

/** History's MigrationService, through the App's plain proxy to History. */
export const historyMigrationClient: Client<typeof MigrationService> = binaryClient(
  MigrationService,
  "/upstream/history"
);

export function followHistoryMigrations(
  handlers: FrameHandlers<WatchMigrationsResponse> & { onOpen?: () => void }
): () => void {
  return followConnect((options) => historyMigrationClient.watchMigrations({}, options), handlers);
}
