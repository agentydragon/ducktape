// Load the app and its styles before Python-only component fixtures.
import {
  archive,
  postKeys,
  sessionHistorySync,
  sessionFixtures,
  mountApp,
  otherThreadReply,
  holdPosts,
  showActionPreview,
  ageOutage,
  pendingCommands,
  rememberPendingInput,
  setFlag,
  publishFlag,
} from "./visual_app";
import { registerRoutes } from "./fetch_mock";
import {
  addProvisioningEnvironment,
  addSuspendedEnvironments,
  requiredEnvironment,
  visualNativeSpec,
} from "../environments/testing/environment_inventory";
import { POLICY_SETS } from "./policies";
import { identities, identityBindings } from "./identities";
import { realisticPolicyGrants } from "./realistic_policy_grants";
import { IDLE_SESSION, RUNNING_SESSION } from "./session_ids";
import {
  addDispatcherActivityHost,
  addDispatcherSession,
  observedActivity,
  projectQueuedSession,
  queueCreateResponse,
  sessionActivityOverrides,
  setHistoricalSession,
  setDispatcherActivity,
} from "./dispatcher_inventory_fixtures";
import { LiveSession } from "./live_session";
import { PAGED_TURN, pagedHistory } from "./paged_history";
import { createSessionHistorySync } from "../sessions/history_sync/sync";
import { requiredSession } from "./session_fixtures";
import {
  collapsibleCommandRows,
  confirmedInput,
  failedRows,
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
} from "./session_rows";
import { publishStreams } from "./network";
import { Paper } from "@mantine/core";
import { HashRouter } from "react-router";
import { create } from "@bufbuild/protobuf";
import { HarnessAttachment_State } from "../../harness_host/harness_host_pb";
import { type SessionListItem } from "../sessions/inventory";
import { AppService } from "../../app/api/app_service_pb";
import { HeadlampSchema } from "../../app/public_config_pb";
import { ItemKind, TurnStatus } from "../../proto/event_pb";
import { Harness, HarnessState, SetupState } from "../../proto/session_pb";
import { type ThreadEntity } from "../../history_service/api/history_service_pb";
import { SandboxStatusTrigger } from "../environments/status_tooltip";
import { StatusView } from "../environments/environment_status_view";
import { mount } from "./mount";
import { QueryClientProvider } from "@tanstack/react-query";
import { createAppQueryClient } from "../transport/query";
import { ChronologicalDebugProvider } from "../sessions/history/chronological_debug";
import { DebugHistoryTrigger, MessageVisual, ReasoningVisual, ShellCallVisual } from "./disclosure_visual";
import { EnvironmentIdentity } from "../sessions/environment_identity";
import { rememberRowHeight } from "../../../util/frontend/transcript/history_sizes";
import { liveStream } from "./stream_status";
import rollout from "./realistic_rollout.json";
import reportedRollout from "./reported_rollout.json";
import { hiddenCodepoints, longPendingAction } from "../actions/testing/action_fixtures";
import {
  recordDispatchCoverageLoss,
  rememberDispatch,
  rememberInput,
  rememberSettledCommands,
} from "./dispatch_fixtures";
import {
  asVmEnvironment,
  autosuspendBusy,
  autosuspendCountdown,
  autosuspendStarting,
  bindEnvironmentIdentity,
  centralSamplerOnEnvironment,
  setRunningEnvironmentConditions,
  setEnvironmentPreset,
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

/** The `failedTurn` scenarios: the idle session's history ends in a failed turn, which is also its last completed one. */
function withFailedTurn(session: SessionListItem): SessionListItem {
  return session.metadata.sessionId === IDLE_SESSION
    ? {
        ...session,
        metadata: { ...session.metadata, name: "Failed-turn session" },
        summary: { ...session.summary, lastTurnStatus: TurnStatus.FAILED },
      }
    : session;
}

let currentLiveSession: LiveSession | null = null;
let currentPagedHistory: ReturnType<typeof pagedHistory> | null = null;

function realisticRolloutRows(sessionId: string, entries: typeof rollout | typeof reportedRollout): ThreadEntity[] {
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

/** Serves the idle Thread as a finished Codex run named `name`, whose history is `entries`. */
function serveRollout(name: string, entries: typeof rollout | typeof reportedRollout): void {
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

/** Callable fixture builders, not a name-to-recipe dispatcher. Python owns their composition. */
const visualHarness = {
  dispatcherActivityHost: addDispatcherActivityHost,
  addSession: addDispatcherSession,
  postKeys,
  otherThreadReply,
  holdPosts,
  mountApp(route: string): void {
    mountApp(
      route,
      currentPagedHistory ? createSessionHistorySync(currentPagedHistory.reads) : sessionHistorySync.sync
    );
  },
  /** This page runs one build while the server holds another, as in a tab left open over a rollout. */
  serveNewBuild(): void {
    const meta = document.createElement("meta");
    meta.name = "agentplane-build";
    meta.content = "running-build";
    document.head.append(meta);
    registerRoutes([
      "GET",
      /^\/$/u,
      () =>
        new Response(
          '<!doctype html><html><head><meta name="agentplane-build" content="served-build" /></head></html>',
          {
            headers: { "Content-Type": "text/html" },
          }
        ),
    ]);
  },
  asVmEnvironment,
  setRunningEnvironmentConditions,
  addRealisticPolicyGrants(): void {
    const fixture = realisticPolicyGrants();
    POLICY_SETS.push(...fixture.sets);
    identities.push(fixture.identity);
    identityBindings.push(
      fixture.identityBinding,
      fixture.operatorBinding,
      fixture.sandboxBinding,
      fixture.callerBinding
    );
  },
  setEnvironmentPreset,
  bindEnvironmentIdentity,
  setHistoricalSession,
  nameSession(sessionId: string, name: string): void {
    const session = requiredSession(sessionId);
    session.metadata.name = name;
    publishStreams(AppService.method.watchSessionMetadata);
  },
  centralSamplerOnEnvironment(sessionId: string, environmentName: string): void {
    centralSamplerOnEnvironment(sessionId, environmentName, (sessionId, activity) => {
      sessionActivityOverrides.set(sessionId, activity);
    });
  },
  mountEnvironmentIdentity(identityName: string | null, width: number): void {
    const identityUid = identityName
      ? (identities.find((item) => item.identity?.name === identityName)?.identity?.uid ?? `identity-${identityName}`)
      : null;
    mount(
      <HashRouter>
        <Paper withBorder p="md" w={width} mx="auto">
          <EnvironmentIdentity
            identityName={identityName}
            identityUid={identityUid}
            environmentStream={liveStream("Environments")}
          />
        </Paper>
      </HashRouter>
    );
  },
  mountEnvironmentStatusTrigger(name: string): void {
    const sandbox = requiredEnvironment(name);
    mount(
      <div style={{ display: "flex", justifyContent: "center", padding: 16 }}>
        <SandboxStatusTrigger sandbox={sandbox} />
      </div>
    );
  },
  mountEnvironmentStatus(name: string, width: number): void {
    const sandbox = requiredEnvironment(name);
    mount(
      <div style={{ width, marginInline: "auto" }}>
        <QueryClientProvider client={createAppQueryClient()}>
          <StatusView
            sandbox={sandbox}
            current
            headlamp={create(HeadlampSchema, {
              baseUrl: "https://headlamp.test.invalid",
              clusterName: "test-cluster",
            })}
            active
          />
        </QueryClientProvider>
      </div>
    );
  },
  mountDebugHistory(): void {
    mount(
      <ChronologicalDebugProvider sessionId={IDLE_SESSION}>
        <DebugHistoryTrigger />
      </ChronologicalDebugProvider>
    );
  },
  mountMessage(props: Parameters<typeof MessageVisual>[0]): void {
    mount(<MessageVisual {...props} />);
  },
  mountReasoning(props: Parameters<typeof ReasoningVisual>[0]): void {
    mount(<ReasoningVisual {...props} />);
  },
  mountShellCall(props: Parameters<typeof ShellCallVisual>[0]): void {
    mount(<ShellCallVisual {...props} />);
  },
  autosuspendCountdown(): void {
    autosuspendCountdown(sessionFixtures);
  },
  autosuspendBusy(): void {
    autosuspendBusy(sessionFixtures);
  },
  autosuspendStarting(): Promise<void> {
    return autosuspendStarting(sessionFixtures, rememberDispatch);
  },
  addProvisioningEnvironment,
  addSuspendedEnvironments,
  queueCreateResponse,
  projectQueuedSession,
  set: setFlag,
  setDispatcherActivity,
  publish: publishFlag,
  ageOutage,
  showActionPreview,
  longPendingAction,
  hiddenCodepoints,
  recovery(kind: "messages" | "tools" | "quiet"): void {
    sessionFixtures.sessionViewRows = (id) => recoveryRows(id, kind);
  },
  failedTurn(afterContent: boolean): void {
    sessionFixtures.mapSession = withFailedTurn;
    sessionFixtures.sessionViewRows = (id) => failedRows(id, afterContent);
    archive.failedTurn(afterContent);
  },
  dormantSession(): void {
    sessionFixtures.mapSession = withDormantSession;
    sessionActivityOverrides.set(RUNNING_SESSION, observedActivity(RUNNING_SESSION, { attached: false }));
    sessionFixtures.sessionViewRows = interleavedRows;
  },
  interleavedEvents(): void {
    sessionFixtures.sessionViewRows = interleavedRows;
    archive.interleavedEvents();
  },
  shortSessionSwitchHistory(): void {
    sessionFixtures.mapSession = (session) =>
      session.metadata.sessionId === IDLE_SESSION
        ? { ...session, metadata: { ...session.metadata, name: "Short session arriving" } }
        : session;
    sessionFixtures.sessionViewRows = shortSessionSwitchRows;
  },
  rememberHistoryRowHeight: rememberRowHeight,
  lifecycleGroup(): void {
    sessionFixtures.sessionViewRows = lifecycleGroupRows;
  },
  sessionSetup(): void {
    sessionFixtures.sessionViewRows = (id) => setupRows(id);
  },
  sessionSetupRunning(): void {
    sessionActivityOverrides.set(
      IDLE_SESSION,
      observedActivity(IDLE_SESSION, {
        attached: false,
        setup: SetupState.RUNNING,
        harnessState: HarnessAttachment_State.STARTING,
      })
    );
    sessionFixtures.sessionViewRows = (id) => setupRows(id, true);
  },
  wrappedOutputHistory(): void {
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
  },
  collapsibleCommandHistory(): void {
    sessionFixtures.sessionViewRows = (id) => collapsibleCommandRows(id, 8);
  },
  midSessionCommandHistory(): void {
    sessionFixtures.sessionViewRows = (id) => collapsibleCommandRows(id, 40);
  },
  shellCalls(): void {
    sessionFixtures.sessionViewRows = shellCallRows;
  },
  pagedHistory(earlier: string[], latest: string[]): void {
    const updated = pagedHistory(earlier, latest);
    // A mounted app holds this reads object across route changes.
    if (currentPagedHistory) Object.assign(currentPagedHistory.reads, updated.reads);
    currentPagedHistory = updated;
    sessionActivityOverrides.set(
      RUNNING_SESSION,
      observedActivity(RUNNING_SESSION, { attached: true, activeTurnId: PAGED_TURN })
    );
  },
  holdEarlierHistory(held: boolean): void {
    if (currentPagedHistory === null) throw new Error("build the paged history before holding its reads");
    currentPagedHistory.hold(held);
  },
  /** Serve the running session from a `LiveSession`, empty and mid-turn, that `live()` extends. */
  liveSession(): void {
    const session = new LiveSession(RUNNING_SESSION, "live-turn", sessionHistorySync.changed);
    sessionActivityOverrides.set(
      RUNNING_SESSION,
      observedActivity(RUNNING_SESSION, { attached: true, activeTurnId: session.turnId })
    );
    const others = sessionFixtures.sessionViewRows;
    sessionFixtures.sessionViewRows = (id) => (id === RUNNING_SESSION ? session.rows() : others(id));
    currentLiveSession = session;
  },
  live(): LiveSession {
    if (currentLiveSession === null) throw new Error("no live session: build the liveSession scene first");
    return currentLiveSession;
  },
  streamingInterleaved(): void {
    sessionActivityOverrides.set(
      RUNNING_SESSION,
      observedActivity(RUNNING_SESSION, { attached: true, activeTurnId: "streaming-turn" })
    );
    sessionFixtures.sessionViewRows = streamingInterleavedRows;
  },
  unfinishedReasoning(): void {
    sessionActivityOverrides.set(
      IDLE_SESSION,
      observedActivity(IDLE_SESSION, { attached: true, activeTurnId: "turn-visual" })
    );
    sessionFixtures.sessionViewRows = unfinishedReasoningRows;
  },
  longStandaloneReasoning(): void {
    sessionFixtures.sessionViewRows = longStandaloneReasoningRows;
  },
  pendingCommands,
  pendingInputEcho(): void {
    sessionFixtures.sessionViewRows = pendingInputEchoRows;
  },
  commandOutcomes(): void {
    sessionFixtures.sessionViewRows = (id) => statesRows(id, true);
  },
  rememberPendingInput,
  rememberInputEcho(): Promise<void> {
    return rememberInput("This browser already knows the text it sent.");
  },
  rememberSettledCommands,
  recordDispatchCoverageLoss,
  completedRollout(): void {
    serveRollout("Completed diagnostic run", rollout);
  },
  reportedRollout(): void {
    serveRollout("Reported session excerpt", reportedRollout);
  },
};

Object.assign(window, { agentplaneVisual: visualHarness });
