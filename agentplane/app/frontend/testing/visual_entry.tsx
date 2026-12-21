import "./switch_probe";
import { routes, UNANSWERED } from "./fetch_mock";
import { connectProtoResponse } from "./connect_proto";
import { HOUR, NOW, ago } from "./clock";
import {
  SANDBOXES,
  POD_RUNTIME,
  POD_EXECUTOR,
  EGRESS_SIDECAR,
  runningContainerStatus,
  addProvisioningSandbox,
  addSuspendedSandboxes,
  visualNativeSpec,
} from "./sandbox_inventory";
import { BINDINGS, POLICY_SETS, TEST_CODER_POLICY_SETS } from "./policies";
import { deleteIdentity, identities, identityBindings } from "./identities";
import { realisticPolicyGrants } from "./realistic_policy_grants";
import { DECISIONS, actionPolicy } from "./egress";
import {
  ACTION_REQUEST_ID,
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
  ListSessionDispatchesRequestSchema,
  ListSessionDispatchesResponseSchema,
  SessionActivitySchema,
  SessionSchema,
  SessionStatus_Admission,
  SessionStatus_Materialization,
  SessionStatus_RequiredEnvironment,
  HistoricalThreadSchema,
  WatchHistoricalThreadsResponseSchema,
  WatchMailboxResponseSchema,
  WatchMailboxStatusResponseSchema,
  WatchSessionsResponseSchema,
  WatchSubscriptionsResponseSchema,
  type HistoricalThread,
  type SessionActivity,
  type Session,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { AutosuspendBlockerSchema } from "../../../proto/environment_lifecycle_pb";
/**
 * Visual-test harness: Python configures canned data and explicitly mounts the app. No scene registry.
 * `fetch` (stubbed by fetch_mock.ts, imported first) answers API, Electric Shape, event stream and watch routes.
 */
import {
  electricLive,
  electricShape,
  electricSubset,
  eventStream,
  liveConnectWatch,
  liveNdjsonWatch,
  ndjsonWatch,
  publishStreams,
} from "./network";
import {
  ActionGroupSchema,
  ActionSchema,
  ActionIdentitySchema,
  ActionRequestSchema,
  ExecutionProfileSchema,
  ListActionRequestHistoryResponseSchema,
  ActionState,
  InputSchemaValidationStatus,
  InputSchemaValidationReason,
  McpLifecycle,
  McpHealthSchema,
  McpUnavailableReason,
  WatchActionPolicyResponseSchema,
  Verdict,
  type ActionGroup,
  type ActionRequest,
} from "../../../action_service/api/contracts/action_service_pb";
import { ExecutorKind } from "../../../action_service/api/contracts/executor_kind_pb";
import { ExecutionProfileMode } from "../../../action_service/api/contracts/execution_profile_mode_pb";
import {
  McpLinkageStatus,
  McpRefreshAction,
  McpServerLinkageSchema,
  type McpServerLinkage,
} from "../../../action_service/api/contracts/operator_action_service_pb";
import {
  PolicyBindingSchema,
  WatchIdentitiesResponseSchema,
  WatchPolicyBindingsResponseSchema,
  WatchPolicySetsResponseSchema,
} from "../../../policy/v1/policy_service_pb";
import {
  WatchCredentialsResponseSchema,
  WatchDecisionsResponseSchema,
} from "../../../egress/api/admin/egress_admin_pb";
import { DurationSchema, TimestampSchema, ValueSchema, timestampFromDate } from "@bufbuild/protobuf/wkt";
import { SubjectSchema } from "../../../policy/api/v1alpha1/policy_types_pb";
import {
  IdentitySchema as PrincipalIdentitySchema,
  ServiceAccountIdentitySchema,
  ServiceAccountSchema,
} from "../../../proto/identity_pb";
import {
  ConnectionSchema,
  GrantSchema,
  GrantStatus,
  ListConnectionIdentitiesResponseSchema,
  type Connection,
} from "../../../mcp_edge/api/connection/connection_service_pb";
import { OwnerReferenceSchema } from "../../../proto/kubernetes_pb";
import {
  CreateVolumeRequestSchema,
  DeleteVolumeRequestSchema,
  ListVolumesResponseSchema,
  VolumeSchema,
  EnvironmentPhase,
  EnvironmentDescriptorSchema,
  GetEnvironmentResourcesResponseSchema,
  EnvironmentResourceWarning_Reason,
  ResourceStatus,
  BatchGetEnvironmentResourceSummariesResponseSchema,
  BatchGetEnvironmentResourceSummariesRequestSchema,
  type EnvironmentDescriptor,
  type GetEnvironmentResourcesResponse,
} from "../../../environments/v1/environment_service_pb";

import { TEST_REASONING_EFFORTS } from "../sessions/testing/model_catalog";
import { acknowledgedQuiescingLifecycleFixture, runtimeDiagnosticsFixture } from "./runtime_diagnostics";
import "@mantine/core/styles.css";
import { Paper } from "@mantine/core";
import { HashRouter } from "react-router";

import {
  clone,
  create,
  fromBinary,
  fromJson,
  toBinary,
  toJson,
  type JsonObject,
  type JsonValue,
  type MessageInitShape,
} from "@bufbuild/protobuf";

import App from "../shell/app";
import {
  actionGroupsSnapshotCompleteProtoJson,
  actionGroupsSnapshotProtoJson,
  actionGroupUpsertProtoJson,
  actionRequestsSnapshotCompleteProtoJson,
  actionRequestsSnapshotProtoJson,
  actionRequestUpsertProtoJson,
  actionStateProtoJson,
  decideActionRequestProtoJson,
  getActionRequestProtoJson,
  listActionGroupsProtoJson,
  listActionHistoryProtoJson,
  listActionRequestsProtoJson,
  mcpLinkagesSnapshotCompleteProtoJson,
  mcpLinkagesSnapshotProtoJson,
  mcpLinkageUpsertProtoJson,
} from "../actions/testing/proto_fixtures";
import { PERSONAL_IDENTITY_UID, sampleConnection } from "../connections/testing/fixture";

import { type ThreadView, dispatchFromJson } from "../sessions/client";
import {
  ListThreadMetadataRequestSchema,
  ListThreadMetadataResponseSchema,
  ThreadMetadataSchema,
  WatchThreadMetadataResponseSchema,
} from "../../app_service_pb";
import { HeadlampSchema } from "../../public_config_pb";
import { EventSchema, ItemKind, TurnStatus } from "../../../proto/event_pb";
import { CommandSchema, Operation } from "../../../proto/command_pb";
import { EventEntrySchema } from "../../../proto/event_log_pb";
import {
  AttachedSchema,
  CentralSamplerV1PlacementSchema,
  EnvironmentHostedPlacementSchema,
  Harness,
  HarnessState,
  ProcessState,
  SessionPlacementSchema,
  SessionSpecSchema,
  SetupState,
} from "../../../proto/session_pb";
import {
  ReadThreadEntitiesRequestSchema,
  ReadThreadEntitiesResponseSchema,
  ThreadCommandOutcome,
  ThreadEntityKind,
  FeedStatus,
  SessionSummarySchema,
  WatchSessionSummariesResponseSchema,
} from "../../../history_service/api/history/history_service_pb";
import {
  actionIntegrationSummaryRoute,
  actionPreview,
  COMPACT_POD_ACTION,
  SSH_COMPLETED_ACTION,
  SSH_EXEC_RESULT,
  SSH_PENDING_ACTION,
} from "../actions/testing/visual_fixtures";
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
import { EnvironmentIdentity } from "../sessions/environment_identity";
import { LocalCommands } from "../sessions/local_commands";
import { rememberRowHeight } from "../../../../util/frontend/transcript/history_sizes";
import { streamRegistry } from "../transport/stream_status";
import rollout from "./realistic_rollout.json";
import reportedRollout from "./reported_rollout.json";

const COMMAND_TARGET = { environmentUid: "0f9c1d2e-0000-4000-8000-00000000a1b2" };

// Each test owns its local-command fixtures.
localStorage.clear();

const retainedMailboxes = new Map<string, { status: JsonObject; entries: ReturnType<typeof mailboxEvent>[] }>();
const requiredEnvironmentOverrides = new Map<string, SessionStatus_RequiredEnvironment>();
const historicalThreads = new Map<string, HistoricalThread>();
const historicalSessionIds = new Set<string>();

// The Dispatcher's mailbox status for each thread that shows a badge, as `WatchMailboxStatus` frames: the same
// notice states the Notification Service fixtures below describe.
function mailboxStatusFixture(session: string): unknown {
  const extra = flags.has("notificationExtraEntry") && session === IDLE_THREAD;
  const admitted = { throughCursor: "7", state: "DELIVERY_STATE_RUNNER_ADMITTED" };
  const mailbox = (cursors: { last: number; acknowledged?: number; covered?: number }) => ({
    sessionId: session,
    mailboxId: `mailbox-${session}`,
    lastCursor: String(cursors.last),
    acknowledged: String(cursors.acknowledged ?? 0),
    covered: String(cursors.covered ?? 0),
  });
  const statusBySession: Record<string, object> = {
    [IDLE_THREAD]: {
      mailbox: mailbox({ last: extra ? 10 : 9, acknowledged: 4, covered: 7 }),
      unannouncedCount: extra ? "3" : "2",
      unacknowledgedCount: extra ? "6" : "5",
      latestNotice: admitted,
      noticeDueAt: ago(-5000),
      wait: "MAILBOX_NOTICE_WAIT_DEBOUNCE",
    },
    [UNNAMED_STOPPED_THREAD]: {
      mailbox: mailbox({ last: 3, acknowledged: 1, covered: 1 }),
      unannouncedCount: "2",
      unacknowledgedCount: "2",
      noticeDueAt: ago(-60000),
      wait: "MAILBOX_NOTICE_WAIT_DEBOUNCE",
    },
    [RUNNING_THREAD]: {
      mailbox: mailbox({ last: 2, covered: 2 }),
      unacknowledgedCount: "2",
      latestNotice: { throughCursor: "2", state: "DELIVERY_STATE_FAILED", reason: "runner unavailable" },
    },
    [THREE_UNPROCESSED_THREAD]: {
      mailbox: mailbox({ last: 3 }),
      unannouncedCount: "2",
      unacknowledgedCount: "3",
      latestNotice: admitted,
    },
    [ONE_UNPROCESSED_THREAD]: {
      mailbox: mailbox({ last: 1, covered: 1 }),
      unacknowledgedCount: "1",
      latestNotice: admitted,
    },
    [DELIVERY_FAILED_THREAD]: {
      mailbox: mailbox({ last: 1 }),
      unannouncedCount: "1",
      unacknowledgedCount: "1",
      latestNotice: { throughCursor: "1", state: "DELIVERY_STATE_FAILED", reason: "runner unreachable" },
    },
  };
  return retainedMailboxes.get(session)?.status ?? statusBySession[session];
}

function mailboxStatusFrames(session: string): unknown[] {
  return [
    toJson(
      WatchMailboxStatusResponseSchema,
      fromJson(WatchMailboxStatusResponseSchema, JSON.parse(JSON.stringify({ status: mailboxStatusFixture(session) })))
    ),
  ];
}

/** What the Dispatcher answers for a Session with no mailbox: the watch fails before its first frame. */
function noMailbox(): Response {
  return new Response('{"error":{"code":9,"message":"session has no mailbox"}}\n', {
    headers: { "Content-Type": "application/x-ndjson" },
  });
}

// The stored content of a mailbox entry is opaque bytes; the page prints it as text.
const mailboxEvent = (cursor: number, provider: string, sourceEventKey: string, payload: object) => ({
  cursor: String(cursor),
  createdAt: ago(0),
  event: { provider, sourceEventKey, subscriptionIds: [], payload: btoa(JSON.stringify(payload)) },
});

// The Dispatcher's entries for the threads with notifications, as `WatchMailbox` frames after `afterCursor`.
function mailboxEntryFrames(session: string, afterCursor: number): unknown[] {
  const extra = flags.has("notificationExtraEntry") && session === IDLE_THREAD;
  const action = (cursor: number, state: string) =>
    mailboxEvent(cursor, "actions", `${ACTION_REQUEST_ID}/${cursor}`, { state });
  const github = (cursor: number, event: string, actionName: string, conclusion?: string) =>
    mailboxEvent(cursor, "github", `delivery-${cursor}`, { event, action: actionName, conclusion });
  const entries =
    retainedMailboxes.get(session)?.entries ??
    (session === IDLE_THREAD
      ? [
          action(5, "decision pending"),
          github(6, "check_run", "completed", "success"),
          github(7, "issue_comment", "created"),
          action(8, "running"),
          action(9, "succeeded"),
          ...(extra ? [github(10, "workflow_run", "completed")] : []),
        ]
      : session === UNNAMED_STOPPED_THREAD
        ? [github(2, "check_run", "completed", "failure"), github(3, "pull_request", "synchronize")]
        : session === RUNNING_THREAD
          ? [action(1, "decision pending"), action(2, "running")]
          : []);
  return [
    ...entries
      .filter((entry) => Number(entry.cursor) > afterCursor)
      .map((entry) =>
        toJson(WatchMailboxResponseSchema, fromJson(WatchMailboxResponseSchema, JSON.parse(JSON.stringify({ entry }))))
      ),
    toJson(WatchMailboxResponseSchema, fromJson(WatchMailboxResponseSchema, { caughtUp: {} })),
  ];
}

// Each fake watch emits the actual generated resource and watch messages.
function subscriptionExamples() {
  const githubSubscription = (id: string, repository: string, number: number, kind?: string, cancelled = false) => ({
    id,
    source: { github: { repository, subject: { pullRequest: { number } } } },
    cancelled,
    expiresAt: ago(cancelled ? HOUR : -HOUR),
    lastSuccessAt: ago(60000),
    github: {
      access: [
        {
          appId: "42",
          installationId: "11",
          repositoryId: "102",
          lastSuccessAt: ago(60000),
          ...(kind
            ? {
                errorKind: `SOURCE_FAILURE_KIND_${kind}`,
                error:
                  kind === "RATE_LIMITED"
                    ? "GitHub rate limited (HTTP 429)"
                    : "GitHub App access unavailable (HTTP 403)",
                errorSince: ago(30000),
                errorObservedAt: ago(10000),
                retryAt: ago(-60000),
              }
            : {}),
        },
      ],
      subject: { repositoryId: "102", subject: { pullRequest: { number } }, lastSuccessAt: ago(60000) },
      ...(number === 2
        ? {
            issueComments: {
              errorKind: "SOURCE_FAILURE_KIND_ACCESS_DENIED",
              error: "Conversation comments denied (HTTP 403)",
              errorSince: ago(30000),
              errorObservedAt: ago(10000),
              retryAt: ago(-60000),
            },
            reviewComments: { lastSuccessAt: ago(60000) },
          }
        : {}),
    },
  });
  return [
    {
      id: "subscription-one",
      source: { actions: { requestId: ACTION_REQUEST_ID } },
      expiresAt: ago(-HOUR),
      lastSuccessAt: ago(60000),
      nextSourceCheckAt: ago(-30000),
    },
    githubSubscription("subscription-two", "test-owner/test-repository", 42, undefined, true),
    githubSubscription("subscription-failure-1", "owner/repo", 1, "RATE_LIMITED"),
    githubSubscription("subscription-failure-2", "owner/repo", 2, "ACCESS_DENIED"),
  ];
}

function dispatcherSubscriptionFrames(session: string): unknown[] | undefined {
  if (session !== IDLE_THREAD) return undefined;
  const watch = (version: number, state: string, fields: object) => ({
    upsert: {
      subscriptionId: `00000000-0000-4000-8000-00000000000${version}`,
      sessionId: session,
      source: {
        github: { repository: `test-owner/dispatcher-${state}`, subject: { pullRequest: { number: version } } },
      },
      version: String(version),
      expiresAt: ago(-2 * HOUR),
      ...fields,
    },
  });
  const examples = subscriptionExamples();
  return [
    watch(1, "accepted", { accepted: true, decisionCursor: "3" }),
    watch(2, "pending", {}),
    watch(3, "rejected", { accepted: false, decisionCursor: "4" }),
    watch(4, "expired", { accepted: true, decisionCursor: "5", expiresAt: ago(HOUR) }),
    watch(5, "cancelled", { accepted: true, decisionCursor: "6", cancelled: true }),
    ...examples.map((row, index) =>
      watch(index + 6, "example", {
        subscriptionId: row.id,
        source: row.source,
        expiresAt: row.expiresAt,
        cancelled: "cancelled" in row && row.cancelled,
        accepted: true,
      })
    ),
    { providerStatus: { subscriptions: [acceptedStatus(), ...examples] } },
    { caughtUp: {} },
  ].map((frame) =>
    toJson(
      WatchSubscriptionsResponseSchema,
      fromJson(WatchSubscriptionsResponseSchema, JSON.parse(JSON.stringify(frame)))
    )
  );
}

// The provider's status for the requested Dispatcher subscriptions: the accepted watch has a GitHub access error; the
// provider has not picked up the pending one, so it is absent.
function acceptedStatus() {
  return {
    id: "00000000-0000-4000-8000-000000000001",
    source: { github: { repository: "test-owner/dispatcher-accepted", subject: { pullRequest: { number: 1 } } } },
    lastSuccessAt: ago(20 * 60000),
    nextSourceCheckAt: ago(-60000),
    errorKind: "SOURCE_FAILURE_KIND_ACCESS_DENIED",
    error: "GitHub App access unavailable (HTTP 403)",
    errorSince: ago(10 * 60000),
    errorObservedAt: ago(30000),
    github: {
      access: [
        {
          appId: "42",
          installationId: "12",
          repositoryId: "201",
          lastSuccessAt: ago(20 * 60000),
          errorKind: "SOURCE_FAILURE_KIND_ACCESS_DENIED",
          error: "GitHub App access unavailable (HTTP 403)",
          errorSince: ago(10 * 60000),
          errorObservedAt: ago(30000),
          retryAt: ago(-60000),
        },
      ],
    },
  };
}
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

const VM_APP_CONTAINERS = ["compute", EGRESS_SIDECAR];
const VM_SIDECARS = [
  "virtiofs-state",
  "virtiofs-agentplane-environment-runtime-trust",
  "virtiofs-agentplane-environment-runtime-tls",
];

function visualResources(sandbox: EnvironmentDescriptor): GetEnvironmentResourcesResponse {
  const pod = sandbox.kubernetesDiagnostics?.pod;
  const environmentUid = sandbox.uid;
  if (pod?.status?.phase !== "Running") {
    return create(GetEnvironmentResourcesResponseSchema, { environmentUid, status: ResourceStatus.UNAVAILABLE });
  }
  const sampledAt = timestampFromDate(new Date(ago(21_000)));
  const mib = 1024n * 1024n;
  const gib = 1024n * mib;
  const vm = pod.ownerReferences.some(({ kind }) => kind === "VirtualMachineInstance");
  const container = (label: string, used: bigint, limit?: bigint, low = false) => {
    const id = `container/${label}`;
    return {
      id,
      label,
      sampledAt,
      resource: {
        case: "containerMemory" as const,
        value: { container: label, incarnationUid: pod.uid, workingSetBytes: used, limitBytes: limit },
      },
      warning: low ? { resourceId: id, label, reason: EnvironmentResourceWarning_Reason.LOW_MEMORY } : undefined,
    };
  };
  const backing = (role: "state" | "workspace", availableBytes: bigint, low = false) => {
    const id = `volume/${role}`;
    const label = `${role === "workspace" ? "Workspace" : "State"} backing filesystem`;
    return {
      id,
      label,
      sampledAt,
      resource: {
        case: "backingFilesystem" as const,
        value: {
          pvcUid: `${environmentUid}-${role}-pvc`,
          capacityBytes: 10n * gib,
          availableBytes,
          inodesTotal: 655360n,
          inodesFree: low ? 36840n : 592610n,
        },
      },
      warning: low ? { resourceId: id, label, reason: EnvironmentResourceWarning_Reason.LOW_DISK_SPACE } : undefined,
    };
  };
  return create(GetEnvironmentResourcesResponseSchema, {
    environmentUid,
    status: ResourceStatus.AVAILABLE,
    readings: vm
      ? [
          container("compute", 6n * gib),
          container(EGRESS_SIDECAR, 36n * mib, 128n * mib),
          ...VM_SIDECARS.map((name) => container(name, 24n * mib)),
          {
            id: "guest/memory",
            label: "Guest RAM",
            sampledAt,
            resource: {
              case: "guestMemory",
              value: {
                runtimeBootId: "visual-guest-boot",
                totalBytes: 8n * gib,
                availableBytes: gib,
              },
            },
            warning: {
              resourceId: "guest/memory",
              label: "Guest RAM",
              reason: EnvironmentResourceWarning_Reason.LOW_MEMORY,
            },
          },
          {
            id: "guest/fs/state/workspaces",
            label: "Guest workspace",
            sampledAt,
            resource: {
              case: "guestFilesystem",
              value: {
                runtimeBootId: "visual-guest-boot",
                mount: "/state/workspaces",
                capacityBytes: 10n * gib,
                availableBytes: 6n * gib,
              },
            },
          },
          backing("state", 7n * gib),
        ]
      : [
          container(POD_RUNTIME, 794n * mib, 4n * gib),
          container(POD_EXECUTOR, 3700n * mib, 4n * gib, true),
          container(EGRESS_SIDECAR, 36n * mib, 128n * mib),
          backing("state", 7n * gib),
          backing("workspace", 700n * mib, true),
        ],
  });
}

function autosuspendCountdown(): void {
  const sandbox = SANDBOXES.find((candidate) => candidate.name === "ready-sandbox");
  if (!sandbox) throw new Error("Missing ready Sandbox fixture");
  sandbox.configuration!.idleSuspendAfter = create(DurationSchema, { seconds: 900n });
  sandbox.observedState!.idleSuspendAt = timestampFromDate(new Date(ago(-12 * 60_000)));
  threadEntityRows = interleavedRows;
  mapThread = (thread) =>
    thread.metadata.threadId === IDLE_THREAD
      ? {
          ...thread,
          metadata: { ...thread.metadata, name: "Idle thread awaiting autosuspend" },
          summary: {
            ...thread.summary,
            lastModelActivityAt: timestampFromDate(new Date(ago(13 * 60_000 + 25_000))),
            idleSince: timestampFromDate(new Date(ago(13 * 60_000 + 5_000))),
            attached: { ...thread.summary.attached!, activeTurnId: "" },
          },
        }
      : thread;
}

function autosuspendBusy(): void {
  autosuspendCountdown();
  const sandbox = SANDBOXES.find((candidate) => candidate.name === "ready-sandbox");
  if (!sandbox) throw new Error("Missing ready Sandbox fixture");
  // Exercise busy facts taking precedence over a retained idle deadline.
  sandbox.observedState!.autosuspendBlockers = [
    create(AutosuspendBlockerSchema, { reason: "ActiveTurn", sessionId: RUNNING_THREAD }),
    create(AutosuspendBlockerSchema, { reason: "Setup", sessionId: UNNAMED_STOPPED_THREAD }),
    create(AutosuspendBlockerSchema, { reason: "Bootstrap" }),
  ];
  const countdownThread = mapThread;
  mapThread = (thread) => {
    const mapped = countdownThread(thread);
    if (thread.metadata.threadId === IDLE_THREAD)
      return { ...mapped, metadata: { ...mapped.metadata, name: "Idle thread sharing a busy Sandbox" } };
    if (thread.metadata.threadId === RUNNING_THREAD)
      return { ...mapped, metadata: { ...mapped.metadata, name: "Session running a turn" } };
    if (thread.metadata.threadId === UNNAMED_STOPPED_THREAD) {
      return {
        ...mapped,
        metadata: { ...mapped.metadata, name: "Session running setup" },
        summary: { ...mapped.summary, attached: { ...mapped.summary.attached!, setupState: SetupState.RUNNING } },
      };
    }
    return mapped;
  };
}

function autosuspendStarting(): void {
  autosuspendCountdown();
  const ready = SANDBOXES.find((candidate) => candidate.name === "ready-sandbox");
  if (!ready) throw new Error("Missing ready Sandbox fixture");
  SANDBOXES.push(
    Object.assign(clone(EnvironmentDescriptorSchema, ready), {
      name: "starting-sandbox",
      uid: "0f9c1d2e-0000-4000-8000-000000000077",
      executionAccount: create(ServiceAccountIdentitySchema, {
        account: { namespace: "agentplane-visual", name: "starting-sandbox" },
        uid: "starting-account",
      }),
      observedState: {
        ...ready.observedState,
        phase: EnvironmentPhase.CREATING,
        idleSuspendAt: undefined,
        autosuspendBlockers: [],
      },
      kubernetesDiagnostics: { ...ready.kubernetesDiagnostics, pod: undefined, recordStatus: {} },
    })
  );
  const countdownThread = mapThread;
  mapThread = (thread) => {
    const mapped = countdownThread(thread);
    return thread.metadata.threadId === IDLE_THREAD
      ? {
          ...mapped,
          metadata: { ...mapped.metadata, name: "Thread waiting for Sandbox startup" },
          summary: {
            ...mapped.summary,
            environmentName: "starting-sandbox",
            environmentUid: "0f9c1d2e-0000-4000-8000-000000000077",
            feedStatus: FeedStatus.ENDED,
            attached: {
              ...mapped.summary.attached!,
              spec: visualNativeSpec(Harness.CLAUDE, "starting-sandbox"),
              harnessState: HarnessState.STOPPED,
            },
          },
        }
      : mapped;
  };
  rememberDispatch(IDLE_THREAD);
}

let mapThread = (thread: ThreadView): ThreadView => thread;

// A 32x32 checkerboard, 95 bytes: a real image, small enough to inline.
const DIAGRAM_PNG =
  "iVBORw0KGgoAAAANSUhEUgAAACAAAAAgAQMAAABJtOi3AAAABlBMVEX///8ii+b/FUc9AAAAFElEQVR42mNg+A+ERBBEKmOgsnkA7b0/wU6R7xwAAAAASUVORK5CYII=";

const ACTIONS: ActionRequest[] = [
  fromJson(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000001",
    action: { group: "everything", name: "echo" },
    arguments: { repository: "test-owner/test-repository", token: "test-token" },
    title: "echo the test repository handle back",
    description: "Confirms the fixture connection still reaches the echo Action before the demo run.",
    idempotencyKey: "visual-pending",
    callerIdentity: { name: "visual-test-identity", uid: "visual-test-identity-uid" },
    state: "ACTION_STATE_DECISION_PENDING",
    version: "1",
    createdAt: ago(3 * 60_000),
    updatedAt: ago(3 * 60_000),
  }),
  SSH_PENDING_ACTION,
  SSH_COMPLETED_ACTION,
  fromJson(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000002",
    // An MCP group in MCP_GROUPS below, so its stored result is the tool's whole CallToolResult.
    action: { group: "example_docs", name: "render_diagram" },
    arguments: { path: "docs/test-diagram.mmd" },
    title: "render the test diagram",
    idempotencyKey: "visual-completed",
    caller: { namespace: "test-agentplane", name: "test-workload" },
    state: "ACTION_STATE_SUCCEEDED",
    version: "4",
    createdAt: ago(40 * 60_000),
    updatedAt: ago(39 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000002",
      verdict: "VERDICT_ALLOW",
      operator: {
        operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
      },
      idempotencyKey: "visual-allow",
      decidedAt: ago(39 * 60_000),
    },
    execution: {
      id: "72000000-0000-4000-8000-000000000002",
      state: "EXECUTION_STATE_SUCCEEDED",
      result: {
        content: [
          { type: "text", text: "Rendered docs/test-diagram.mmd as a 32x32 PNG." },
          { type: "image", data: DIAGRAM_PNG, mimeType: "image/png" },
          {
            type: "resource_link",
            uri: "https://docs-mcp.example.test/diagrams/test-diagram",
            name: "test-diagram",
            title: "Test diagram page",
          },
        ],
        structuredContent: { path: "docs/test-diagram.mmd", width: 32, height: 32 },
        isError: false,
      },
      createdAt: ago(39 * 60_000),
      startedAt: ago(39 * 60_000 - 500),
      completedAt: ago(39 * 60_000 - 900),
    },
  }),
  fromJson(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000003",
    action: { group: "everything", name: "echo" },
    arguments: { repository: "test-owner/other-repository" },
    title: "echo a repository outside the binding",
    description: "Reads test-owner/other-repository, which this workload has no binding for.",
    idempotencyKey: "visual-denied",
    caller: { namespace: "agentplane-visual", name: "test-coder" },
    state: "ACTION_STATE_DENIED",
    version: "2",
    createdAt: ago(80 * 60_000),
    updatedAt: ago(79 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000003",
      verdict: "VERDICT_DENY",
      operator: {
        operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
        decisionNote: "Out of scope for this workload's binding.",
      },
      idempotencyKey: "visual-deny",
      decidedAt: ago(79 * 60_000),
    },
  }),
  fromJson(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000004",
    action: { group: "github", name: "search_code" },
    presentationContract: "github.search_code",
    arguments: { repository: "test-owner/test-repository", query: "auto_allow" },
    title: "search test-repository for auto_allow",
    idempotencyKey: "visual-auto-approved",
    caller: { namespace: "agentplane-visual", name: "ready-sandbox" },
    state: "ACTION_STATE_SUCCEEDED",
    version: "3",
    createdAt: ago(15 * 60_000),
    updatedAt: ago(14 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000004",
      verdict: "VERDICT_ALLOW",
      policy: {
        reasonCode: "REASON_CODE_AUTO_APPROVE",
        evidence: {
          bindings: [{ namespace: "agentplane-visual", name: "ready-sandbox-github-public", resourceVersion: "12345" }],
          policySets: [{ namespace: "agentplane-visual", name: "fixture_auto_allow", generation: 1 }],
          matched: {
            namespace: "agentplane-visual",
            policySet: "fixture_auto_allow",
            source: "POLICY_SOURCE_RULES",
            index: 0,
            type: "POLICY_KIND_EXACT_ACTIONS",
          },
        },
      },
      idempotencyKey: "visual-policy-allow",
      decidedAt: ago(14 * 60_000),
    },
    execution: {
      id: "72000000-0000-4000-8000-000000000004",
      state: "EXECUTION_STATE_SUCCEEDED",
      result: { matches: 3 },
      createdAt: ago(14 * 60_000),
      startedAt: ago(14 * 60_000 - 500),
      completedAt: ago(14 * 60_000 - 900),
    },
  }),
  fromJson(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000005",
    // A tool's error answer: the Action succeeded, and the CallToolResult says the tool failed.
    action: { group: "example_notes", name: "get_note" },
    arguments: { note_id: "test-missing-note" },
    title: "read the missing test note",
    idempotencyKey: "visual-tool-error",
    caller: { namespace: "agentplane-visual", name: "ready-sandbox" },
    state: "ACTION_STATE_SUCCEEDED",
    version: "4",
    createdAt: ago(10 * 60_000),
    updatedAt: ago(9 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000005",
      verdict: "VERDICT_ALLOW",
      operator: {
        operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
      },
      idempotencyKey: "visual-allow-tool-error",
      decidedAt: ago(9 * 60_000),
    },
    execution: {
      id: "72000000-0000-4000-8000-000000000005",
      state: "EXECUTION_STATE_SUCCEEDED",
      result: { content: [{ type: "text", text: "No note has the id test-missing-note." }], isError: true },
      createdAt: ago(9 * 60_000),
      startedAt: ago(9 * 60_000 - 500),
      completedAt: ago(9 * 60_000 - 900),
    },
  }),
];

