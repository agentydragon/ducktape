import "@mantine/core/styles.css";
import { ChronologicalDebugProvider, useOpenChronologicalDebug } from "../history/chronological_debug";
import { HistoryService } from "../../../history_service/api/history_service_pb";
import { rpcRoute, registerRoutes } from "../../testing/fetch_mock";
import { historyArchive } from "../testing/history_archive";
import { mount } from "../../testing/mount";
import { IDLE_SESSION } from "../testing/session_ids";

function DebugHistoryTrigger() {
  const open = useOpenChronologicalDebug();
  return <button onClick={() => open()}>Debug history</button>;
}

export function mountDebugHistory(scene: "failed" | "failedAfterContent" | "interleaved" | "stderr"): void {
  const archive = historyArchive();
  if (scene === "interleaved") archive.interleavedEvents();
  if (scene === "failed" || scene === "failedAfterContent") archive.failedTurn(scene === "failedAfterContent");
  registerRoutes(
    ...archive.routes,
    rpcRoute(HistoryService.method.getSessionSummary, () => ({ summary: {} }))
  );
  mount(
    <ChronologicalDebugProvider sessionId={IDLE_SESSION}>
      <DebugHistoryTrigger />
    </ChronologicalDebugProvider>
  );
}
declare global {
  interface Window {
    mountDebugHistory: typeof mountDebugHistory;
  }
}
window.mountDebugHistory = mountDebugHistory;
