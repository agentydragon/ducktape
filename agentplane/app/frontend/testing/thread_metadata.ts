import { create } from "@bufbuild/protobuf";
import { AppService, type ThreadMetadata } from "../../app_service_pb";
import { rpcRoute, type RpcRoute } from "./connect_fetch";
import { rpcWatchRoute, type ServedRpcWatch } from "./rpc_watch";

export function threadMetadataRoutes(
  list: () => ThreadMetadata[],
  open: (watch: ServedRpcWatch<typeof AppService.method.watchThreadMetadata>) => void
): RpcRoute[] {
  const methods = AppService.method;
  const listing = rpcRoute("app", methods.listThreadMetadata, () =>
    create(methods.listThreadMetadata.output, { threads: list() })
  );
  const watching = rpcWatchRoute("app", methods.watchThreadMetadata, open);
  return [listing, watching.route];
}