const COMPACT_RESOURCE_ACTION = clone(ActionRequestSchema, COMPACT_POD_ACTION);
COMPACT_RESOURCE_ACTION.id = "70000000-0000-4000-8000-000000000011";
COMPACT_RESOURCE_ACTION.action = create(ActionIdentitySchema, { group: "kubernetes_admin", name: "resources_get" });
COMPACT_RESOURCE_ACTION.arguments = {
  apiVersion: "v1",
  kind: "ConfigMap",
  namespace: "test-apps",
  name: "test-demo-config",
};
COMPACT_RESOURCE_ACTION.title = "read the demo config";
COMPACT_RESOURCE_ACTION.description = "Read-only inspection of the demo configuration.";
COMPACT_RESOURCE_ACTION.idempotencyKey = "visual-resource-compact-pending";

const GMAIL_DRAFT_ACTION: ActionRequest = fromJson(ActionRequestSchema, {
  id: "70000000-0000-4000-8000-000000000010",
  action: { group: "gmail", name: "drafts_create" },
  presentationContract: "gmail.drafts_create",
  arguments: {
    to: ["reviewer@example.com"],
    cc: ["release-team@example.com"],
    subject: "Release notes",
    body: "The release is ready.\nPlease review it before sending.",
    thread_id: "release-thread-123",
  },
  title: "prepare the release email",
  description: "Check the recipients and body before approving.",
  idempotencyKey: "visual-gmail-draft-completed",
  caller: { namespace: "agentplane-visual", name: "ready-sandbox" },
  state: "ACTION_STATE_SUCCEEDED",
  version: "4",
  createdAt: ago(7 * 60_000),
  updatedAt: ago(6 * 60_000),
  decision: {
    id: "71000000-0000-4000-8000-000000000010",
    verdict: "VERDICT_ALLOW",
    operator: {
      operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
    },
    idempotencyKey: "visual-allow-gmail-draft",
    decidedAt: ago(6 * 60_000),
  },
  execution: {
    id: "72000000-0000-4000-8000-000000000010",
    state: "EXECUTION_STATE_SUCCEEDED",
    result: {
      content: [],
      structuredContent: {
        id: "draft-release-123",
        message: { payload: { headers: [{ name: "Subject", value: "Release notes" }] } },
      },
      isError: false,
    },
    createdAt: ago(6 * 60_000),
    startedAt: ago(6 * 60_000 - 500),
    completedAt: ago(6 * 60_000 - 1_500),
  },
});

