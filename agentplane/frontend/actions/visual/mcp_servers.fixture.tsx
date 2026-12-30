import "@mantine/core/styles.css";

import { registerRoutes } from "../../testing/fetch_mock";
import { ageOutage } from "../../testing/outage";
import { mountSettingsTab } from "../../testing/page_frame";
import { McpServers } from "../mcp/mcp_servers";
import { changeHealth, expireLink, mcpFlags, mcpRoutes } from "../testing/mcp_routes";

registerRoutes(...mcpRoutes);

function open(state: "healthy" | "stale" | "unknown" = "healthy"): void {
  if (state === "stale") {
    mcpFlags.set("watchStale");
    ageOutage(90_000);
  }
  if (state === "unknown") mcpFlags.set("unknownMcpStatus");
  mountSettingsTab(<McpServers />);
}

declare global {
  interface Window {
    mcp: {
      open: typeof open;
      expireLink: typeof expireLink;
      changeHealth: typeof changeHealth;
    };
  }
}
window.mcp = { open, expireLink, changeHealth };
