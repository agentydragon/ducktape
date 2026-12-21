import "./switch_probe";
import { rpcRoute, routes, UNANSWERED } from "./fetch_mock";
import { ThreadService } from "../../../thread_service/api/threads/threads_pb";
import { WebPushService } from "../../../action_service/api/web_push/web_push_service_pb";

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
  SessionDispatcher,
  DeliveryState,
  MailboxNoticeWait,
  DeliveryStateSchema,
  type MailboxStatusSchema,
  type MailboxSubscriptionSchema,
  MailboxEntrySchema,
  DispatchSchema,
  DispatchWorksetSchema,
  ListSessionDispatchesResponse_Coverage,
  SessionActivitySchema,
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
  liveRpcWatch,
  rpcWatch,
  publishStreams,
} from "./network";
import {
  ActionService,
  ActionGroupSchema,
  ActionSchema,
  ActionIdentitySchema,
  ActionRequestSchema,
  ExecutionProfileSchema,
  ListActionRequestHistoryResponseSchema,
  ActionState,
  PolicyDecision_ReasonCode,
  PolicyKind,
  PolicySource,
  ExecutionState,
  InputSchemaValidationStatus,
  InputSchemaValidationReason,
  McpLifecycle,
  McpHealthSchema,
  McpUnavailableReason,
  Verdict,
  type ActionGroup,
  type ActionRequest,
} from "../../../action_service/api/contracts/action_service_pb";
import { ExecutorKind } from "../../../action_service/api/contracts/executor_kind_pb";
import { ExecutionProfileMode } from "../../../action_service/api/contracts/execution_profile_mode_pb";
import {
  OperatorActionService,
  McpLinkageStatus,
  McpRefreshAction,
  McpServerLinkageSchema,
  type McpServerLinkage,
} from "../../../action_service/api/contracts/operator_action_service_pb";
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
import {
  type Timestamp,
  DurationSchema,
  TimestampSchema,
  ValueSchema,
  timestampFromDate,
  timestampFromMs,
} from "@bufbuild/protobuf/wkt";
import { SubjectSchema } from "../../../policy/api/v1alpha1/policy_types_pb";
import {
  IdentitySchema as PrincipalIdentitySchema,
  ServiceAccountIdentitySchema,
  ServiceAccountSchema,
} from "../../../proto/identity_pb";
import {
  ConnectionService,
  ConnectionSchema,
  GrantSchema,
  GrantStatus,
  ListConnectionIdentitiesResponseSchema,
  type Connection,
} from "../../../mcp_edge/api/connection/connection_service_pb";
import { OwnerReferenceSchema } from "../../../proto/kubernetes_pb";
import {
  EnvironmentService,
  RuntimeAdmission,
  ListVolumesResponseSchema,
  VolumeSchema,
  EnvironmentPhase,
  EnvironmentDescriptorSchema,
  GetEnvironmentResourcesResponseSchema,
  EnvironmentResourceWarning_Reason,
  ResourceStatus,
  BatchGetEnvironmentResourceSummariesResponseSchema,
  type EnvironmentDescriptor,
  type GetEnvironmentResourcesResponse,
} from "../../../environments/v1/environment_service_pb";

import { TEST_REASONING_EFFORTS } from "../sessions/testing/model_catalog";
import { acknowledgedQuiescingLifecycleFixture, runtimeDiagnosticsFixture } from "./runtime_diagnostics";
import "@mantine/core/styles.css";
import { Paper } from "@mantine/core";
import { HashRouter } from "react-router";

import {
  enumFromJson,
  clone,
  create,
  fromJson,
  toJson,
  type JsonObject,
  type JsonValue,
  type MessageInitShape,
} from "@bufbuild/protobuf";

import App from "../shell/app";
import { Code, ConnectError } from "@connectrpc/connect";
import { PERSONAL_IDENTITY_UID, sampleConnection } from "../connections/testing/fixture";

