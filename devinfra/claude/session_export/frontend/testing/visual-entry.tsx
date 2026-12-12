import "@mantine/core/styles.css";

import { MantineProvider } from "@mantine/core";
import { createRoot } from "react-dom/client";

import { App } from "../app";
import { CompactToolRun, ToolDisclosureProvider } from "../tool-run";
import { foldSessionEvents } from "../transcript";
import { createMockFetch } from "./mock-fetch";
import { longCommandActivityDetail, longCommandActivityTitle, noisySessionEvents } from "./noisy-session";
import { readFileEventPage, subagentEventPage, toolResultEventPage } from "./pages";

const FIXED_NOW = Date.parse("2026-09-30T18:45:00Z");
Date.now = () => FIXED_NOW;

const root = document.getElementById("app");
if (!root) throw new Error("Visual test harness is missing #app");
const fixture = new URLSearchParams(window.location.search).get("page") ?? "";
const toolPage = new Map([
  ["file-result", readFileEventPage],
  ["tool-result", toolResultEventPage],
  ["subagent", subagentEventPage],
]).get(fixture);
if (
  !toolPage &&
  ![
    "sync-paired",
    "sync",
    "markdown",
    "history",
    "completed-activity",
    "narration",
    "sidebar",
    "noisy",
    "peer-message",
    "peer-hold",
    "local-commands",
    "viewer",
    "viewer-unpaired",
  ].includes(fixture)
) {
  throw new Error(`Unknown session fixture ${fixture}`);
}
if (!toolPage) window.fetch = createMockFetch(fixture);

try {
  window.localStorage.removeItem("claude-session-sidebar-visible");
  window.localStorage.removeItem("claude-session-sidebar-width");
} catch {
  // The visual harness starts with its default sidebar state when storage is unavailable.
}
const pathname = fixture === "sync" || fixture === "sync-paired" ? "/sync" : "/sessions";

// Expected fixture data only. Python owns interactions, layout assertions and capture readiness.
Object.assign(window, {
  __visualFixture__: {
    longCommandActivityTitle,
    longCommandActivityDetail,
    noisyEventCount: noisySessionEvents.length,
  },
});

const toolRun = toolPage && foldSessionEvents(toolPage.data).find((item) => item.kind === "tool-run");
if (toolPage && !toolRun) throw new Error(`No tool run in ${fixture}`);

createRoot(root).render(
  <MantineProvider defaultColorScheme="auto">
    {toolRun ? (
      <ToolDisclosureProvider>
        <CompactToolRun item={toolRun} />
      </ToolDisclosureProvider>
    ) : (
      <App pathname={pathname} />
    )}
  </MantineProvider>
);
