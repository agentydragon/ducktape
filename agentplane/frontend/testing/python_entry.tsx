// Load the app and its styles before Python-only component fixtures.
import {
  archive,
  postKeys,
  sessionHistorySync,
  threadState,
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
  addProvisioningSandbox,
  addSuspendedSandboxes,
  requiredSandbox,
  visualNativeSpec,
} from "../environments/testing/environment_inventory";
import { POLICY_SETS } from "./policies";
import { identities, identityBindings } from "./identities";
import { realisticPolicyGrants } from "./realistic_policy_grants";
import { IDLE_THREAD, RUNNING_THREAD } from "./thread_ids";
import {
  addDispatcherActivityHost,
  addDispatcherSession,
  observedActivity,
  projectQueuedSession,
  queueCreateResponse,
  sessionActivityOverrides,
  setHistoricalThread,
  setDispatcherActivity,
} from "./dispatcher_inventory_fixtures";
import { LiveThread } from "./live_thread";
import { PAGED_TURN, pagedHistory } from "./paged_history";
import { createSessionHistorySync } from "../sessions/history_sync/sync";
import { requiredThread } from "./threads";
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
  shortThreadSwitchRows,
  longStandaloneReasoningRows,
  statesRows,
  streamingInterleavedRows,
  unfinishedReasoningRows,
  inThread,
  viewState,
} from "./thread_rows";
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
import {
  DebugHistoryTrigger,
  DisclosureVisual,
  MessageVisual,
  ReasoningVisual,
  ShellCallVisual,
  ToolRunVisual,
} from "./disclosure_visual";
import { setEnvironmentIdentity } from "../environments/client";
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
  asVmSandbox,
  autosuspendBusy,
  autosuspendCountdown,
  autosuspendStarting,
  bindSandboxIdentity,
  centralSamplerOnSandbox,
  setRunningSandboxConditions,
  setSandboxPreset,
} from "./environment_fixtures";

function withDormantSession(thread: SessionListItem): SessionListItem {
  return thread.metadata.sessionId === RUNNING_THREAD
    ? {
        ...thread,
        metadata: { ...thread.metadata, name: "Dormant harness thread" },
        summary: {
          ...thread.summary,
          attached: { ...thread.summary.attached!, harnessState: HarnessState.STOPPED, activeTurnId: "" },
        },
      }
    : thread;
}

/** The `failedTurn` scenarios: the idle thread's history ends in a failed turn, which is also its last completed one. */
function withFailedTurn(thread: SessionListItem): SessionListItem {
  return thread.metadata.sessionId === IDLE_THREAD
    ? {
        ...thread,
        metadata: { ...thread.metadata, name: "Failed-turn thread" },
        summary: { ...thread.summary, lastTurnStatus: TurnStatus.FAILED },
      }
    : thread;
}

let currentLiveThread: LiveThread | null = null;
let currentPagedHistory: ReturnType<typeof pagedHistory> | null = null;

function realisticRolloutRows(threadId: string, entries: typeof rollout | typeof reportedRollout): ThreadEntity[] {
  const rows = entries.map((entry, index) => {
    const cursor = index + 1;
    const id = `rollout-${cursor}`;
    const turn = `rollout-turn-${entry.turn}`;
    if (entry.kind === "input") {
      if (entry.text === null) throw new Error("Rollout input requires text");
      return confirmedInput(cursor, id, id, [], entry.text, { threadId, turnId: turn });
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
      threadId,
      turn,
      tool: entry.tool ?? undefined,
      arguments: entry.arguments ?? undefined,
      output: entry.output ?? undefined,
      failed: entry.failed,
    });
  });
  return [inThread(threadId, viewState(entries.length, null)), ...rows];
}

/** Serves the idle Thread as a finished Codex run named `name`, whose history is `entries`. */
function serveRollout(name: string, entries: typeof rollout | typeof reportedRollout): void {
  threadState.mapThread = (thread) =>
    thread.metadata.sessionId === IDLE_THREAD
      ? {
          ...thread,
          metadata: { ...thread.metadata, name },
          summary: {
            ...thread.summary,
            lastTurnStatus: TurnStatus.COMPLETED,
            attached: {
              ...thread.summary.attached!,
              spec: visualNativeSpec(Harness.CODEX, "ready-sandbox"),
              activeTurnId: "",
            },
          },
        }
      : thread;
  threadState.threadEntityRows = (id) => realisticRolloutRows(id, entries);
}

