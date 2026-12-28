import { create, fromJson, type JsonValue } from "@bufbuild/protobuf";
import { HOUR, timestampAgo } from "./clock";
import { liveRpcWatch, publishStreams } from "./network";
import { rpcRoute, type Route } from "./fetch_mock";
import { requiredThread, threadById, THREADS, THREADS_WITH_SANDBOXES } from "./threads";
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
import { threadFixture, threadView } from "./thread_fixture";
import { type SessionListItem } from "../sessions/inventory";
import { AppService } from "../../app/api/app_service_pb";
import { FeedStatus, HistoryService } from "../../history_service/api/history_service_pb";
import { HarnessAttachment_State } from "../../harness_host/harness_host_pb";
import { AttachedSchema, Harness, HarnessState, SessionSpecSchema, SetupState } from "../../proto/session_pb";
import {
  HistoricalThreadSchema,
  ListSessionsResponseSchema,
  SessionDispatcherService,
  SessionActivitySchema,
  SessionActivity_EnvironmentDown_Cause,
  SessionActivity_Unknown_Reason,
  SessionSchema,
  SessionStatus_Admission,
  SessionStatus_Materialization,
  SessionStatus_RequiredEnvironment,
  WatchHistoricalThreadsResponseSchema,
  WatchSessionsResponseSchema,
  type HistoricalThread,
  type Session,
  type SessionActivity,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";

type SessionThreadState = {
  mapThread: (thread: SessionListItem) => SessionListItem;
};

const requiredEnvironmentOverrides = new Map<string, SessionStatus_RequiredEnvironment>();

// Session activity is the Dispatcher's live account of attachment and turn state. Keep it apart
// from History's SessionSummary so fixtures can describe cases where the two disagree.
export const sessionActivityOverrides: Map<string, SessionActivity> = new Map();

export function observedActivity(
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

export function addDispatcherActivityHost(): void {
  const fixtures: SessionListItem[] = [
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
    if (threadById(thread.metadata.sessionId)) continue;
    THREADS_WITH_SANDBOXES.push(thread);
  }
}

// Historical inventory carries only archive and Session identity. It is independent of the live
// Session watch and hides those rows from that watch after its snapshot has been accepted.
const historicalThreads = new Map<string, HistoricalThread>();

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

export function setHistoricalThread(threadId: string, archived: boolean): void {
  requiredThread(threadId);
  historicalThreads.set(threadId, create(HistoricalThreadSchema, { sessionId: threadId, archived }));
  publishStreams(SessionDispatcherService.method.watchHistoricalThreads);
  publishStreams(SessionDispatcherService.method.watchSessions);
}

// Session creation has its own Dispatcher inventory until App and History publish the projected
// Thread. The visual setup methods keep this state explicit.
const unrecordedSessions = new Map<string, Session>();
let queueCreateResponses = false;
let queuedSessionId: string | null = null;

export function addDispatcherSession(value: JsonValue): void {
  const session = fromJson(SessionSchema, value);
  unrecordedSessions.set(session.sessionId, session);
  publishStreams(SessionDispatcherService.method.watchSessions);
}

export function setDispatcherActivity(sessionId: string, activity: JsonValue): void {
  sessionActivityOverrides.set(sessionId, fromJson(SessionActivitySchema, activity));
  publishStreams(SessionDispatcherService.method.watchSessions);
}

export function queueCreateResponse(): void {
  queueCreateResponses = true;
}

export function projectQueuedSession(): void {
  if (!queuedSessionId) throw new Error("No queued Session Create to project");
  const sessionId = queuedSessionId;
  const source = THREADS[0];
  if (!source) throw new Error("No Session fixture to copy");
  const sourceAttached = source.summary.attached;
  if (!sourceAttached) throw new Error("Queued Session source has no attachment");
  const projected = threadView(
    {
      ...source.metadata,
      sessionId,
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
  publishStreams(AppService.method.watchSessionMetadata);
  unrecordedSessions.delete(sessionId);
  publishStreams(SessionDispatcherService.method.watchSessions);
  publishStreams(HistoryService.method.watchSessionSummaries);
}

// Dispatcher creation and App/History recording have separate timestamps. Preserve the
// established fixture order with independent Session creation times.
const fixtureSessionCreatedAt = new Map(
  THREADS_WITH_SANDBOXES.map((thread, index) => [thread.metadata.sessionId, timestampAgo((index + 1) * HOUR)])
);

function sessionInventoryFrames(threadState: SessionThreadState, flags: ReadonlySet<string>) {
  const sessions = THREADS_WITH_SANDBOXES.filter((thread) => !historicalThreads.has(thread.metadata.sessionId))
    .map(threadState.mapThread)
    .map((thread) =>
      create(SessionSchema, {
        sessionId: thread.metadata.sessionId,
        placementGeneration: 1n,
        identity:
          flags.has("authoredThreads") && [IDLE_THREAD, ARCHIVED_THREAD].includes(thread.metadata.sessionId)
            ? { name: "public-coder", uid: "demo-coder" }
            : thread.metadata.sessionId === DELETED_SANDBOX_THREAD
              ? { name: "sandbox-policy-identity", uid: "identity-sandbox-policy-identity" }
              : undefined,
        createdAt: fixtureSessionCreatedAt.get(thread.metadata.sessionId) ?? thread.metadata.createdAt,
        placement: thread.summary.attached?.spec?.placement ?? {
          kind: {
            case: "environmentHosted",
            value: {
              environmentUid: thread.summary.environmentUid,
              harness: Harness.CLAUDE,
            },
          },
        },
        status: {
          materialization: SessionStatus_Materialization.ACCEPTED,
          requiredEnvironment:
            requiredEnvironmentOverrides.get(thread.metadata.sessionId) ?? SessionStatus_RequiredEnvironment.AVAILABLE,
          // A stale inventory alone does not establish deletion.
          detached: thread.metadata.sessionId === DELETED_SANDBOX_THREAD && !flags.has("watchStale"),
          acceptsDetachedInput: thread.metadata.sessionId === DELETED_SANDBOX_THREAD && !flags.has("watchStale"),
          hasNativeContinuation: thread.metadata.sessionId === DELETED_SANDBOX_THREAD && !flags.has("watchStale"),
          activity: defaultSessionActivity(thread.metadata.sessionId),
          archived: thread.metadata.archived,
          admission:
            thread.metadata.archived || (flags.has("closedThreadSession") && thread.metadata.sessionId === IDLE_THREAD)
              ? SessionStatus_Admission.CLOSED
              : SessionStatus_Admission.OPEN,
          // The retained HarnessStore volume in visual_entry.tsx, so its row shows the linked Session.
          harnessStoreUid: thread.metadata.sessionId === RUNNING_THREAD ? "de124a9d-f271-4533-a721-b15667023ab2" : "",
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

export function dispatcherInventoryRoutes(threadState: SessionThreadState, flags: ReadonlySet<string>): Route[] {
  return [
    rpcRoute(SessionDispatcherService.method.watchHistoricalThreads, (_input, signal) =>
      liveRpcWatch(
        SessionDispatcherService.method.watchHistoricalThreads,
        historicalInventoryFrames(),
        historicalInventoryFrames,
        signal
      )
    ),
    rpcRoute(SessionDispatcherService.method.watchSessions, (_input, signal) =>
      liveRpcWatch(
        SessionDispatcherService.method.watchSessions,
        sessionInventoryFrames(threadState, flags),
        () => sessionInventoryFrames(threadState, flags),
        signal,
        flags.has("threadStreamDropped")
      )
    ),
    rpcRoute(SessionDispatcherService.method.listSessions, () =>
      create(ListSessionsResponseSchema, { sessions: [...unrecordedSessions.values()] })
    ),
    rpcRoute(AppService.method.createSession, (input) => {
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
    }),
  ];
}

export function setRequiredEnvironment(threadId: string, deleted: boolean): void {
  requiredEnvironmentOverrides.set(
    threadId,
    deleted ? SessionStatus_RequiredEnvironment.DELETED : SessionStatus_RequiredEnvironment.AVAILABLE
  );
  publishStreams(SessionDispatcherService.method.watchSessions);
}
