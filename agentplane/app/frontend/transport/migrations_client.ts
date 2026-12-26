import type { Client } from "@connectrpc/connect";
import { MigrationService, type WatchMigrationsResponse } from "../../../postgres/migrationstatus/migrations_pb";
import { binaryClient, followConnect } from "./connect";
import type { FrameHandlers } from "./stream_reader";

/** The services that serve their database's MigrationService through the App's plain proxy. */
export type MigrationsBackend = "history" | "sampler";

const clients: Record<MigrationsBackend, Client<typeof MigrationService>> = {
  history: binaryClient(MigrationService, "/upstream/history"),
  sampler: binaryClient(MigrationService, "/upstream/sampler"),
};

export function followMigrations(
  backend: MigrationsBackend,
  handlers: FrameHandlers<WatchMigrationsResponse> & { onOpen?: () => void }
): () => void {
  return followConnect((options) => clients[backend].watchMigrations({}, options), handlers);
}
