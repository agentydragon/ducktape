import "./switch_probe";
import { VolumeLayout, VolumePurpose } from "../../proto/volume_pb";
import { registerRoutes, rpcRoute, UNANSWERED } from "./fetch_mock";
import { ThreadService } from "../../thread_service/api/threads_pb";
import { WebPushService } from "../../action_service/api/web_push_service_pb";

import { timestampAgo } from "./clock";
import {
  SANDBOXES,
  addProvisioningSandbox,
  addSuspendedSandboxes,
  requiredSandbox,
  sandboxByUid,
  visualNativeSpec,
} from "./sandbox_inventory";
import { BINDINGS, POLICY_SETS, TEST_CODER_POLICY_SETS } from "./policies";
import { deleteIdentity, identities, identityBindings } from "./identities";
import { realisticPolicyGrants } from "./realistic_policy_grants";
import { DECISIONS, actionPolicy } from "./egress";
import { IDLE_THREAD, RUNNING_THREAD, SUSPENDED_THREAD } from "./thread_ids";
import { CONVERSATION_EPOCH } from "./thread_fixture";
import {
  addDispatcherActivityHost,
  addDispatcherSession,
  dispatcherInventoryRoutes,
  observedActivity,
  projectQueuedSession,
  queueCreateResponse,
  sessionActivityOverrides,
  setHistoricalThread,
  setRequiredEnvironment,
  setDispatcherActivity,
} from "./dispatcher_inventory_fixtures";
import { historyArchive } from "./history_archive";
import { fixtureSessionHistorySync, type FixtureSyncState } from "./fixture_history_sync";
import { LiveThread } from "./live_thread";
import { PAGED_TURN, pagedHistory } from "./paged_history";
import { createSessionHistorySync } from "../sessions/history_sync/sync";
import { requiredThread, threadById, THREADS, THREADS_WITH_SANDBOXES } from "./threads";
import {
  collapsibleCommandRows,
  commandProgressRows,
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
  standardRows,
  statesRows,
  streamingInterleavedRows,
  unfinishedReasoningRows,
  inThread,
  payloadBodies,
  payloadKey,
  viewState,
} from "./thread_rows";
import { SessionDispatcherService } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
/**
 * Visual-test harness: Python configures canned data and explicitly mounts the app. No scene registry.
 * `fetch` (stubbed by fetch_mock.ts, imported first) answers API, event stream and watch routes; the
 * thread view reads the scene's rows through `fixtureSessionHistorySync`.
 */
import { eventStream, liveRpcWatch, rpcWatch, publishStreams } from "./network";
import {
  ActionService,
  ActionRequestSchema,
  ListActionRequestHistoryResponseSchema,
  ActionState,
  Verdict,
  type ActionRequest,
} from "../../action_service/api/action_service_pb";
import { OperatorActionService } from "../../action_service/api/operator_action_service_pb";
import {
  PolicyService,
  PolicyBindingSchema,
  WatchPolicyBindingsResponseSchema,
  WatchPolicySetsResponseSchema,
} from "../../policy/api/policy_service_pb";
import { EgressAdminService, WatchDecisionsResponseSchema } from "../../egress/api/egress_admin_pb";
import { SubjectSchema } from "../../policy/api/policy_types_pb";
import { ConnectionService } from "../../mcp_edge/api/connection_service_pb";
import {
  EnvironmentService,
  RuntimeAdmission,
  KubernetesVolumeState as State,
  VolumeSchema,
  ResourceStatus,
  WatchEnvironmentResourceSummariesResponseSchema,
} from "../../controlplane/environments/api/environment_service_pb";

import { TEST_REASONING_EFFORTS } from "../sessions/testing/model_catalog";
import { acknowledgedQuiescingLifecycleFixture, runtimeDiagnosticsFixture } from "./runtime_diagnostics";
import "@mantine/core/styles.css";
import { Paper } from "@mantine/core";
import { HashRouter } from "react-router";

import { clone, create, type JsonValue } from "@bufbuild/protobuf";

import App from "../shell/app";
import { Code, ConnectError } from "@connectrpc/connect";

import { HarnessAttachment_State } from "../../harness_host/harness_host_pb";
import { type SessionListItem } from "../sessions/inventory";
import {
  AppService,
  JournalStore,
  SystemComponentState,
  ListModelsResponseSchema,
  WatchThreadMetadataResponseSchema,
  WatchOperatorThreadStatesResponseSchema,
} from "../../app/api/app_service_pb";
import { HeadlampSchema } from "../../app/public_config_pb";
import { ItemKind, TurnStatus } from "../../proto/event_pb";
import { MigrationService } from "../../postgres/migrationstatus/migrations_pb";
import { Harness, HarnessState, ProcessState, SetupState } from "../../proto/session_pb";
import {
  HistoryService,
  ReadThreadEntitiesResponseSchema,
  ThreadEntityKind,
  SessionSummarySchema,
  type ThreadEntity,
  WatchSessionSummariesResponseSchema,
} from "../../history_service/api/history_service_pb";
import { actionIntegrationSummaryRoutes, actionPreview } from "../actions/testing/visual_fixtures";
import { maskSessionSummary } from "../sessions/testing/session_summary_mask";
import { NotificationStatus } from "../notifications/notification_status";
import { SandboxStatusTrigger } from "../sandboxes/status_tooltip";
import { StatusView } from "../sandboxes/sandbox_status_view";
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
import { setEnvironmentIdentity } from "../sandboxes/client";
import { EnvironmentIdentity } from "../sessions/environment_identity";
import { rememberRowHeight } from "../../../util/frontend/transcript/history_sizes";
import { streamRegistry } from "../transport/stream_status";
import { liveStream } from "./stream_status";
import rollout from "./realistic_rollout.json";
import reportedRollout from "./reported_rollout.json";
import {
  ACTIONS,
  actionGroups,
  GMAIL_DRAFT_ACTION,
  hiddenCodepoints,
  longPendingAction,
  MCP_GROUPS,
  mcpLinkages,
  pendingActions,
} from "./action_fixtures";
import { draftRoutes } from "./draft_fixtures";
import { notificationRoutes, setRetainedMailbox } from "./notification_fixtures";
import { connectionRoutes, credentialRoutes } from "./connection_fixtures";
import {
  commandRoutes,
  dispatchWorkset,
  outstandingCommandConversation,
  recordDispatchCoverageLoss,
  rememberDispatch,
  rememberFailedAndUnknownDispatches,
  rememberInput,
  rememberSettledCommands,
  rememberShortRefusedWake,
  savedDeliveryIssueOutsideWorkset,
} from "./dispatch_fixtures";
import {
  asVmSandbox,
  autosuspendBusy,
  autosuspendCountdown,
  autosuspendStarting,
  bindSandboxIdentity,
  centralSamplerOnSandbox,
  enableSuspendedSandboxWakeOnMessage,
  RETAINED_IDENTITY_RECORDS,
  type SandboxThreadFixtureState,
  setRunningSandboxConditions,
  setSandboxPreset,
  visualResources,
} from "./sandbox_fixtures";

