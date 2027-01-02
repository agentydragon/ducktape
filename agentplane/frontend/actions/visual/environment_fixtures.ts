import { EnvironmentService } from "../../../controlplane/environments/api/environment_service_pb";
import { rpcRoute, type RpcRoute } from "../../testing/connect_fetch";

export const workspacePool = { uid: "test-pool", name: "test-ssd-pool" };

export const environmentRoutes: RpcRoute[] = [
  rpcRoute(EnvironmentService.method.listStoragePools, ({ afterUid }) =>
    afterUid
      ? { pools: [workspacePool] }
      : { pools: [{ uid: "other-pool", name: "test-hdd-pool" }], nextAfterUid: "other-pool" }
  ),
];
