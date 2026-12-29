import { mountApp, ageOutage, setFlag, publishFlag } from "../../testing/visual_app";

function open(state: "healthy" | "stale" | "unknown" = "healthy"): void {
  if (state === "stale") {
    setFlag("watchStale");
    ageOutage(90_000);
  }
  if (state === "unknown") setFlag("unknownMcpStatus");
  mountApp("/mcp-servers");
}

function expireLink(): void {
  publishFlag("mcpLinkageChanged");
}
function changeHealth(): void {
  publishFlag("mcpHealthChanged");
}

declare global {
  interface Window {
    mcp: { open: typeof open; expireLink: typeof expireLink; changeHealth: typeof changeHealth };
  }
}
window.mcp = { open, expireLink, changeHealth };