// Each test owns its local-command fixtures.
localStorage.clear();

function fail(code: Code, message: string): never {
  throw new ConnectError(message, code);
}

function withDormantSession(thread: SessionListItem): SessionListItem {
  return thread.metadata.threadId === RUNNING_THREAD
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
  return thread.metadata.threadId === IDLE_THREAD
    ? {
        ...thread,
        metadata: { ...thread.metadata, name: "Failed-turn thread" },
        summary: { ...thread.summary, lastTurnStatus: TurnStatus.FAILED },
      }
    : thread;
}

let currentLiveThread: LiveThread | null = null;
let currentPagedHistory: ReturnType<typeof pagedHistory> | null = null;

const threadState: SandboxThreadFixtureState = {
  mapThread: (thread) => thread,
  threadEntityRows: (threadId) =>
    threadId === THREADS[2].metadata.threadId ? statesRows(threadId) : standardRows(threadId),
};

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
    thread.metadata.threadId === IDLE_THREAD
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

/** Switches a test sets on the mock services, before mounting or (`publish`) while a stream is open. */
const publications = {
  connectionRenamed: [ConnectionService.method.watchConnections],
  mcpLinkageChanged: [OperatorActionService.method.watchMcpServers],
  mcpHealthChanged: [ActionService.method.watchActionGroups],
  pushBrowserAdded: [WebPushService.method.watchPushSubscriptions],
  notificationExtraEntry: [
    SessionDispatcherService.method.watchMailboxStatus,
    SessionDispatcherService.method.followMailbox,
  ],
};

type Flag =
  | "manyThreads"
  | "readPositionOutage"
  | "readPositionDenied"
  | "authoredThreads"
  | "closedThreadSession"
  | "routeGroups"
  | "centralSamplerEnabled"
  | "claudePaused"
  | "watchStale"
  | "threadDatabaseDisconnected"
  | "threadStreamDropped"
  | "inventoryStreamDropped"
  | "commandAdmissionTimedOut"
  | "commandSubmissionRefused"
  | "dispatchWatchUnavailable"
  | "pendingActions"
  | "profiledAction"
  | "pendingActionOverflow"
  | "compactPodAction"
  | "gmailDraftHistory"
  | "pagedActionHistory"
  | "actionGroupsUnavailable"
  | "notificationStatusUnavailable"
  | "notificationStreamDropped"
  | "notificationExtraEntry"
  | "pushBrowserAdded"
  | "connectionRenamed"
  | "unknownMcpStatus"
  | "mcpLinkageChanged"
  | "mcpHealthChanged"
  | "identityWatchUnavailable"
  | "identityBindingsUnavailable"
  | "identityStreamDropped"
  | "volumeStreamDropped"
  | "healthChecksWaiting"
  | "threadsWaiting"
  | "inventoryWaiting"
  | "actionsWaiting";
const retainedVolumes = [
  {
    poolUid: "test-pool-uid",
    backing: { case: "kubernetes" as const, value: { storageClass: "hdd", claimUid: "claim-1", state: State.BOUND } },
    uid: "98f6fba0-f271-4533-a721-b15667023ab1",
    purpose: VolumePurpose.WORKSPACE,
    capacityBytes: 107374182400n,
    layout: VolumeLayout.DIRECTORY_TREE,
  },
  {
    poolUid: "test-fast-pool-uid",
    backing: { case: "kubernetes" as const, value: { storageClass: "ssd", claimUid: "claim-2", state: State.BOUND } },
    uid: "de124a9d-f271-4533-a721-b15667023ab2",
    purpose: VolumePurpose.HARNESS_STORE,
    capacityBytes: 10737418240n,
    layout: VolumeLayout.DIRECTORY_TREE,
    environmentUid: requiredSandbox("ready-sandbox").uid,
  },
  {
    backing: { case: "kubernetes" as const, value: { storageClass: "ssd", claimUid: "claim-3", state: State.BOUND } },
    uid: "fc25c091-bb49-4553-8bed-f4d704ed26c5",
    purpose: VolumePurpose.HARNESS_STORE,
    capacityBytes: 10737418240n,
    layout: VolumeLayout.RAW_DISK_IMAGE,
  },
].map((volume) => create(VolumeSchema, volume));

const flags = new Set<Flag>();

/** Watches flagged to drop whose first opening is already sent, by method and resource: their reconnects fail, so
 * the outage lasts. */
const droppedOpenings = new Set<string>();

/** Whether `flag` drops this watch and it has sent its opening once, so this reconnect fails. */
function droppedBefore(flag: Flag, method: { name: string }, resource = ""): boolean {
  if (!flags.has(flag)) return false;
  const key = `${method.name} ${resource}`;
  if (droppedOpenings.has(key)) return true;
  droppedOpenings.add(key);
  return false;
}

let historyState: FixtureSyncState = "live";
const sessionHistorySync = fixtureSessionHistorySync({
  rows: (threadId) => threadState.threadEntityRows(threadId),
  body: ({ ownerId, field, generation, chunkCount }) =>
    payloadBodies
      .get(payloadKey(ownerId, field, String(generation)))
      ?.chunks.slice(0, Number(chunkCount))
      .join("") ?? null,
  state: () => historyState,
});
let migrationWatchOpened = 0;

