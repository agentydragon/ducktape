import type { Client } from "@connectrpc/connect";
import { PolicyService } from "../../../policy/api/policy_service_pb";
import { binaryClient } from "./connect";

export const policy: Client<typeof PolicyService> = binaryClient(PolicyService, "/upstream/policy");