let threadEntityRows = (threadId: string): Record<string, unknown>[] =>
  threadId === THREADS[2].metadata.threadId ? statesRows(threadId) : standardRows(threadId);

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

function threadScope(threadId: string): Record<string, unknown> {
  const through = threadEntityRows(threadId).find((row) => row.entity_kind === "view_state")?.revision_cursor ?? "0";
  return toJson(
    ReadThreadEntitiesResponseSchema,
    create(ReadThreadEntitiesResponseSchema, {
      projectionEpoch: CONVERSATION_EPOCH,
      throughCursor: BigInt(String(through)),
    })
  ) as Record<string, unknown>;
}

function rememberInput(text: string): void {
  new LocalCommands(THREADS[2].metadata.threadId).remember(
    create(CommandSchema, { commandId: "locally-retained", operation: { case: "submitInput", value: { text } } })
  );
}

function rememberSettledCommands(): void {
  // A settled command shows while the browser that sent it still holds it.
  const local = new LocalCommands(THREADS[2].metadata.threadId);
  local.remember(
    create(CommandSchema, {
      commandId: "queued-model",
      operation: { case: "changeModel", value: { model: "next-model" } },
    })
  );
  local.remember(
    create(CommandSchema, {
      commandId: "queued-interrupt",
      operation: { case: "interruptTurn", value: { turnId: "t2" } },
    })
  );
}

function enableSuspendedSandboxWakeOnMessage(): void {
  const sandbox = SANDBOXES.find((candidate) => candidate.name === "suspended-sandbox");
  if (!sandbox) throw new Error("Missing suspended Sandbox fixture");
  sandbox.configuration!.wakeOnSend = true;
  sandbox.observedState!.suspendedBy = "Requested";
}

/** An input `commandId` this browser sent to `threadId`, and the state and reason the Dispatcher reports for it. */
function rememberDispatched(
  threadId: string,
  commandId: string,
  text: string,
  { state, reason }: { state: string; reason: string }
): void {
  const command = create(CommandSchema, { commandId, operation: { case: "submitInput", value: { text } } });
  const local = new LocalCommands(threadId);
  local.remember(command);
  local.acknowledgeDispatch(
    command,
    dispatchFromJson({
      commandId,
      sessionId: threadId,
      ...COMMAND_TARGET,
      operation: "OPERATION_SUBMIT_INPUT",
      state,
      reason,
      updatedAt: ago(1_000),
      admission: null,
    })
  );
}

function rememberDispatch(threadId = RUNNING_THREAD): void {
  rememberDispatched(threadId, "queued-dispatch", "Continue when the Sandbox is ready.", {
    state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
    reason: "sandbox_resuming",
  });
}

// What the mock Dispatcher's stream reports for a queued command, where a scene gives it a reason of
// its own.
const queuedReasons = new Map<string, string>();
const LEGACY_DISPATCH_WITH_LONG_REASON = "5034baaf-0000-4000-8000-000000000001";
const dispatchWorksets = new Map<string, Record<string, unknown>>();
const dispatchDetails = new Map<string, Record<string, unknown>>();
type NoticeRevision = { commandId: string; receiptVersion?: string; outcomeCursor?: string };
const noticeAcknowledgements = new Map<string, Array<{ notice: NoticeRevision; acknowledgedAt: string }>>();

function dispatchWorkset(withNoticeVersions = false): void {
  const reason =
    "Runner connection was lost while setting the model. The Runtime recorded the command, but the Dispatcher could not obtain an outcome before the Sandbox became unavailable. A later History update may still establish the result. The last response mentioned the disconnected execution stream.";
  const issue = {
    commandId: LEGACY_DISPATCH_WITH_LONG_REASON,
    operation: "OPERATION_CHANGE_MODEL",
    state: "DELIVERY_STATE_UNKNOWN",
    updatedAt: ago(1_000),
    ...(withNoticeVersions ? { receiptVersion: "9007199254740993" } : {}),
  };
  const failed = {
    commandId: "ef4ce91a-0000-4000-8000-000000000004",
    operation: "OPERATION_CHANGE_REASONING_EFFORT",
    state: "DELIVERY_STATE_FAILED",
    reason: "Runner refused the reasoning effort change.",
    updatedAt: ago(2_000),
    receiptVersion: "9007199254740992",
  };
  dispatchWorksets.set(RUNNING_THREAD, {
    active: [
      {
        commandId: "7988d401-0000-4000-8000-000000000002",
        operation: "OPERATION_SUBMIT_INPUT",
        state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
        reason: "sandbox_resuming",
      },
    ],
    recentIssues: [
      { ...issue, journalAdmitted: true, reason: reason.slice(0, 256), reasonTruncated: true },
      ...(withNoticeVersions ? [failed] : []),
    ],
    recentAdmittedOrCancelled: [
      {
        commandId: "2e08b63a-0000-4000-8000-000000000003",
        operation: "OPERATION_INTERRUPT_TURN",
        state: "DELIVERY_STATE_CANCELLED_IN_DISPATCHER",
      },
    ],
    moreRecentIssuesAvailable: true,
  });
  dispatchDetails.set("7988d401-0000-4000-8000-000000000002", {
    sessionId: RUNNING_THREAD,
    commandId: "7988d401-0000-4000-8000-000000000002",
    operation: "OPERATION_SUBMIT_INPUT",
    state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
    command: {
      commandId: "7988d401-0000-4000-8000-000000000002",
      submitInput: { text: "Continue when the Sandbox is ready." },
    },
  });
  dispatchDetails.set(issue.commandId, { ...issue, reason, sessionId: RUNNING_THREAD });
  if (withNoticeVersions) dispatchDetails.set(failed.commandId, { ...failed, sessionId: RUNNING_THREAD });
}

