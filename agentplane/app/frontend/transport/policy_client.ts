import type { Client } from "@connectrpc/connect";
import { PolicyService } from "../../../policy/v1/policy_service_pb";
import { binaryClient } from "./connect";

export const policy: Client<typeof PolicyService> = binaryClient(PolicyService, "/upstream/policy");