import { type ThreadView, dispatchFromJson } from "../sessions/client";
import {
  AppService,
  JournalStore,
  SystemComponentState,
  type CommandNoticeRevision,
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
  CentralSamplerV1PlacementSchema,
  Harness,
  HarnessState,
  ProcessState,
  SessionPlacementSchema,
  SessionSpecSchema,
  SetupState,
} from "../../../proto/session_pb";
import {
  HistoryService,
  ReadThreadEntitiesResponseSchema,
  ThreadCommandOutcome,
  ThreadEntityKind,
  ThreadEntitySchema,
  FeedStatus,
  SessionSummarySchema,
  WatchSessionSummariesResponseSchema,
} from "../../../history_service/api/history/history_service_pb";
import {
  actionIntegrationSummaryRoutes,
  actionPreview,
  COMPACT_POD_ACTION,
  SSH_COMPLETED_ACTION,
  SSH_EXEC_RESULT,
  SSH_PENDING_ACTION,
} from "../actions/testing/visual_fixtures";
import { SourceFailureKind, type SubscriptionSchema } from "../../../notifications/api/notifications_pb";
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
import { LocalCommands } from "../sessions/local_commands";
import { rememberRowHeight } from "../../../../util/frontend/transcript/history_sizes";
import { streamRegistry } from "../transport/stream_status";
import rollout from "./realistic_rollout.json";
import reportedRollout from "./reported_rollout.json";

const COMMAND_TARGET = { environmentUid: "0f9c1d2e-0000-4000-8000-00000000a1b2" };

// Each test owns its local-command fixtures.
localStorage.clear();

function timestampAgo(ms: number): Timestamp {
  return timestampFromDate(new Date(NOW - ms));
}

type MailboxStatusInit = MessageInitShape<typeof MailboxStatusSchema>;
const retainedMailboxes = new Map<string, { status: MailboxStatusInit; entries: ReturnType<typeof mailboxEvent>[] }>();
const requiredEnvironmentOverrides = new Map<string, SessionStatus_RequiredEnvironment>();
const historicalThreads = new Map<string, HistoricalThread>();
const historicalSessionIds = new Set<string>();

// The Dispatcher's mailbox status for each thread that shows a badge, as `WatchMailboxStatus` frames: the same
// notice states the Notification Service fixtures below describe.
function mailboxStatusFixture(session: string): MailboxStatusInit | undefined {
  const extra = flags.has("notificationExtraEntry") && session === IDLE_THREAD;
  const admitted = { throughCursor: 7n, state: DeliveryState.RUNNER_ADMITTED };
  const mailbox = (cursors: { last: number; acknowledged?: number; covered?: number }) => ({
    sessionId: session,
    mailboxId: `mailbox-${session}`,
    lastCursor: BigInt(cursors.last),
    acknowledged: BigInt(cursors.acknowledged ?? 0),
    covered: BigInt(cursors.covered ?? 0),
  });
  const statusBySession: Record<string, MailboxStatusInit> = {
    [IDLE_THREAD]: {
      mailbox: mailbox({ last: extra ? 10 : 9, acknowledged: 4, covered: 7 }),
      unannouncedCount: extra ? 3n : 2n,
      unacknowledgedCount: extra ? 6n : 5n,
      latestNotice: admitted,
      noticeDueAt: timestampAgo(-5000),
      wait: MailboxNoticeWait.DEBOUNCE,
    },
    [UNNAMED_STOPPED_THREAD]: {
      mailbox: mailbox({ last: 3, acknowledged: 1, covered: 1 }),
      unannouncedCount: 2n,
      unacknowledgedCount: 2n,
      noticeDueAt: timestampAgo(-60000),
      wait: MailboxNoticeWait.DEBOUNCE,
    },
    [RUNNING_THREAD]: {
      mailbox: mailbox({ last: 2, covered: 2 }),
      unacknowledgedCount: 2n,
      latestNotice: { throughCursor: 2n, state: DeliveryState.FAILED, reason: "runner unavailable" },
    },
    [THREE_UNPROCESSED_THREAD]: {
      mailbox: mailbox({ last: 3 }),
      unannouncedCount: 2n,
      unacknowledgedCount: 3n,
      latestNotice: admitted,
    },
    [ONE_UNPROCESSED_THREAD]: {
      mailbox: mailbox({ last: 1, covered: 1 }),
      unacknowledgedCount: 1n,
      latestNotice: admitted,
    },
    [DELIVERY_FAILED_THREAD]: {
      mailbox: mailbox({ last: 1 }),
      unannouncedCount: 1n,
      unacknowledgedCount: 1n,
      latestNotice: { throughCursor: 1n, state: DeliveryState.FAILED, reason: "runner unreachable" },
    },
  };
  return retainedMailboxes.get(session)?.status ?? statusBySession[session];
}