function outstandingCommandConversation(): void {
  const cannotApply = "runner FailedPrecondition: session cannot apply this operation";
  const descriptions = [
    { text: ".", reason: cannotApply },
    { text: ".", reason: cannotApply },
    { text: "continue", reason: cannotApply },
    { text: ".", reason: "sandbox_deleted" },
    {
      text: ".",
      reason:
        "runner FailedPrecondition: selected model is no longer configured; the conversation cannot continue with this model",
    },
    { model: "chatgpt-sub/oai-responses/gpt-6-astra", reason: cannotApply },
    { model: "chatgpt-sub/oai-responses/gpt-6.2-astra", reason: cannotApply },
    { model: "chatgpt-sub/oai-responses/gpt-6.2-sol", reason: cannotApply },
    { model: "chatgpt-sub/oai-responses/gpt-6.2-sol", reason: cannotApply },
    {
      model: "chatgpt-sub/oai-responses/gpt-6.2-sol",
      reason:
        "runner FailedPrecondition: cannot change model: the current model configuration is no longer available for compatibility checking",
    },
  ];
  const issues = descriptions.map(({ text, model, reason }, index) => {
    const commandId = `4d396206-d814-4443-8978-${String(index + 1).padStart(12, "0")}`;
    const row = {
      commandId,
      operation: text === undefined ? "OPERATION_CHANGE_MODEL" : "OPERATION_SUBMIT_INPUT",
      state: "DELIVERY_STATE_UNKNOWN",
      reason,
      updatedAt: ago((10 - index) * 1000),
      receiptVersion: String(index + 1),
      journalAdmitted: index === 0,
    };
    dispatchDetails.set(commandId, {
      ...row,
      sessionId: RUNNING_THREAD,
      command: { commandId, ...(text === undefined ? { changeModel: { model } } : { submitInput: { text } }) },
    });
    return row;
  });
  const queuedId = "4d396206-d814-4443-8978-000000000011";
  const projectedId = "4d396206-d814-4443-8978-000000000012";
  const queued = {
    commandId: queuedId,
    operation: "OPERATION_SUBMIT_INPUT",
    state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
    reason: "sandbox_resuming",
    updatedAt: ago(500),
  };
  const archiveTestInput =
    "Review the deployment once the Sandbox is ready. Include build status and the last deployment result in the report.";
  dispatchDetails.set(queuedId, {
    ...queued,
    sessionId: RUNNING_THREAD,
    command: { commandId: queuedId, submitInput: { text: archiveTestInput } },
  });
  const pendingHistoryIssue = {
    commandId: projectedId,
    operation: "OPERATION_SUBMIT_INPUT",
    state: "DELIVERY_STATE_UNKNOWN",
    reason: "Dispatcher did not receive an outcome before the runner disconnected.",
    updatedAt: ago(12_000),
    receiptVersion: "25",
    journalAdmitted: true,
  };
  dispatchDetails.set(projectedId, {
    ...pendingHistoryIssue,
    sessionId: RUNNING_THREAD,
    command: { commandId: projectedId, submitInput: { text: "Save a deployment summary." } },
  });
  const admissions = Array.from({ length: 7 }, (_, index) => ({
    commandId: `ad710000-0000-4000-8000-${String(index + 1).padStart(12, "0")}`,
    operation: "OPERATION_SUBMIT_INPUT",
    state: "DELIVERY_STATE_RUNNER_ADMITTED",
    updatedAt: ago(15_000 + index * 1000),
  }));
  dispatchWorksets.set(RUNNING_THREAD, {
    active: [queued],
    recentIssues: [...issues, pendingHistoryIssue],
    recentAdmittedOrCancelled: admissions,
    moreRecentAdmittedOrCancelledAvailable: true,
  });
  const original = threadEntityRows;
  threadEntityRows = (id) =>
    id === RUNNING_THREAD
      ? [
          viewState(45, "turn-visual"),
          confirmedInput(
            34,
            "user-earlier",
            "user-earlier",
            admissions.slice(0, 3).map((row) => row.commandId),
            "Continue the repository review."
          ),
          item(
            35,
            "last-reply",
            ItemKind.ASSISTANT_TEXT,
            "The previous deployment is healthy. I can check the pending changes next."
          ),
          command(37, projectedId, Operation.SUBMIT_INPUT, ThreadCommandOutcome.PENDING, {
            text: "Save a deployment summary.",
          }),
        ]
      : original(id);
}