const caughtUp = { frame: { case: "caughtUp", value: {} } } as const;
registerRoutes(
  ...draftRoutes,
  rpcRoute(AppService.method.getFrontendConfig, () => ({
    frontendConfig: {
      authoredThreads: flags.has("authoredThreads"),
      traceSearch: {
        grafanaBaseUrl: "https://grafana.test.invalid",
        tempoDatasourceUid: "tempo-test",
        deploymentEnvironment: "agentplane-visual-test",
      },
      langfuseSearch: {
        baseUrl: "https://langfuse.test.invalid",
        projectId: "langfuse-visual-test",
        sessionMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.session_id",
        sandboxIdentityMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity",
        sandboxIdentityUidMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity_uid",
      },
    },
  })),
  rpcRoute(AppService.method.listModels, () =>
    create(ListModelsResponseSchema, {
      grouping: flags.has("routeGroups")
        ? {
            groups: [
              { id: "sub", displayName: "Subscription", models: ["harness-claude-model", "harness-codex-model"] },
              { id: "api", displayName: "API", models: ["next-model"] },
            ],
          }
        : undefined,
      models: [
        {
          model: "harness-claude-model",
          displayName: "Harness Claude Model",
          reasoningEfforts: TEST_REASONING_EFFORTS,
        },
        { model: "next-model", displayName: "Next Model", reasoningEfforts: TEST_REASONING_EFFORTS },
        {
          model: "harness-codex-model",
          displayName: "Harness Codex Model",
          reasoningEfforts: TEST_REASONING_EFFORTS,
        },
      ],
      harnesses: [
        {
          harness: Harness.CLAUDE,
          models: flags.has("claudePaused") ? [] : ["harness-claude-model", "next-model"],
        },
        { harness: Harness.CODEX, models: ["harness-codex-model"] },
        ...(flags.has("centralSamplerEnabled")
          ? [{ harness: Harness.CENTRAL_SAMPLER, models: ["harness-codex-model"] }]
          : []),
      ],
    })
  ),
  rpcRoute(AppService.method.watchJournalStats, (_, signal) =>
    rpcWatch(
      [
        {
          sampler: {
            measuredAt: timestampAgo(60000),
            sessions: 10n,
            estimatedBlocks: 25n,
            diskBytes: 1536n,
          },
        },
      ],
      signal
    )
  ),
  rpcRoute(AppService.method.watchSystemStatus, (_, signal) =>
    rpcWatch(
      flags.has("healthChecksWaiting")
        ? []
        : [
            {
              components: [
                {
                  name: "Sampler",
                  journalStore: JournalStore.SAMPLER,
                  state: SystemComponentState.OK,
                  checkedAt: timestampAgo(4000),
                },
                {
                  name: "History Service",
                  journalStore: JournalStore.HISTORY,
                  state: SystemComponentState.DOWN,
                  detail: "UNAVAILABLE: connection refused",
                  checkedAt: timestampAgo(4000),
                },
              ],
            },
          ],
      signal
    )
  ),
  // History is down in this mock: the first watch delivers one status and drops, and later ones are refused, so the
  // System page keeps that status as Last seen.
  rpcRoute(
    MigrationService.method.watchMigrations,
    (_input, signal) =>
      migrationWatchOpened++ > 0
        ? fail(Code.Unavailable, "connection refused")
        : liveRpcWatch(
            MigrationService.method.watchMigrations,
            [
              {
                schemaVersion: 42n,
                knownSchemaVersion: 42n,
                backgroundMigrations: [
                  {
                    name: "running_backfill",
                    pass: 1,
                    rowsDone: 1204311n,
                    cursor: '{"session_id": "5f1c4a2e-0000-4000-8000-00000000abcd", "first_cursor": 41}',
                    state: { case: "running", value: {} },
                  },
                  {
                    name: "failing_backfill",
                    pass: 2,
                    rowsDone: 80n,
                    cursor: '{"id": 512}',
                    state: { case: "failing", value: { error: "canceling statement due to lock timeout" } },
                  },
                  {
                    name: "finished_backfill",
                    pass: 1,
                    rowsDone: 3500n,
                    state: { case: "finished", value: { finishedAt: timestampAgo(3_600_000) } },
                  },
                ],
              },
            ],
            () => [],
            signal,
            true
          ),
    "history"
  ),
  ...(["actions", "dispatcher"] as const).map((backend) =>
    rpcRoute(
      MigrationService.method.watchMigrations,
      (_input, signal) => {
        const version = backend === "actions" ? 30n : 65n;
        return liveRpcWatch(
          MigrationService.method.watchMigrations,
          [{ schemaVersion: version, knownSchemaVersion: version }],
          () => [],
          signal
        );
      },
      backend
    )
  ),
  // Sampler answers: its selected executor batch has finished.
  rpcRoute(
    MigrationService.method.watchMigrations,
    (_input, signal) =>
      liveRpcWatch(
        MigrationService.method.watchMigrations,
        [
          {
            schemaVersion: 80n,
            knownSchemaVersion: 80n,
            backgroundMigrations: [
              {
                name: "running_rewrite",
                unknownToReplica: true,
                pass: 1,
                rowsDone: 115410n,
                cursor: '{"session_id": "5f1c4a2e-0000-4000-8000-00000000ef01", "first_cursor": 7}',
                state: { case: "running", value: {} },
              },
              {
                name: "session_executor_uids",
                pass: 1,
                rowsDone: 0n,
                state: { case: "finished", value: {} },
              },
            ],
          },
        ],
        () => [],
        signal
      ),
    "sampler"
  ),
  rpcRoute(AppService.method.listSandboxPresets, () => ({
    presets: [
      {
        name: "test-coder",
        title: "Test coder",
        template: "runner",
        policySets: [...TEST_CODER_POLICY_SETS],
        inboxTags: [],
        threadPreset: "test-coder-thread",
        workspace: { poolName: "builds", layout: VolumeLayout.DIRECTORY_TREE, capacityBytes: 20n << 30n },
        harnessStore: { poolName: "builds", layout: VolumeLayout.DIRECTORY_TREE, capacityBytes: 8_000_000_000n },
      },
    ],
    threadPresets: {
      "test-coder-thread": {
        title: "Test coder thread",
        harness: Harness.CODEX,
        model: "harness-codex-model",
        cwd: "/state/workspaces/{session_id}",
        reasoningEffort: "medium",
        instructions: "Work on public repositories only.",
        setupScript: "",
      },
    },
  })),
  rpcRoute(EnvironmentService.method.watchVolumes, (_input, signal) => {
    if (droppedBefore("volumeStreamDropped", EnvironmentService.method.watchVolumes))
      fail(Code.Unavailable, "the harness dropped this stream");
    let previous = new Set(retainedVolumes.map((v) => v.uid));
    return liveRpcWatch(
      EnvironmentService.method.watchVolumes,
      [...retainedVolumes.map((value) => ({ frame: { case: "upsert" as const, value } })), caughtUp],
      () => {
        const current = new Set(retainedVolumes.map((v) => v.uid));
        const removed = [...previous]
          .filter((uid) => !current.has(uid))
          .map((uid) => ({ frame: { case: "removed" as const, value: { uid } } }));
        previous = current;
        return [...removed, ...retainedVolumes.map((value) => ({ frame: { case: "upsert" as const, value } }))];
      },
      signal,
      flags.has("volumeStreamDropped")
    );
  }),
  rpcRoute(EnvironmentService.method.listStoragePools, () => ({
    pools: [
      { uid: "test-pool-uid", name: "builds", storageClass: "hdd", ceilingBytes: 200n << 30n },
      { uid: "test-fast-pool-uid", name: "fast", storageClass: "ssd", ceilingBytes: undefined },
    ].map(({ uid, name, storageClass, ceilingBytes }) => ({
      uid,
      name,
      spec: { backend: { case: "kubernetes" as const, value: { storageClass } }, ceilingBytes },
      requestedBytes: retainedVolumes.reduce((sum, v) => (v.poolUid === uid ? sum + v.capacityBytes : sum), 0n),
    })),
  })),
  rpcRoute(EnvironmentService.method.createVolume, ({ uid, purpose, layout, capacityBytes, poolUid }) => {
    if (capacityBytes > 64n << 30n) return fail(Code.ResourceExhausted, "Pool capacity exceeded");
    const volume = create(VolumeSchema, {
      uid,
      purpose,
      layout,
      capacityBytes,
      poolUid,
      backing: {
        case: "kubernetes",
        value: { storageClass: "test-storage", claimUid: "created-claim", state: State.PENDING },
      },
    });
    retainedVolumes.push(volume);
    publishStreams(EnvironmentService.method.watchVolumes);
    return { volume };
  }),
  rpcRoute(EnvironmentService.method.deleteVolume, ({ uid }) => {
    const index = retainedVolumes.findIndex((v) => v.uid === uid);
    if (index === -1 || retainedVolumes[index]!.environmentUid)
      throw new ConnectError("Volume unavailable", Code.Aborted);
    retainedVolumes.splice(index, 1);
    publishStreams(EnvironmentService.method.watchVolumes);
    return {};
  }),
  rpcRoute(EnvironmentService.method.watchRuntimeAssignments, (_input, signal) =>
    rpcWatch(
      [
        {
          frame: {
            case: "upsert" as const,
            value: {
              environmentUid: "runtime-ready-sandbox-uid",
              environmentName: "ready-sandbox",
              generation: 12n,
              incarnationUid: "runtime-ready-sandbox-pod",
              host: "10.42.0.18",
              port: 7443,
              expectedPeerUri: "spiffe://agentplane.test/ns/sandboxes/sa/ready-sandbox",
              admission: RuntimeAdmission.SERVING,
              acceptedBootId: "runtime-boot-12",
            },
          },
        },
        caughtUp,
      ],
      signal
    )
  ),
  rpcRoute(EnvironmentService.method.listEnvironmentTemplates, () => ({ names: ["runner"] })),
  rpcRoute(AppService.method.getSandboxForm, () => ({
    policySets: [...TEST_CODER_POLICY_SETS, "pypi", "github-public"],
    newSandboxDefaults: { wakeOnSend: false },
  })),
  rpcRoute(ActionService.method.watchActionRequests, (_input, signal) => {
    if (flags.has("actionsWaiting")) return rpcWatch([], signal);
    return liveRpcWatch(
      ActionService.method.watchActionRequests,
      [
        ...pendingActions(flags, previewAction).map((value) => ({ frame: { case: "upsert" as const, value } })),
        caughtUp,
      ],
      () => pendingActions(flags, previewAction).map((value) => ({ frame: { case: "upsert" as const, value } })),
      signal
    );
  }),
  rpcRoute(ActionService.method.watchActionGroups, (_input, signal) => {
    return liveRpcWatch(
      ActionService.method.watchActionGroups,
      [...actionGroups(flags).map((value) => ({ frame: { case: "upsert" as const, value } })), caughtUp],
      () => actionGroups(flags).map((value) => ({ frame: { case: "upsert" as const, value } })),
      signal
    );
  }),
  rpcRoute(OperatorActionService.method.watchMcpServers, (_input, signal) => {
    if (droppedBefore("watchStale", OperatorActionService.method.watchMcpServers))
      fail(Code.Unavailable, "the harness dropped this stream");
    return liveRpcWatch(
      OperatorActionService.method.watchMcpServers,
      [...mcpLinkages(flags).map((value) => ({ frame: { case: "upsert" as const, value } })), caughtUp],
      () =>
        mcpLinkages(flags)
          .filter((linkage) => linkage.serverId === "example_docs")
          .map((value) => ({ frame: { case: "upsert" as const, value } })),
      signal,
      flags.has("watchStale")
    );
  }),
  rpcRoute(ActionService.method.listActionRequestHistory, (input) => {
    const past = flags.has("gmailDraftHistory")
      ? [GMAIL_DRAFT_ACTION]
      : ACTIONS.filter((request) => request.state !== ActionState.DECISION_PENDING);
    const filtered = !input.includeAutoAllowed
      ? past.filter(
          (request) => !(request.decision?.verdict === Verdict.ALLOW && request.decision.decider.case === "policy")
        )
      : past;
    const page =
      flags.has("pagedActionHistory") && !input.cursor
        ? create(ListActionRequestHistoryResponseSchema, {
            actionRequests: filtered.slice(0, 2),
            nextCursor: "second-page",
          })
        : create(ListActionRequestHistoryResponseSchema, {
            actionRequests: flags.has("pagedActionHistory") ? filtered.slice(2) : filtered,
          });
    return page;
  }),
  rpcRoute(ActionService.method.getActionRequest, (input) => {
    const request =
      previewAction?.id === input.requestId ? previewAction : ACTIONS.find((item) => item.id === input.requestId);
    return request ? { actionRequest: request } : fail(Code.NotFound, "Action request not found");
  }),
  ...actionIntegrationSummaryRoutes(() => actionIntegrationSummaries),
  ...connectionRoutes,
  // The Settings modal mounts all three tabs at once (Mantine keepMounted), so MCP servers and
  // Notifications fetch on mount even while the OAuth clients tab is the one shown in the shot.
  rpcRoute(ActionService.method.listActionGroups, () => {
    if (flags.has("actionGroupsUnavailable")) {
      return fail(Code.Unavailable, "the Action Service did not answer: connection refused");
    }
    return { actionGroups: [...MCP_GROUPS] };
  }),
  rpcRoute(WebPushService.method.getPushConfig, () => ({})),
  rpcRoute(WebPushService.method.listPushSubscriptions, () => ({ pushSubscriptions: [] })),
  rpcRoute(WebPushService.method.watchPushSubscriptions, (_input, signal) =>
    liveRpcWatch(
      WebPushService.method.watchPushSubscriptions,
      [caughtUp],
      () =>
        flags.has("pushBrowserAdded")
          ? [
              {
                frame: {
                  case: "upsert" as const,
                  value: {
                    endpoint: "https://push.example/browser",
                    userAgent: "Second browser",
                    createdAt: timestampAgo(0),
                  },
                },
              },
            ]
          : [],
      signal
    )
  ),
  rpcRoute(OperatorActionService.method.decideActionRequest, (input) => {
    const request = ACTIONS.find((item) => item.id === input.requestId);
    return request
      ? { actionRequest: create(ActionRequestSchema, { ...request, state: ActionState.ALLOWED, version: 2n }) }
      : fail(Code.NotFound, "Action request not found");
  }),
  rpcRoute(EnvironmentService.method.watchEnvironmentResources, (input, signal) => {
    const sandbox = sandboxByUid(input.environmentUid);
    return rpcWatch(sandbox ? [visualResources(sandbox)] : [], signal);
  }),
  rpcRoute(EnvironmentService.method.watchEnvironmentResourceSummaries, (input, signal) => {
    const { environmentUids } = input;
    return rpcWatch(
      [
        create(WatchEnvironmentResourceSummariesResponseSchema, {
          items: environmentUids.map((uid) => {
            const sandbox = sandboxByUid(uid);
            if (!sandbox) return { environmentUid: uid, status: ResourceStatus.NOT_FOUND };
            const resources = visualResources(sandbox);
            return {
              environmentUid: uid,
              status: resources.status,
              warnings: resources.readings.flatMap(({ warning }) => (warning ? [warning] : [])),
            };
          }),
        }),
      ],
      signal
    );
  }),
  rpcRoute(EnvironmentService.method.watchRuntimeDiagnostics, (input, signal) =>
    rpcWatch(
      [
        {
          diagnostics: runtimeDiagnosticsFixture(sandboxByUid(input.environmentUid)!.uid, {
            environmentRuntimeBootId: "visual-runner-boot-01",
            lifecycle: acknowledgedQuiescingLifecycleFixture({
              generation: 3n,
              sessionId: "ready-session",
              journalSealUid: "visual-incarnation-01",
              journalSealCursor: 19n,
              acknowledgementCursor: 18n,
            }),
            processes: [
              {
                processId: "visual-claude-process-01",
                pid: 18001n,
                harness: Harness.CLAUDE,
                state: ProcessState.RUNNING,
                assignedSessionIds: ["ready-session"],
              },
            ],
          }),
        },
      ],
      signal
    )
  )
);

