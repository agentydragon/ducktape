import type { Client } from "@connectrpc/connect";
import { EgressAdminService } from "../../egress/api/egress_admin_pb";
import { binaryClient } from "./connect";

export const egress: Client<typeof EgressAdminService> = binaryClient(EgressAdminService, "/upstream/egress");