function fail(code: Code, message: string): never {
  throw new ConnectError(message, code);
}

function mailboxStatusFrames(session: string) {
  return [
    create(SessionDispatcher.method.watchMailboxStatus.output, {
      frame: { case: "status", value: mailboxStatusFixture(session)! },
    }),
  ];
}

/** What the Dispatcher answers for a Session with no mailbox: the watch fails before its first frame. */
function noMailbox(): never {
  return fail(Code.FailedPrecondition, "session has no mailbox");
}

// The stored content of a mailbox entry is opaque bytes; the page prints it as text.
const mailboxEvent = (cursor: number, provider: string, sourceEventKey: string, payload: object) =>
  create(MailboxEntrySchema, {
    cursor: BigInt(cursor),
    createdAt: timestampAgo(0),
    content: {
      case: "event",
      value: { provider, sourceEventKey, payload: new TextEncoder().encode(JSON.stringify(payload)) },
    },
  });

// The Dispatcher's entries for the threads with notifications, as `WatchMailbox` frames after `afterCursor`.
function mailboxEntryFrames(session: string, afterCursor: bigint) {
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
      .filter((entry) => entry.cursor > afterCursor)
      .map((entry) => ({ frame: { case: "entry" as const, value: entry } })),
    { frame: { case: "caughtUp" as const, value: {} } },
  ];
}

// Each fake watch emits the actual generated resource and watch messages.
function pullRequest(number: number) {
  return { subject: { case: "pullRequest" as const, value: { number } } };
}

function githubSource(repository: string, number: number) {
  return { provider: { case: "github" as const, value: { repository, subject: pullRequest(number) } } };
}

function subscriptionExamples() {
  const githubSubscription = (
    id: string,
    repository: string,
    number: number,
    kind?: SourceFailureKind,
    cancelled = false
  ) => ({
    id,
    source: githubSource(repository, number),
    cancelled,
    expiresAt: timestampAgo(cancelled ? HOUR : -HOUR),
    lastSuccessAt: timestampAgo(60000),
    github: {
      access: [
        {
          appId: 42n,
          installationId: 11n,
          repositoryId: 102n,
          lastSuccessAt: timestampAgo(60000),
          ...(kind
            ? {
                errorKind: kind,
                error:
                  kind === SourceFailureKind.RATE_LIMITED
                    ? "GitHub rate limited (HTTP 429)"
                    : "GitHub App access unavailable (HTTP 403)",
                errorSince: timestampAgo(30000),
                errorObservedAt: timestampAgo(10000),
                retryAt: timestampAgo(-60000),
              }
            : {}),
        },
      ],
      subject: { repositoryId: 102n, subject: pullRequest(number), lastSuccessAt: timestampAgo(60000) },
      ...(number === 2
        ? {
            issueComments: {
              errorKind: SourceFailureKind.ACCESS_DENIED,
              error: "Conversation comments denied (HTTP 403)",
              errorSince: timestampAgo(30000),
              errorObservedAt: timestampAgo(10000),
              retryAt: timestampAgo(-60000),
            },
            reviewComments: { lastSuccessAt: timestampAgo(60000) },
          }
        : {}),
    },
  });
  return [
    {
      id: "subscription-one",
      source: { provider: { case: "actions" as const, value: { requestId: ACTION_REQUEST_ID } } },
      expiresAt: timestampAgo(-HOUR),
      lastSuccessAt: timestampAgo(60000),
      nextSourceCheckAt: timestampAgo(-30000),
    },
    githubSubscription("subscription-two", "test-owner/test-repository", 42, undefined, true),
    githubSubscription("subscription-failure-1", "owner/repo", 1, SourceFailureKind.RATE_LIMITED),
    githubSubscription("subscription-failure-2", "owner/repo", 2, SourceFailureKind.ACCESS_DENIED),
  ];
}