/** Callable fixture builders, not a name-to-recipe dispatcher. Python owns their composition. */
const visualHarness = {
  setEnvironmentIdentity,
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
  asVmSandbox,
  setRunningSandboxConditions,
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
  setSandboxPreset,
  bindSandboxIdentity,
  setHistoricalThread,
  nameThread(threadId: string, name: string): void {
    const thread = requiredThread(threadId);
    thread.metadata.name = name;
    publishStreams(AppService.method.watchSessionMetadata);
  },
  centralSamplerOnSandbox(threadId: string, sandboxName: string): void {
    centralSamplerOnSandbox(threadId, sandboxName, (sessionId, activity) => {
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
  mountSandboxStatusTrigger(name: string): void {
    const sandbox = requiredSandbox(name);
    mount(
      <div style={{ display: "flex", justifyContent: "center", padding: 16 }}>
        <SandboxStatusTrigger sandbox={sandbox} />
      </div>
    );
  },
  mountSandboxStatus(name: string, width: number): void {
    const sandbox = requiredSandbox(name);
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
      <ChronologicalDebugProvider threadId={IDLE_THREAD}>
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
  mountToolRun(width: number): void {
    mount(<ToolRunVisual width={width} />);
  },
  mountShellCall(props: Parameters<typeof ShellCallVisual>[0]): void {
    mount(<ShellCallVisual {...props} />);
  },
  mountDisclosure(props: Parameters<typeof DisclosureVisual>[0]): void {
    mount(<DisclosureVisual {...props} />);
  },
  autosuspendCountdown(): void {
    autosuspendCountdown(threadState);
  },
  autosuspendBusy(): void {
    autosuspendBusy(threadState);
  },
  autosuspendStarting(): Promise<void> {
    return autosuspendStarting(threadState, rememberDispatch);
  },
  addProvisioningSandbox,
  addSuspendedSandboxes,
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
    threadState.threadEntityRows = (id) => recoveryRows(id, kind);
  },
  failedTurn(afterContent: boolean): void {
    threadState.mapThread = withFailedTurn;
    threadState.threadEntityRows = (id) => failedRows(id, afterContent);
    archive.failedTurn(afterContent);
  },
  dormantSession(): void {
    threadState.mapThread = withDormantSession;
    sessionActivityOverrides.set(RUNNING_THREAD, observedActivity(RUNNING_THREAD, { attached: false }));
    threadState.threadEntityRows = interleavedRows;
  },
  interleavedEvents(): void {
    threadState.threadEntityRows = interleavedRows;
    archive.interleavedEvents();
  },
  shortThreadSwitchHistory(): void {
    threadState.mapThread = (thread) =>
      thread.metadata.sessionId === IDLE_THREAD
        ? { ...thread, metadata: { ...thread.metadata, name: "Short thread arriving" } }
        : thread;
    threadState.threadEntityRows = shortThreadSwitchRows;
  },
  rememberHistoryRowHeight: rememberRowHeight,
  lifecycleGroup(): void {
    threadState.threadEntityRows = lifecycleGroupRows;
  },
  threadSetup(): void {
    threadState.threadEntityRows = (id) => setupRows(id);
  },
  threadSetupRunning(): void {
    sessionActivityOverrides.set(
      IDLE_THREAD,
      observedActivity(IDLE_THREAD, {
        attached: false,
        setup: SetupState.RUNNING,
        harnessState: HarnessAttachment_State.STARTING,
      })
    );
    threadState.threadEntityRows = (id) => setupRows(id, true);
  },
  wrappedOutputHistory(): void {
    threadState.threadEntityRows = (threadId) => [
      inThread(threadId, viewState(2, null)),
      item(1, "question", ItemKind.ASSISTANT_TEXT, "Inspect the output.", { threadId }),
      item(2, "wrap", ItemKind.TOOL_CALL, null, {
        threadId,
        tool: "Bash",
        arguments: JSON.stringify({ command: "cat report.txt", description: "Read report" }),
        output: "wrapped output ".repeat(650),
      }),
    ];
  },
  collapsibleCommandHistory(): void {
    threadState.threadEntityRows = (id) => collapsibleCommandRows(id, 8);
  },
  midThreadCommandHistory(): void {
    threadState.threadEntityRows = (id) => collapsibleCommandRows(id, 40);
  },
  shellCalls(): void {
    threadState.threadEntityRows = shellCallRows;
  },
  pagedHistory(earlier: string[], latest: string[]): void {
    const updated = pagedHistory(earlier, latest);
    // A mounted app holds this reads object across route changes.
    if (currentPagedHistory) Object.assign(currentPagedHistory.reads, updated.reads);
    currentPagedHistory = updated;
    sessionActivityOverrides.set(
      RUNNING_THREAD,
      observedActivity(RUNNING_THREAD, { attached: true, activeTurnId: PAGED_TURN })
    );
  },
  holdEarlierHistory(held: boolean): void {
    if (currentPagedHistory === null) throw new Error("build the paged history before holding its reads");
    currentPagedHistory.hold(held);
  },
  /** Serve the running thread from a `LiveThread`, empty and mid-turn, that `live()` extends. */
  liveThread(): void {
    const thread = new LiveThread(RUNNING_THREAD, "live-turn", sessionHistorySync.changed);
    sessionActivityOverrides.set(
      RUNNING_THREAD,
      observedActivity(RUNNING_THREAD, { attached: true, activeTurnId: thread.turnId })
    );
    const others = threadState.threadEntityRows;
    threadState.threadEntityRows = (id) => (id === RUNNING_THREAD ? thread.rows() : others(id));
    currentLiveThread = thread;
  },
  live(): LiveThread {
    if (currentLiveThread === null) throw new Error("no live thread: build the liveThread scene first");
    return currentLiveThread;
  },
  streamingInterleaved(): void {
    sessionActivityOverrides.set(
      RUNNING_THREAD,
      observedActivity(RUNNING_THREAD, { attached: true, activeTurnId: "streaming-turn" })
    );
    threadState.threadEntityRows = streamingInterleavedRows;
  },
  unfinishedReasoning(): void {
    sessionActivityOverrides.set(
      IDLE_THREAD,
      observedActivity(IDLE_THREAD, { attached: true, activeTurnId: "turn-visual" })
    );
    threadState.threadEntityRows = unfinishedReasoningRows;
  },
  longStandaloneReasoning(): void {
    threadState.threadEntityRows = longStandaloneReasoningRows;
  },
  pendingCommands,
  pendingInputEcho(): void {
    threadState.threadEntityRows = pendingInputEchoRows;
  },
  commandOutcomes(): void {
    threadState.threadEntityRows = (id) => statesRows(id, true);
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
    serveRollout("Reported thread excerpt", reportedRollout);
  },
};

Object.assign(window, { agentplaneVisual: visualHarness });