const archive = historyArchive();

registerRoutes(
  ...commandRoutes(flags),
  // The delivery history reads old commands' rows from History's own fold.
  rpcRoute(HistoryService.method.readThreadEntities, ({ sessionId, window }) => {
    if (window.case !== "keys") throw new Error("the app reads History's fold only by command key");
    const ids = new Set(
      window.value.keys
        .filter(({ entityKind }) => entityKind === ThreadEntityKind.COMMAND)
        .map(({ entityId }) => entityId)
    );
    const rows = threadState.threadEntityRows(sessionId);
    return create(ReadThreadEntitiesResponseSchema, {
      projectionEpoch: CONVERSATION_EPOCH,
      throughCursor: rows.find((row) => row.entity.case === "viewState")?.revisionCursor ?? 0n,
      entities: rows
        .filter((row) => row.entity.case === "command" && ids.has(row.entityId))
        .map((row) => inThread(sessionId, row)),
    });
  }),
  rpcRoute(AppService.method.getThreadMetadata, (input) => {
    const thread = threadById(input.threadId);
    return thread === undefined
      ? fail(Code.NotFound, "thread not found")
      : { metadata: threadState.mapThread(thread).metadata };
  }),
  rpcRoute(HistoryService.method.getSessionSummary, (input) => {
    const thread = threadById(input.sessionId);
    if (thread === undefined) return fail(Code.NotFound, "session not found");
    return { summary: create(SessionSummarySchema, threadState.mapThread(thread).summary) };
  }),
  ...archive.routes
);

