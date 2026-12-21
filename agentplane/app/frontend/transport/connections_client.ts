import type { Client } from "@connectrpc/connect";
import { ConnectionService } from "../../../mcp_edge/api/connection/connection_service_pb";
import { binaryClient } from "./connect";

export const connections: Client<typeof ConnectionService> = binaryClient(ConnectionService, "/upstream/connections");
