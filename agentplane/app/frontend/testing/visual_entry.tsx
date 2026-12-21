import "./switch_probe";
import { rpcRoute, routes, UNANSWERED } from "./fetch_mock";
import { ThreadService } from "../../../thread_service/api/threads/threads_pb";
import { WebPushService } from "../../../action_service/api/web_push/web_push_service_pb";

import { HOUR, NOW, ago, timestampAgo } from "./clock";
import { SANDBOXES, addProvisioningSandbox, addSuspendedSandboxes, visualNativeSpec } from "./sandbox_inventory";
import { BINDINGS, POLICY_SETS, TEST_CODER_POLICY_SETS } from "./policies";
import { deleteIdentity, identities, identityBindings } from "./identities";
import { realisticPolicyGrants } from "./realistic_policy_grants";
import { DECISIONS, actionPolicy } from "./egress";
import {
  ARCHIVED_THREAD,
  CODEX_ACTIVITY_HISTORY_IDLE_THREAD,
  CODEX_ACTIVITY_HISTORY_RUNNING_THREAD,
  CODEX_ACTIVITY_RESTARTING_THREAD,
  DELETED_SANDBOX_THREAD,
  DELIVERY_FAILED_THREAD,
  IDLE_THREAD,
  ONE_UNPROCESSED_THREAD,
  RUNNING_THREAD,
  SUSPENDED_THREAD,
  THREE_UNPROCESSED_THREAD,
  UNNAMED_STOPPED_THREAD,
} from "./thread_ids";
import { CONVERSATION_EPOCH, threadFixture, threadView } from "./thread_fixture";
import { THREADS, THREADS_WITH_SANDBOXES } from "./threads";
import {
  CONVERSATION_SOURCE,
  collapsibleCommandRows,
  command,
  commandProgressRows,
  confirmedInput,
  failedRows,
  failedTurnEvent,
  fixtureStderr,
  interleavedInput,
  interleavedRows,
  interruptedTurnEvent,
  item,
  lifecycleGroupRows,
  payloadBodies,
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
  viewState,
} from "./thread_rows";
import {
  SessionDispatcher,
  DeliveryState,
  DispatchSchema,
  DispatchWorksetSchema,
  ListSessionDispatchesResponse_Coverage,
  SessionActivitySchema,
  SessionActivity_EnvironmentDown_Cause,
  SessionActivity_Unknown_Reason,
  ListSessionsResponseSchema,
  SessionSchema,
  SessionStatus_Admission,
  SessionStatus_Materialization,
  SessionStatus_RequiredEnvironment,
  HistoricalThreadSchema,
  WatchHistoricalThreadsResponseSchema,
  WatchSessionsResponseSchema,
  type HistoricalThread,
  type SessionActivity,
  type Session,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
/**
 * Visual-test harness: Python configures canned data and explicitly mounts the app. No scene registry.
 * `fetch` (stubbed by fetch_mock.ts, imported first) answers API, Electric Shape, event stream and watch routes.
 */
import {
  electricLive,
  electricShape,
  electricSubset,
  eventStream,
  liveRpcWatch,
  rpcWatch,
  publishStreams,
} from "./network";
import {
  ActionService,
  ActionRequestSchema,
  ListActionRequestHistoryResponseSchema,
  ActionState,
  Verdict,
  type ActionRequest,
} from "../../../action_service/api/contracts/action_service_pb";
import { OperatorActionService } from "../../../action_service/api/contracts/operator_action_service_pb";
import {
  PolicyService,
  PolicyBindingSchema,
  WatchIdentitiesResponseSchema,
  WatchPolicyBindingsResponseSchema,
  WatchPolicySetsResponseSchema,
} from "../../../policy/v1/policy_service_pb";
import {
  EgressAdmin,
  WatchCredentialsResponseSchema,
  WatchDecisionsResponseSchema,
} from "../../../egress/api/admin/egress_admin_pb";
import { type Timestamp, timestampFromDate, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { SubjectSchema } from "../../../policy/api/v1alpha1/policy_types_pb";
import { IdentitySchema as PrincipalIdentitySchema, ServiceAccountSchema } from "../../../proto/identity_pb";
import {
  ConnectionService,
  ConnectionSchema,
  GrantSchema,
  GrantStatus,
  ListConnectionIdentitiesResponseSchema,
  type Connection,
} from "../../../mcp_edge/api/connection/connection_service_pb";
import {
  EnvironmentService,
  RuntimeAdmission,
  ListVolumesResponseSchema,
  VolumeSchema,
  ResourceStatus,
  BatchGetEnvironmentResourceSummariesResponseSchema,
  type EnvironmentDescriptor,
} from "../../../environments/v1/environment_service_pb";

import { TEST_REASONING_EFFORTS } from "../sessions/testing/model_catalog";
import { acknowledgedQuiescingLifecycleFixture, runtimeDiagnosticsFixture } from "./runtime_diagnostics";
import "@mantine/core/styles.css";
import { Paper } from "@mantine/core";
import { HashRouter } from "react-router";

import { clone, create, fromJson, type JsonValue, type MessageInitShape } from "@bufbuild/protobuf";

import { reflect, isReflectMessage, type ReflectMessage } from "@bufbuild/protobuf/reflect";
import App from "../shell/app";
import { Code, ConnectError } from "@connectrpc/connect";
import { PERSONAL_IDENTITY_UID, sampleConnection } from "../connections/testing/fixture";

import { HarnessAttachment_State } from "../../../harness_host/harness_host_pb";
import type { ThreadView } from "../sessions/client";
import {
  AppService,
  JournalStore,
  SystemComponentState,
  ListModelsResponseSchema,
  ListThreadMetadataResponseSchema,
  WatchThreadMetadataResponseSchema,
} from "../../app_service_pb";
import { HeadlampSchema } from "../../public_config_pb";
import { EventSchema, ItemKind, TurnStatus } from "../../../proto/event_pb";
import { CommandSchema, Operation } from "../../../proto/command_pb";
import { EventEntrySchema } from "../../../proto/event_log_pb";
import {
  AttachedSchema,
  Harness,
  HarnessState,
  ProcessState,
  SessionSpecSchema,
  SetupState,
} from "../../../proto/session_pb";
import {
  HistoryService,
  ReadThreadEntitiesResponseSchema,
  ThreadCommandOutcome,
  ThreadEntityKind,
  ThreadCommandSchema,
  ThreadEntitySchema,
  FeedStatus,
  SessionSummarySchema,
  WatchSessionSummariesResponseSchema,
} from "../../../history_service/api/history/history_service_pb";
import { actionIntegrationSummaryRoutes, actionPreview } from "../actions/testing/visual_fixtures";
import { NotificationStatus } from "../notifications/notification_status";
import { SandboxStatusTrigger } from "../sandboxes/status_tooltip";
import { StatusView } from "../sandboxes/sandbox_status_view";
import { mount } from "./mount";
import { ChronologicalDebugProvider } from "../sessions/chronological_debug";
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
import { rememberRowHeight } from "../../../../util/frontend/transcript/history_sizes";
import { streamRegistry } from "../transport/stream_status";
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
import {
  dispatcherSubscriptionFrames,
  mailboxEntryFrames,
  mailboxStatusFixture,
  mailboxStatusFrames,
  setRetainedMailbox,
} from "./mailbox_fixtures";
import {
  COMMAND_TARGET,
  LEGACY_DISPATCH_WITH_LONG_REASON,
  dispatchDetails,
  dispatchWorkset,
  dispatchWorksets,
  noticeAcknowledgements,
  outstandingCommandConversation,
  queuedReasons,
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

/** What the Dispatcher answers for a Session with no mailbox: the watch fails before its first frame. */
function noMailbox(): never {
  return fail(Code.FailedPrecondition, "session has no mailbox");
}

const requiredEnvironmentOverrides = new Map<string, SessionStatus_RequiredEnvironment>();
const historicalThreads = new Map<string, HistoricalThread>();
const historicalSessionIds = new Set<string>();

function addDispatcherActivityHost(): void {
  const fixtures: ThreadView[] = [
    // A shared Codex host reports current attachment and turn state for Sessions whose retained
    // History snapshots say the opposite. The final Session starts at STREAM_LOST and recovers
    // through a later Dispatcher watch upsert.
    threadFixture({
      id: CODEX_ACTIVITY_HISTORY_IDLE_THREAD,
      name: "Codex host reports a running turn",
      createdAgo: 20 * HOUR,
      foldedThrough: 3n,
      firstEventAgo: 20 * HOUR,
      lastEventAgo: 19 * HOUR,
      sandbox: { name: "ready-sandbox", harness: Harness.CODEX },
      harnessState: HarnessState.RUNNING,
    }),
    threadFixture({
      id: CODEX_ACTIVITY_HISTORY_RUNNING_THREAD,
      name: "Codex host reports a dormant harness",
      createdAgo: 21 * HOUR,
      foldedThrough: 3n,
      firstEventAgo: 21 * HOUR,
      lastEventAgo: 20 * HOUR,
      sandbox: { name: "ready-sandbox", harness: Harness.CODEX },
      harnessState: HarnessState.RUNNING,
      activeTurnId: "history-stale-turn",
    }),
    threadFixture({
      id: CODEX_ACTIVITY_RESTARTING_THREAD,
      name: "Codex host restarting",
      createdAgo: 22 * HOUR,
      foldedThrough: 3n,
      firstEventAgo: 22 * HOUR,
      lastEventAgo: 21 * HOUR,
      sandbox: { name: "ready-sandbox", harness: Harness.CODEX },
      harnessState: HarnessState.RUNNING,
    }),
  ];
  for (const thread of fixtures) {
    if (THREADS_WITH_SANDBOXES.some((candidate) => candidate.metadata.threadId === thread.metadata.threadId)) continue;
    const sandbox = SANDBOXES.find((candidate) => candidate.name === thread.summary.environmentName);
    if (sandbox?.uid && thread.summary.environmentName !== undefined) thread.summary.environmentUid = sandbox.uid;
    THREADS_WITH_SANDBOXES.push(thread);
  }
}

function withDormantSession(thread: ThreadView): ThreadView {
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
function withFailedTurn(thread: ThreadView): ThreadView {
  return thread.metadata.threadId === IDLE_THREAD
    ? {
        ...thread,
        metadata: { ...thread.metadata, name: "Failed-turn thread" },
        summary: { ...thread.summary, lastTurnStatus: TurnStatus.FAILED },
      }
    : thread;
}

let mapThread = (thread: ThreadView): ThreadView => thread;

let threadEntityRows = (threadId: string): Record<string, unknown>[] =>
  threadId === THREADS[2].metadata.threadId ? statesRows(threadId) : standardRows(threadId);

const sandboxThreadState: SandboxThreadFixtureState = {
  get threadEntityRows() {
    return threadEntityRows;
  },
  set threadEntityRows(rows) {
    threadEntityRows = rows;
  },
  get mapThread() {
    return mapThread;
  },
  set mapThread(mapper) {
    mapThread = mapper;
  },
};

function realisticRolloutRows(
  threadId: string,
  entries: typeof rollout | typeof reportedRollout
): Record<string, unknown>[] {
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
  return [{ ...viewState(entries.length, null), thread_id: threadId }, ...rows];
}

/** Serves the idle Thread as a finished Codex run named `name`, whose history is `entries`. */
function serveRollout(name: string, entries: typeof rollout | typeof reportedRollout): void {
  mapThread = (thread) =>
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
  threadEntityRows = (id) => realisticRolloutRows(id, entries);
}

function threadScope(threadId: string) {
  const through = threadEntityRows(threadId).find((row) => row.entity_kind === "view_state")?.revision_cursor ?? "0";
  return create(ReadThreadEntitiesResponseSchema, {
    projectionEpoch: CONVERSATION_EPOCH,
    throughCursor: BigInt(String(through)),
  });
}

/** Switches a test sets on the mock services, before mounting or (`publish`) while a stream is open. */
const publications = {
  connectionRenamed: [ConnectionService.method.watchConnections],
  mcpLinkageChanged: [OperatorActionService.method.watchMcpServers],
  mcpHealthChanged: [ActionService.method.watchActionGroups],
  pushBrowserAdded: [WebPushService.method.watchPushSubscriptions],
  notificationExtraEntry: [SessionDispatcher.method.watchMailboxStatus, SessionDispatcher.method.watchMailbox],
};

type Flag =
  | "authoredThreads"
  | "routeGroups"
  | "centralSamplerEnabled"
  | "claudePaused"
  | "watchStale"
  | "threadDatabaseDisconnected"
  | "threadStreamDropped"
  | "inventoryStreamDropped"
  | "entityStreamDisconnected"
  | "entitySegmentsWithheld"
  | "threadScopeUnavailable"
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
  | "identityBindingsUnavailable";
const retainedVolumes = create(ListVolumesResponseSchema, {
  volumes: [
    {
      request: {
        uid: "98f6fba0-f271-4533-a721-b15667023ab1",
        purpose: "Workspace",
        storageClass: "hdd",
        capacityBytes: 107374182400n,
        layout: "DirectoryTree",
      },
      claimUid: "claim-1",
      backingState: "Bound",
    },
    {
      request: {
        uid: "de124a9d-f271-4533-a721-b15667023ab2",
        purpose: "HarnessStore",
        storageClass: "ssd",
        capacityBytes: 10737418240n,
        layout: "DirectoryTree",
      },
      claimUid: "claim-2",
      backingState: "Bound",
      environmentName: "ready-sandbox",
      environmentUid: "ready-sandbox-uid",
    },
  ],
}).volumes;

const flags = new Set<Flag>();

// Only what a page still asks for: the sandboxes, their bindings and their threads arrive on the
// live streams above.
const visualDrafts = new Map<string, Map<string, { revisionId: string; text: string; updatedAt: Timestamp }>>();
const snapshotComplete = { frame: { case: "snapshotComplete", value: {} } } as const;
const visualDraftAccount = "visual-draft-account";
routes.push(
  rpcRoute("app", AppService.method.listDraftThreads, () => ({
    accountKey: visualDraftAccount,
    threadIds: [...visualDrafts]
      .filter(([, drafts]) => [...drafts.values()].some((draft) => draft.text.trim()))
      .map(([id]) => id),
  }))
);
routes.push(
  rpcRoute("app", AppService.method.listThreadDrafts, (input) => {
    if (!navigator.onLine) throw new TypeError("Offline");
    return { accountKey: visualDraftAccount, drafts: [...(visualDrafts.get(input.threadId)?.values() ?? [])] };
  }),
  rpcRoute("app", AppService.method.writeThreadDraft, (input) => {
    if (!navigator.onLine) throw new TypeError("Offline");
    const { revisionId, baseRevisionId, text } = input;
    const drafts = visualDrafts.get(input.threadId) ?? new Map();
    const separated = !!baseRevisionId && !drafts.delete(baseRevisionId);
    if (text) drafts.set(revisionId, { revisionId, text, updatedAt: timestampFromDate(new Date()) });
    visualDrafts.set(input.threadId, drafts);
    return { separated };
  })
);

routes.push(
  rpcRoute("app", AppService.method.getFrontendConfig, () => ({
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
  rpcRoute("app", AppService.method.listModels, () =>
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
  rpcRoute("app", AppService.method.getJournalStats, () => ({
    sampler: {
      measuredAt: timestampAgo(60000),
      sessions: 10n,
      blocks: 25n,
      classifiedBlocks: 25n,
      storedBytes: 1536n,
      apbBlocks: 20n,
      apbBytes: 1024n,
      apbUncompressedBytes: 4096n,
    },
  })),
  rpcRoute("app", AppService.method.getSystemStatus, () => ({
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
  })),
  rpcRoute("app", AppService.method.listSandboxPresets, () => ({
    presets: [
      {
        name: "test-coder",
        title: "Test coder",
        template: "runner",
        policySets: [...TEST_CODER_POLICY_SETS],
        inboxTags: [],
        threadPreset: "test-coder-thread",
        bootstrap: "mkdir -p /state/workspaces",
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
  rpcRoute("environments", EnvironmentService.method.listVolumes, () =>
    create(ListVolumesResponseSchema, { volumes: retainedVolumes })
  ),
  rpcRoute("environments", EnvironmentService.method.createVolume, (request) => {
    const volume = create(VolumeSchema, { request, claimUid: "created-claim", backingState: "Pending" });
    retainedVolumes.push(volume);
    return volume;
  }),
  rpcRoute("environments", EnvironmentService.method.deleteVolume, ({ uid }) => {
    const index = retainedVolumes.findIndex((v) => v.request?.uid === uid);
    if (index === -1 || retainedVolumes[index]!.environmentUid)
      throw new ConnectError("Volume unavailable", Code.Aborted);
    retainedVolumes.splice(index, 1);
    return {};
  }),
  rpcRoute("environments", EnvironmentService.method.listRuntimeAssignments, () => ({
    items: [
      {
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
    ],
    nextPageToken: "",
  })),
  rpcRoute("environments", EnvironmentService.method.listEnvironmentTemplates, () => ({ names: ["runner"] })),
  rpcRoute("app", AppService.method.getSandboxForm, () => ({
    policySets: [...TEST_CODER_POLICY_SETS, "pypi", "github-public"],
    newSandboxDefaults: { wakeOnSend: false },
  })),
  rpcRoute("actions", ActionService.method.watchActionRequests, (_input, signal) => {
    return liveRpcWatch(
      ActionService.method.watchActionRequests,
      [
        { frame: { case: "snapshot" as const, value: { actionRequests: [...pendingActions(flags, previewAction)] } } },
        snapshotComplete,
      ],
      () => pendingActions(flags, previewAction).map((value) => ({ frame: { case: "upsert" as const, value } })),
      signal
    );
  }),
  rpcRoute("actions", ActionService.method.watchActionGroups, (_input, signal) => {
    return liveRpcWatch(
      ActionService.method.watchActionGroups,
      [{ frame: { case: "snapshot" as const, value: { actionGroups: [...actionGroups(flags)] } } }, snapshotComplete],
      () => actionGroups(flags).map((value) => ({ frame: { case: "upsert" as const, value } })),
      signal
    );
  }),
  rpcRoute("actions", OperatorActionService.method.watchMcpServers, (_input, signal) => {
    return liveRpcWatch(
      OperatorActionService.method.watchMcpServers,
      [{ frame: { case: "snapshot" as const, value: { linkages: [...mcpLinkages(flags)] } } }, snapshotComplete],
      () =>
        mcpLinkages(flags)
          .filter((linkage) => linkage.serverId === "example_docs")
          .map((value) => ({ frame: { case: "upsert" as const, value } })),
      signal
    );
  }),
  rpcRoute("actions", ActionService.method.listActionRequests, (input) => ({
    actionRequests: ACTIONS.filter((request) => input.state.length === 0 || input.state.includes(request.state)),
  })),
  rpcRoute("actions", ActionService.method.listActionRequestHistory, (input) => {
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
  rpcRoute("actions", ActionService.method.getActionRequest, (input) => {
    const request =
      previewAction?.id === input.requestId ? previewAction : ACTIONS.find((item) => item.id === input.requestId);
    return request ? { actionRequest: request } : fail(Code.NotFound, "Action request not found");
  }),
  ...actionIntegrationSummaryRoutes(() => actionIntegrationSummaries),
  rpcRoute("connections", ConnectionService.method.listConnections, () => ({
    connections: [sampleConnection(), ...retiredConnectionRows()],
  })),
  rpcRoute("connections", ConnectionService.method.listConnectionIdentities, () =>
    create(ListConnectionIdentitiesResponseSchema, {
      identities: [
        create(PrincipalIdentitySchema, { name: "personal", uid: PERSONAL_IDENTITY_UID }),
        create(PrincipalIdentitySchema, {
          name: "operator-assistant",
          uid: "30000000-0000-4000-8000-000000000003",
        }),
      ],
    })
  ),
  // The Settings modal mounts all three tabs at once (Mantine keepMounted), so MCP servers and
  // Notifications fetch on mount even while the OAuth clients tab is the one shown in the shot.
  rpcRoute("actions", ActionService.method.listActionGroups, () => {
    if (flags.has("actionGroupsUnavailable")) {
      return fail(Code.Unavailable, "the Action Service did not answer: connection refused");
    }
    return { actionGroups: [...MCP_GROUPS] };
  }),
  rpcRoute("actions", WebPushService.method.getPushConfig, () => ({})),
  rpcRoute("actions", WebPushService.method.listPushSubscriptions, () => ({ pushSubscriptions: [] })),
  rpcRoute("actions", WebPushService.method.watchPushSubscriptions, (_input, signal) =>
    liveRpcWatch(
      WebPushService.method.watchPushSubscriptions,
      [snapshotComplete],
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
  rpcRoute("connections", ConnectionService.method.previewConnectionEnrollment, () => ({
    clientId: "test-client-registration-5d46c4f2",
    clientName: "Test external client",
    redirectUri: "https://test-client.example/oauth/callback",
    expiresAt: timestampFromMs(NOW + 10 * 60_000),
    version: 1n,
  })),
  rpcRoute("connections", ConnectionService.method.watchConnections, (_input, signal) =>
    liveRpcWatch(
      ConnectionService.method.watchConnections,
      [
        {
          frame: {
            case: "snapshot" as const,
            value: { connections: [sampleConnection(), ...retiredConnectionRows()] },
          },
        },
        snapshotComplete,
      ],
      () => [
        {
          frame: {
            case: "upsert" as const,
            value: create(ConnectionSchema, { ...sampleConnection(), displayName: "Updated OAuth client" }),
          },
        },
      ],
      signal
    )
  ),
  rpcRoute("connections", ConnectionService.method.decideConnectionEnrollment, () => ({
    verdict: Verdict.ALLOW,
    redirectUrl: "https://idp.test/held-authorization",
  })),
  rpcRoute("actions", OperatorActionService.method.decideActionRequest, (input) => {
    const request = ACTIONS.find((item) => item.id === input.requestId);
    return request
      ? { actionRequest: create(ActionRequestSchema, { ...request, state: ActionState.ALLOWED, version: 2n }) }
      : fail(Code.NotFound, "Action request not found");
  }),
  rpcRoute("environments", EnvironmentService.method.getEnvironmentResources, (input) => {
    const sandbox = SANDBOXES.find((item) => item.uid === input.environmentUid);
    return sandbox ? visualResources(sandbox) : undefined;
  }),
  rpcRoute("environments", EnvironmentService.method.batchGetEnvironmentResourceSummaries, (input) => {
    const { environmentUids } = input;
    return create(BatchGetEnvironmentResourceSummariesResponseSchema, {
      items: environmentUids.map((uid) => {
        const sandbox = SANDBOXES.find((item) => item.uid === uid);
        if (!sandbox) return { environmentUid: uid, status: ResourceStatus.NOT_FOUND };
        const resources = visualResources(sandbox);
        return {
          environmentUid: uid,
          status: resources.status,
          warnings: resources.readings.flatMap(({ warning }) => (warning ? [warning] : [])),
        };
      }),
    });
  }),
  rpcRoute("environments", EnvironmentService.method.getRuntimeDiagnostics, (input) =>
    runtimeDiagnosticsFixture(SANDBOXES.find((item) => item.uid === input.environmentUid)!.uid, {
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
    })
  ),
  rpcRoute("app", AppService.method.createSession, (input) => {
    if (!queueCreateResponses) throw new Error("No queued Session Create fixture is configured");

    if (!input.sessionId || !input.spec) throw new Error("Create request has no Session ID or spec");
    const spec = fromJson(SessionSpecSchema, input.spec);
    if (spec.placement?.kind.case !== "environmentHosted") {
      throw new Error("Queued fixture requires native placement");
    }
    queuedSessionId = input.sessionId;
    return {
      session: {
        sessionId: input.sessionId,
        status: { materialization: SessionStatus_Materialization.WAITING, reason: "waiting for owner" },
        placement: spec.placement,
      },
    };
  })
);

/** Encode the database-facing Electric row, including PostgreSQL JSONB and bool columns. */
function electricEntity(row: Record<string, unknown>): Record<string, unknown> {
  const value = { ...row };
  value.state = JSON.stringify(value.state);
  value.pending = String(value.pending);
  return value;
}

interface Subset {
  where?: string;
  params?: Record<string, string>;
  order_by?: string;
  limit?: number;
}

function subsetOf(query: URLSearchParams, body: string | undefined): Subset {
  if (query.get("projection_epoch") !== CONVERSATION_EPOCH) {
    throw new Error("thread shapes must name the resolved thread fold projection epoch");
  }
  if (body === undefined) throw new Error("a subset is POSTed with its parameters in the body");
  return JSON.parse(body) as Subset;
}

/** The proxy's entity subset forms, evaluated over the fixture rows. */
function entitySubset(rows: Record<string, unknown>[], subset: Subset): Record<string, unknown>[] {
  const index = (row: Record<string, unknown>) => BigInt(String(row.entity_index));
  const newestFirst = (selected: Record<string, unknown>[]) =>
    selected.sort((left, right) => (index(right) > index(left) ? 1 : index(right) < index(left) ? -1 : 0));
  const selected =
    subset.where === undefined && subset.order_by === "entity_index DESC"
      ? newestFirst(rows)
      : subset.where === "entity_index < $1" && subset.order_by === "entity_index DESC"
        ? newestFirst(rows.filter((row) => index(row) < BigInt(subset.params?.["1"] ?? "0")))
        : subset.where === "entity_kind = 'view_state'"
          ? rows.filter((row) => row.entity_kind === "view_state")
          : subset.where === "entity_kind = 'command' AND pending = true"
            ? rows.filter((row) => row.entity_kind === "command" && row.pending === "true")
            : subset.where === "entity_kind = 'command' AND entity_id = ANY($1)"
              ? rows.filter(
                  (row) =>
                    row.entity_kind === "command" &&
                    (JSON.parse(`[${(subset.params?.["1"] ?? "{}").slice(1, -1)}]`) as string[]).includes(
                      String(row.entity_id)
                    )
                )
              : undefined;
  if (selected === undefined) throw new Error(`the proxy admits no entity subset ${JSON.stringify(subset)}`);
  return selected.slice(0, subset.limit);
}

function shapeRow(relation: string, value: Record<string, unknown>) {
  const identity =
    relation === "thread_entity"
      ? [value.thread_id, value.projection_epoch, value.entity_kind, value.entity_id]
      : [
          value.thread_id,
          value.projection_epoch,
          value.owner_cursor,
          value.owner_id,
          value.field,
          value.generation,
          value.chunk_index,
        ];
  return {
    headers: { relation: ["public", relation] as ["public", string], operation: "insert" as const },
    key: `"public"."${relation}"/${identity.map((part) => JSON.stringify(String(part))).join("/")}`,
    // PostgreSQL JSON columns arrive as their JSON representation; ShapeStream parses this scalar.
    value: relation === "thread_payload_chunk" ? { ...value, text: JSON.stringify(value.text) } : value,
  };
}

/** Positions in the order the fixture lists its rows, which is the order they were first written. */
function threadRows(threadId: string): Record<string, unknown>[] {
  return threadEntityRows(threadId).map((row, index) => electricEntity({ ...row, entity_index: String(index) }));
}

// The drawer lists identities first and fetches the raw payload only on expansion.
// Derive both responses from the same sparse archive, in ascending cursor order.
function archivedEntry(cursor: bigint, event: MessageInitShape<typeof EventSchema>) {
  return create(EventEntrySchema, { cursor, origin: { sourceId: CONVERSATION_SOURCE, sequence: cursor }, event });
}

function assistantStart(cursor: bigint, itemId: string) {
  return archivedEntry(cursor, {
    observation: { case: "itemStarted", value: { itemId, kind: ItemKind.ASSISTANT_TEXT } },
  });
}

const stderrEntry = archivedEntry(31n, fixtureStderr);
let archive = [stderrEntry, assistantStart(34n, "m-2")];

function historyObservationPage(input: { afterCursor?: bigint; beforeCursor?: bigint; limit: number }) {
  const after = input.afterCursor ?? 0n;
  const lastCursor = archive.at(-1)!.cursor;
  const before = input.beforeCursor ?? lastCursor + 1n;
  const limit = input.limit || 30;
  const observations = archive
    .filter(({ cursor }) => cursor > after && cursor < before)
    .slice(-limit)
    .map(({ cursor, event }) => ({
      cursor,
      // EventKind is the wire field number of Event.observation.
      kind: EventSchema.field[event!.observation.case!].number,
    }));
  const settled = archive.flatMap(({ cursor }, i) => {
    const first = i === 0 ? 1n : archive[i - 1].cursor + 1n;
    const last = cursor - 1n;
    return first <= last && first < before && last > after ? [{ first, last }] : [];
  });
  return { lastCursor, observations, settled };
}

function retiredConnectionRows(): Connection[] {
  const sample = sampleConnection();
  return [
    create(ConnectionSchema, {
      ...sample,
      id: "10000000-0000-4000-8000-000000000002",
      displayName: "Retired research client",
      boundIdentity: undefined,
      grants: sample.grants.map((grant) =>
        create(GrantSchema, {
          ...grant,
          id: "20000000-0000-4000-8000-000000000002",
          connectionId: "10000000-0000-4000-8000-000000000002",
          identity: undefined,
          caller: create(ServiceAccountSchema, { namespace: "agentplane-visual", name: "retired" }),
          status: GrantStatus.REVOKED,
          revokedAt: timestampFromDate(new Date("2026-09-09T12:03:00Z")),
        })
      ),
    }),
  ];
}

routes.push(
  rpcRoute("dispatcher", SessionDispatcher.method.batchGetDispatches, (input) => ({
    results: input.commandIds.map((commandId) => {
      const detail = dispatchDetails.get(commandId);
      if (!detail || detail.sessionId !== input.sessionId)
        return { commandId, result: { case: "notFound" as const, value: {} } };
      const receipt = { ...detail, receiptVersion: detail.receiptVersion ?? 1n };
      const legacy = commandId === LEGACY_DISPATCH_WITH_LONG_REASON;
      const value = create(DispatchSchema, legacy ? receipt : { ...COMMAND_TARGET, ...receipt });
      return {
        commandId,
        result: legacy ? { case: "legacyDeletionReceipt" as const, value } : { case: "dispatch" as const, value },
      };
    }),
  })),
  // These scenes seed browser-local commands with no corresponding stored records.
  rpcRoute("dispatcher", SessionDispatcher.method.listSessionDispatches, ({ sessionId }) => {
    const dispatches = [...dispatchDetails.values()]
      .filter((row) => row.sessionId === sessionId && String(row.commandId).startsWith("4d396206-"))
      .reverse()
      .map((row) => {
        const { command: _original, ...summary } = row;
        return create(DispatchSchema, { ...COMMAND_TARGET, ...summary });
      });
    return { coverage: ListSessionDispatchesResponse_Coverage.RETAINED_DISPATCH_ROWS, dispatches };
  }),
  rpcRoute("dispatcher", SessionDispatcher.method.getDispatch, (input) => ({
    dispatch: create(DispatchSchema, { ...COMMAND_TARGET, ...dispatchDetails.get(input.commandId) }),
  })),
  rpcRoute("app", AppService.method.listCommandNoticeAcknowledgements, (input) => ({
    acknowledgements: (noticeAcknowledgements.get(input.threadId) ?? []).filter(({ notice }) =>
      input.executionFailures ? notice.outcomeCursor !== undefined : notice.receiptVersion !== undefined
    ),
  })),
  rpcRoute("app", AppService.method.batchGetCommandNoticeAcknowledgements, (input) => {
    const acknowledgements = (noticeAcknowledgements.get(input.threadId) ?? []).filter(({ notice }) =>
      input.notices.some(
        (item) =>
          item.commandId === notice.commandId &&
          item.receiptVersion === notice.receiptVersion &&
          item.outcomeCursor === notice.outcomeCursor
      )
    );
    return { acknowledgements };
  }),
  rpcRoute("app", AppService.method.acknowledgeCommandNotice, (input) => {
    if (!input.notice) throw new Error("Acknowledgement requires a notice");

    noticeAcknowledgements.set(input.threadId, [
      { notice: input.notice, acknowledgedAt: timestampAgo(0) },
      ...(noticeAcknowledgements.get(input.threadId) ?? []),
    ]);
    return {};
  }),
  rpcRoute("dispatcher", SessionDispatcher.method.watchDispatches, (input, signal) => {
    const worksetId = input.worksetSessionId;
    if (worksetId) {
      return rpcWatch(
        [
          {
            frame: {
              case: "workset" as const,
              value: create(DispatchWorksetSchema, {
                sessionId: worksetId,
                ...dispatchWorksets.get(worksetId),
              }),
            },
            resumeToken: "visual-workset",
          },
        ],
        signal
      );
    }
    if (flags.has("dispatchWatchUnavailable")) {
      return fail(Code.Unavailable, "Dispatcher temporarily unavailable");
    }
    return rpcWatch(
      [
        ...(input.filter?.commandIds ?? []).map((commandId) => ({
          frame: {
            case: "dispatch" as const,
            value: create(
              DispatchSchema,
              dispatchDetails.get(commandId) ?? {
                commandId,
                sessionId: input.filter?.scope.case === "sessionId" ? input.filter.scope.value : undefined,
                ...COMMAND_TARGET,
                state: DeliveryState.QUEUED_IN_DISPATCHER,
                reason: queuedReasons.get(commandId) ?? "sandbox_resuming",
                updatedAt: timestampAgo(1_000),
              }
            ),
          },
          resumeToken: `visual-dispatch-${commandId}`,
        })),
        { frame: { case: "caughtUp" as const, value: {} }, resumeToken: "visual-dispatch-checkpoint" },
      ],
      signal
    );
  }),
  rpcRoute("history", HistoryService.method.readThreadEntities, (input) => {
    const request = input;
    if (request.window.case === "keys") {
      const ids = new Set(
        request.window.value.keys
          .filter(({ entityKind }) => entityKind === ThreadEntityKind.COMMAND)
          .map(({ entityId }) => entityId)
      );
      const entities = threadEntityRows(input.sessionId)
        .filter((row) => row.entity_kind === "command" && ids.has(String(row.entity_id)))
        .map((row) =>
          create(ThreadEntitySchema, {
            sessionId: input.sessionId,
            projectionEpoch: CONVERSATION_EPOCH,
            entityId: String(row.entity_id),
            cursor: BigInt(String(row.cursor)),
            revisionCursor: BigInt(String(row.revision_cursor)),
            entity: { case: "command", value: fromJson(ThreadCommandSchema, row.state as JsonValue) },
          })
        );
      return { ...threadScope(input.sessionId), entities };
    }
    if (
      request.projectionEpoch !== "" ||
      request.window.case !== "range" ||
      request.window.value.startEntityIndex !== 0n ||
      request.window.value.limit !== 1
    ) {
      throw new Error("scope read must request range 0 with limit 1 at the current projection");
    }
    return flags.has("threadScopeUnavailable")
      ? // A persistent service failure is distinct from a retired epoch's 410, which the
        // production store resolves by reading the scope again.
        fail(Code.Unavailable, "thread fold is temporarily unavailable")
      : threadScope(input.sessionId);
  }),
  [
    "GET",
    /^\/threads\/([0-9a-f-]+)\/sync\/entities$/,
    (match, query, signal) =>
      query.get("live") !== "true"
        ? electricShape([], `visual-entities-${match[1]}`)
        : flags.has("entityStreamDisconnected")
          ? Response.json({ detail: "thread shape is temporarily unavailable" }, { status: 503 })
          : electricLive(`visual-entities-${match[1]}`, undefined, signal),
  ],
  [
    "POST",
    /^\/threads\/([0-9a-f-]+)\/sync\/entities$/,
    (match, query, _signal, body) => {
      const rows = threadRows(match[1]).map((row) =>
        flags.has("entitySegmentsWithheld") && row.entity_kind === "view_state"
          ? { ...row, cursor: "8", revision_cursor: "8" }
          : row
      );
      return electricSubset(
        entitySubset(rows, subsetOf(query, body)).map((row) => shapeRow("thread_entity", row)),
        `visual-entities-${match[1]}`,
        "thread_entity"
      );
    },
  ],
  [
    "GET",
    /^\/threads\/([0-9a-f-]+)\/sync\/chunks\/([a-z_]+)$/,
    (match, query, signal) =>
      query.get("live") === "true"
        ? electricLive(`visual-chunks-${match[1]}-${match[2]}`, "thread_payload_chunk", signal)
        : electricShape([], `visual-chunks-${match[1]}-${match[2]}`, "thread_payload_chunk"),
  ],
  [
    "POST",
    /^\/threads\/([0-9a-f-]+)\/sync\/chunks\/([a-z_]+)$/,
    (match, query, _signal, body) => {
      const params = subsetOf(query, body).params ?? {};
      const rows = Array.from({ length: Object.keys(params).length / 2 }, (_, index) => ({
        ownerId: params[String(2 * index + 1)],
        generation: params[String(2 * index + 2)],
      })).flatMap(({ ownerId, generation }) => {
        const text = payloadBodies.get(`${ownerId}:${match[2]}:${generation}`);
        return text === undefined
          ? []
          : [
              shapeRow("thread_payload_chunk", {
                thread_id: match[1],
                projection_epoch: CONVERSATION_EPOCH,
                owner_cursor: "0",
                owner_id: ownerId,
                field: match[2],
                generation,
                chunk_index: "0",
                text,
              }),
            ];
      });
      return electricSubset(rows, `visual-chunks-${match[1]}-${match[2]}`, "thread_payload_chunk");
    },
  ],
  rpcRoute("app", AppService.method.getThreadMetadata, (input) => {
    const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === input.threadId);
    return thread === undefined ? fail(Code.NotFound, "thread not found") : mapThread(thread).metadata;
  }),
  rpcRoute("app", AppService.method.listThreadMetadata, (request) => {
    const listed = THREADS_WITH_SANDBOXES.map(mapThread);
    const offset = Number(request.pageToken || "0");
    const limit = request.limit || 50;
    const threads = listed.slice(offset, offset + limit);
    return create(ListThreadMetadataResponseSchema, {
      threads: threads.map((thread) => thread.metadata),
      nextPageToken: offset + threads.length < listed.length ? String(offset + threads.length) : "",
    });
  }),
  rpcRoute("history", HistoryService.method.getSessionSummary, (input) => {
    const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === input.sessionId);
    if (thread === undefined) return fail(Code.NotFound, "session not found");
    return create(SessionSummarySchema, mapThread(thread).summary);
  }),
  rpcRoute("history", HistoryService.method.readSessionObservations, (input) => historyObservationPage(input)),
  rpcRoute("history", HistoryService.method.readSessionEvents, (input) => {
    const after = input.afterCursor ?? 0n;
    const limit = input.limit || 128;
    const entries = archive.filter(({ cursor }) => cursor > after).slice(0, limit);
    return { lastCursor: archive.at(-1)!.cursor, entries, settlements: [], removed: [] };
  }),
  rpcRoute("history", HistoryService.method.readEntityEvidence, (input) => {
    const request = input;
    return {
      observations: BigInt(request.afterCursor ?? "0") < 31n ? [{ observationCursor: 31n, hasNative: true }] : [],
    };
  }),
  rpcRoute("history", HistoryService.method.readNativeFrames, (input) => {
    const request = input;
    return {
      frames:
        request.observationCursor === 31n && BigInt(request.afterSequence ?? "0") < 31n
          ? [{ sourceSequence: 31n, entry: stderrEntry }]
          : [],
    };
  }),
  // No runner here admits a command, so one the page delivers on load stays unadmitted.
  ...[
    SessionDispatcher.method.submitInput,
    SessionDispatcher.method.changeModel,
    SessionDispatcher.method.changeReasoningEffort,
    SessionDispatcher.method.interruptTurn,
  ].map((method) =>
    rpcRoute("dispatcher", method, () => {
      if (flags.has("commandAdmissionTimedOut")) {
        return fail(Code.DeadlineExceeded, "deadline exceeded");
      }
      if (flags.has("commandSubmissionRefused")) {
        return fail(Code.PermissionDenied, "Permission denied by Dispatcher");
      }
      return UNANSWERED;
    })
  )
);

const unrecordedSessions = new Map<string, Session>();
const sessionActivityOverrides = new Map<string, SessionActivity>();

function observedActivity(
  sessionId: string,
  options: { attached: boolean; activeTurnId?: string; setup?: SetupState; harnessState?: HarnessAttachment_State }
): SessionActivity {
  return create(SessionActivitySchema, {
    recordedAt: timestampAgo(1_000),
    kind: {
      case: "observed",
      value: {
        sessionId,
        activeTurnId: options.activeTurnId ?? "",
        pendingCommands: 0,
        host: {
          case: "environmentHosted",
          value: {
            setup: options.setup ?? SetupState.SUCCEEDED,
            harness: {
              state:
                options.harnessState ??
                (options.attached ? HarnessAttachment_State.ATTACHED : HarnessAttachment_State.DETACHED),
            },
          },
        },
      },
    },
  });
}

function defaultSessionActivity(sessionId: string): SessionActivity {
  const override = sessionActivityOverrides.get(sessionId);
  if (override) return override;
  if (sessionId === SUSPENDED_THREAD) {
    return create(SessionActivitySchema, {
      recordedAt: timestampAgo(1_000),
      kind: { case: "environmentDown", value: { cause: SessionActivity_EnvironmentDown_Cause.SUSPENDED } },
    });
  }
  if (sessionId === DELETED_SANDBOX_THREAD) {
    return create(SessionActivitySchema, {
      recordedAt: timestampAgo(1_000),
      kind: { case: "environmentDown", value: { cause: SessionActivity_EnvironmentDown_Cause.DELETED } },
    });
  }
  if (sessionId === RUNNING_THREAD) return observedActivity(sessionId, { attached: true, activeTurnId: "t2" });
  if (sessionId === CODEX_ACTIVITY_HISTORY_IDLE_THREAD)
    return observedActivity(sessionId, { attached: true, activeTurnId: "dispatcher-turn" });
  if (sessionId === CODEX_ACTIVITY_HISTORY_RUNNING_THREAD) return observedActivity(sessionId, { attached: false });
  if (sessionId === CODEX_ACTIVITY_RESTARTING_THREAD) {
    return create(SessionActivitySchema, {
      recordedAt: timestampAgo(1_000),
      kind: { case: "unknown", value: { reason: SessionActivity_Unknown_Reason.STREAM_LOST } },
    });
  }
  if (sessionId === IDLE_THREAD || sessionId === THREE_UNPROCESSED_THREAD || sessionId === ONE_UNPROCESSED_THREAD)
    return observedActivity(sessionId, { attached: true });
  if (sessionId === UNNAMED_STOPPED_THREAD || sessionId === DELIVERY_FAILED_THREAD || sessionId === ARCHIVED_THREAD)
    return observedActivity(sessionId, { attached: false });
  return create(SessionActivitySchema, {
    recordedAt: timestampAgo(1_000),
    kind: { case: "unknown", value: { reason: SessionActivity_Unknown_Reason.NOT_YET_OBSERVED } },
  });
}

// Dispatcher creation and App/History recording have separate timestamps. Preserve the
// established fixture order with independent Session creation times.
const fixtureSessionCreatedAt = new Map(
  THREADS_WITH_SANDBOXES.map((thread, index) => [thread.metadata.threadId, timestampAgo((index + 1) * HOUR)])
);
function sessionInventoryFrames() {
  const sessions = THREADS_WITH_SANDBOXES.filter((thread) => !historicalSessionIds.has(thread.metadata.threadId))
    .map(mapThread)
    .map((thread) =>
      create(SessionSchema, {
        sessionId: thread.metadata.threadId,
        placementGeneration: 1n,
        identity:
          thread.metadata.threadId === DELETED_SANDBOX_THREAD
            ? { name: "sandbox-policy-identity", uid: "identity-sandbox-policy-identity" }
            : undefined,
        createdAt: fixtureSessionCreatedAt.get(thread.metadata.threadId) ?? thread.metadata.createdAt,
        placement: thread.summary.attached?.spec?.placement ?? {
          kind: {
            case: "environmentHosted",
            value: {
              environment: { name: thread.summary.environmentName, uid: thread.summary.environmentUid },
              harness: Harness.CLAUDE,
            },
          },
        },
        status: {
          materialization: SessionStatus_Materialization.ACCEPTED,
          requiredEnvironment:
            requiredEnvironmentOverrides.get(thread.metadata.threadId) ?? SessionStatus_RequiredEnvironment.AVAILABLE,
          // A stale inventory alone does not establish deletion.
          detached: thread.metadata.threadId === DELETED_SANDBOX_THREAD && !flags.has("watchStale"),
          acceptsDetachedInput: thread.metadata.threadId === DELETED_SANDBOX_THREAD && !flags.has("watchStale"),
          hasNativeContinuation: thread.metadata.threadId === DELETED_SANDBOX_THREAD && !flags.has("watchStale"),
          activity: defaultSessionActivity(thread.metadata.threadId),
          archived: thread.metadata.archived,
          admission: thread.metadata.archived ? SessionStatus_Admission.CLOSED : SessionStatus_Admission.OPEN,
        },
      })
    );
  return [
    ...[...sessions, ...unrecordedSessions.values()].map((session) =>
      create(WatchSessionsResponseSchema, {
        frame: { case: "session", value: session },
        resumeToken: "test-inventory-token",
      })
    ),
    create(WatchSessionsResponseSchema, {
      frame: { case: "caughtUp", value: {} },
      resumeToken: "test-inventory-token",
    }),
  ];
}

function historicalInventoryFrames() {
  return [
    ...[...historicalThreads.values()].map((thread) =>
      create(WatchHistoricalThreadsResponseSchema, {
        frame: { case: "thread", value: thread },
        resumeToken: "test-historical-snapshot",
      })
    ),
    create(WatchHistoricalThreadsResponseSchema, {
      frame: { case: "caughtUp", value: {} },
      resumeToken: "test-historical-caught-up",
    }),
  ];
}

// The current WorkloadCredential record is independent of a Sandbox's configured Identity.
routes.unshift(
  rpcRoute("dispatcher", SessionDispatcher.method.watchHistoricalThreads, (_input, signal) =>
    liveRpcWatch(
      SessionDispatcher.method.watchHistoricalThreads,
      historicalInventoryFrames(),
      historicalInventoryFrames,
      signal
    )
  ),
  rpcRoute("dispatcher", SessionDispatcher.method.watchSessions, (_input, signal) =>
    liveRpcWatch(
      SessionDispatcher.method.watchSessions,
      sessionInventoryFrames(),
      sessionInventoryFrames,
      signal,
      flags.has("threadStreamDropped")
    )
  ),
  rpcRoute("environments", EnvironmentService.method.getEnvironmentIdentityRecord, (input) => {
    const sandbox = SANDBOXES.find((item) => item.uid === input.environmentUid);
    if (!sandbox) return fail(Code.NotFound, "environment not found");
    const identityName = RETAINED_IDENTITY_RECORDS.get(sandbox.name);
    const identity = identityName ? identities.find((item) => item.identity?.name === identityName)?.identity : null;
    return identity ? { identity: { name: identity.name, uid: identity.uid } } : {};
  }),
  rpcRoute("environments", EnvironmentService.method.setEnvironmentIdentity, (input) => {
    const sandbox = SANDBOXES.find((item) => item.uid === input.environmentUid);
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

const postedMessages: { messageId: string; position: bigint; revision: bigint; body: string }[] = [];
// Fail each Notification watch once, then leave its retries unanswered until the outage ends.
const droppedNotificationStreams = new Set<string>();
routes.unshift(
  rpcRoute("dispatcher", SessionDispatcher.method.watchMailboxStatus, (input, signal) => {
    const session = input.sessionId;
    if (mailboxStatusFixture(session, flags.has("notificationExtraEntry")) === undefined) return noMailbox();
    const unavailable = flags.has("notificationStatusUnavailable");
    const drop = unavailable || flags.has("notificationStreamDropped");
    const key = session;
    if (!drop) droppedNotificationStreams.delete(key);
    else if (droppedNotificationStreams.has(key)) return UNANSWERED;
    else droppedNotificationStreams.add(key);
    return liveRpcWatch(
      SessionDispatcher.method.watchMailboxStatus,
      unavailable ? [] : mailboxStatusFrames(session, flags.has("notificationExtraEntry")),
      () => mailboxStatusFrames(session, flags.has("notificationExtraEntry")),
      signal,
      drop
    );
  }),
  rpcRoute("dispatcher", SessionDispatcher.method.watchMailbox, (input, signal) => {
    const session = input.sessionId;
    if (mailboxStatusFixture(session, flags.has("notificationExtraEntry")) === undefined) return noMailbox();
    const unavailable = flags.has("notificationStatusUnavailable");
    const after = BigInt(input.afterCursor ?? 0n);
    return liveRpcWatch(
      SessionDispatcher.method.watchMailbox,
      unavailable ? [] : mailboxEntryFrames(session, after, flags.has("notificationExtraEntry")),
      () => mailboxEntryFrames(session, after, flags.has("notificationExtraEntry")),
      signal,
      unavailable
    );
  }),
  rpcRoute("dispatcher", SessionDispatcher.method.getSession, (input) => ({
    session: {
      sessionId: input.sessionId,
      status: { activity: { kind: { case: "observed" as const, value: { sessionId: input.sessionId } } } },
    },
  })),
  rpcRoute("dispatcher", SessionDispatcher.method.listSubscriptions, () => ({
    subscriptions: flags.has("authoredThreads")
      ? [{ source: { provider: { case: "threads" as const, value: { threadId: "demo" } } }, accepted: true }]
      : [],
  })),
  rpcRoute("threads", ThreadService.method.listThreads, () => ({
    threads: [{ threadId: "demo", agent: { name: "public-coder" } }],
  })),
  rpcRoute("threads", ThreadService.method.readThread, () => ({
    thread: { threadId: "demo", agent: { name: "public-coder" } },
    messages: [
      ...postedMessages,
      {
        messageId: "second",
        position: 2n,
        revision: 1n,
        agent: { name: "public-coder" },
        body: "The spike starts at the database restart. I’m checking the writers.",
      },
      { messageId: "first", position: 1n, revision: 2n, body: "Compare the last **two days** of WAL growth." },
    ],
  })),
  rpcRoute("threads", ThreadService.method.postThreadMessage, (input) => {
    const text = input.body;
    const position = String(postedMessages.length + 3);
    const message = { messageId: position, position: BigInt(position), revision: 1n, body: text };
    postedMessages.unshift(message);
    return { message };
  }),
  rpcRoute("threads", ThreadService.method.readThreadMessage, () => ({
    message: { messageId: "first", revision: 1n, body: "Compare the last day of WAL growth." },
  })),
  rpcRoute("dispatcher", SessionDispatcher.method.watchSubscriptions, (input, signal) => {
    const frames = dispatcherSubscriptionFrames(input.sessionId);
    if (frames === undefined) return fail(Code.FailedPrecondition, "No mailbox");
    // Every fixture row has a version, so a resumed watch has caught up.
    return rpcWatch(
      input.afterVersion === 0n
        ? frames
        : [create(SessionDispatcher.method.watchSubscriptions.output, { frame: { case: "caughtUp", value: {} } })],
      signal
    );
  }),
  [
    "GET",
    /^\/environment-uids\/[^/]+\/console\/stream$/,
    (_match, _query, signal) => eventStream("output", btoa("guest console output\r\n"), signal),
  ]
);

routes.unshift(
  rpcRoute("environments", EnvironmentService.method.watchEnvironment, (input, signal) => {
    const frames = () => {
      const environment = SANDBOXES.find((item) => item.uid === input.environmentUid);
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
  })
);

routes.unshift(
  rpcRoute("environments", EnvironmentService.method.watchEnvironments, (_input, signal) => {
    const snapshot = [
      { frame: { case: "snapshot" as const, value: { environments: [...SANDBOXES] } } },
      snapshotComplete,
    ];
    let previous = new Set(SANDBOXES.map((sandbox) => sandbox.uid));
    const updates = () => {
      const current = new Set(SANDBOXES.map((sandbox) => sandbox.uid));
      const removals = Array.from(previous, (uid) =>
        current.has(uid) ? null : { frame: { case: "removed" as const, value: { uid } } }
      ).filter((frame) => frame !== null);
      previous = current;
      return [...removals, ...SANDBOXES.map((sandbox) => ({ frame: { case: "upsert" as const, value: sandbox } }))];
    };
    return liveRpcWatch(
      EnvironmentService.method.watchEnvironments,
      snapshot,
      updates,
      signal,
      flags.has("inventoryStreamDropped") || flags.has("watchStale")
    );
  })
);

routes.unshift(
  rpcRoute("environments", EnvironmentService.method.deleteEnvironment, (input) => {
    const sandbox = SANDBOXES.find((item) => item.uid === input.environmentUid);
    if (!sandbox) return fail(Code.Aborted, "Sandbox changed");
    // The controller removes a Sandbox asynchronously; keep it in the watch until the test advances it.
    return {};
  }),
  rpcRoute("egress", EgressAdmin.method.watchDecisions, (input, signal) => {
    const uid = input.filter?.scope.case === "identityUid" ? input.filter.scope.value : undefined;
    const identity = identities.find((item) => item.identity?.uid === uid)?.identity;
    if (!identity?.uid) {
      return fail(Code.InvalidArgument, "Expected the exact test Identity");
    }
    return window.matchMedia("(max-width: 600px)").matches
      ? fail(Code.Unavailable, "the egress proxy did not answer: connection refused")
      : rpcWatch(
          [
            create(WatchDecisionsResponseSchema, {
              frame: {
                case: "snapshot",
                value: { decisions: DECISIONS.map((decision) => ({ ...decision, identityUid: identity.uid })) },
              },
            }),
          ],
          signal
        );
  }),
  rpcRoute("egress", EgressAdmin.method.watchCredentials, (_input, signal) =>
    rpcWatch(
      [
        create(WatchCredentialsResponseSchema, {
          frame: {
            case: "snapshot",
            value: {
              credentials: [
                {
                  name: "harness-github-pat",
                  uid: "credential-uid",
                  description: "GitHub API access",
                  targets: [{ method: 2, header: "Authorization", scheme: "Bearer" }],
                },
                {
                  name: "harness-kube-token",
                  uid: "credential-kube-uid",
                  description: "Kubernetes API access as kube-reader",
                  targets: [{ method: 2, header: "Authorization", scheme: "Bearer" }],
                  kubernetesServiceAccount: { namespace: "agentplane-visual", name: "kube-reader" },
                },
                {
                  name: "build-cache",
                  uid: "credential-build-cache",
                  description: "Build cache access",
                  targets: [{ method: 2, header: "x-build-cache-key" }],
                },
              ],
            },
          },
        }),
        create(WatchCredentialsResponseSchema, { frame: { case: "snapshotComplete", value: {} } }),
      ],
      signal
    )
  ),
  rpcRoute("policy", PolicyService.method.watchPolicyBindings, (input, signal) => {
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
        create(WatchPolicyBindingsResponseSchema, { frame: { case: "snapshot", value: { bindings } } }),
        create(WatchPolicyBindingsResponseSchema, { frame: { case: "snapshotComplete", value: {} } }),
      ],
      signal
    );
  }),
  rpcRoute("policy", PolicyService.method.watchIdentities, (_input, signal) => {
    if (flags.has("identityWatchUnavailable")) {
      return fail(Code.Unavailable, "the Policy Service identity watch is unavailable");
    }
    return rpcWatch(
      [
        create(WatchIdentitiesResponseSchema, { frame: { case: "snapshot", value: { identities } } }),
        create(WatchIdentitiesResponseSchema, { frame: { case: "snapshotComplete", value: {} } }),
      ],
      signal
    );
  }),
  rpcRoute("policy", PolicyService.method.deleteIdentity, (input) => deleteIdentity(input.uid, input.validateOnly)),
  rpcRoute("dispatcher", SessionDispatcher.method.listSessions, () =>
    create(ListSessionsResponseSchema, { sessions: [...unrecordedSessions.values()] })
  ),
  rpcRoute("policy", PolicyService.method.watchPolicySets, (_input, signal) =>
    rpcWatch(
      [
        create(WatchPolicySetsResponseSchema, { frame: { case: "snapshot", value: { policySets: POLICY_SETS } } }),
        create(WatchPolicySetsResponseSchema, { frame: { case: "snapshotComplete", value: {} } }),
      ],
      signal
    )
  )
);

routes.unshift(
  rpcRoute("actions", ActionService.method.watchActionPolicy, (input, signal) =>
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
  rpcRoute("app", AppService.method.watchThreadMetadata, (_input, signal) => {
    const update = () => [
      create(WatchThreadMetadataResponseSchema, {
        changed: {},
        updatesConnected: !flags.has("threadDatabaseDisconnected"),
      }),
    ];
    return liveRpcWatch(
      AppService.method.watchThreadMetadata,
      update(),
      update,
      signal,
      flags.has("threadStreamDropped")
    );
  }),
  rpcRoute("history", HistoryService.method.watchSessionSummaries, (input, signal) => {
    const wanted = new Set(input.selected?.sessionIds);
    const fields = input.selected?.fieldMask?.paths ?? [];
    const frames = () =>
      wanted.size
        ? [
            create(WatchSessionSummariesResponseSchema, {
              observation: {
                case: "snapshot",
                value: {
                  summaries: THREADS_WITH_SANDBOXES.map(mapThread)
                    .filter((thread) => wanted.has(thread.metadata.threadId))
                    .map((thread) => {
                      const summary = clone(SessionSummarySchema, create(SessionSummarySchema, thread.summary));
                      if (fields.length)
                        retainFields(reflect(SessionSummarySchema, summary), ["session_id", ...fields]);
                      return summary;
                    }),
                },
              },
            }),
          ]
        : [create(WatchSessionSummariesResponseSchema, { observation: { case: "changed", value: {} } })];
    return liveRpcWatch(
      HistoryService.method.watchSessionSummaries,
      frames(),
      frames,
      signal,
      flags.has("threadStreamDropped")
    );
  })
);

/** Apply History's mask to a private copy. Paths use proto field names, including nested Attached fields. */
function retainFields(message: ReflectMessage, paths: readonly string[]): void {
  for (const field of message.fields) {
    if (!message.isSet(field) || paths.includes(field.name)) continue;
    const prefix = field.name + ".";
    const children = paths.filter((path) => path.startsWith(prefix)).map((path) => path.slice(prefix.length));
    const value = message.get(field);
    if (children.length && isReflectMessage(value)) retainFields(value, children);
    else message.clear(field);
  }
}

// Mutable mock service state; Python fixture methods change it before mounting React.
let previewAction: ActionRequest | null = null;
let actionIntegrationSummaries: Record<string, JsonValue> | null = null;
let queueCreateResponses = false;
let queuedSessionId: string | null = null;

function projectQueuedSession(): void {
  if (!queuedSessionId) throw new Error("No queued Session Create to project");
  const sessionId = queuedSessionId;
  const source = THREADS[0];
  if (!source) throw new Error("No Session fixture to copy");
  const sourceAttached = source.summary.attached;
  if (!sourceAttached) throw new Error("Queued Session source has no attachment");
  const projected = threadView(
    {
      ...source.metadata,
      threadId: sessionId,
      name: "Waiting Session thread",
      createdAt: timestampAgo(0),
    },
    {
      ...source.summary,
      sessionId,
      foldedThrough: 0n,
      lastEventAt: timestampAgo(0),
      feedStatus: FeedStatus.ACTIVE,
      attached: {
        ...create(AttachedSchema, sourceAttached),
        sessionId,
        lastCursor: 0n,
        harnessState: HarnessState.STOPPED,
        activeTurnId: "",
      },
    }
  );
  THREADS.push(projected);
  THREADS_WITH_SANDBOXES.push(projected);
  publishStreams(AppService.method.watchThreadMetadata);
  unrecordedSessions.delete(sessionId);
  publishStreams(SessionDispatcher.method.watchSessions);
  publishStreams(HistoryService.method.watchSessionSummaries);
}

/** Callable fixture builders, not a name-to-recipe dispatcher. Python owns their composition. */
const visualHarness = {
  setEnvironmentIdentity,
  dispatcherActivityHost(): void {
    addDispatcherActivityHost();
  },
  addSession(value: JsonValue): void {
    const session = fromJson(SessionSchema, value);
    unrecordedSessions.set(session.sessionId, session);
    publishStreams(SessionDispatcher.method.watchSessions);
  },
  mountApp(route: string): void {
    window.location.hash = route;
    mount(<App />);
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
    const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === threadId);
    if (!thread) throw new Error(`Missing thread fixture ${threadId}`);
    thread.metadata.archived = archived;
    publishStreams(SessionDispatcher.method.watchSessions);
  },
  setHistoricalThread(threadId: string, archived: boolean): void {
    if (!THREADS_WITH_SANDBOXES.some((candidate) => candidate.metadata.threadId === threadId))
      throw new Error(`Missing thread fixture ${threadId}`);
    historicalSessionIds.add(threadId);
    historicalThreads.set(threadId, create(HistoricalThreadSchema, { sessionId: threadId, archived }));
    publishStreams(SessionDispatcher.method.watchHistoricalThreads);
    publishStreams(SessionDispatcher.method.watchSessions);
  },
  setRequiredEnvironment(threadId: string, deleted: boolean): void {
    requiredEnvironmentOverrides.set(
      threadId,
      deleted ? SessionStatus_RequiredEnvironment.DELETED : SessionStatus_RequiredEnvironment.AVAILABLE
    );
    publishStreams(SessionDispatcher.method.watchSessions);
  },
  setRetainedMailbox,
  nameThread(threadId: string, name: string): void {
    const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === threadId);
    if (!thread) throw new Error(`Missing thread fixture ${threadId}`);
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
          <EnvironmentIdentity identityName={identityName} identityUid={identityUid} />
        </Paper>
      </HashRouter>
    );
  },
  mountSandboxStatusTrigger(name: string): void {
    const sandbox = SANDBOXES.find((candidate) => candidate.name === name);
    if (!sandbox) throw new Error(`Missing Sandbox fixture ${name}`);
    mount(
      <div style={{ display: "flex", justifyContent: "center", padding: 16 }}>
        <SandboxStatusTrigger sandbox={sandbox} />
      </div>
    );
  },
  mountSandboxStatus(name: string, width: number): void {
    const sandbox = SANDBOXES.find((candidate) => candidate.name === name);
    if (!sandbox) throw new Error(`Missing Sandbox fixture ${name}`);
    mount(
      <div style={{ width, marginInline: "auto" }}>
        <StatusView
          sandbox={sandbox}
          headlamp={create(HeadlampSchema, {
            baseUrl: "https://headlamp.test.invalid",
            clusterName: "test-cluster",
          })}
          active
          onError={(message) => {
            if (message) throw new Error(message);
          }}
        />
      </div>
    );
  },
  mountNotificationStatus(threadId: string, deleted: boolean): void {
    const sandbox = THREADS_WITH_SANDBOXES.find((thread) => thread.metadata.threadId === threadId)?.summary
      .environmentName;
    if (sandbox === undefined) throw new Error(`Missing Sandbox for Thread ${threadId}`);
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
    autosuspendCountdown(sandboxThreadState);
  },
  autosuspendBusy(): void {
    autosuspendBusy(sandboxThreadState);
  },
  autosuspendStarting(): void {
    autosuspendStarting(sandboxThreadState, rememberDispatch);
  },
  addProvisioningSandbox,
  addSuspendedSandboxes,
  queueCreateResponse(): void {
    queueCreateResponses = true;
  },
  projectQueuedSession,
  set(flag: Flag, on = true): void {
    if (on) flags.add(flag);
    else flags.delete(flag);
  },
  setDispatcherActivity(sessionId: string, activity: JsonValue): void {
    sessionActivityOverrides.set(sessionId, fromJson(SessionActivitySchema, activity));
    publishStreams(SessionDispatcher.method.watchSessions);
  },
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
    threadEntityRows = (id) => recoveryRows(id, kind);
  },
  failedTurn(afterContent: boolean): void {
    mapThread = withFailedTurn;
    threadEntityRows = (id) => failedRows(id, afterContent);
    archive = [
      ...(afterContent ? [assistantStart(6n, "partial")] : []),
      archivedEntry(afterContent ? 8n : 6n, failedTurnEvent),
    ];
  },
  dormantSession(): void {
    mapThread = withDormantSession;
    sessionActivityOverrides.set(RUNNING_THREAD, observedActivity(RUNNING_THREAD, { attached: false }));
    threadEntityRows = interleavedRows;
  },
  interleavedEvents(): void {
    threadEntityRows = interleavedRows;
    archive = [
      assistantStart(8n, "before-input"),
      archivedEntry(10n, {
        observation: {
          case: "harnessUserMessageConfirmed",
          value: {
            harnessMessageId: "coalesced-message",
            originCommandIds: ["input-B", "input-C"],
            text: interleavedInput,
            turnId: "interleaved-turn",
          },
        },
      }),
      assistantStart(15n, "after-input"),
      archivedEntry(18n, interruptedTurnEvent),
    ];
  },
  shortThreadSwitchHistory(): void {
    mapThread = (thread) =>
      thread.metadata.threadId === IDLE_THREAD
        ? { ...thread, metadata: { ...thread.metadata, name: "Short thread arriving" } }
        : thread;
    threadEntityRows = shortThreadSwitchRows;
  },
  rememberHistoryRowHeight: rememberRowHeight,
  lifecycleGroup(): void {
    threadEntityRows = lifecycleGroupRows;
  },
  threadSetup(): void {
    threadEntityRows = (id) => setupRows(id);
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
    threadEntityRows = (id) => setupRows(id, true);
  },
  wrappedOutputHistory(): void {
    threadEntityRows = (threadId) => [
      { ...viewState(2, null), thread_id: threadId },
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
    threadEntityRows = (id) => collapsibleCommandRows(id, 8);
  },
  midThreadCommandHistory(): void {
    threadEntityRows = (id) => collapsibleCommandRows(id, 40);
  },
  shellCalls(): void {
    threadEntityRows = shellCallRows;
  },
  streamingInterleaved(): void {
    sessionActivityOverrides.set(
      RUNNING_THREAD,
      observedActivity(RUNNING_THREAD, { attached: true, activeTurnId: "streaming-turn" })
    );
    threadEntityRows = streamingInterleavedRows;
  },
  unfinishedReasoning(): void {
    sessionActivityOverrides.set(
      IDLE_THREAD,
      observedActivity(IDLE_THREAD, { attached: true, activeTurnId: "turn-visual" })
    );
    threadEntityRows = unfinishedReasoningRows;
  },
  longStandaloneReasoning(): void {
    threadEntityRows = longStandaloneReasoningRows;
  },
  commandProgress(): void {
    threadEntityRows = commandProgressRows;
  },
  pendingCommands(): void {
    threadEntityRows = (id) => statesRows(id);
    archive = [
      archivedEntry(26n, {
        observation: {
          case: "commandAdmitted",
          value: {
            command: {
              commandId: "queued-submit",
              operation: { case: "submitInput", value: { text: "Continue past the failing test once it lands." } },
            },
          },
        },
      }),
      archivedEntry(27n, {
        observation: {
          case: "commandFailed",
          value: { commandId: "failed-submit", reason: "Runner could not start this turn." },
        },
      }),
      archivedEntry(28n, {
        observation: {
          case: "commandNoop",
          value: { commandId: "noop-submit", reason: "The harness was already stopping." },
        },
      }),
    ];
  },
  pendingInputEcho(): void {
    threadEntityRows = pendingInputEchoRows;
  },
  commandOutcomes(): void {
    threadEntityRows = (id) => statesRows(id, true);
  },
  rememberPendingInput(): void {
    rememberInput("Continue when ready. This message has no saved confirmation yet.");
  },
  rememberInputEcho(): void {
    rememberInput("This browser already knows the text it sent.");
  },
  rememberSettledCommands,
  enableSuspendedSandboxWakeOnMessage,
  rememberDispatch,
  rememberShortRefusedWake,
  rememberFailedAndUnknownDispatches,
  dispatchWorkset,
  versionedDispatchWorkset(): void {
    dispatchWorkset(true);
  },
  savedDeliveryIssueOutsideWorkset,
  outstandingCommandConversation(): void {
    outstandingCommandConversation(sandboxThreadState);
  },
  completedRollout(): void {
    serveRollout("Completed diagnostic run", rollout);
  },
  reportedRollout(): void {
    serveRollout("Reported thread excerpt", reportedRollout);
  },
};
Object.assign(window, { agentplaneVisual: visualHarness });