registerRoutes(
  ...dispatcherInventoryRoutes(threadState, flags),
  // The current WorkloadCredential record is independent of an Environment's configured Identity.
  rpcRoute(EnvironmentService.method.watchEnvironmentIdentityRecord, (input, signal) => {
    const sandbox = sandboxByUid(input.environmentUid);
    if (!sandbox) return fail(Code.NotFound, "environment not found");
    const identityName = RETAINED_IDENTITY_RECORDS.get(sandbox.name);
    const identity = identityName ? identities.find((item) => item.identity?.name === identityName)?.identity : null;
    return rpcWatch([identity ? { identity: { name: identity.name, uid: identity.uid } } : {}], signal);
  }),
  // A Wake on message change stays in flight, so a scene can show the mark beside the checkbox.
  rpcRoute(EnvironmentService.method.setEnvironmentWakeOnSend, () => UNANSWERED),
  rpcRoute(EnvironmentService.method.setEnvironmentIdentity, (input) => {
    const sandbox = sandboxByUid(input.environmentUid);
    if (!sandbox) return fail(Code.NotFound, "environment not found");
    if (sandbox.observedState?.stopStage !== "Stopped")
      return fail(Code.FailedPrecondition, "spec.identity changes only while nothing runs");
    const identity = input.actingIdentityUid
      ? identities.find((item) => item.identity?.uid === input.actingIdentityUid)?.identity
      : undefined;
    if (input.actingIdentityUid && !identity) return fail(Code.FailedPrecondition, "Expected the exact test Identity");
    if (identity?.name === "git-origin-identity") {
      sandbox.observedState.stopStage = "";
      publishStreams(EnvironmentService.method.watchEnvironment, sandbox.uid);
      return fail(Code.FailedPrecondition, "spec.identity changes only while nothing runs");
    }
    if (identity?.name === "credential-referenced-identity")
      return fail(Code.FailedPrecondition, "environment identity is still named by Sessions: session-001");
    sandbox.identityName = identity?.name || undefined;
    sandbox.identityUid = identity?.uid;
    publishStreams(EnvironmentService.method.watchEnvironments);
    publishStreams(EnvironmentService.method.watchEnvironment, sandbox.uid);
    return {};
  })
);

