import { fetchWithLogin, type Fetcher } from "../../transport/client";
import { required } from "../../transport/response_fields";
import type { StreamConnection } from "../../transport/stream_reader";
import { binaryClient, followConnect } from "../../transport/connect";
import {
  OperatorActionService,
  type McpServerLinkage,
  type WatchMcpServersResponse,
} from "../../../../action_service/api/contracts/operator_action_service_pb";

const ACTION_FACADE = "/upstream/actions";
const operatorActions = (fetcher: Fetcher = fetchWithLogin) =>
  binaryClient(OperatorActionService, ACTION_FACADE, fetcher);

export async function startMcpLinkage(
  serverId: string,
  scopes: string[],
  fetcher: Fetcher = fetchWithLogin
): Promise<string> {
  const response = await operatorActions(fetcher).startMcpServerLinkage({ serverId, scopes });
  const url = required(response.authorizationUrl, "linkage authorization URL");
  if (url === "") throw new Error("The Action Service returned an empty linkage authorization URL.");
  return url;
}

export async function disconnectMcpLinkage(
  serverId: string,
  fetcher: Fetcher = fetchWithLogin
): Promise<McpServerLinkage> {
  const response = await operatorActions(fetcher).disconnectMcpServer({ serverId });
  return required(response.linkage, "disconnected MCP linkage");
}

export function followMcpLinkages(handlers: {
  onOpen: () => void;
  onFrame: (frame: WatchMcpServersResponse["frame"]) => void;
  onConnection: (connection: StreamConnection) => void;
}): () => void {
  return followConnect((options) => operatorActions().watchMcpServers({}, options), {
    ...handlers,
    onFrame: (response) => {
      if (response.frame.case === undefined)
        throw new Error("The Action Service returned an empty MCP linkage watch frame.");
      handlers.onFrame(response.frame);
    },
  });
}