// A short message puts its wake failure indicator near the right edge.
function rememberShortRefusedWake(): void {
  const commandId = "short-wake-refused";
  const reason = "sandbox_wake_failed";
  queuedReasons.set(commandId, reason);
  rememberDispatched(RUNNING_THREAD, commandId, "Short", { state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER", reason });
}

function rememberFailedAndUnknownDispatches(): void {
  rememberDispatched(RUNNING_THREAD, "wake-deadline-dispatch", "Please start the Sandbox when capacity is available.", {
    state: "DELIVERY_STATE_FAILED",
    reason: "wake_deadline_expired: Ready=False/Unschedulable: 0/2 nodes are available: PVC is not bound",
  });
  rememberDispatched(RUNNING_THREAD, "unknown-dispatch", "Continue when you can.", {
    state: "DELIVERY_STATE_UNKNOWN",
    reason: "Connection to the runner closed before it returned a receipt",
  });
}

function savedDeliveryIssueOutsideWorkset(): void {
  const commandId = "73343335-0000-4000-8000-000000000001";
  const state = "DELIVERY_STATE_FAILED";
  const reason = "Dispatcher could not deliver the saved input.";
  rememberDispatched(RUNNING_THREAD, commandId, "Please keep the original text.", { state, reason });
  dispatchWorksets.set(RUNNING_THREAD, { moreRecentIssuesAvailable: true });
  dispatchDetails.set(commandId, {
    commandId,
    sessionId: RUNNING_THREAD,
    operation: "OPERATION_SUBMIT_INPUT",
    state,
    reason,
    updatedAt: ago(1_000),
    receiptVersion: "9007199254740993",
  });
}

// One MCP server per row state the MCP servers page draws: linked and connected, a link whose token
// lapsed while its refresh keeps failing, a refresh the provider refused, never linked, and
// bearer-only backends that are up or unreachable.
const MCP_LINKAGES: McpServerLinkage[] = [
  create(McpServerLinkageSchema, {
    serverId: "example_docs",
    serverUrl: "https://docs-mcp.example.test/mcp",
    status: McpLinkageStatus.LINKED,
    scopes: ["openid", "offline_access"],
  }),
  create(McpServerLinkageSchema, {
    serverId: "example_cluster",
    serverUrl: "https://cluster-mcp.example.test/mcp",
    status: McpLinkageStatus.EXPIRED,
    scopes: ["openid", "email", "profile", "offline_access"],
    refreshFailure: {
      action: McpRefreshAction.RETRYING,
      error: "the token endpoint answered HTTP 503 Service Unavailable",
      attempts: 6,
      retryAt: fromJson(TimestampSchema, new Date(NOW + 4 * 60_000).toISOString()),
    },
  }),
  create(McpServerLinkageSchema, {
    serverId: "example_calendar",
    serverUrl: "https://calendar-mcp.example.test/mcp",
    status: McpLinkageStatus.DEGRADED,
    scopes: ["openid", "offline_access"],
    refreshFailure: {
      action: McpRefreshAction.RECONNECT,
      error: "the OAuth provider refused the token request: invalid_grant: Token is not active",
      attempts: 1,
    },
  }),
  create(McpServerLinkageSchema, {
    serverId: "example_pantry",
    serverUrl: "https://pantry-mcp.example.test/mcp",
    status: McpLinkageStatus.UNLINKED,
    scopes: [],
  }),
  create(McpServerLinkageSchema, {
    serverId: "example_future",
    serverUrl: "https://future-mcp.example.test/mcp",
    status: 91 as McpLinkageStatus,
    scopes: [],
    refreshFailure: {
      action: 91 as McpRefreshAction,
      error: "The provider returned an unrecognized refresh action.",
      attempts: 1,
    },
  }),
];

type McpFailure = {
  reason: McpUnavailableReason;
  detail: string;
  lastDiscoveryAt: string | undefined;
  failures: number;
};

/** An MCP group, available unless `failure` says why it is disconnected. */
function mcpGroup(key: string, executorDescription: string, failure?: McpFailure): ActionGroup {
  return create(ActionGroupSchema, {
    key,
    title: key,
    description: `Test MCP backend ${key}.`,
    executorKind: ExecutorKind.MCP,
    executorDescription,
    available: failure === undefined,
    health: failure
      ? create(McpHealthSchema, {
          state: McpLifecycle.DISCONNECTED,
          reason: failure.reason,
          detail: failure.detail,
          lastDiscoveryAt:
            failure.lastDiscoveryAt === undefined ? undefined : fromJson(TimestampSchema, failure.lastDiscoveryAt),
          retryAt: fromJson(TimestampSchema, new Date(NOW + 20_000).toISOString()),
          failures: failure.failures,
        })
      : create(McpHealthSchema, {
          state: McpLifecycle.AVAILABLE,
          lastDiscoveryAt: fromJson(TimestampSchema, ago(60_000)),
        }),
    actions: [],
    directTools: [],
  });
}

const LINKED = "Linked operator account.";
const BEARER = "Test MCP backend behind a static bearer.";
const MCP_GROUPS: ActionGroup[] = [
  mcpGroup("example_docs", LINKED),
  mcpGroup("example_cluster", LINKED, {
    reason: McpUnavailableReason.LINKAGE_UNAVAILABLE,
    detail: `the access token expired at ${ago(2 * HOUR)
      .replace("T", " ")
      .slice(0, 19)} UTC and has not been refreshed`,
    lastDiscoveryAt: ago(3 * HOUR),
    failures: 12,
  }),
  mcpGroup("example_calendar", LINKED, {
    reason: McpUnavailableReason.LINKAGE_UNAVAILABLE,
    detail: "refreshing the token failed in a way retrying cannot fix; link the account again",
    lastDiscoveryAt: ago(HOUR),
    failures: 9,
  }),
  mcpGroup("example_pantry", LINKED, {
    reason: McpUnavailableReason.LINKAGE_UNAVAILABLE,
    detail: "no account is linked",
    lastDiscoveryAt: undefined,
    failures: 4,
  }),
  mcpGroup("example_mail", BEARER, {
    reason: McpUnavailableReason.CONNECT_FAILED,
    detail: "RuntimeError: Client failed to connect: All connection attempts failed",
    lastDiscoveryAt: undefined,
    failures: 7,
  }),
  mcpGroup("gmail", "Test Gmail action group for Agentplane rendering."),
  create(ActionGroupSchema, {
    ...mcpGroup("example_notes", BEARER),
    actions: [
      create(ActionSchema, {
        name: "search_notes",
        inputSchemaValidation: {
          status: InputSchemaValidationStatus.NOT_ENFORCED,
          reason: InputSchemaValidationReason.SCHEMA_COMPILE_FAILED,
          detail: "Agentplane could not compile this tool's input schema.",
        },
      }),
    ],
  }),
  mcpGroup("ssh", BEARER),
];
const MCP_UNKNOWN_GROUPS: ActionGroup[] = [
  create(ActionGroupSchema, {
    ...mcpGroup("example_future", LINKED),
    available: false,
    health: create(McpHealthSchema, {
      state: 91 as McpLifecycle,
      detail: "This backend returned an unrecognized lifecycle state.",
    }),
  }),
  create(ActionGroupSchema, {
    ...mcpGroup("example_future_reason", BEARER),
    available: false,
    health: create(McpHealthSchema, {
      state: McpLifecycle.DISCONNECTED,
      reason: 92 as McpUnavailableReason,
      detail: "This backend returned an unrecognized health reason.",
    }),
  }),
];

/** Switches a test sets on the mock services, before mounting or (`publish`) while a stream is open. */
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

function actionGroups(): ActionGroup[] {
  const groups = flags.has("unknownMcpStatus") ? [...MCP_GROUPS, ...MCP_UNKNOWN_GROUPS] : MCP_GROUPS;
  return groups.map((row) =>
    row.key === "example_docs" && flags.has("mcpHealthChanged")
      ? create(ActionGroupSchema, {
          ...row,
          available: false,
          health: create(McpHealthSchema, {
            state: McpLifecycle.DISCONNECTED,
            reason: McpUnavailableReason.CONNECT_FAILED,
            detail: "Connection refused",
            lastDiscoveryAt: row.health?.lastDiscoveryAt,
            retryAt: fromJson(TimestampSchema, new Date(NOW + 20_000).toISOString()),
            failures: 1,
          }),
        })
      : row
  );
}

function mcpLinkages(): McpServerLinkage[] {
  return MCP_LINKAGES.filter((row) => row.serverId !== "example_future" || flags.has("unknownMcpStatus")).map((row) =>
    row.serverId === "example_docs" && flags.has("mcpLinkageChanged")
      ? create(McpServerLinkageSchema, { ...row, status: McpLinkageStatus.EXPIRED })
      : row
  );
}

function pendingActions(): ActionRequest[] {
  const pending = ACTIONS.filter((request) => request.state === ActionState.DECISION_PENDING);
  if (flags.has("profiledAction")) {
    const profiled = clone(ActionRequestSchema, SSH_PENDING_ACTION);
    profiled.executionProfile = create(ExecutionProfileSchema, {
      id: "action_service",
      description: "Use the Agentplane Action Service workload authority.",
      mode: ExecutionProfileMode.ACTION_SERVICE,
    });
    return [profiled];
  }
  return previewAction !== null
    ? [previewAction]
    : flags.has("compactPodAction")
      ? [COMPACT_POD_ACTION]
      : flags.has("pendingActionOverflow")
        ? [COMPACT_POD_ACTION, COMPACT_RESOURCE_ACTION, ...pending]
        : flags.has("pendingActions")
          ? pending
          : [];
}

// Only what a page still asks for: the sandboxes, their bindings and their threads arrive on the
// live streams above.
const visualDrafts = new Map<string, Map<string, { revisionId: string; text: string; updatedAt: string }>>();
const visualDraftAccount = "visual-draft-account";
routes.push([
  "GET",
  /^\/upstream\/app\/v1\/draft-threads$/,
  () => ({
    accountKey: visualDraftAccount,
    threadIds: [...visualDrafts]
      .filter(([, drafts]) => [...drafts.values()].some((draft) => draft.text.trim()))
      .map(([id]) => id),
  }),
]);
routes.push(
  [
    "GET",
    /^\/upstream\/app\/v1\/threads\/([^/]+)\/drafts$/,
    (match) => {
      if (!navigator.onLine) throw new TypeError("Offline");
      return { accountKey: visualDraftAccount, drafts: [...(visualDrafts.get(match[1])?.values() ?? [])] };
    },
  ],
  [
    "POST",
    /^\/upstream\/app\/v1\/threads\/([^/]+)\/drafts$/,
    (match, _query, _signal, body) => {
      if (!navigator.onLine) throw new TypeError("Offline");
      const { revisionId, baseRevisionId, text } = JSON.parse(body ?? "{}") as {
        revisionId: string;
        baseRevisionId: string;
        text: string;
      };
      const drafts = visualDrafts.get(match[1]) ?? new Map();
      const separated = !!baseRevisionId && !drafts.delete(baseRevisionId);
      if (text) drafts.set(revisionId, { revisionId, text, updatedAt: new Date().toISOString() });
      visualDrafts.set(match[1], drafts);
      return { separated };
    },
  ]
);

routes.push(
  [
    "GET",
    /^\/upstream\/app-config\/v1\/frontend-config$/,
    () => ({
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
    }),
  ],
  [
    "GET",
    /^\/upstream\/app-config\/v1\/models$/,
    () => ({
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
          harness: "HARNESS_CLAUDE",
          models: flags.has("claudePaused") ? [] : ["harness-claude-model", "next-model"],
        },
        { harness: "HARNESS_CODEX", models: ["harness-codex-model"] },
        ...(flags.has("centralSamplerEnabled")
          ? [{ harness: "HARNESS_CENTRAL_SAMPLER", models: ["harness-codex-model"] }]
          : []),
      ],
    }),
  ],
  [
    "GET",
    /^\/upstream\/app\/v1\/system\/journal-stats$/,
    () => ({
      sampler: {
        measuredAt: ago(60000),
        sessions: "10",
        blocks: "25",
        classifiedBlocks: "25",
        storedBytes: "1536",
        apbBlocks: "20",
        apbBytes: "1024",
        apbUncompressedBytes: "4096",
      },
    }),
  ],
  [
    "GET",
    /^\/upstream\/app\/v1\/system\/status$/,
    () => ({
      components: [
        {
          name: "Sampler",
          journalStore: "JOURNAL_STORE_SAMPLER",
          state: "SYSTEM_COMPONENT_STATE_OK",
          detail: null,
          checkedAt: ago(4000),
        },
        {
          name: "History Service",
          journalStore: "JOURNAL_STORE_HISTORY",
          state: "SYSTEM_COMPONENT_STATE_DOWN",
          detail: "UNAVAILABLE: connection refused",
          checkedAt: ago(4000),
        },
      ],
    }),
  ],
  [
    "GET",
    /^\/upstream\/app-config\/v1\/presets$/,
    () => ({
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
          harness: "HARNESS_CODEX",
          model: "harness-codex-model",
          cwd: "/state/workspaces/{session_id}",
          reasoningEffort: "medium",
          instructions: "Work on public repositories only.",
          setupScript: "",
        },
      },
    }),
  ],
  [
    "POST",
    /^\/upstream\/environments\/agentplane\.environments\.v1\.EnvironmentService\/ListVolumes$/,
    () =>
      connectProtoResponse(
        toBinary(ListVolumesResponseSchema, create(ListVolumesResponseSchema, { volumes: retainedVolumes }))
      ),
  ],
  [
    "POST",
    /^\/upstream\/environments\/agentplane\.environments\.v1\.EnvironmentService\/CreateVolume$/,
    (_match, _query, _signal, _body, binaryBody) => {
      if (!binaryBody) throw new Error("CreateVolume requires a binary protobuf request");
      const request = fromBinary(CreateVolumeRequestSchema, binaryBody);
      const volume = create(VolumeSchema, { request, claimUid: "created-claim", backingState: "Pending" });
      retainedVolumes.push(volume);
      return connectProtoResponse(toBinary(VolumeSchema, volume));
    },
  ],
  [
    "POST",
    /^\/upstream\/environments\/agentplane\.environments\.v1\.EnvironmentService\/DeleteVolume$/,
    (_match, _query, _signal, _body, binaryBody) => {
      if (!binaryBody) throw new Error("DeleteVolume requires a binary protobuf request");
      const { uid } = fromBinary(DeleteVolumeRequestSchema, binaryBody);
      const index = retainedVolumes.findIndex((v) => v.request?.uid === uid);
      if (index === -1 || retainedVolumes[index]!.environmentUid) return new Response(null, { status: 409 });
      retainedVolumes.splice(index, 1);
      return connectProtoResponse(new Uint8Array());
    },
  ],
  [
    "GET",
    /^\/upstream\/environments\/v1\/runtime-assignments$/,
    () => ({
      items: [
        {
          environmentUid: "runtime-ready-sandbox-uid",
          environmentName: "ready-sandbox",
          generation: "12",
          incarnationUid: "runtime-ready-sandbox-pod",
          host: "10.42.0.18",
          port: 7443,
          expectedPeerUri: "spiffe://agentplane.test/ns/sandboxes/sa/ready-sandbox",
          admission: "RUNTIME_ADMISSION_SERVING",
          acceptedBootId: "runtime-boot-12",
        },
      ],
      nextPageToken: "",
    }),
  ],
  ["GET", /^\/upstream\/environments\/v1\/environment-templates$/, () => ({ names: ["runner"] })],
  [
    "GET",
    /^\/upstream\/app-config\/v1\/sandbox-form$/,
    () => ({
      policySets: [...TEST_CODER_POLICY_SETS, "pypi", "github-public"],
      newSandboxDefaults: { wakeOnSend: false },
    }),
  ],
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-requests:watch$/,
    (_match, _query, signal) => {
      const path = "/upstream/actions/v1/action-requests:watch";
      return liveNdjsonWatch(
        path,
        [actionRequestsSnapshotProtoJson(pendingActions()), actionRequestsSnapshotCompleteProtoJson()],
        () => pendingActions().map(actionRequestUpsertProtoJson),
        signal
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-groups:watch$/,
    (_match, _query, signal) => {
      const path = "/upstream/actions/v1/action-groups:watch";
      return liveNdjsonWatch(
        path,
        [actionGroupsSnapshotProtoJson(actionGroups()), actionGroupsSnapshotCompleteProtoJson()],
        () => actionGroups().map(actionGroupUpsertProtoJson),
        signal
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/actions\/v1\/operator\/mcp-servers:watch$/,
    (_match, _query, signal) => {
      const path = "/upstream/actions/v1/operator/mcp-servers:watch";
      return liveNdjsonWatch(
        path,
        [mcpLinkagesSnapshotProtoJson(mcpLinkages()), mcpLinkagesSnapshotCompleteProtoJson()],
        () =>
          mcpLinkages()
            .filter((linkage) => linkage.serverId === "example_docs")
            .map(mcpLinkageUpsertProtoJson),
        signal
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-requests$/,
    (_match, query) =>
      listActionRequestsProtoJson(
        ACTIONS.filter((request) => !query.has("state") || actionStateProtoJson(request.state) === query.get("state"))
      ),
  ],
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-requests:history$/,
    (_match, query) => {
      const past = flags.has("gmailDraftHistory")
        ? [GMAIL_DRAFT_ACTION]
        : ACTIONS.filter((request) => request.state !== ActionState.DECISION_PENDING);
      const filtered =
        query.get("includeAutoAllowed") === "false"
          ? past.filter(
              (request) => !(request.decision?.verdict === Verdict.ALLOW && request.decision.decider.case === "policy")
            )
          : past;
      const page =
        flags.has("pagedActionHistory") && !query.has("cursor")
          ? create(ListActionRequestHistoryResponseSchema, {
              actionRequests: filtered.slice(0, 2),
              nextCursor: "second-page",
            })
          : create(ListActionRequestHistoryResponseSchema, {
              actionRequests: flags.has("pagedActionHistory") ? filtered.slice(2) : filtered,
            });
      return listActionHistoryProtoJson(page);
    },
  ],
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-requests\/([^/]+)$/,
    (match) => {
      const request = previewAction?.id === match[1] ? previewAction : ACTIONS.find((item) => item.id === match[1]);
      return request
        ? getActionRequestProtoJson(request)
        : Response.json({ code: 5, message: "Action request not found" }, { status: 404 });
    },
  ],
  actionIntegrationSummaryRoute(() => actionIntegrationSummaries),
  [
    "GET",
    /^\/upstream\/connections\/v1\/operator\/connections$/,
    () => ({ connections: [sampleConnection(), ...retiredConnectionRows()].map(connectionJson) }),
  ],
  [
    "GET",
    /^\/upstream\/connections\/v1\/operator\/connection-identities$/,
    () =>
      toJson(
        ListConnectionIdentitiesResponseSchema,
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
  ],
  // The Settings modal mounts all three tabs at once (Mantine keepMounted), so MCP servers and
  // Notifications fetch on mount even while the OAuth clients tab is the one shown in the shot.
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-groups$/,
    () => {
      if (flags.has("actionGroupsUnavailable")) {
        return Response.json(
          { code: 14, message: "the Action Service did not answer: connection refused" },
          { status: 503 }
        );
      }
      return listActionGroupsProtoJson(MCP_GROUPS);
    },
  ],
  ["GET", /^\/upstream\/actions\/v1\/operator\/push\/config$/, () => ({})],
  ["GET", /^\/upstream\/actions\/v1\/operator\/push\/subscriptions$/, () => ({ pushSubscriptions: [] })],
  [
    "GET",
    /^\/upstream\/actions\/v1\/operator\/push\/subscriptions:watch$/,
    (_match, _query, signal) =>
      liveNdjsonWatch(
        "/upstream/actions/v1/operator/push/subscriptions:watch",
        [{ snapshotComplete: {} }],
        () =>
          flags.has("pushBrowserAdded")
            ? [{ upsert: { endpoint: "https://push.example/browser", userAgent: "Second browser", createdAt: ago(0) } }]
            : [],
        signal
      ),
  ],
  [
    "POST",
    /^\/upstream\/connections\/v1\/operator\/connection-enrollments\/[^/]+\/preview$/,
    () => ({
      clientId: "test-client-registration-5d46c4f2",
      clientName: "Test external client",
      redirectUri: "https://test-client.example/oauth/callback",
      expiresAt: new Date(NOW + 10 * 60_000).toISOString(),
      version: "1",
    }),
  ],
  [
    "GET",
    /^\/upstream\/connections\/v1\/operator\/connections:watch$/,
    (_match, _query, signal) =>
      liveNdjsonWatch(
        CONNECTIONS_WATCH,
        [
          { snapshot: { connections: [sampleConnection(), ...retiredConnectionRows()].map(connectionJson) } },
          { snapshotComplete: {} },
        ],
        () => [
          {
            upsert: connectionJson(
              create(ConnectionSchema, { ...sampleConnection(), displayName: "Updated OAuth client" })
            ),
          },
        ],
        signal
      ),
  ],
  [
    "POST",
    /^\/upstream\/connections\/v1\/operator\/connection-enrollments\/[^/]+\/decision$/,
    () => ({ verdict: "VERDICT_ALLOW", redirectUrl: "https://idp.test/held-authorization" }),
  ],
  [
    "POST",
    /^\/upstream\/actions\/v1\/operator\/action-requests\/([^/]+)\/decision$/,
    (match) => {
      const request = ACTIONS.find((item) => item.id === match[1]);
      return request
        ? decideActionRequestProtoJson(
            create(ActionRequestSchema, { ...request, state: ActionState.ALLOWED, version: 2n })
          )
        : Response.json({ code: 5, message: "Action request not found" }, { status: 404 });
    },
  ],
  [
    "GET",
    /^\/upstream\/environments\/v1\/environment-uids\/([^/]+):resources$/,
    (match) => {
      const sandbox = SANDBOXES.find((item) => item.uid === decodeURIComponent(match[1]!));
      return sandbox ? toJson(GetEnvironmentResourcesResponseSchema, visualResources(sandbox)) : undefined;
    },
  ],
  [
    "POST",
    /^\/upstream\/environments\/v1\/environments:batchGetResourceSummaries$/,
    (_match, _query, _signal, request) => {
      if (!request) throw new Error("Missing resource summary request");
      const { environmentUids } = fromJson(
        BatchGetEnvironmentResourceSummariesRequestSchema,
        JSON.parse(request) as JsonValue
      );
      return toJson(
        BatchGetEnvironmentResourceSummariesResponseSchema,
        create(BatchGetEnvironmentResourceSummariesResponseSchema, {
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
        })
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/environments\/v1\/environment-uids\/([^/]+):runtime-diagnostics$/,
    (match) =>
      runtimeDiagnosticsFixture(SANDBOXES.find((item) => item.uid === decodeURIComponent(match[1]!))!.uid, {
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
  ],
  [
    "POST",
    /^\/environment-uids\/([^/]+)\/sessions$/,
    (_match, _query, _signal, body) => {
      if (!queueCreateResponses || body === undefined)
        throw new Error("No queued Session Create fixture is configured");
      const request = JSON.parse(body) as { session_id?: string; spec?: JsonValue };
      if (!request.session_id || !request.spec) throw new Error("Create request has no Session ID or spec");
      const spec = fromJson(SessionSpecSchema, request.spec);
      if (spec.placement?.kind.case !== "environmentHosted") {
        throw new Error("Queued fixture requires native placement");
      }
      queuedSessionId = request.session_id;
      return {
        sessionId: request.session_id,
        status: { materialization: "MATERIALIZATION_WAITING", reason: "waiting for owner" },
        placement: {
          environmentHosted: toJson(EnvironmentHostedPlacementSchema, spec.placement.kind.value),
        },
      };
    },
  ],
  [
    "GET",
    /^\/threads$/,
    (_match, query) => ({
      threads: THREADS.filter(
        (thread) => !query.has("sandbox") || thread.summary.environmentName === query.get("sandbox")
      ).map((thread) => ({
        metadata: toJson(ThreadMetadataSchema, thread.metadata),
        summary: toJson(SessionSummarySchema, create(SessionSummarySchema, thread.summary)),
      })),
      next_page_token: null,
    }),
  ],
  [
    "GET",
    /^\/threads\/([0-9a-f-]+)$/,
    (match) => {
      const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === match[1]);
      if (!thread) return undefined;
      const mapped = mapThread(thread);
      return {
        metadata: toJson(ThreadMetadataSchema, mapped.metadata),
        summary: toJson(SessionSummarySchema, create(SessionSummarySchema, mapped.summary)),
      };
    },
  ]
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

function historyObservationPage(query: URLSearchParams) {
  const after = BigInt(query.get("after_cursor") ?? "0");
  const lastCursor = archive.at(-1)!.cursor;
  const before = BigInt(query.get("before_cursor") ?? lastCursor + 1n);
  const limit = Number(query.get("limit") ?? "30");
  const observations = archive
    .filter(({ cursor }) => cursor > after && cursor < before)
    .slice(-limit)
    .map(({ cursor, event }) => ({
      cursor: cursor.toString(),
      // EventKind is the wire field number of Event.observation.
      kind: EventSchema.field[event!.observation.case!].number,
    }));
  const settled = archive.flatMap(({ cursor }, i) => {
    const first = i === 0 ? 1n : archive[i - 1].cursor + 1n;
    const last = cursor - 1n;
    return first <= last && first < before && last > after ? [{ first: first.toString(), last: last.toString() }] : [];
  });
  return { lastCursor: lastCursor.toString(), observations, settled };
}

const CONNECTIONS_WATCH = "/upstream/connections/v1/operator/connections:watch";

function connectionJson(row: Connection): Record<string, unknown> {
  return toJson(ConnectionSchema, row) as Record<string, unknown>;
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
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/sessions\/([^/]+)\/dispatches:batchGet$/,
    (match, query) => ({
      results: query.getAll("commandIds").map((commandId) => {
        const detail = dispatchDetails.get(commandId);
        if (!detail || detail.sessionId !== match[1]) return { commandId, notFound: {} };
        const receipt = { ...detail, receiptVersion: detail.receiptVersion ?? "1" };
        return commandId === LEGACY_DISPATCH_WITH_LONG_REASON
          ? { commandId, legacyDeletionReceipt: receipt }
          : { commandId, dispatch: { ...COMMAND_TARGET, ...receipt } };
      }),
    }),
  ],
  // These scenes seed browser-local commands with no corresponding stored records.
  [
    "POST",
    /^\/upstream\/dispatcher\/agentplane\.runner_gateway\.dispatcher\.SessionDispatcher\/ListSessionDispatches$/,
    (_match, _query, _signal, _body, binaryBody) => {
      if (binaryBody === undefined) throw new Error("ListSessionDispatches requires a binary protobuf request");
      const { sessionId } = fromBinary(ListSessionDispatchesRequestSchema, binaryBody);
      const dispatches = [...dispatchDetails.values()]
        .filter((row) => row.sessionId === sessionId && String(row.commandId).startsWith("4d396206-"))
        .reverse()
        .map((row) => {
          const { command: _original, ...summary } = row;
          return { ...COMMAND_TARGET, ...summary };
        });
      const page = fromJson(
        ListSessionDispatchesResponseSchema,
        {
          coverage: "COVERAGE_RETAINED_DISPATCH_ROWS",
          dispatches,
        },
        { ignoreUnknownFields: true }
      );
      return connectProtoResponse(toBinary(ListSessionDispatchesResponseSchema, page));
    },
  ],
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/dispatches\/(4d396206-[0-9a-f-]+)$/,
    (match) => ({ dispatch: { ...COMMAND_TARGET, ...dispatchDetails.get(match[1]) } }),
  ],
  [
    "GET",
    /^\/upstream\/app\/v1\/threads\/([^/]+)\/notice-acknowledgements$/,
    (match, query) => ({
      acknowledgements: (noticeAcknowledgements.get(match[1]) ?? []).filter(({ notice }) =>
        query.get("executionFailures") === "true"
          ? notice.outcomeCursor !== undefined
          : notice.receiptVersion !== undefined
      ),
    }),
  ],
  [
    "POST",
    /^\/upstream\/app\/v1\/threads\/([^/]+)\/notice-acknowledgements:batchGet$/,
    (match, _query, _signal, body) => {
      const { notices } = JSON.parse(body ?? "{}") as { notices: NoticeRevision[] };
      const acknowledgements = (noticeAcknowledgements.get(match[1]) ?? []).filter(({ notice }) =>
        notices.some(
          (item) =>
            item.commandId === notice.commandId &&
            item.receiptVersion === notice.receiptVersion &&
            item.outcomeCursor === notice.outcomeCursor
        )
      );
      return { acknowledgements };
    },
  ],
  [
    "POST",
    /^\/upstream\/app\/v1\/threads\/([^/]+)\/notice-acknowledgements$/,
    (match, _query, _signal, body) => {
      const { notice } = JSON.parse(body ?? "{}") as { notice: NoticeRevision };
      noticeAcknowledgements.set(match[1], [
        { notice, acknowledgedAt: ago(0) },
        ...(noticeAcknowledgements.get(match[1]) ?? []),
      ]);
      return {};
    },
  ],
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/dispatches:watch$/,
    (_match, query, signal) => {
      const worksetId = query.get("worksetSessionId");
      if (worksetId) {
        return ndjsonWatch(
          [{ workset: { sessionId: worksetId, ...dispatchWorksets.get(worksetId) }, resumeToken: "visual-workset" }],
          signal
        );
      }
      if (flags.has("dispatchWatchUnavailable")) {
        return Response.json({ error: { code: 14, message: "Dispatcher temporarily unavailable" } }, { status: 503 });
      }
      return ndjsonWatch(
        [
          ...query.getAll("filter.commandIds").map((commandId) => ({
            dispatch: dispatchDetails.get(commandId) ?? {
              commandId,
              sessionId: query.get("filter.sessionId"),
              ...COMMAND_TARGET,
              state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
              reason: queuedReasons.get(commandId) ?? "sandbox_resuming",
              updatedAt: ago(1_000),
            },
            resumeToken: `visual-dispatch-${commandId}`,
          })),
          { caughtUp: {}, resumeToken: "visual-dispatch-checkpoint" },
        ],
        signal
      );
    },
  ],
  [
    "POST",
    /^\/upstream\/history\/v1\/sessions\/([0-9a-f-]+)\/entities$/,
    (match, _query, _signal, body) => {
      if (body === undefined) throw new Error("ReadThreadEntities must use a JSON request body");
      const request = fromJson(ReadThreadEntitiesRequestSchema, JSON.parse(body) as JsonValue);
      if (request.window.case === "keys") {
        const ids = new Set(
          request.window.value.keys
            .filter(({ entityKind }) => entityKind === ThreadEntityKind.COMMAND)
            .map(({ entityId }) => entityId)
        );
        const entities = threadEntityRows(match[1])
          .filter((row) => row.entity_kind === "command" && ids.has(String(row.entity_id)))
          .map((row) => ({
            sessionId: match[1],
            projectionEpoch: CONVERSATION_EPOCH,
            entityId: row.entity_id,
            cursor: row.cursor,
            revisionCursor: row.revision_cursor,
            command: row.state,
          }));
        return Response.json({ ...threadScope(match[1]), entities });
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
          Response.json({ detail: "thread fold is temporarily unavailable" }, { status: 503 })
        : Response.json(threadScope(match[1]));
    },
  ],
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
  [
    "GET",
    /^\/upstream\/app\/v1\/threads\/([0-9a-f-]+)$/,
    (match) => {
      const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === match[1]);
      return thread === undefined
        ? Response.json({ detail: "thread not found" }, { status: 404 })
        : toJson(ThreadMetadataSchema, mapThread(thread).metadata);
    },
  ],
  [
    "POST",
    /^\/upstream\/app\/agentplane\.app\.AppService\/ListThreadMetadata$/,
    (_match, _query, _signal, _body, binaryBody) => {
      if (binaryBody === undefined) throw new Error("ListThreadMetadata requires a binary protobuf request");
      const request = fromBinary(ListThreadMetadataRequestSchema, binaryBody);
      const listed = THREADS_WITH_SANDBOXES.map(mapThread);
      const offset = Number(request.pageToken || "0");
      const limit = request.limit || 50;
      const threads = listed.slice(offset, offset + limit);
      return connectProtoResponse(
        toBinary(
          ListThreadMetadataResponseSchema,
          create(ListThreadMetadataResponseSchema, {
            threads: threads.map((thread) => thread.metadata),
            nextPageToken: offset + threads.length < listed.length ? String(offset + threads.length) : "",
          })
        )
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/history\/v1\/sessions\/([0-9a-f-]+)\/summary$/,
    (match) => {
      const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === match[1]);
      if (thread === undefined) return Response.json({ detail: "session not found" }, { status: 404 });
      return toJson(SessionSummarySchema, create(SessionSummarySchema, mapThread(thread).summary));
    },
  ],
  [
    "GET",
    /^\/upstream\/history\/v1\/sessions\/([0-9a-f-]+)\/observations$/,
    (_match, query) => historyObservationPage(query),
  ],
  [
    "GET",
    /^\/upstream\/history\/v1\/sessions\/([0-9a-f-]+)\/events$/,
    (_match, query) => {
      const after = BigInt(query.get("after_cursor") ?? "0");
      const limit = Number(query.get("limit") ?? "128");
      const entries = archive
        .filter(({ cursor }) => cursor > after)
        .slice(0, limit)
        .map((entry) => toJson(EventEntrySchema, entry));
      return { lastCursor: archive.at(-1)!.cursor.toString(), entries, settlements: [], removed: [] };
    },
  ],
  [
    "POST",
    /^\/upstream\/history\/v1\/sessions\/([0-9a-f-]+)\/entity-evidence$/,
    (_match, _query, _signal, body) => {
      const request = body === undefined ? {} : (JSON.parse(body) as { afterCursor?: string });
      return {
        observations: BigInt(request.afterCursor ?? "0") < 31n ? [{ observationCursor: "31", hasNative: true }] : [],
      };
    },
  ],
  [
    "POST",
    /^\/upstream\/history\/v1\/sessions\/([0-9a-f-]+)\/native-frames$/,
    (_match, _query, _signal, body) => {
      const request =
        body === undefined ? {} : (JSON.parse(body) as { observationCursor?: string; afterSequence?: string });
      return {
        frames:
          request.observationCursor === "31" && BigInt(request.afterSequence ?? "0") < 31n
            ? [{ sourceSequence: "31", entry: toJson(EventEntrySchema, stderrEntry) }]
            : [],
      };
    },
  ],
  // No runner here admits a command, so one the page delivers on load stays unadmitted.
  [
    "POST",
    /^\/upstream\/dispatcher\/v1\/sessions\/([0-9a-f-]+):(?:submitInput|changeModel|changeReasoningEffort|interruptTurn)$/,
    () => {
      if (flags.has("commandAdmissionTimedOut")) {
        return Response.json({ code: 4, message: "deadline exceeded" }, { status: 504 });
      }
      if (flags.has("commandSubmissionRefused")) {
        return Response.json({ code: 7, message: "Permission denied by Dispatcher" }, { status: 403 });
      }
      return UNANSWERED;
    },
  ]
);

const unrecordedSessions = new Map<string, Session>();
const sessionActivityOverrides = new Map<string, SessionActivity>();

function observedActivity(
  sessionId: string,
  options: { attached: boolean; activeTurnId?: string; setup?: string; harnessState?: string }
): SessionActivity {
  return fromJson(SessionActivitySchema, {
    recordedAt: toJson(TimestampSchema, timestampFromDate(new Date(ago(1_000)))),
    observed: {
      sessionId,
      activeTurnId: options.activeTurnId ?? "",
      pendingCommands: 0,
      environmentHosted: {
        setup: options.setup ?? "SETUP_STATE_SUCCEEDED",
        harness: { state: options.harnessState ?? (options.attached ? "STATE_ATTACHED" : "STATE_DETACHED") },
      },
    },
  });
}

function defaultSessionActivity(sessionId: string): SessionActivity {
  const override = sessionActivityOverrides.get(sessionId);
  if (override) return override;
  if (sessionId === SUSPENDED_THREAD) {
    return fromJson(SessionActivitySchema, {
      recordedAt: toJson(TimestampSchema, timestampFromDate(new Date(ago(1_000)))),
      environmentDown: { cause: "CAUSE_SUSPENDED" },
    });
  }
  if (sessionId === DELETED_SANDBOX_THREAD) {
    return fromJson(SessionActivitySchema, {
      recordedAt: toJson(TimestampSchema, timestampFromDate(new Date(ago(1_000)))),
      environmentDown: { cause: "CAUSE_DELETED" },
    });
  }
  if (sessionId === RUNNING_THREAD) return observedActivity(sessionId, { attached: true, activeTurnId: "t2" });
  if (sessionId === CODEX_ACTIVITY_HISTORY_IDLE_THREAD)
    return observedActivity(sessionId, { attached: true, activeTurnId: "dispatcher-turn" });
  if (sessionId === CODEX_ACTIVITY_HISTORY_RUNNING_THREAD) return observedActivity(sessionId, { attached: false });
  if (sessionId === CODEX_ACTIVITY_RESTARTING_THREAD) {
    return fromJson(SessionActivitySchema, {
      recordedAt: toJson(TimestampSchema, timestampFromDate(new Date(ago(1_000)))),
      unknown: { reason: "REASON_STREAM_LOST" },
    });
  }
  if (sessionId === IDLE_THREAD || sessionId === THREE_UNPROCESSED_THREAD || sessionId === ONE_UNPROCESSED_THREAD)
    return observedActivity(sessionId, { attached: true });
  if (sessionId === UNNAMED_STOPPED_THREAD || sessionId === DELIVERY_FAILED_THREAD || sessionId === ARCHIVED_THREAD)
    return observedActivity(sessionId, { attached: false });
  return fromJson(SessionActivitySchema, {
    recordedAt: toJson(TimestampSchema, timestampFromDate(new Date(ago(1_000)))),
    unknown: { reason: "REASON_NOT_YET_OBSERVED" },
  });
}

// Dispatcher creation and App/History recording have separate timestamps. Preserve the
// established fixture order with independent Session creation times.
const fixtureSessionCreatedAt = new Map(
  THREADS_WITH_SANDBOXES.map((thread, index) => [
    thread.metadata.threadId,
    timestampFromDate(new Date(ago((index + 1) * HOUR))),
  ])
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
      toJson(
        WatchSessionsResponseSchema,
        create(WatchSessionsResponseSchema, {
          frame: { case: "session", value: session },
          resumeToken: "test-inventory-token",
        })
      )
    ),
    toJson(
      WatchSessionsResponseSchema,
      create(WatchSessionsResponseSchema, {
        frame: { case: "caughtUp", value: {} },
        resumeToken: "test-inventory-token",
      })
    ),
  ];
}

function historicalInventoryFrames(): unknown[] {
  return [
    ...[...historicalThreads.values()].map((thread) =>
      toJson(
        WatchHistoricalThreadsResponseSchema,
        create(WatchHistoricalThreadsResponseSchema, {
          frame: { case: "thread", value: thread },
          resumeToken: "test-historical-snapshot",
        })
      )
    ),
    toJson(
      WatchHistoricalThreadsResponseSchema,
      create(WatchHistoricalThreadsResponseSchema, {
        frame: { case: "caughtUp", value: {} },
        resumeToken: "test-historical-caught-up",
      })
    ),
  ];
}

// The current WorkloadCredential record is independent of a Sandbox's configured Identity.
const RETAINED_IDENTITY_RECORDS = new Map<string, string>([["ready-sandbox", "sandbox-policy-identity"]]);

routes.unshift(
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/historicalThreads:watch$/,
    (_match, _query, signal) =>
      liveNdjsonWatch(
        "/upstream/dispatcher/v1/historicalThreads:watch",
        historicalInventoryFrames(),
        historicalInventoryFrames,
        signal
      ),
  ],
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/sessions:watch$/,
    (_match, _query, signal) =>
      liveNdjsonWatch(
        "/upstream/dispatcher/v1/sessions:watch",
        sessionInventoryFrames(),
        sessionInventoryFrames,
        signal,
        flags.has("threadStreamDropped")
      ),
  ],
  [
    "GET",
    /^\/upstream\/environments\/v1\/environment-uids\/([^/]+):identity-record$/,
    (match) => {
      const sandbox = SANDBOXES.find((item) => item.uid === decodeURIComponent(match[1]));
      if (!sandbox) return Response.json({ code: 5, message: "environment not found" }, { status: 404 });
      const identityName = RETAINED_IDENTITY_RECORDS.get(sandbox.name);
      const identity = identityName ? identities.find((item) => item.identity?.name === identityName)?.identity : null;
      return identity ? { identity: { name: identity.name, uid: identity.uid } } : {};
    },
  ],
  [
    "PATCH",
    /^\/upstream\/environments\/v1\/environment-uids\/([^/]+):identity$/,
    (match, _query, _signal, body) => {
      const sandbox = SANDBOXES.find((item) => item.uid === decodeURIComponent(match[1]));
      const request = body ? (JSON.parse(body) as { actingIdentityUid?: string }) : {};
      if (!sandbox) return Response.json({ code: 5, message: "environment not found" }, { status: 404 });
      if (sandbox.observedState?.stopStage !== "Stopped")
        return Response.json({ code: 9, message: "spec.identity changes only while nothing runs" }, { status: 400 });
      const identity = request.actingIdentityUid
        ? identities.find((item) => item.identity?.uid === request.actingIdentityUid)?.identity
        : undefined;
      if (request.actingIdentityUid && !identity)
        return Response.json({ code: 9, message: "Expected the exact test Identity" }, { status: 400 });
      if (identity?.name === "git-origin-identity") {
        sandbox.observedState.stopStage = "";
        publishStreams(`/upstream/environments/v1/environment-uids/${sandbox.uid}:watch`);
        return Response.json({ code: 9, message: "spec.identity changes only while nothing runs" }, { status: 400 });
      }
      if (identity?.name === "credential-referenced-identity")
        return Response.json(
          { code: 9, message: "environment identity is still named by Sessions: session-001" },
          { status: 400 }
        );
      sandbox.identityName = identity?.name || undefined;
      sandbox.identityUid = identity?.uid;
      publishStreams("/upstream/environments/v1/environments:watch");
      publishStreams(`/upstream/environments/v1/environment-uids/${sandbox.uid}:watch`);
      return {};
    },
  ]
);