function dispatcherSubscriptionFrames(
  session: string
): MessageInitShape<typeof SessionDispatcher.method.watchSubscriptions.output>[] | undefined {
  if (session !== IDLE_THREAD) return undefined;
  const watch = (
    version: number,
    state: string,
    fields: Omit<MessageInitShape<typeof MailboxSubscriptionSchema>, "$typeName" | "$unknown">
  ) => ({
    frame: {
      case: "upsert" as const,
      value: {
        subscriptionId: `00000000-0000-4000-8000-00000000000${version}`,
        sessionId: session,
        source: githubSource(`test-owner/dispatcher-${state}`, version),
        version: BigInt(version),
        expiresAt: timestampAgo(-2 * HOUR),
        ...fields,
      },
    },
  });
  const examples = subscriptionExamples();
  return [
    watch(1, "accepted", { accepted: true, decisionCursor: 3n }),
    watch(2, "pending", {}),
    watch(3, "rejected", { accepted: false, decisionCursor: 4n }),
    watch(4, "expired", { accepted: true, decisionCursor: 5n, expiresAt: timestampAgo(HOUR) }),
    watch(5, "cancelled", { accepted: true, decisionCursor: 6n, cancelled: true }),
    ...examples.map((row, index) =>
      watch(index + 6, "example", {
        subscriptionId: row.id,
        source: row.source,
        expiresAt: row.expiresAt,
        cancelled: "cancelled" in row && row.cancelled,
        accepted: true,
      })
    ),
    { frame: { case: "providerStatus" as const, value: { subscriptions: [acceptedStatus(), ...examples] } } },
    { frame: { case: "caughtUp" as const, value: {} } },
  ];
}

