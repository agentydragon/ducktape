import { AppService, type SessionMetadata } from "../../../app/api/app_service_pb";
import type { RpcRoute } from "../../testing/connect_fetch";
import { rpcWatchRoute, type ServedRpcWatch } from "../../testing/rpc_watch";

/** Serve the Session metadata watch: each connection opens with an upsert per row of `list()`, then caught_up. */
export function sessionMetadataRoute(list: () => SessionMetadata[]): {
  route: RpcRoute;
  served: ServedRpcWatch<typeof AppService.method.watchSessionMetadata>[];
} {
  return rpcWatchRoute(AppService.method.watchSessionMetadata, (watch) => {
    for (const row of list()) watch.send({ frame: { case: "upsert", value: row }, updatesConnected: true });
    watch.send({ frame: { case: "caughtUp", value: {} }, updatesConnected: true });
  });
}