let postGate: Promise<void> | undefined;
let releasePost: (() => void) | undefined;
const postKeys: string[] = [];
let otherReply: string | undefined;
let threadTitle = "";
let seenChange = 0n;
const lifecycleVersions = new Map<string, bigint>();
const authoredMetadata = (threadId: string) => ({
  lifecycleVersion: lifecycleVersions.get(threadId) ?? 0n,
  closedAt: (lifecycleVersions.get(threadId) ?? 0n) % 2n ? { seconds: 1738368004n } : undefined,
  threadId,
  agent: { name: "public-coder", uid: "demo-coder" },
  lastChange: 3n + BigInt(postedMessages.length),
  lastActivityAt: { seconds: 1738368002n },
});
const postedMessages: { messageId: string; position: bigint; revision: bigint; body: string }[] = [];
registerRoutes(
  ...notificationRoutes((flag) => flags.has(flag)),
  rpcRoute(SessionDispatcherService.method.getSession, (input) => ({
    session: {
      sessionId: input.sessionId,
      status: { activity: { kind: { case: "observed" as const, value: { sessionId: input.sessionId } } } },
    },
  })),
  // An archive stays in flight, so a scene can show a change that nothing on screen holds any more.
  rpcRoute(SessionDispatcherService.method.archiveSession, () => UNANSWERED),
  rpcRoute(SessionDispatcherService.method.listSubscriptions, () => ({
    subscriptions: flags.has("authoredThreads")
      ? [{ source: { provider: { case: "threads" as const, value: { threadId: "demo" } } }, accepted: true }]
      : [],
  })),
  rpcRoute(AppService.method.watchOperatorThreadStates, (_, signal) => {
    const frames = () => [
      create(WatchOperatorThreadStatesResponseSchema, {
        frame: { case: "upsert", value: { threadId: "demo", seenChange, title: threadTitle } },
      }),
      create(WatchOperatorThreadStatesResponseSchema, { frame: { case: "caughtUp", value: {} } }),
    ];
    return liveRpcWatch(AppService.method.watchOperatorThreadStates, frames(), frames, signal);
  }),
  rpcRoute(AppService.method.markThreadSeen, ({ seenChange: change }) => {
    if (flags.has("readPositionOutage")) fail(Code.Unavailable, "Read position temporarily unavailable");
    if (flags.has("readPositionDenied")) fail(Code.PermissionDenied, "Read position denied");
    if (change > seenChange) seenChange = change;
    publishStreams(AppService.method.watchOperatorThreadStates);
    return {};
  }),
  rpcRoute(AppService.method.setThreadTitle, ({ title }) => {
    threadTitle = title;
    publishStreams(AppService.method.watchOperatorThreadStates);
    return {};
  }),
  rpcRoute(ThreadService.method.setThreadClosed, ({ threadId, closed, expectedLifecycleVersion }) => {
    const version = lifecycleVersions.get(threadId) ?? 0n;
    if (version !== expectedLifecycleVersion || closed === !!authoredMetadata(threadId).closedAt)
      return fail(Code.Aborted, "Thread state changed");
    lifecycleVersions.set(threadId, version + 1n);
    publishStreams(ThreadService.method.watchThread);
    publishStreams(ThreadService.method.watchThreads);
    return {};
  }),
  rpcRoute(ThreadService.method.watchThreads, ({ limit, includeClosed }, signal) => {
    if (flags.has("manyThreads")) {
      const frames = () => [
        ...Array.from({ length: Math.min(45, limit) }, (_, i) => ({
          frame: {
            case: "upsert" as const,
            value: {
              threadId: `discussion-${i}`,
              agent: { name: `discussion-${i}` },
              lastActivityAt: { seconds: BigInt(1700000000 - i) },
              lastChange: 1n,
            },
          },
        })),
        create(ThreadService.method.watchThreads.output, { frame: { case: "caughtUp", value: {} } }),
      ];
      return liveRpcWatch(ThreadService.method.watchThreads, frames(), frames, signal);
    }
    const frames = () => [
      !includeClosed && authoredMetadata("demo").closedAt
        ? { frame: { case: "removed" as const, value: "demo" } }
        : { frame: { case: "upsert" as const, value: authoredMetadata("demo") } },
      ...(otherReply === undefined
        ? [
            {
              frame: {
                case: "upsert" as const,
                value: { threadId: "past", agent: { name: "previous", uid: "demo-coder" } },
              },
            },
            { frame: { case: "upsert" as const, value: { threadId: "standalone" } } },
          ]
        : [
            {
              frame: {
                case: "upsert" as const,
                value: {
                  threadId: "other",
                  agent: { name: "reviewer", uid: "demo-reviewer" },
                  lastActivityAt: { seconds: otherReply ? 1738368003n : 1738368001n },
                  lastChange: otherReply ? 1n : 0n,
                },
              },
            },
          ]),
      create(ThreadService.method.watchThreads.output, { frame: { case: "caughtUp", value: {} } }),
    ];
    return liveRpcWatch(ThreadService.method.watchThreads, frames(), frames, signal);
  }),
  rpcRoute(ThreadService.method.readThread, ({ threadId }) => ({
    thread: authoredMetadata(threadId),
    messages:
      threadId === "other"
        ? [{ messageId: "reply", position: 1n, revision: 1n, body: otherReply ?? "" }]
        : [
            ...postedMessages,
            {
              messageId: "second",
              position: 2n,
              revision: 1n,
              agent: { name: "public-coder" },
              body: "The spike starts at the **database restart**. I’m checking the writers.",
            },
            { messageId: "first", position: 1n, revision: 2n, body: "Compare the last **two days** of WAL growth." },
          ],
  })),
  rpcRoute(ThreadService.method.watchThread, ({ threadId }, signal) => {
    const checkpoint = () => ({ thread: authoredMetadata(threadId) });
    return liveRpcWatch(
      ThreadService.method.watchThread,
      [checkpoint()],
      () => (postedMessages[0] ? [{ message: postedMessages[0] }, checkpoint()] : [checkpoint()]),
      signal
    );
  }),
  rpcRoute(ThreadService.method.postThreadMessage, async (input) => {
    postKeys.push(input.idempotencyKey);
    if (!navigator.onLine) return fail(Code.Unavailable, "Could not post message");
    await postGate;
    const text = input.body;
    const position = String(postedMessages.length + 3);
    const message = { messageId: position, position: BigInt(position), revision: 1n, body: text };
    postedMessages.unshift(message);
    publishStreams(ThreadService.method.watchThread);
    publishStreams(ThreadService.method.watchThreads);
    return { message };
  }),
  rpcRoute(ThreadService.method.readThreadMessage, () => ({
    message: { messageId: "first", revision: 1n, body: "Compare the last day of WAL growth." },
  })),
  [
    "GET",
    /^\/environment-uids\/[^/]+\/console\/stream$/,
    (_match, _query, signal) => eventStream("output", btoa("guest console output\r\n"), signal),
  ],
  rpcRoute(EnvironmentService.method.watchEnvironment, (input, signal) => {
    if (droppedBefore("watchStale", EnvironmentService.method.watchEnvironment, input.environmentUid))
      fail(Code.Unavailable, "the harness dropped this stream");
    const frames = () => {
      const environment = sandboxByUid(input.environmentUid);
      return environment ? [{ environment }] : [];
    };
    return liveRpcWatch(
      EnvironmentService.method.watchEnvironment,
      frames(),
      frames,
      signal,
      flags.has("watchStale"),
      input.environmentUid
    );
  }),
  rpcRoute(EnvironmentService.method.watchEnvironments, (_input, signal) => {
    if (flags.has("inventoryWaiting")) return rpcWatch([], signal);
    const dropped = flags.has("inventoryStreamDropped") ? "inventoryStreamDropped" : "watchStale";
    if (droppedBefore(dropped, EnvironmentService.method.watchEnvironments))
      fail(Code.Unavailable, "the harness dropped this stream");
    const opening = [...SANDBOXES.map((value) => ({ frame: { case: "upsert" as const, value } })), caughtUp];
    let previous = new Set(SANDBOXES.map((sandbox) => sandbox.uid));
    const updates = () => {
      const current = new Set(SANDBOXES.map((sandbox) => sandbox.uid));
      const removals = Array.from(previous, (uid) =>
        current.has(uid) ? null : { frame: { case: "removed" as const, value: { uid } } }
      ).filter((frame) => frame !== null);
      previous = current;
      return [...removals, ...SANDBOXES.map((sandbox) => ({ frame: { case: "upsert" as const, value: sandbox } }))];
    };
    return liveRpcWatch(EnvironmentService.method.watchEnvironments, opening, updates, signal, flags.has(dropped));
  }),
  rpcRoute(EnvironmentService.method.deleteEnvironment, (input) => {
    const sandbox = sandboxByUid(input.environmentUid);
    if (!sandbox) return fail(Code.Aborted, "Environment changed");
    // The controller removes an Environment asynchronously; keep it in the watch until the test advances it.
    return {};
  }),
  rpcRoute(EgressAdminService.method.watchDecisions, (input, signal) => {
    const uid = input.filter?.scope.case === "identityUid" ? input.filter.scope.value : undefined;
    const identity = identities.find((item) => item.identity?.uid === uid)?.identity;
    if (!identity?.uid) {
      return fail(Code.InvalidArgument, "Expected the exact test Identity");
    }
    return window.matchMedia("(max-width: 600px)").matches
      ? fail(Code.Unavailable, "the egress proxy did not answer: connection refused")
      : rpcWatch(
          [
            ...DECISIONS.map((decision) =>
              create(WatchDecisionsResponseSchema, {
                frame: { case: "upsert", value: { ...decision, identityUid: identity.uid } },
              })
            ),
            create(WatchDecisionsResponseSchema, { frame: { case: "caughtUp", value: {} } }),
          ],
          signal
        );
  }),
  ...credentialRoutes,
  rpcRoute(PolicyService.method.watchPolicyBindings, (input, signal) => {
    const subject = input.selector.case === "subject" ? input.selector.value : {};
    const identityUid = input.selector.case === "identityUid" ? input.selector.value : null;
    if (identityUid !== null && flags.has("identityBindingsUnavailable")) {
      return fail(Code.Unavailable, "the Policy Service identity bindings watch is unavailable");
    }
    const bindings =
      input.selector.case === "everyIdentity"
        ? identityBindings
        : identityUid !== null
          ? identityBindings.filter((item) => item.subjectIdentityUid === identityUid)
          : BINDINGS.map((item) => clone(PolicyBindingSchema, item)).map((item) => {
              item.subjectIdentityUid = "";
              item.spec!.subject = create(SubjectSchema, subject);
              return item;
            });
    return rpcWatch(
      [
        ...bindings.map((value) => create(WatchPolicyBindingsResponseSchema, { frame: { case: "upsert", value } })),
        create(WatchPolicyBindingsResponseSchema, { frame: { case: "caughtUp", value: {} } }),
      ],
      signal
    );
  }),
  rpcRoute(PolicyService.method.watchIdentities, (_input, signal) => {
    if (flags.has("identityWatchUnavailable")) {
      return fail(Code.Unavailable, "the Policy Service identity watch is unavailable");
    }
    if (droppedBefore("identityStreamDropped", PolicyService.method.watchIdentities))
      fail(Code.Unavailable, "the harness dropped this stream");
    return liveRpcWatch(
      PolicyService.method.watchIdentities,
      [
        ...identities.map((value) => ({ frame: { case: "upsert" as const, value } })),
        { frame: { case: "caughtUp" as const, value: {} } },
      ],
      () => [],
      signal,
      flags.has("identityStreamDropped")
    );
  }),
  rpcRoute(PolicyService.method.deleteIdentity, (input) => deleteIdentity(input.uid, input.validateOnly)),
  rpcRoute(PolicyService.method.watchPolicySets, (_input, signal) =>
    rpcWatch(
      [
        ...POLICY_SETS.map((value) => create(WatchPolicySetsResponseSchema, { frame: { case: "upsert", value } })),
        create(WatchPolicySetsResponseSchema, { frame: { case: "caughtUp", value: {} } }),
      ],
      signal
    )
  )
);

