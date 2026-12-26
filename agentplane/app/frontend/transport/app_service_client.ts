import type { Client } from "@connectrpc/connect";
import { AppService } from "../../api/app_service_pb";
import { binaryClient } from "./connect";

export const appServiceClient: Client<typeof AppService> = binaryClient(AppService, "/upstream/app");
