import type { Client } from "@connectrpc/connect";
import { EnvironmentService } from "../../../controlplane/environments/api/environment_service_pb";
import { binaryClient } from "./connect";

export const environments: Client<typeof EnvironmentService> = binaryClient(
  EnvironmentService,
  "/upstream/environments"
);
