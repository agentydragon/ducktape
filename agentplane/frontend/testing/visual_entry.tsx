import "../sessions/testing/switch_probe";
import { VolumeLayout, VolumePurpose } from "../../proto/volume_pb";
import { registerRoutes, rpcRoute, UNANSWERED } from "./fetch_mock";
import { ThreadService } from "../../thread_service/api/threads_pb";
import { WebPushService } from "../../action_service/api/web_push_service_pb";

import { timestampAgo } from "./clock";
import {
  ENVIRONMENTS,
  addProvisioningEnvironment,
  addSuspendedEnvironments,
  requiredEnvironment,
  environmentByUid,
  visualNativeSpec,
} from "../environments/testing/environment_inventory";
import { BINDINGS, POLICY_SETS, TEST_CODER_POLICY_SETS } from "./policies";
import { deleteIdentity, identities, identityBindings } from "./identities";
import { realisticPolicyGrants } from "./realistic_policy_grants";
import { DECISIONS, actionPolicy } from "./egress";
import { IDLE_SESSION, RUNNING_SESSION } from "./session_ids";
import { CONVERSATION_EPOCH } from "./session_fixture";
import {
  addDispatcherActivityHost,
  addDispatcherSession,
  dispatcherInventoryRoutes,
  observedActivity,
  projectQueuedSession,
  queueCreateResponse,
  sessionActivityOverrides,
  setHistoricalSession,
  setRequiredEnvironment,
  setDispatcherActivity,
} from "./dispatcher_inventory_fixtures";
import { historyArchive } from "./history_archive";
import { fixtureSessionHistorySync } from "./fixture_history_sync";
import { LiveSession } from "./live_session";
import { PAGED_TURN, pagedHistory } from "./paged_history";
import { createSessionHistorySync } from "../sessions/history_sync/sync";
import { requiredSession, sessionById, SESSIONS, SESSIONS_WITH_ENVIRONMENTS } from "./session_fixtures";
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
  shortSessionSwitchRows,
  longStandaloneReasoningRows,
  standardRows,
  statesRows,
  streamingInterleavedRows,
  unfinishedReasoningRows,
  inSession,
  payloadBodies,
  payloadKey,
  viewState,
} from "./session_rows";
import { SessionDispatcherService } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
/**
 * Visual-test harness: Python configures canned data and explicitly mounts the app. No scene registry.
 * `fetch` (stubbed by fetch_mock.ts, imported first) answers API, event stream and watch routes; the
 * session view reads the scene's rows through `fixtureSessionHistorySync`.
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
import { bindingSubjectIdentityUid } from "../policy/metadata";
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
import {
  acknowledgedQuiescingLifecycleFixture,
  runtimeDiagnosticsFixture,
} from "../environments/testing/runtime_diagnostics";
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
  WatchSessionMetadataResponseSchema,
  WatchOperatorThreadStatesResponseSchema,
} from "../../app/api/app_service_pb";
import { HeadlampSchema } from "../../app/public_config_pb";
import { ItemKind, TurnStatus } from "../../proto/event_pb";
import { MigrationService } from "../../postgres/migrationstatus/migrations_pb";
import { Harness, HarnessState, ProcessState, SetupState } from "../../proto/session_pb";
import {
  HistoryService,
  ReadSessionViewEntitiesResponseSchema,
  SessionViewEntityKind,
  SessionSummarySchema,
  type SessionViewEntity,
  WatchSessionSummariesResponseSchema,
} from "../../history_service/api/history_service_pb";
import { actionIntegrationSummaryRoutes, actionPreview } from "../actions/testing/visual_fixtures";
import { maskSessionSummary } from "../sessions/testing/session_summary_mask";
import { NotificationStatus } from "../notifications/notification_status";
import { EnvironmentStatusTrigger } from "../environments/status_tooltip";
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
} from "../actions/testing/action_fixtures";
import { draftRoutes } from "./draft_fixtures";
import { notificationRoutes, setRetainedMailbox } from "../notifications/testing/notification_fixtures";
import { connectionRoutes, credentialRoutes } from "../connections/testing/connection_fixtures";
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
  asVmEnvironment,
  autosuspendBusy,
  autosuspendCountdown,
  autosuspendStarting,
  bindEnvironmentIdentity,
  centralSamplerOnEnvironment,
  enableSuspendedEnvironmentWakeOnMessage,
  RETAINED_IDENTITY_RECORDS,
  type EnvironmentSessionFixtureState,
  setRunningEnvironmentConditions,
  setEnvironmentPreset,
  visualResources,
} from "./environment_fixtures";

// Each test owns its local-command fixtures.
localStorage.clear();

function fail(code: Code, message: string): never {
  throw new ConnectError(message, code);
}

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

const sessionFixtures: EnvironmentSessionFixtureState = {
  mapSession: (session) => session,
  sessionViewRows: (sessionId) =>
    sessionId === SESSIONS[2].metadata.sessionId ? statesRows(sessionId) : standardRows(sessionId),
};

function realisticRolloutRows(
  sessionId: string,
  entries: typeof rollout | typeof reportedRollout
): SessionViewEntity[] {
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
  | "manySessions"
  | "readPositionOutage"
  | "readPositionDenied"
  | "authoredThreads"
  | "closedSession"
  | "routeGroups"
  | "centralSamplerEnabled"
  | "claudePaused"
  | "watchStale"
  | "sessionDatabaseDisconnected"
  | "sessionStreamDropped"
  | "inventoryStreamDropped"
  | "sessionHistorySyncReconnecting"
  | "sessionWindowWaiting"
  | "sessionCatchingUp"
  | "sessionSavedCatchingUp"
  | "sessionHistorySyncUnavailable"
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
  | "sessionsWaiting"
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
    environmentUid: requiredEnvironment("ready-environment").uid,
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

const sessionHistorySync = fixtureSessionHistorySync({
  rows: (sessionId) => sessionFixtures.sessionViewRows(sessionId),
  body: ({ ownerId, field, generation, chunkCount }) =>
    payloadBodies
      .get(payloadKey(ownerId, field, String(generation)))
      ?.chunks.slice(0, Number(chunkCount))
      .join("") ?? null,
  state: () =>
    flags.has("sessionHistorySyncUnavailable")
      ? "unavailable"
      : flags.has("sessionHistorySyncReconnecting")
        ? "reconnecting"
        : flags.has("sessionWindowWaiting")
          ? "waiting"
          : flags.has("sessionCatchingUp")
            ? "catchingUp"
            : flags.has("sessionSavedCatchingUp")
              ? "savedCatchingUp"
              : "live",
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
        environmentIdentityMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity",
        environmentIdentityUidMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity_uid",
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
  rpcRoute(AppService.method.listEnvironmentPresets, () => ({
    presets: [
      {
        name: "test-coder",
        backend: {
          case: "kubernetesPod" as const,
          value: {
            resources: {
              requests: { cpu: "250m", memory: "1Gi", ephemeralStorage: "2Gi" },
              limits: { cpu: "2", memory: "8Gi" },
            },
          },
        },
        policySets: [...TEST_CODER_POLICY_SETS],
        inboxTags: [],
        sessionPreset: "test-coder-session",
        workspace: { poolName: "builds", capacityBytes: 20n << 30n },
        harnessStore: { poolName: "builds", capacityBytes: 8_000_000_000n },
      },
    ],
    sessionPresets: {
      "test-coder-session": {
        title: "Test coder session",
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
              environmentUid: "runtime-ready-environment-uid",
              environmentName: "ready-environment",
              generation: 12n,
              incarnationUid: "runtime-ready-environment-pod",
              host: "10.42.0.18",
              port: 7443,
              expectedPeerUri: "spiffe://agentplane.test/ns/environments/sa/ready-environment",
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
  rpcRoute(AppService.method.getEnvironmentForm, () => ({
    policySets: [...TEST_CODER_POLICY_SETS, "pypi", "github-public"],
    newEnvironmentDefaults: { wakeOnSend: false },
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
    const environment = environmentByUid(input.environmentUid);
    return rpcWatch(environment ? [visualResources(environment)] : [], signal);
  }),
  rpcRoute(EnvironmentService.method.watchEnvironmentResourceSummaries, (input, signal) => {
    const { environmentUids } = input;
    return rpcWatch(
      [
        create(WatchEnvironmentResourceSummariesResponseSchema, {
          items: environmentUids.map((uid) => {
            const environment = environmentByUid(uid);
            if (!environment) return { environmentUid: uid, status: ResourceStatus.NOT_FOUND };
            const resources = visualResources(environment);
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
          diagnostics: runtimeDiagnosticsFixture(environmentByUid(input.environmentUid)!.uid, {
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
  rpcRoute(HistoryService.method.readSessionViewEntities, ({ sessionId, window }) => {
    if (window.case !== "keys") throw new Error("the app reads History's fold only by command key");
    const ids = new Set(
      window.value.keys
        .filter(({ entityKind }) => entityKind === SessionViewEntityKind.COMMAND)
        .map(({ entityId }) => entityId)
    );
    const rows = sessionFixtures.sessionViewRows(sessionId);
    return create(ReadSessionViewEntitiesResponseSchema, {
      projectionEpoch: CONVERSATION_EPOCH,
      throughCursor: rows.find((row) => row.entity.case === "viewState")?.revisionCursor ?? 0n,
      entities: rows
        .filter((row) => row.entity.case === "command" && ids.has(row.entityId))
        .map((row) => inSession(sessionId, row)),
    });
  }),
  rpcRoute(AppService.method.getSessionMetadata, (input) => {
    const session = sessionById(input.sessionId);
    return session === undefined
      ? fail(Code.NotFound, "session not found")
      : { metadata: sessionFixtures.mapSession(session).metadata };
  }),
  rpcRoute(HistoryService.method.getSessionSummary, (input) => {
    const session = sessionById(input.sessionId);
    if (session === undefined) return fail(Code.NotFound, "session not found");
    return { summary: create(SessionSummarySchema, sessionFixtures.mapSession(session).summary) };
  }),
  ...archive.routes
);

registerRoutes(
  ...dispatcherInventoryRoutes(sessionFixtures, flags),
  // The current WorkloadCredential record is independent of an Environment's configured Identity.
  rpcRoute(EnvironmentService.method.watchEnvironmentIdentityRecord, (input, signal) => {
    const environment = environmentByUid(input.environmentUid);
    if (!environment) return fail(Code.NotFound, "environment not found");
    const identityName = RETAINED_IDENTITY_RECORDS.get(environment.name);
    const identity = identityName ? identities.find((item) => item.identity?.name === identityName)?.identity : null;
    return rpcWatch([identity ? { identity: { name: identity.name, uid: identity.uid } } : {}], signal);
  }),
  // A Wake on message change stays in flight, so a scene can show the mark beside the checkbox.
  rpcRoute(EnvironmentService.method.setEnvironmentWakeOnSend, () => UNANSWERED),
  rpcRoute(EnvironmentService.method.setEnvironmentIdentity, (input) => {
    const environment = environmentByUid(input.environmentUid);
    if (!environment) return fail(Code.NotFound, "environment not found");
    if (environment.observedState?.stopStage !== "Stopped")
      return fail(Code.FailedPrecondition, "spec.identity changes only while nothing runs");
    const identity = input.actingIdentityUid
      ? identities.find((item) => item.identity?.uid === input.actingIdentityUid)?.identity
      : undefined;
    if (input.actingIdentityUid && !identity) return fail(Code.FailedPrecondition, "Expected the exact test Identity");
    if (identity?.name === "git-origin-identity") {
      environment.observedState.stopStage = "";
      publishStreams(EnvironmentService.method.watchEnvironment, environment.uid);
      return fail(Code.FailedPrecondition, "spec.identity changes only while nothing runs");
    }
    if (identity?.name === "credential-referenced-identity")
      return fail(Code.FailedPrecondition, "environment identity is still named by Sessions: session-001");
    environment.identityName = identity?.name || undefined;
    environment.identityUid = identity?.uid;
    publishStreams(EnvironmentService.method.watchEnvironments);
    publishStreams(EnvironmentService.method.watchEnvironment, environment.uid);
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
    if (flags.has("manySessions")) {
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
      const environment = environmentByUid(input.environmentUid);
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
    const opening = [...ENVIRONMENTS.map((value) => ({ frame: { case: "upsert" as const, value } })), caughtUp];
    let previous = new Set(ENVIRONMENTS.map((environment) => environment.uid));
    const updates = () => {
      const current = new Set(ENVIRONMENTS.map((environment) => environment.uid));
      const removals = Array.from(previous, (uid) =>
        current.has(uid) ? null : { frame: { case: "removed" as const, value: { uid } } }
      ).filter((frame) => frame !== null);
      previous = current;
      return [
        ...removals,
        ...ENVIRONMENTS.map((environment) => ({ frame: { case: "upsert" as const, value: environment } })),
      ];
    };
    return liveRpcWatch(EnvironmentService.method.watchEnvironments, opening, updates, signal, flags.has(dropped));
  }),
  rpcRoute(EnvironmentService.method.deleteEnvironment, (input) => {
    const environment = environmentByUid(input.environmentUid);
    if (!environment) return fail(Code.Aborted, "Environment changed");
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
          ? identityBindings.filter((item) => bindingSubjectIdentityUid(item) === identityUid)
          : BINDINGS.map((item) => clone(PolicyBindingSchema, item)).map((item) => {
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
  rpcRoute(AppService.method.watchSessionMetadata, (_input, signal) => {
    if (flags.has("sessionsWaiting")) return rpcWatch([], signal);
    // Each publish resends every Thread, which is a valid batch of changes.
    const frames = () => {
      const updatesConnected = !flags.has("sessionDatabaseDisconnected");
      return [
        ...SESSIONS_WITH_ENVIRONMENTS.map((session) =>
          create(WatchSessionMetadataResponseSchema, {
            frame: { case: "upsert", value: sessionFixtures.mapSession(session).metadata },
            updatesConnected,
          })
        ),
        create(WatchSessionMetadataResponseSchema, { frame: { case: "caughtUp", value: {} }, updatesConnected }),
      ];
    };
    return liveRpcWatch(
      AppService.method.watchSessionMetadata,
      frames(),
      frames,
      signal,
      flags.has("sessionStreamDropped")
    );
  }),
  rpcRoute(HistoryService.method.watchSessionSummaries, (input, signal) => {
    const wanted = new Set(input.selected?.sessionIds);
    const fields = input.selected?.fieldMask?.paths ?? [];
    const frames = () => [
      ...SESSIONS_WITH_ENVIRONMENTS.map(sessionFixtures.mapSession)
        .filter((session) => wanted.has(session.metadata.sessionId))
        .map((session) =>
          create(WatchSessionSummariesResponseSchema, {
            observation: { case: "upsert", value: maskSessionSummary(session.summary, fields) },
          })
        ),
      create(WatchSessionSummariesResponseSchema, { observation: { case: "caughtUp", value: {} } }),
    ];
    return liveRpcWatch(
      HistoryService.method.watchSessionSummaries,
      frames(),
      frames,
      signal,
      flags.has("sessionStreamDropped")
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
  seedReadThread(): void {
    seenChange = authoredMetadata("demo").lastChange;
  },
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
  asVmEnvironment,
  setRunningEnvironmentConditions,
  addRealisticPolicyGrants(): void {
    const fixture = realisticPolicyGrants();
    POLICY_SETS.push(...fixture.sets);
    identities.push(fixture.identity);
    identityBindings.push(
      fixture.identityBinding,
      fixture.operatorBinding,
      fixture.environmentBinding,
      fixture.callerBinding
    );
  },
  setEnvironmentPreset,
  bindEnvironmentIdentity,
  setSessionArchived(sessionId: string, archived: boolean): void {
    const session = requiredSession(sessionId);
    session.metadata.archived = archived;
    publishStreams(SessionDispatcherService.method.watchSessions);
  },
  setHistoricalSession,
  setRequiredEnvironment,
  setRetainedMailbox,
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
    const environment = requiredEnvironment(name);
    mount(
      <div style={{ display: "flex", justifyContent: "center", padding: 16 }}>
        <EnvironmentStatusTrigger environment={environment} />
      </div>
    );
  },
  mountEnvironmentStatus(name: string, width: number): void {
    const environment = requiredEnvironment(name);
    mount(
      <div style={{ width, marginInline: "auto" }}>
        <QueryClientProvider client={createAppQueryClient()}>
          <StatusView
            environment={environment}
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
  mountNotificationStatus(sessionId: string, deleted: boolean): void {
    const environment = sessionById(sessionId)?.summary.environmentName;
    if (environment === undefined) throw new Error(`Missing Environment for Thread ${sessionId}`);
    mount(
      <NotificationStatus
        environment={environment}
        sessionIds={[sessionId]}
        deletedEnvironmentSessionIds={deleted ? [sessionId] : []}
        opened
        onClose={() => undefined}
      />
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
  set(flag: Flag, on = true): void {
    if (on) flags.add(flag);
    else flags.delete(flag);
    sessionHistorySync.changed();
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
  commandProgress(): void {
    sessionFixtures.sessionViewRows = commandProgressRows;
  },
  pendingCommands(): void {
    sessionFixtures.sessionViewRows = (id) => statesRows(id);
    archive.pendingCommands();
  },
  pendingInputEcho(): void {
    sessionFixtures.sessionViewRows = pendingInputEchoRows;
  },
  commandOutcomes(): void {
    sessionFixtures.sessionViewRows = (id) => statesRows(id, true);
  },
  rememberPendingInput(): Promise<void> {
    return rememberInput("Continue when ready. This message has no saved confirmation yet.");
  },
  rememberInputEcho(): Promise<void> {
    return rememberInput("This browser already knows the text it sent.");
  },
  rememberSettledCommands,
  enableSuspendedEnvironmentWakeOnMessage,
  recordDispatchCoverageLoss,
  rememberDispatch,
  rememberShortRefusedWake,
  rememberFailedAndUnknownDispatches,
  dispatchWorkset,
  versionedDispatchWorkset(): void {
    dispatchWorkset(true);
  },
  savedDeliveryIssueOutsideWorkset,
  outstandingCommandConversation(): void {
    outstandingCommandConversation(sessionFixtures);
  },
  completedRollout(): void {
    serveRollout("Completed diagnostic run", rollout);
  },
  reportedRollout(): void {
    serveRollout("Reported session excerpt", reportedRollout);
  },
};
Object.assign(window, { agentplaneVisual: visualHarness });