const postedMessages: JsonValue[] = [];
// Fail each Notification watch once, then leave its retries unanswered until the outage ends.
const droppedNotificationStreams = new Set<string>();
routes.unshift(
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/sessions\/([^/]+)\/mailbox\/status:watch$/,
    (match, query, signal) => {
      const session = decodeURIComponent(match[1]!);
      if (mailboxStatusFixture(session) === undefined) return noMailbox();
      const unavailable = flags.has("notificationStatusUnavailable");
      const drop = unavailable || flags.has("notificationStreamDropped");
      const key = `${match[0]}?${query.toString()}`;
      if (!drop) droppedNotificationStreams.delete(key);
      else if (droppedNotificationStreams.has(key)) return UNANSWERED;
      else droppedNotificationStreams.add(key);
      return liveNdjsonWatch(
        match[0],
        unavailable ? [] : mailboxStatusFrames(session),
        () => mailboxStatusFrames(session),
        signal,
        drop
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/sessions\/([^/]+)\/mailbox\/entries:watch$/,
    (match, query, signal) => {
      const session = decodeURIComponent(match[1]!);
      if (mailboxStatusFixture(session) === undefined) return noMailbox();
      const unavailable = flags.has("notificationStatusUnavailable");
      const after = Number(query.get("after_cursor") ?? "0");
      return liveNdjsonWatch(
        match[0],
        unavailable ? [] : mailboxEntryFrames(session, after),
        () => mailboxEntryFrames(session, after),
        signal,
        unavailable
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/sessions\/([^/]+)$/,
    (match) => ({ session: { sessionId: match[1], status: { activity: { observed: { sessionId: match[1] } } } } }),
  ],
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/sessions\/([^/]+)\/subscriptions$/,
    () => ({
      subscriptions: flags.has("authoredThreads")
        ? [{ source: { threads: { threadId: "demo" } }, accepted: true }]
        : [],
    }),
  ],
  [
    "GET",
    /^\/upstream\/threads\/v1\/threads$/,
    () => ({ threads: [{ threadId: "demo", agent: { name: "public-coder" } }] }),
  ],
  [
    "GET",
    /^\/upstream\/threads\/v1\/threads\/demo$/,
    () => ({
      thread: { threadId: "demo", agent: { name: "public-coder" } },
      messages: [
        ...postedMessages,
        {
          messageId: "second",
          position: "2",
          revision: "1",
          agent: { name: "public-coder" },
          body: "The spike starts at the database restart. I’m checking the writers.",
        },
        { messageId: "first", position: "1", revision: "2", body: "Compare the last **two days** of WAL growth." },
      ],
    }),
  ],
  [
    "POST",
    /^\/upstream\/threads\/v1\/threads\/demo\/messages$/,
    (_match, _query, _signal, body) => {
      const { body: text } = JSON.parse(body ?? "{}") as { body: string };
      const position = String(postedMessages.length + 3);
      const message = { messageId: position, position, revision: "1", body: text };
      postedMessages.unshift(message);
      return { message };
    },
  ],
  [
    "GET",
    /^\/upstream\/threads\/v1\/threads\/demo\/messages\/first$/,
    () => ({ message: { messageId: "first", revision: "1", body: "Compare the last day of WAL growth." } }),
  ],
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/sessions\/([^/]+)\/subscriptions:watch$/,
    (match, query, signal) => {
      const frames = dispatcherSubscriptionFrames(decodeURIComponent(match[1]!));
      if (frames === undefined)
        return new Response('{"error":{"code":9,"message":"No mailbox"}}\n', {
          headers: { "Content-Type": "application/x-ndjson" },
        });
      // Every fixture row has a version, so a resumed watch has caught up.
      return ndjsonWatch(query.get("after_version") === "0" ? frames : [{ caughtUp: {} }], signal);
    },
  ],
  [
    "GET",
    /^\/environment-uids\/[^/]+\/console\/stream$/,
    (_match, _query, signal) => eventStream("output", btoa("guest console output\r\n"), signal),
  ]
);

routes.unshift([
  "GET",
  /^\/upstream\/environments\/v1\/environment-uids\/([^/]+):watch$/,
  (match, _query, signal) => {
    const frames = (): unknown[] => {
      const environment = SANDBOXES.find((item) => item.uid === decodeURIComponent(match[1]!));
      return environment ? [{ environment: toJson(EnvironmentDescriptorSchema, environment) }] : [];
    };
    return liveNdjsonWatch(match[0], frames(), frames, signal, flags.has("watchStale"));
  },
]);

routes.unshift([
  "GET",
  /^\/upstream\/environments\/v1\/environments:watch$/,
  (_match, _query, signal) => {
    const snapshot = [
      { snapshot: { environments: SANDBOXES.map((sandbox) => toJson(EnvironmentDescriptorSchema, sandbox)) } },
      { snapshotComplete: {} },
    ];
    let previous = new Set(SANDBOXES.map((sandbox) => sandbox.uid));
    const updates = (): unknown[] => {
      const current = new Set(SANDBOXES.map((sandbox) => sandbox.uid));
      const removals = Array.from(previous, (uid) => (current.has(uid) ? null : { removed: { uid } })).filter(
        (frame) => frame !== null
      );
      previous = current;
      return [...removals, ...SANDBOXES.map((sandbox) => ({ upsert: toJson(EnvironmentDescriptorSchema, sandbox) }))];
    };
    return liveNdjsonWatch(
      "/upstream/environments/v1/environments:watch",
      snapshot,
      updates,
      signal,
      flags.has("inventoryStreamDropped") || flags.has("watchStale")
    );
  },
]);

routes.unshift(
  [
    "DELETE",
    /^\/upstream\/environments\/v1\/environment-uids\/([^/]+)$/,
    (match) => {
      const sandbox = SANDBOXES.find((item) => item.uid === decodeURIComponent(match[1]!));
      if (!sandbox) return Response.json({ message: "Sandbox changed" }, { status: 409 });
      // The controller removes a Sandbox asynchronously; keep it in the watch until the test advances it.
      return {};
    },
  ],
  [
    "GET",
    /^\/upstream\/egress\/v1\/decisions:watch$/,
    (_match, query, signal) => {
      const identity = identities.find((item) => item.identity?.uid === query.get("filter.identityUid"))?.identity;
      if (!identity?.uid || query.get("filter.identityUid") !== identity.uid) {
        return Response.json({ code: 3, message: "Expected the exact test Identity" }, { status: 400 });
      }
      return window.matchMedia("(max-width: 600px)").matches
        ? Response.json({ code: 14, message: "the egress proxy did not answer: connection refused" }, { status: 503 })
        : ndjsonWatch(
            [
              toJson(
                WatchDecisionsResponseSchema,
                create(WatchDecisionsResponseSchema, {
                  frame: {
                    case: "snapshot",
                    value: { decisions: DECISIONS.map((decision) => ({ ...decision, identityUid: identity.uid })) },
                  },
                })
              ),
            ],
            signal
          );
    },
  ],
  [
    "GET",
    /^\/upstream\/egress\/v1\/credentials:watch$/,
    (_match, _query, signal) =>
      ndjsonWatch(
        [
          toJson(
            WatchCredentialsResponseSchema,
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
            })
          ),
          toJson(
            WatchCredentialsResponseSchema,
            create(WatchCredentialsResponseSchema, { frame: { case: "snapshotComplete", value: {} } })
          ),
        ],
        signal
      ),
  ],
  [
    "GET",
    /^\/upstream\/policy\/v1\/policy-bindings:watch$/,
    (_match, query, signal) => {
      const subject = { namespace: query.get("subject.namespace") ?? "", name: query.get("subject.name") ?? "" };
      const identityUid = query.get("identityUid");
      if (identityUid !== null && flags.has("identityBindingsUnavailable")) {
        return Response.json(
          { code: 14, message: "the Policy Service identity bindings watch is unavailable" },
          { status: 503 }
        );
      }
      const bindings =
        query.get("everyIdentity") === "true"
          ? identityBindings
          : identityUid !== null
            ? identityBindings.filter((item) => item.subjectIdentityUid === identityUid)
            : BINDINGS.map((item) => clone(PolicyBindingSchema, item)).map((item) => {
                item.subjectIdentityUid = "";
                item.spec!.subject = create(SubjectSchema, subject);
                return item;
              });
      return ndjsonWatch(
        [
          toJson(
            WatchPolicyBindingsResponseSchema,
            create(WatchPolicyBindingsResponseSchema, { frame: { case: "snapshot", value: { bindings } } })
          ),
          toJson(
            WatchPolicyBindingsResponseSchema,
            create(WatchPolicyBindingsResponseSchema, { frame: { case: "snapshotComplete", value: {} } })
          ),
        ],
        signal
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/policy\/v1\/identities:watch$/,
    (_match, _query, signal) => {
      if (flags.has("identityWatchUnavailable")) {
        return Response.json(
          { code: 14, message: "the Policy Service identity watch is unavailable" },
          { status: 503 }
        );
      }
      return ndjsonWatch(
        [
          toJson(
            WatchIdentitiesResponseSchema,
            create(WatchIdentitiesResponseSchema, { frame: { case: "snapshot", value: { identities } } })
          ),
          toJson(
            WatchIdentitiesResponseSchema,
            create(WatchIdentitiesResponseSchema, { frame: { case: "snapshotComplete", value: {} } })
          ),
        ],
        signal
      );
    },
  ],
  [
    "DELETE",
    /^\/upstream\/policy\/v1\/identity-uids\/([^/]+)$/,
    (match, query) => deleteIdentity(decodeURIComponent(match[1]!), query.get("validateOnly") === "true"),
  ],
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/sessions$/,
    () =>
      Response.json({ sessions: [...unrecordedSessions.values()].map((session) => toJson(SessionSchema, session)) }),
  ],
  [
    "GET",
    /^\/upstream\/policy\/v1\/policy-sets:watch$/,
    (_match, _query, signal) =>
      ndjsonWatch(
        [
          toJson(
            WatchPolicySetsResponseSchema,
            create(WatchPolicySetsResponseSchema, { frame: { case: "snapshot", value: { policySets: POLICY_SETS } } })
          ),
          toJson(
            WatchPolicySetsResponseSchema,
            create(WatchPolicySetsResponseSchema, { frame: { case: "snapshotComplete", value: {} } })
          ),
        ],
        signal
      ),
  ]
);

