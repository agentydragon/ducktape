import "@mantine/core/styles.css";

import { MantineProvider } from "@mantine/core";
import { createRoot } from "react-dom/client";

import { App } from "../app";
import { createMockFetch } from "./mock-fetch";
import { longCommandActivityDetail, longCommandActivityTitle, noisySessionEvents } from "./noisy-session";

const FIXED_NOW = Date.parse("2026-09-30T18:45:00Z");
Date.now = () => FIXED_NOW;

const root = document.getElementById("app");
if (!root) throw new Error("Visual test harness is missing #app");
const fixture = new URLSearchParams(window.location.search).get("page") ?? "";
if (
  ![
    "sync-paired",
    "sync",
    "markdown",
    "history",
    "completed-activity",
    "narration",
    "sidebar",
    "noisy",
    "file-result",
    "tool-result",
    "subagent",
    "peer-message",
    "peer-hold",
    "local-commands",
    "viewer",
    "viewer-unpaired",
  ].includes(fixture)
) {
  throw new Error(`Unknown session fixture ${fixture}`);
}
window.fetch = createMockFetch(fixture);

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

createRoot(root).render(
  <MantineProvider defaultColorScheme="auto">
    <App pathname={pathname} />
  </MantineProvider>
);