registerRoutes(
  rpcRoute(ActionService.method.watchActionPolicy, (input, signal) =>
    rpcWatch(
      [
        actionPolicy(
          input.identityUid !== undefined
            ? {
                name: identities.find((item) => item.identity?.uid === input.identityUid)?.identity?.name ?? "",
                uid: input.identityUid ?? "",
              }
            : { namespace: input.subject?.namespace ?? "", name: input.subject?.name ?? "" }
        ),
      ],
      signal
    )
  ),
  rpcRoute(AppService.method.watchThreadMetadata, (_input, signal) => {
    if (flags.has("threadsWaiting")) return rpcWatch([], signal);
    // Each publish resends every Thread, which is a valid batch of changes.
    const frames = () => {
      const updatesConnected = !flags.has("threadDatabaseDisconnected");
      return [
        ...THREADS_WITH_SANDBOXES.map((thread) =>
          create(WatchThreadMetadataResponseSchema, {
            frame: { case: "upsert", value: threadState.mapThread(thread).metadata },
            updatesConnected,
          })
        ),
        create(WatchThreadMetadataResponseSchema, { frame: { case: "caughtUp", value: {} }, updatesConnected }),
      ];
    };
    return liveRpcWatch(
      AppService.method.watchThreadMetadata,
      frames(),
      frames,
      signal,
      flags.has("threadStreamDropped")
    );
  }),
  rpcRoute(HistoryService.method.watchSessionSummaries, (input, signal) => {
    const wanted = new Set(input.selected?.sessionIds);
    const fields = input.selected?.fieldMask?.paths ?? [];
    const frames = () => [
      ...THREADS_WITH_SANDBOXES.map(threadState.mapThread)
        .filter((thread) => wanted.has(thread.metadata.threadId))
        .map((thread) =>
          create(WatchSessionSummariesResponseSchema, {
            observation: { case: "upsert", value: maskSessionSummary(thread.summary, fields) },
          })
        ),
      create(WatchSessionSummariesResponseSchema, { observation: { case: "caughtUp", value: {} } }),
    ];
    return liveRpcWatch(
      HistoryService.method.watchSessionSummaries,
      frames(),
      frames,
      signal,
      flags.has("threadStreamDropped")
    );
  })
);

