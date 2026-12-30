/** Scenes of a Session page: what its history, activity and commands hold before a suite mounts it. */
import { archive, sessionHistorySync } from "../sessions/testing/session_history_routes";
import { sessionFixtures } from "../sessions/testing/session_routes";
import { IDLE_SESSION, RUNNING_SESSION } from "../sessions/testing/session_ids";
import { observedActivity, sessionActivityOverrides } from "./dispatcher_inventory_fixtures";
import { LiveSession } from "./live_session";
import { PAGED_TURN, pagedHistory as buildPagedHistory } from "./paged_history";
import { createSessionHistorySync } from "../sessions/history_sync/sync";
import { requiredSession } from "../sessions/testing/session_fixtures";
import {
  collapsibleCommandRows,
  interleavedRows,
  item,
  lifecycleGroupRows,
  pendingInputEchoRows,
  recoveryRows,
  setupRows,
  shellCallRows,
  shortSessionSwitchRows,
  longStandaloneReasoningRows,
  statesRows,
  streamingInterleavedRows,
  unfinishedReasoningRows,
  inSession,
  viewState,
} from "../sessions/testing/session_rows";
import { publishStreams } from "./network";
import { HarnessAttachment_State } from "../../harness_host/harness_host_pb";
import type { SessionHistorySync } from "../sessions/history/sync_context";
import { type SessionListItem } from "../sessions/inventory";
import { AppService } from "../../app/api/app_service_pb";
import { ItemKind } from "../../proto/event_pb";
import { HarnessState, SetupState } from "../../proto/session_pb";
import { rememberInput } from "./dispatch_fixtures";

function withDormantSession(session: SessionListItem): SessionListItem {
  return session.metadata.sessionId === RUNNING_SESSION
    ? {
        ...session,
        metadata: { ...session.metadata, name: "Dormant harness session" },
        summary: {
          ...session.summary,
          attached: { ...session.summary.attached!, harnessState: HarnessState.STOPPED, activeTurnId: "" },
        },
      }
    : session;
}

let currentLiveSession: LiveSession | null = null;
let currentPagedHistory: ReturnType<typeof buildPagedHistory> | null = null;

