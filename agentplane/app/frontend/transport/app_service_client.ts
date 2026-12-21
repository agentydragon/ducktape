import type { Client } from "@connectrpc/connect";
import { AppService } from "../../app_service_pb";
import { binaryClient } from "./connect";

export const appServiceClient: Client<typeof AppService> = binaryClient(AppService, "/upstream/app");