// Mutable mock service state; Python fixture methods change it before mounting React.
let previewAction: ActionRequest | null = null;
let actionIntegrationSummaries: Record<string, JsonValue> | null = null;
/** Callable fixture builders, not a name-to-recipe dispatcher. Python owns their composition. */
const visualHarness = {
  setEnvironmentIdentity,
  dispatcherActivityHost: addDispatcherActivityHost,
  addSession: addDispatcherSession,
  postKeys,
  otherThreadReply(body: string): void {
    otherReply = body;
    publishStreams(ThreadService.method.watchThreads);
  },
  holdPosts(hold: boolean): void {
    if (hold)
      postGate = new Promise<void>((resolve) => {
        releasePost = resolve;
      });
    else releasePost?.();
  },
  mountApp(route: string): void {
    window.location.hash = route;
    const sync =
      currentPagedHistory === null ? sessionHistorySync.sync : createSessionHistorySync(currentPagedHistory.reads);
    mount(<App sessionHistorySync={sync} />);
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
  setThreadArchived(threadId: string, archived: boolean): void {
    const thread = requiredThread(threadId);
    thread.metadata.archived = archived;
    publishStreams(SessionDispatcherService.method.watchSessions);
  },
  setHistoricalThread,
  setRequiredEnvironment,
  setRetainedMailbox,
  nameThread(threadId: string, name: string): void {
    const thread = requiredThread(threadId);
    thread.metadata.name = name;
    publishStreams(AppService.method.watchThreadMetadata);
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
  mountNotificationStatus(threadId: string, deleted: boolean): void {
    const sandbox = threadById(threadId)?.summary.environmentName;
    if (sandbox === undefined) throw new Error(`Missing Environment for Thread ${threadId}`);
    mount(
      <NotificationStatus
        sandbox={sandbox}
        sessionIds={[threadId]}
        deletedEnvironmentSessionIds={deleted ? [threadId] : []}
        opened
        onClose={() => undefined}
      />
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
  set(flag: Flag, on = true): void {
    if (on) flags.add(flag);
    else flags.delete(flag);
  },
  setDispatcherActivity,
  publish(flag: keyof typeof publications): void {
    flags.add(flag);
    for (const method of publications[flag]) publishStreams(method);
  },
  ageOutage(milliseconds: number): void {
    streamRegistry.now = () => Date.now() + milliseconds;
  },
  showActionPreview(
    action: { group: string; name: string },
    args: NonNullable<ActionRequest["arguments"]>,
    summaries: Record<string, JsonValue> | null
  ): void {
    previewAction = actionPreview(action, args);
    actionIntegrationSummaries = summaries;
  },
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
      thread.metadata.threadId === IDLE_THREAD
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
  pendingCommands(): void {
    threadState.threadEntityRows = (id) => statesRows(id);
    archive.pendingCommands();
  },
  pendingInputEcho(): void {
    threadState.threadEntityRows = pendingInputEchoRows;
  },
  commandOutcomes(): void {
    threadState.threadEntityRows = (id) => statesRows(id, true);
  },
  rememberPendingInput(): Promise<void> {
    return rememberInput("Continue when ready. This message has no saved confirmation yet.");
  },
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
export interface HistoryControls {
  mountSession(session: "idle" | "running" | "suspended"): void;
  dispatchWorkset: typeof dispatchWorkset;
  setState(state: FixtureSyncState): void;
  ageOutage(milliseconds: number): void;
  pendingCommands(): void;
  rememberPendingInput(): Promise<void>;
  rememberDispatch(suspended?: boolean): Promise<void>;
  enableSuspendedSandboxWakeOnMessage: typeof enableSuspendedSandboxWakeOnMessage;
  rememberShortRefusedWake: typeof rememberShortRefusedWake;
  rememberFailedAndUnknownDispatches: typeof rememberFailedAndUnknownDispatches;
  savedDeliveryIssueOutsideWorkset: typeof savedDeliveryIssueOutsideWorkset;
  outstandingCommandConversation(): ReturnType<typeof outstandingCommandConversation>;
  setWatchUnavailable(on: boolean): void;
  commandProgress(): void;
}
const historyControls: HistoryControls = {
  mountSession: (session) =>
    visualHarness.mountApp(
      `/sessions/${{ running: RUNNING_THREAD, idle: IDLE_THREAD, suspended: SUSPENDED_THREAD }[session]}`
    ),
  dispatchWorkset,
  setState(state: FixtureSyncState) {
    historyState = state;
    sessionHistorySync.changed();
  },
  ageOutage: visualHarness.ageOutage,
  pendingCommands: visualHarness.pendingCommands,
  rememberPendingInput: visualHarness.rememberPendingInput,
  rememberDispatch: (suspended = false) => rememberDispatch(suspended ? SUSPENDED_THREAD : RUNNING_THREAD),
  enableSuspendedSandboxWakeOnMessage,
  rememberShortRefusedWake,
  rememberFailedAndUnknownDispatches,
  savedDeliveryIssueOutsideWorkset,
  outstandingCommandConversation: () => outstandingCommandConversation(threadState),
  setWatchUnavailable: (on: boolean) => visualHarness.set("dispatchWatchUnavailable", on),
  commandProgress(): void {
    threadState.threadEntityRows = commandProgressRows;
  },
};

Object.assign(window, { agentplaneVisual: visualHarness, historyControls });
