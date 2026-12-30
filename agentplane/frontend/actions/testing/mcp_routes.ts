/** Mock MCP servers: their linkages and Action groups. */
import { Code, ConnectError } from "@connectrpc/connect";
import { ActionService } from "../../../action_service/api/action_service_pb";
import { OperatorActionService } from "../../../action_service/api/operator_action_service_pb";
import { rpcRoute, type Route } from "../../testing/fetch_mock";
import { liveRpcWatch, publishStreams } from "../../testing/network";
import { SceneFlags } from "../../testing/scene_flags";
import { actionGroups, mcpLinkages } from "./action_fixtures";

export const mcpFlags: SceneFlags<"watchStale" | "unknownMcpStatus" | "mcpLinkageChanged" | "mcpHealthChanged"> =
  new SceneFlags();

export function expireLink(): void {
  mcpFlags.set("mcpLinkageChanged");
  publishStreams(OperatorActionService.method.watchMcpServers);
}
export function changeHealth(): void {
  mcpFlags.set("mcpHealthChanged");
  publishStreams(ActionService.method.watchActionGroups);
}

const caughtUp = { frame: { case: "caughtUp", value: {} } } as const;

export const mcpRoutes: Route[] = [
  rpcRoute(ActionService.method.watchActionGroups, (_input, signal) => {
    return liveRpcWatch(
      ActionService.method.watchActionGroups,
      [...actionGroups(mcpFlags).map((value) => ({ frame: { case: "upsert" as const, value } })), caughtUp],
      () => actionGroups(mcpFlags).map((value) => ({ frame: { case: "upsert" as const, value } })),
      signal
    );
  }),
  rpcRoute(OperatorActionService.method.watchMcpServers, (_input, signal) => {
    if (mcpFlags.droppedBefore("watchStale", OperatorActionService.method.watchMcpServers))
      throw new ConnectError("the harness dropped this stream", Code.Unavailable);
    return liveRpcWatch(
      OperatorActionService.method.watchMcpServers,
      [...mcpLinkages(mcpFlags).map((value) => ({ frame: { case: "upsert" as const, value } })), caughtUp],
      () =>
        mcpLinkages(mcpFlags)
          .filter((linkage) => linkage.serverId === "example_docs")
          .map((value) => ({ frame: { case: "upsert" as const, value } })),
      signal,
      mcpFlags.has("watchStale")
    );
  }),
];
