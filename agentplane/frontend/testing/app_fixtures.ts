import {
  archive,
  postKeys,
  sessionHistorySync,
  sessionFixtures,
  mountApp as buildMountApp,
  otherThreadReply,
  holdPosts,
  ageOutage,
  pendingCommands,
  rememberPendingInput,
  setFlag,
  publishFlag,
} from "./visual_app";
import { registerRoutes } from "./fetch_mock";
import { addProvisioningEnvironment, visualNativeSpec } from "../environments/testing/environment_inventory";
import { IDLE_SESSION, RUNNING_SESSION } from "../sessions/testing/session_ids";
import { observedActivity, sessionActivityOverrides } from "./dispatcher_inventory_fixtures";
import { failedTurn } from "../sessions/testing/failed_turn";
import { LiveSession } from "./live_session";
import { PAGED_TURN, pagedHistory as buildPagedHistory } from "./paged_history";
import { createSessionHistorySync } from "../sessions/history_sync/sync";
import { requiredSession } from "../sessions/testing/session_fixtures";
import {
  collapsibleCommandRows,
  confirmedInput,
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
import { type SessionListItem } from "../sessions/inventory";
import { AppService } from "../../app/api/app_service_pb";
import { ItemKind, TurnStatus } from "../../proto/event_pb";
import { Harness, HarnessState, SetupState } from "../../proto/session_pb";
import { type SessionViewEntity } from "../../history_service/api/history_service_pb";
import { rememberRowHeight } from "../../../util/frontend/transcript/history_sizes";
import rollout from "./realistic_rollout.json";
import reportedRows from "./reported_rollout.json";
import {
  recordDispatchCoverageLoss,
  rememberDispatch,
  rememberInput,
  rememberSettledCommands,
} from "./dispatch_fixtures";
import {
  autosuspendBusy as buildAutosuspendBusy,
  autosuspendCountdown as buildAutosuspendCountdown,
  autosuspendStarting as buildAutosuspendStarting,
  centralSamplerOnEnvironment as buildCentralSamplerOnEnvironment,
} from "./environment_fixtures";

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

function realisticRolloutRows(sessionId: string, entries: typeof rollout | typeof reportedRows): SessionViewEntity[] {
  const rows = entries.map((entry, index) => {
    const cursor = index + 1;
    const id = `rollout-${cursor}`;
    const turn = `rollout-turn-${entry.turn}`;
    if (entry.kind === "input") {
      if (entry.text === null) throw new Error("Rollout input requires text");
      return confirmedInput(cursor, id, id, [], entry.text, { sessionId, turnId: turn });
    }
    let kind: ItemKind;
    switch (entry.kind) {
      case "tool":
        kind = ItemKind.TOOL_CALL;
        break;
      case "reasoning":
        kind = ItemKind.REASONING;
        break;
      case "assistant":
        kind = ItemKind.ASSISTANT_TEXT;
        break;
      default:
        throw new Error(`Unknown rollout item kind: ${entry.kind}`);
    }
    return item(cursor, id, kind, entry.text, {
      sessionId,
      turn,
      tool: entry.tool ?? undefined,
      arguments: entry.arguments ?? undefined,
      output: entry.output ?? undefined,
      failed: entry.failed,
    });
  });
  return [inSession(sessionId, viewState(entries.length, null)), ...rows];
}

/** Serves the idle Session as a finished Codex run named `name`, whose history is `entries`. */
function serveRollout(name: string, entries: typeof rollout | typeof reportedRows): void {
  sessionFixtures.mapSession = (session) =>
    session.metadata.sessionId === IDLE_SESSION
      ? {
          ...session,
          metadata: { ...session.metadata, name },
          summary: {
            ...session.summary,
            lastTurnStatus: TurnStatus.COMPLETED,
            attached: {
              ...session.summary.attached!,
              spec: visualNativeSpec(Harness.CODEX, "ready-environment"),
              activeTurnId: "",
            },
          },
        }
      : session;
  sessionFixtures.sessionViewRows = (id) => realisticRolloutRows(id, entries);
}

export {
  postKeys,
  otherThreadReply,
  holdPosts,
  addProvisioningEnvironment,
  setFlag as set,
  publishFlag as publish,
  ageOutage,
  failedTurn,
  rememberRowHeight as rememberHistoryRowHeight,
  pendingCommands,
  rememberPendingInput,
  rememberSettledCommands,
  recordDispatchCoverageLoss,
};
export function mountApp(route: string): void {
  buildMountApp(
    route,
    currentPagedHistory ? createSessionHistorySync(currentPagedHistory.reads) : sessionHistorySync.sync
  );
}
/** This page runs one build while the server holds another, as in a tab left open over a rollout. */
export function serveNewBuild(): void {
  const meta = document.createElement("meta");
  meta.name = "agentplane-build";
  meta.content = "running-build";
  document.head.append(meta);
  registerRoutes([
    "GET",
    /^\/$/u,
    () =>
      new Response('<!doctype html><html><head><meta name="agentplane-build" content="served-build" /></head></html>', {
        headers: { "Content-Type": "text/html" },
      }),
  ]);
}
export function nameSession(sessionId: string, name: string): void {
  const session = requiredSession(sessionId);
  session.metadata.name = name;
  publishStreams(AppService.method.watchSessionMetadata);
}
export function centralSamplerOnEnvironment(sessionId: string, environmentName: string): void {
  buildCentralSamplerOnEnvironment(sessionId, environmentName, (sessionId, activity) => {
    sessionActivityOverrides.set(sessionId, activity);
  });
}
export function autosuspendCountdown(): void {
  buildAutosuspendCountdown(sessionFixtures);
}
export function autosuspendBusy(): void {
  buildAutosuspendBusy(sessionFixtures);
}
export function autosuspendStarting(): Promise<void> {
  return buildAutosuspendStarting(sessionFixtures, rememberDispatch);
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
export function completedRollout(): void {
  serveRollout("Completed diagnostic run", rollout);
}
export function reportedRollout(): void {
  serveRollout("Reported session excerpt", reportedRows);
}

export function startItem(id: string, kind: "assistant" | "tool", tool: string): number {
  return live().itemStarted(id, kind === "assistant" ? ItemKind.ASSISTANT_TEXT : ItemKind.TOOL_CALL, tool);
}
