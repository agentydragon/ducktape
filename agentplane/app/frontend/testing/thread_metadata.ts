import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { AppService, type ThreadMetadata, type WatchThreadMetadataResponse } from "../../app_service_pb";
import { rpcRoute, type RpcRoute, RpcStream } from "./connect_fetch";
import { ServedWatch } from "./watch";

export function threadMetadataRoutes(
  list: (path: string) => ThreadMetadata[],
  open: (watch: ServedWatch) => void
): RpcRoute[] {
  const methods = AppService.method;
  const listing: RpcRoute = rpcRoute("app", methods.listThreadMetadata, () =>
    create(methods.listThreadMetadata.output, { threads: list(listing.path) })
  );
  const watching: RpcRoute = rpcRoute("app", methods.watchThreadMetadata, (_, signal) => {
    const schema = methods.watchThreadMetadata.output;
    const watch = new ServedWatch(watching.path, signal, {
      request: {},
      decodeMessage: (message) => create(schema, message as MessageInitShape<typeof schema>),
    });
    open(watch);
    if (!(watch.response instanceof RpcStream)) throw new Error("Expected an RPC watch");
    return new RpcStream(watch.response.frames as ReadableStream<WatchThreadMetadataResponse>);
  });
  return [listing, watching];
}