// The provider's status for the requested Dispatcher subscriptions: the accepted watch has a GitHub access error; the
// provider has not picked up the pending one, so it is absent.
function acceptedStatus(): MessageInitShape<typeof SubscriptionSchema> {
  return {
    id: "00000000-0000-4000-8000-000000000001",
    source: githubSource("test-owner/dispatcher-accepted", 1),
    lastSuccessAt: timestampAgo(20 * 60000),
    nextSourceCheckAt: timestampAgo(-60000),
    errorKind: SourceFailureKind.ACCESS_DENIED,
    error: "GitHub App access unavailable (HTTP 403)",
    errorSince: timestampAgo(10 * 60000),
    errorObservedAt: timestampAgo(30000),
    github: {
      access: [
        {
          appId: 42n,
          installationId: 12n,
          repositoryId: 201n,
          lastSuccessAt: timestampAgo(20 * 60000),
          errorKind: SourceFailureKind.ACCESS_DENIED,
          error: "GitHub App access unavailable (HTTP 403)",
          errorSince: timestampAgo(10 * 60000),
          errorObservedAt: timestampAgo(30000),
          retryAt: timestampAgo(-60000),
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
  create(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000001",
    action: { group: "everything", name: "echo" },
    arguments: { repository: "test-owner/test-repository", token: "test-token" },
    title: "echo the test repository handle back",
    description: "Confirms the fixture connection still reaches the echo Action before the demo run.",
    idempotencyKey: "visual-pending",
    callerIdentity: { name: "visual-test-identity", uid: "visual-test-identity-uid" },
    state: ActionState.DECISION_PENDING,
    version: 1n,
    createdAt: timestampFromMs(NOW - 3 * 60_000),
    updatedAt: timestampFromMs(NOW - 3 * 60_000),
  }),
  SSH_PENDING_ACTION,
  SSH_COMPLETED_ACTION,
  create(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000002",
    // An MCP group in MCP_GROUPS below, so its stored result is the tool's whole CallToolResult.
    action: { group: "example_docs", name: "render_diagram" },
    arguments: { path: "docs/test-diagram.mmd" },
    title: "render the test diagram",
    idempotencyKey: "visual-completed",
    caller: { namespace: "test-agentplane", name: "test-workload" },
    state: ActionState.SUCCEEDED,
    version: 4n,
    createdAt: timestampFromMs(NOW - 40 * 60_000),
    updatedAt: timestampFromMs(NOW - 39 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000002",
      verdict: Verdict.ALLOW,
      decider: {
        case: "operator",
        value: {
          operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
        },
      },
      idempotencyKey: "visual-allow",
      decidedAt: timestampFromMs(NOW - 39 * 60_000),
    },
    execution: {
      id: "72000000-0000-4000-8000-000000000002",
      state: ExecutionState.SUCCEEDED,
      result: fromJson(ValueSchema, {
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
      }),
      createdAt: timestampFromMs(NOW - 39 * 60_000),
      startedAt: timestampFromMs(NOW - (39 * 60_000 - 500)),
      completedAt: timestampFromMs(NOW - (39 * 60_000 - 900)),
    },
  }),
  create(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000003",
    action: { group: "everything", name: "echo" },
    arguments: { repository: "test-owner/other-repository" },
    title: "echo a repository outside the binding",
    description: "Reads test-owner/other-repository, which this workload has no binding for.",
    idempotencyKey: "visual-denied",
    caller: { namespace: "agentplane-visual", name: "test-coder" },
    state: ActionState.DENIED,
    version: 2n,
    createdAt: timestampFromMs(NOW - 80 * 60_000),
    updatedAt: timestampFromMs(NOW - 79 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000003",
      verdict: Verdict.DENY,
      decider: {
        case: "operator",
        value: {
          operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
          decisionNote: "Out of scope for this workload's binding.",
        },
      },
      idempotencyKey: "visual-deny",
      decidedAt: timestampFromMs(NOW - 79 * 60_000),
    },
  }),
  create(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000004",
    action: { group: "github", name: "search_code" },
    presentationContract: "github.search_code",
    arguments: { repository: "test-owner/test-repository", query: "auto_allow" },
    title: "search test-repository for auto_allow",
    idempotencyKey: "visual-auto-approved",
    caller: { namespace: "agentplane-visual", name: "ready-sandbox" },
    state: ActionState.SUCCEEDED,
    version: 3n,
    createdAt: timestampFromMs(NOW - 15 * 60_000),
    updatedAt: timestampFromMs(NOW - 14 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000004",
      verdict: Verdict.ALLOW,
      decider: {
        case: "policy",
        value: {
          reasonCode: PolicyDecision_ReasonCode.AUTO_APPROVE,
          evidence: {
            bindings: [
              { namespace: "agentplane-visual", name: "ready-sandbox-github-public", resourceVersion: "12345" },
            ],
            policySets: [{ namespace: "agentplane-visual", name: "fixture_auto_allow", generation: 1n }],
            matched: {
              namespace: "agentplane-visual",
              policySet: "fixture_auto_allow",
              source: PolicySource.RULES,
              index: 0,
              type: PolicyKind.EXACT_ACTIONS,
            },
          },
        },
      },
      idempotencyKey: "visual-policy-allow",
      decidedAt: timestampFromMs(NOW - 14 * 60_000),
    },
    execution: {
      id: "72000000-0000-4000-8000-000000000004",
      state: ExecutionState.SUCCEEDED,
      result: fromJson(ValueSchema, { matches: 3 }),
      createdAt: timestampFromMs(NOW - 14 * 60_000),
      startedAt: timestampFromMs(NOW - (14 * 60_000 - 500)),
      completedAt: timestampFromMs(NOW - (14 * 60_000 - 900)),
    },
  }),
  create(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000005",
    // A tool's error answer: the Action succeeded, and the CallToolResult says the tool failed.
    action: { group: "example_notes", name: "get_note" },
    arguments: { note_id: "test-missing-note" },
    title: "read the missing test note",
    idempotencyKey: "visual-tool-error",
    caller: { namespace: "agentplane-visual", name: "ready-sandbox" },
    state: ActionState.SUCCEEDED,
    version: 4n,
    createdAt: timestampFromMs(NOW - 10 * 60_000),
    updatedAt: timestampFromMs(NOW - 9 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000005",
      verdict: Verdict.ALLOW,
      decider: {
        case: "operator",
        value: {
          operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
        },
      },
      idempotencyKey: "visual-allow-tool-error",
      decidedAt: timestampFromMs(NOW - 9 * 60_000),
    },
    execution: {
      id: "72000000-0000-4000-8000-000000000005",
      state: ExecutionState.SUCCEEDED,
      result: fromJson(ValueSchema, {
        content: [{ type: "text", text: "No note has the id test-missing-note." }],
        isError: true,
      }),
      createdAt: timestampFromMs(NOW - 9 * 60_000),
      startedAt: timestampFromMs(NOW - (9 * 60_000 - 500)),
      completedAt: timestampFromMs(NOW - (9 * 60_000 - 900)),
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

const GMAIL_DRAFT_ACTION: ActionRequest = create(ActionRequestSchema, {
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
  state: ActionState.SUCCEEDED,
  version: 4n,
  createdAt: timestampFromMs(NOW - 7 * 60_000),
  updatedAt: timestampFromMs(NOW - 6 * 60_000),
  decision: {
    id: "71000000-0000-4000-8000-000000000010",
    verdict: Verdict.ALLOW,
    decider: {
      case: "operator",
      value: {
        operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
      },
    },
    idempotencyKey: "visual-allow-gmail-draft",
    decidedAt: timestampFromMs(NOW - 6 * 60_000),
  },
  execution: {
    id: "72000000-0000-4000-8000-000000000010",
    state: ExecutionState.SUCCEEDED,
    result: fromJson(ValueSchema, {
      content: [],
      structuredContent: {
        id: "draft-release-123",
        message: { payload: { headers: [{ name: "Subject", value: "Release notes" }] } },
      },
      isError: false,
    }),
    createdAt: timestampFromMs(NOW - 6 * 60_000),
    startedAt: timestampFromMs(NOW - (6 * 60_000 - 500)),
    completedAt: timestampFromMs(NOW - (6 * 60_000 - 1_500)),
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

function threadScope(threadId: string) {
  const through = threadEntityRows(threadId).find((row) => row.entity_kind === "view_state")?.revision_cursor ?? "0";
  return create(ReadThreadEntitiesResponseSchema, {
    projectionEpoch: CONVERSATION_EPOCH,
    throughCursor: BigInt(String(through)),
  });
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

const noticeAcknowledgements = new Map<string, Array<{ notice: CommandNoticeRevision; acknowledgedAt: Timestamp }>>();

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
      retryAt: timestampFromMs(NOW + 4 * 60_000),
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
  lastDiscoveryAt: Timestamp | undefined;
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
          lastDiscoveryAt: failure.lastDiscoveryAt,
          retryAt: timestampFromMs(NOW + 20_000),
          failures: failure.failures,
        })
      : create(McpHealthSchema, {
          state: McpLifecycle.AVAILABLE,
          lastDiscoveryAt: timestampFromMs(NOW - 60_000),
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
    lastDiscoveryAt: timestampFromMs(NOW - 3 * HOUR),
    failures: 12,
  }),
  mcpGroup("example_calendar", LINKED, {
    reason: McpUnavailableReason.LINKAGE_UNAVAILABLE,
    detail: "refreshing the token failed in a way retrying cannot fix; link the account again",
    lastDiscoveryAt: timestampFromMs(NOW - HOUR),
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
            retryAt: timestampFromMs(NOW + 20_000),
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
      measuredAt: timestampFromMs(NOW - 60000),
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
        checkedAt: timestampFromMs(NOW - 4000),
      },
      {
        name: "History Service",
        journalStore: JournalStore.HISTORY,
        state: SystemComponentState.DOWN,
        detail: "UNAVAILABLE: connection refused",
        checkedAt: timestampFromMs(NOW - 4000),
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
      [{ frame: { case: "snapshot" as const, value: { actionRequests: [...pendingActions()] } } }, snapshotComplete],
      () => pendingActions().map((value) => ({ frame: { case: "upsert" as const, value } })),
      signal
    );
  }),
  rpcRoute("actions", ActionService.method.watchActionGroups, (_input, signal) => {
    return liveRpcWatch(
      ActionService.method.watchActionGroups,
      [{ frame: { case: "snapshot" as const, value: { actionGroups: [...actionGroups()] } } }, snapshotComplete],
      () => actionGroups().map((value) => ({ frame: { case: "upsert" as const, value } })),
      signal
    );
  }),
  rpcRoute("actions", OperatorActionService.method.watchMcpServers, (_input, signal) => {
    return liveRpcWatch(
      OperatorActionService.method.watchMcpServers,
      [{ frame: { case: "snapshot" as const, value: { linkages: [...mcpLinkages()] } } }, snapshotComplete],
      () =>
        mcpLinkages()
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
                    createdAt: timestampFromMs(NOW - 0),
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
    expiresAt: timestampFromDate(new Date(NOW + 10 * 60_000)),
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
      const receipt = { ...detail, receiptVersion: String(detail.receiptVersion ?? "1") };
      const legacy = commandId === LEGACY_DISPATCH_WITH_LONG_REASON;
      const value = fromJson(DispatchSchema, (legacy ? receipt : { ...COMMAND_TARGET, ...receipt }) as JsonObject, {
        ignoreUnknownFields: true,
      });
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
        return fromJson(DispatchSchema, { ...COMMAND_TARGET, ...summary } as JsonObject, { ignoreUnknownFields: true });
      });
    return { coverage: ListSessionDispatchesResponse_Coverage.RETAINED_DISPATCH_ROWS, dispatches };
  }),
  rpcRoute("dispatcher", SessionDispatcher.method.getDispatch, (input) => ({
    dispatch: fromJson(DispatchSchema, { ...COMMAND_TARGET, ...dispatchDetails.get(input.commandId) } as JsonObject, {
      ignoreUnknownFields: true,
    }),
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
      { notice: input.notice, acknowledgedAt: timestampFromDate(new Date(NOW)) },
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
              value: fromJson(DispatchWorksetSchema, {
                sessionId: worksetId,
                ...dispatchWorksets.get(worksetId),
              } as JsonObject),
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
            value: fromJson(
              DispatchSchema,
              (dispatchDetails.get(commandId) ?? {
                commandId,
                sessionId: input.filter?.scope.case === "sessionId" ? input.filter.scope.value : undefined,
                ...COMMAND_TARGET,
                state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
                reason: queuedReasons.get(commandId) ?? "sandbox_resuming",
                updatedAt: ago(1_000),
              }) as JsonObject,
              { ignoreUnknownFields: true }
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
          fromJson(
            ThreadEntitySchema,
            {
              sessionId: input.sessionId,
              projectionEpoch: CONVERSATION_EPOCH,
              entityId: row.entity_id,
              cursor: row.cursor,
              revisionCursor: row.revision_cursor,
              command: row.state,
            } as JsonObject,
            { ignoreUnknownFields: true }
          )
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
const RETAINED_IDENTITY_RECORDS = new Map<string, string>([["ready-sandbox", "sandbox-policy-identity"]]);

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
    if (mailboxStatusFixture(session) === undefined) return noMailbox();
    const unavailable = flags.has("notificationStatusUnavailable");
    const drop = unavailable || flags.has("notificationStreamDropped");
    const key = session;
    if (!drop) droppedNotificationStreams.delete(key);
    else if (droppedNotificationStreams.has(key)) return UNANSWERED;
    else droppedNotificationStreams.add(key);
    return liveRpcWatch(
      SessionDispatcher.method.watchMailboxStatus,
      unavailable ? [] : mailboxStatusFrames(session),
      () => mailboxStatusFrames(session),
      signal,
      drop
    );
  }),
  rpcRoute("dispatcher", SessionDispatcher.method.watchMailbox, (input, signal) => {
    const session = input.sessionId;
    if (mailboxStatusFixture(session) === undefined) return noMailbox();
    const unavailable = flags.has("notificationStatusUnavailable");
    const after = input.afterCursor;
    return liveRpcWatch(
      SessionDispatcher.method.watchMailbox,
      unavailable ? [] : mailboxEntryFrames(session, after),
      () => mailboxEntryFrames(session, after),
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
            fromJson(WatchSessionSummariesResponseSchema, {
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
          acknowledged: 739n,
          covered,
        },
        unacknowledgedCount: BigInt(entries.length),
        unannouncedCount: 1n,
        latestNotice: {
          throughCursor: covered,
          state: enumFromJson(DeliveryStateSchema, state),
          reason: reason ?? undefined,
        },
      },
    });
  },
  nameThread(threadId: string, name: string): void {
    const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === threadId);
    if (!thread) throw new Error(`Missing thread fixture ${threadId}`);
    thread.metadata.name = name;
    publishStreams(AppService.method.watchThreadMetadata);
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