/** The paged history's own sync, once `pagedHistory` built one, or the scene's rows. */
export function historySync(): SessionHistorySync {
  return currentPagedHistory ? createSessionHistorySync(currentPagedHistory.reads) : sessionHistorySync.sync;
}
export function pendingCommands(): void {
  sessionFixtures.sessionViewRows = (id) => statesRows(id);
  archive.pendingCommands();
}
export function rememberPendingInput(): Promise<void> {
  return rememberInput("Continue when ready. This message has no saved confirmation yet.");
}
export function nameSession(sessionId: string, name: string): void {
  const session = requiredSession(sessionId);
  session.metadata.name = name;
  publishStreams(AppService.method.watchSessionMetadata);
}
export function recovery(kind: "messages" | "tools" | "quiet"): void {
  sessionFixtures.sessionViewRows = (id) => recoveryRows(id, kind);
}
export function dormantSession(): void {
  sessionFixtures.mapSession = withDormantSession;
  sessionActivityOverrides.set(RUNNING_SESSION, observedActivity(RUNNING_SESSION, { attached: false }));
  sessionFixtures.sessionViewRows = interleavedRows;
}
export function interleavedEvents(): void {
  sessionFixtures.sessionViewRows = interleavedRows;
  archive.interleavedEvents();
}
export function shortSessionSwitchHistory(): void {
  sessionFixtures.mapSession = (session) =>
    session.metadata.sessionId === IDLE_SESSION
      ? { ...session, metadata: { ...session.metadata, name: "Short session arriving" } }
      : session;
  sessionFixtures.sessionViewRows = shortSessionSwitchRows;
}
export function lifecycleGroup(): void {
  sessionFixtures.sessionViewRows = lifecycleGroupRows;
}
export function sessionSetup(): void {
  sessionFixtures.sessionViewRows = (id) => setupRows(id);
}
export function sessionSetupRunning(): void {
  sessionActivityOverrides.set(
    IDLE_SESSION,
    observedActivity(IDLE_SESSION, {
      attached: false,
      setup: SetupState.RUNNING,
      harnessState: HarnessAttachment_State.STARTING,
    })
  );
  sessionFixtures.sessionViewRows = (id) => setupRows(id, true);
}
export function wrappedOutputHistory(): void {
  sessionFixtures.sessionViewRows = (sessionId) => [
    inSession(sessionId, viewState(2, null)),
    item(1, "question", ItemKind.ASSISTANT_TEXT, "Inspect the output.", { sessionId }),
    item(2, "wrap", ItemKind.TOOL_CALL, null, {
      sessionId,
      tool: "Bash",
      arguments: JSON.stringify({ command: "cat report.txt", description: "Read report" }),
      output: "wrapped output ".repeat(650),
    }),
  ];
}
export function collapsibleCommandHistory(): void {
  sessionFixtures.sessionViewRows = (id) => collapsibleCommandRows(id, 8);
}
export function midSessionCommandHistory(): void {
  sessionFixtures.sessionViewRows = (id) => collapsibleCommandRows(id, 40);
}
export function shellCalls(): void {
  sessionFixtures.sessionViewRows = shellCallRows;
}
export function pagedHistory(earlier: string[], latest: string[]): void {
  const updated = buildPagedHistory(earlier, latest);
  // A mounted app holds this reads object across route changes.
  if (currentPagedHistory) Object.assign(currentPagedHistory.reads, updated.reads);
  currentPagedHistory = updated;
  sessionActivityOverrides.set(
    RUNNING_SESSION,
    observedActivity(RUNNING_SESSION, { attached: true, activeTurnId: PAGED_TURN })
  );
}
export function holdEarlierHistory(held: boolean): void {
  if (currentPagedHistory === null) throw new Error("build the paged history before holding its reads");
  currentPagedHistory.hold(held);
}
/** Serve the running session from a `LiveSession`, empty and mid-turn, that `live()` extends. */
export function liveSession(): void {
  const session = new LiveSession(RUNNING_SESSION, "live-turn", sessionHistorySync.changed);
  sessionActivityOverrides.set(
    RUNNING_SESSION,
    observedActivity(RUNNING_SESSION, { attached: true, activeTurnId: session.turnId })
  );
  const others = sessionFixtures.sessionViewRows;
  sessionFixtures.sessionViewRows = (id) => (id === RUNNING_SESSION ? session.rows() : others(id));
  currentLiveSession = session;
}
export function live(): LiveSession {
  if (currentLiveSession === null) throw new Error("no live session: build the liveSession scene first");
  return currentLiveSession;
}
export function streamingInterleaved(): void {
  sessionActivityOverrides.set(
    RUNNING_SESSION,
    observedActivity(RUNNING_SESSION, { attached: true, activeTurnId: "streaming-turn" })
  );
  sessionFixtures.sessionViewRows = streamingInterleavedRows;
}
export function unfinishedReasoning(): void {
  sessionActivityOverrides.set(
    IDLE_SESSION,
    observedActivity(IDLE_SESSION, { attached: true, activeTurnId: "turn-visual" })
  );
  sessionFixtures.sessionViewRows = unfinishedReasoningRows;
}
export function longStandaloneReasoning(): void {
  sessionFixtures.sessionViewRows = longStandaloneReasoningRows;
}
export function pendingInputEcho(): void {
  sessionFixtures.sessionViewRows = pendingInputEchoRows;
}
export function commandOutcomes(): void {
  sessionFixtures.sessionViewRows = (id) => statesRows(id, true);
}
export function rememberInputEcho(): Promise<void> {
  return rememberInput("This browser already knows the text it sent.");
}
export function startItem(id: string, kind: "assistant" | "tool", tool: string): number {
  return live().itemStarted(id, kind === "assistant" ? ItemKind.ASSISTANT_TEXT : ItemKind.TOOL_CALL, tool);
}