routes.unshift(
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-policy:watch$/,
    (_match, query, signal) =>
      ndjsonWatch(
        [
          toJson(
            WatchActionPolicyResponseSchema,
            actionPolicy(
              query.has("identityUid")
                ? {
                    name:
                      identities.find((item) => item.identity?.uid === query.get("identityUid"))?.identity?.name ?? "",
                    uid: query.get("identityUid") ?? "",
                  }
                : { namespace: query.get("subject.namespace") ?? "", name: query.get("subject.name") ?? "" }
            )
          ),
        ],
        signal
      ),
  ],
  [
    "POST",
    /^\/upstream\/app\/agentplane\.app\.AppService\/WatchThreadMetadata$/,
    (_match, _query, signal) => {
      const update = () =>
        toBinary(
          WatchThreadMetadataResponseSchema,
          create(WatchThreadMetadataResponseSchema, {
            changed: {},
            updatesConnected: !flags.has("threadDatabaseDisconnected"),
          })
        );
      return liveConnectWatch(
        "/upstream/app/agentplane.app.AppService/WatchThreadMetadata",
        update,
        signal,
        flags.has("threadStreamDropped")
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/history\/v1\/session-summaries:watch$/,
    (_match, query, signal) => {
      const wanted = new Set(query.getAll("selected.session_ids"));
      const fields = query.get("selected.field_mask")?.split(",") ?? [];
      const frames = () =>
        wanted.size
          ? [
              {
                snapshot: {
                  summaries: THREADS_WITH_SANDBOXES.map(mapThread)
                    .filter((thread) => wanted.has(thread.metadata.threadId))
                    .map((thread) =>
                      reduceToFields(
                        toJson(SessionSummarySchema, create(SessionSummarySchema, thread.summary)) as JsonObject,
                        fields
                      )
                    ),
                },
              },
            ]
          : [
              toJson(
                WatchSessionSummariesResponseSchema,
                create(WatchSessionSummariesResponseSchema, { observation: { case: "changed", value: {} } })
              ),
            ];
      return liveNdjsonWatch(
        "/upstream/history/v1/session-summaries:watch",
        frames(),
        frames,
        signal,
        flags.has("threadStreamDropped")
      );
    },
  ]
);

const camelCase = (name: string): string => name.replace(/_([a-z])/g, (_, letter: string) => letter.toUpperCase());

/** What History sends for a field set: the requested fields of the summary, plus its `sessionId`. An empty set sends it whole. */
function reduceToFields(summary: JsonObject, paths: readonly string[]): JsonObject {
  if (paths.length === 0) return summary;
  const reduced: JsonObject = { sessionId: summary.sessionId ?? null };
  for (const path of paths) {
    const keys = path.split(".").map(camelCase);
    let from: JsonValue | undefined = summary;
    let into = reduced;
    for (const [index, key] of keys.entries()) {
      if (typeof from !== "object" || from === null || Array.isArray(from) || !(key in from)) break;
      const value: JsonValue | undefined = from[key];
      if (value === undefined) break;
      if (index === keys.length - 1) {
        into[key] = value;
        break;
      }
      const existing = into[key];
      into =
        typeof existing === "object" && existing !== null && !Array.isArray(existing) ? existing : (into[key] = {});
      from = value;
    }
  }
  return reduced;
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
      createdAt: timestampFromDate(new Date(ago(0))),
    },
    {
      ...source.summary,
      sessionId,
      foldedThrough: 0n,
      lastEventAt: timestampFromDate(new Date(ago(0))),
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
  publishStreams("/upstream/app/agentplane.app.AppService/WatchThreadMetadata");
  unrecordedSessions.delete(sessionId);
  publishStreams("/upstream/dispatcher/v1/sessions:watch");
  publishStreams("/upstream/history/v1/session-summaries:watch");
}

/** Callable fixture builders, not a name-to-recipe dispatcher. Python owns their composition. */
const visualHarness = {
  dispatcherActivityHost(): void {
    addDispatcherActivityHost();
  },
  addSession(value: JsonValue): void {
    const session = fromJson(SessionSchema, value);
    unrecordedSessions.set(session.sessionId, session);
    publishStreams("/upstream/dispatcher/v1/sessions:watch");
  },
  mountApp(route: string): void {
    window.location.hash = route;
    mount(<App />);
  },
  asVmSandbox(name: string): void {
    const sandbox = SANDBOXES.find((candidate) => candidate.name === name);
    if (!sandbox?.kubernetesDiagnostics?.pod) throw new Error(`Sandbox ${name} has no running Pod fixture`);
    const pod = sandbox.kubernetesDiagnostics.pod;
    if (pod.status) {
      pod.status.containerStatuses = VM_APP_CONTAINERS.map(runningContainerStatus);
      pod.status.initContainerStatuses = VM_SIDECARS.map(runningContainerStatus);
    }
    sandbox.kubernetesDiagnostics.pod.ownerReferences = [
      create(OwnerReferenceSchema, {
        apiVersion: "kubevirt.io/v1",
        kind: "VirtualMachineInstance",
        name,
        uid: `${sandbox.uid}-vmi`,
        controller: true,
      }),
    ];
  },
  setRunningSandboxConditions(name: string): void {
    const diagnostics = SANDBOXES.find((sandbox) => sandbox.name === name)?.kubernetesDiagnostics;
    if (!diagnostics?.pod?.status) throw new Error("Expected running Pod");
    const conditions = [
      ["Running", "PodRunning", `Pod ${name} is running`, 240],
      ["WorkloadReady", "PodReady", `Pod ${name} is Ready`, 45],
      ["EnvironmentRuntimeConnected", "Connected", "The controller recently observed this incarnation", 45],
      ["Bootstrapped", "BootstrapSucceeded", "The bootstrap ran to success", 242],
      ["Ready", "Connected", "The controller recently observed this incarnation", 45],
    ] as const;
    diagnostics.recordStatus = {
      conditions: conditions.map(([type, reason, message, seconds]) => ({
        type,
        reason,
        message,
        status: "True",
        lastTransitionTime: ago(seconds * 1000),
      })),
    };
    diagnostics.pod.status.conditions = [
      "PodReadyToStartContainers",
      "Initialized",
      "Ready",
      "ContainersReady",
      "PodScheduled",
    ].map((type, index) => ({
      type,
      status: "True",
      lastTransitionTime: ago([245, 245, 46, 46, 255][index]! * 1000),
    }));
  },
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
  setSandboxPreset(sandboxName: string, preset: string): void {
    const sandbox = SANDBOXES.find((candidate) => candidate.name === sandboxName);
    if (!sandbox?.configuration) throw new Error(`Sandbox ${sandboxName} has no configuration fixture`);
    sandbox.configuration.preset = preset;
  },
  bindSandboxIdentity(sandboxName: string, identityName: string): void {
    const sandbox = SANDBOXES.find((candidate) => candidate.name === sandboxName);
    if (!sandbox) throw new Error(`Missing Sandbox fixture ${sandboxName}`);
    sandbox.identityName = identityName;
    sandbox.identityUid =
      identities.find((item) => item.identity?.name === identityName)?.identity?.uid ?? `identity-${identityName}`;
  },
  setThreadArchived(threadId: string, archived: boolean): void {
    const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === threadId);
    if (!thread) throw new Error(`Missing thread fixture ${threadId}`);
    thread.metadata.archived = archived;
    publishStreams("/upstream/dispatcher/v1/sessions:watch");
  },
  setHistoricalThread(threadId: string, archived: boolean): void {
    if (!THREADS_WITH_SANDBOXES.some((candidate) => candidate.metadata.threadId === threadId))
      throw new Error(`Missing thread fixture ${threadId}`);
    historicalSessionIds.add(threadId);
    historicalThreads.set(threadId, create(HistoricalThreadSchema, { sessionId: threadId, archived }));
    publishStreams("/upstream/dispatcher/v1/historicalThreads:watch");
    publishStreams("/upstream/dispatcher/v1/sessions:watch");
  },
  setRequiredEnvironment(threadId: string, deleted: boolean): void {
    requiredEnvironmentOverrides.set(
      threadId,
      deleted ? SessionStatus_RequiredEnvironment.DELETED : SessionStatus_RequiredEnvironment.AVAILABLE
    );
    publishStreams("/upstream/dispatcher/v1/sessions:watch");
  },
  setRetainedMailbox(sessionId: string, state: string, reason: string | null): void {
    // The archived Thread has two entries after acknowledgement. Only the first is covered by the notice.
    const entries = [
      mailboxEvent(740, "github", "delivery-740", { event: "pull_request", action: "opened" }),
      mailboxEvent(741, "github", "delivery-741", { event: "issue_comment", action: "created" }),
    ];
    const covered = entries[0].cursor;
    retainedMailboxes.set(sessionId, {
      entries,
      status: {
        mailbox: {
          sessionId,
          mailboxId: "retained-inbox",
          lastCursor: entries[1].cursor,
          acknowledged: "739",
          covered,
        },
        unacknowledgedCount: String(entries.length),
        unannouncedCount: "1",
        latestNotice: { throughCursor: covered, state, reason },
      },
    });
  },
  nameThread(threadId: string, name: string): void {
    const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === threadId);
    if (!thread) throw new Error(`Missing thread fixture ${threadId}`);
    thread.metadata.name = name;
    publishStreams("/upstream/app/agentplane.app.AppService/WatchThreadMetadata");
  },
  centralSamplerOnSandbox(threadId: string, sandboxName: string): void {
    const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === threadId);
    if (!thread) throw new Error(`Missing thread fixture ${threadId}`);
    const target = SANDBOXES.find((candidate) => candidate.name === sandboxName);
    if (!target) throw new Error(`Missing Sandbox fixture ${sandboxName}`);
    const spec = thread.summary.attached?.spec;
    if (!spec) throw new Error(`Thread fixture ${threadId} has no attached Session spec`);
    thread.summary.environmentName = target.name;
    thread.summary.environmentUid = target.uid;
    spec.placement = create(SessionPlacementSchema, {
      kind: {
        case: "centralSamplerV1",
        value: create(CentralSamplerV1PlacementSchema, {
          executorEnvironment: { name: target.name, uid: target.uid },
        }),
      },
    });
    spec.model = "harness-codex-model";
    sessionActivityOverrides.set(
      threadId,
      fromJson(SessionActivitySchema, {
        recordedAt: toJson(TimestampSchema, timestampFromDate(new Date(ago(1_000)))),
        observed: {
          sessionId: threadId,
          activeTurnId: "turn-visual",
          pendingCommands: 0,
          centralSamplerV1: { setup: "SETUP_STATE_NOT_REQUIRED" },
        },
      })
    );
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
  autosuspendCountdown,
  autosuspendBusy,
  autosuspendStarting,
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
    publishStreams("/upstream/dispatcher/v1/sessions:watch");
  },
  /** Sets `flag` and serves the open streams whose path ends in `pathSuffix` again. */
  publish(flag: Flag, pathSuffix: string): void {
    flags.add(flag);
    publishStreams(pathSuffix);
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
  longPendingAction(): void {
    ACTIONS[1]!.arguments = {
      host: "test-archive-host",
      user: "test-user",
      timeout_seconds: 60,
      command: Array.from({ length: 55 }, (_, index) => `echo review-step-${index + 1}`).join("\n"),
    };
  },
  hiddenCodepoints(): void {
    ACTIONS[1]!.arguments = {
      host: "test-archive-host",
      user: "test-user",
      timeout_seconds: 60,
      command: 'printf "review \u202Ereversed\u202C zero\u200Bwidth control\u001B"',
    };
    const result = {
      ...SSH_EXEC_RESULT,
      stdout: "review result: visible start \u202Ereversed\u202C, joined\u200Bword, and control\u001Bmarker",
      stderr: "stderr contains a zero-width\u200B separator and U+202E bidi override\u202C\n",
    };
    ACTIONS[2]!.execution!.result = fromJson(ValueSchema, {
      _meta: { "io.modelcontextprotocol/serverInfo": { name: "ssh-mcp", version: "4.0.3" } },
      content: [{ type: "text", text: JSON.stringify(result) }],
      structuredContent: result,
      isError: false,
    });
  },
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
      observedActivity(IDLE_THREAD, { attached: false, setup: "SETUP_STATE_RUNNING", harnessState: "STATE_STARTING" })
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
  outstandingCommandConversation,
  completedRollout(): void {
    serveRollout("Completed diagnostic run", rollout);
  },
  reportedRollout(): void {
    serveRollout("Reported thread excerpt", reportedRollout);
  },
};
Object.assign(window, { agentplaneVisual: visualHarness });
