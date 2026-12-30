import "@mantine/core/styles.css";

import type { SessionEventPage } from "../schema";
import { mount } from "../testing/mount";
import { readFileEventPage, subagentEventPage, toolResultEventPage } from "../testing/pages";
import { CompactToolRun, ToolDisclosureProvider } from "../tool-run";
import { foldSessionEvents } from "../transcript";

function mountToolRun(events: SessionEventPage): void {
  const run = foldSessionEvents(events.data).find((item) => item.kind === "tool-run");
  if (!run) throw new Error("No tool run in these events");
  mount(
    <ToolDisclosureProvider>
      <CompactToolRun item={run} />
    </ToolDisclosureProvider>
  );
}

function mountImageResult(): void {
  mountToolRun(toolResultEventPage);
}
function mountFileResult(): void {
  mountToolRun(readFileEventPage);
}
function mountSubagent(): void {
  mountToolRun(subagentEventPage);
}

declare global {
  interface Window {
    toolResults: {
      mountImageResult: typeof mountImageResult;
      mountFileResult: typeof mountFileResult;
      mountSubagent: typeof mountSubagent;
    };
  }
}
window.toolResults = { mountImageResult, mountFileResult, mountSubagent };
