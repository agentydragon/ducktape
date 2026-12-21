import type { Client } from "@connectrpc/connect";
import { EgressAdmin } from "../../../egress/api/admin/egress_admin_pb";
import { binaryClient } from "./connect";

export const egress: Client<typeof EgressAdmin> = binaryClient(EgressAdmin, "/upstream/egress");
