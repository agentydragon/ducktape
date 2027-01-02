import { create, fromJson, type JsonValue } from "@bufbuild/protobuf";
import { HOUR, timestampAgo } from "./clock";
import { liveRpcWatch, publishStreams, rpcWatch } from "./network";
import { rpcRoute, type Route } from "./fetch_mock";
import { frontendConfigFlags } from "./frontend_config_routes";
import { SceneFlags } from "./scene_flags";
import {
  requiredSession,
  sessionById,
  SESSIONS,
  SESSIONS_WITH_ENVIRONMENTS,
} from "../sessions/testing/session_fixtures";
import {
  ARCHIVED_SESSION,
  CODEX_ACTIVITY_HISTORY_IDLE_SESSION,
  CODEX_ACTIVITY_HISTORY_RUNNING_SESSION,
  CODEX_ACTIVITY_RESTARTING_SESSION,
  DELETED_ENVIRONMENT_SESSION,
  DELIVERY_FAILED_SESSION,
  IDLE_SESSION,
  ONE_UNPROCESSED_SESSION,
  RUNNING_SESSION,
  SUSPENDED_SESSION,
  THREE_UNPROCESSED_SESSION,
  UNNAMED_STOPPED_SESSION,
} from "../sessions/testing/session_ids";
import { sessionFixture, sessionView } from "../sessions/testing/session_fixture";
import { type SessionListItem } from "../sessions/inventory";
import { AppService } from "../../app/api/app_service_pb";
import { FeedStatus, HistoryService } from "../../history_service/api/history_service_pb";
import { HarnessAttachment_State } from "../../harness_host/harness_host_pb";
import { AttachedSchema, Harness, HarnessState, SetupState } from "../../proto/session_pb";
import {
  HistoricalSessionSchema,
  ListSessionsResponseSchema,
  SessionDispatcherService,
  SessionActivitySchema,
  SessionActivity_EnvironmentDown_Cause,
  SessionActivity_Unknown_Reason,
  SessionSchema,
  SessionStatus_Admission,
  SessionStatus_Materialization,
  SessionStatus_RequiredEnvironment,
  WatchHistoricalSessionsResponseSchema,
  WatchSessionsResponseSchema,
  type HistoricalSession,
  type Session,
  type SessionActivity,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";

export const sessionFlags: SceneFlags<
  | "sessionsWaiting"
  | "sessionStreamDropped"
  | "sessionDatabaseDisconnected"
  | "closedSession"
  | "deletedEnvironmentUnresolved"
> = new SceneFlags();

type SessionInventoryState = {
  mapSession: (session: SessionListItem) => SessionListItem;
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
  if (sessionId === SUSPENDED_SESSION) {
    return create(SessionActivitySchema, {
      recordedAt: timestampAgo(1_000),
      kind: { case: "environmentDown", value: { cause: SessionActivity_EnvironmentDown_Cause.SUSPENDED } },
    });
  }
  if (sessionId === DELETED_ENVIRONMENT_SESSION) {
    return create(SessionActivitySchema, {
      recordedAt: timestampAgo(1_000),
      kind: { case: "environmentDown", value: { cause: SessionActivity_EnvironmentDown_Cause.DELETED } },
    });
  }
  if (sessionId === RUNNING_SESSION) return observedActivity(sessionId, { attached: true, activeTurnId: "t2" });
  if (sessionId === CODEX_ACTIVITY_HISTORY_IDLE_SESSION)
    return observedActivity(sessionId, { attached: true, activeTurnId: "dispatcher-turn" });
  if (sessionId === CODEX_ACTIVITY_HISTORY_RUNNING_SESSION) return observedActivity(sessionId, { attached: false });
  if (sessionId === CODEX_ACTIVITY_RESTARTING_SESSION) {
    return create(SessionActivitySchema, {
      recordedAt: timestampAgo(1_000),
      kind: { case: "unknown", value: { reason: SessionActivity_Unknown_Reason.STREAM_LOST } },
    });
  }
  if (sessionId === IDLE_SESSION || sessionId === THREE_UNPROCESSED_SESSION || sessionId === ONE_UNPROCESSED_SESSION)
    return observedActivity(sessionId, { attached: true });
  if (sessionId === UNNAMED_STOPPED_SESSION || sessionId === DELIVERY_FAILED_SESSION || sessionId === ARCHIVED_SESSION)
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
    sessionFixture({
      id: CODEX_ACTIVITY_HISTORY_IDLE_SESSION,
      name: "Codex host reports a running turn",
      createdAgo: 20 * HOUR,
      foldedThrough: 3n,
      firstEventAgo: 20 * HOUR,
      lastEventAgo: 19 * HOUR,
      environment: { name: "ready-environment", harness: Harness.CODEX },
      harnessState: HarnessState.RUNNING,
    }),
    sessionFixture({
      id: CODEX_ACTIVITY_HISTORY_RUNNING_SESSION,
      name: "Codex host reports a dormant harness",
      createdAgo: 21 * HOUR,
      foldedThrough: 3n,
      firstEventAgo: 21 * HOUR,
      lastEventAgo: 20 * HOUR,
      environment: { name: "ready-environment", harness: Harness.CODEX },
      harnessState: HarnessState.RUNNING,
      activeTurnId: "history-stale-turn",
    }),
    sessionFixture({
      id: CODEX_ACTIVITY_RESTARTING_SESSION,
      name: "Codex host restarting",
      createdAgo: 22 * HOUR,
      foldedThrough: 3n,
      firstEventAgo: 22 * HOUR,
      lastEventAgo: 21 * HOUR,
      environment: { name: "ready-environment", harness: Harness.CODEX },
      harnessState: HarnessState.RUNNING,
    }),
  ];
  for (const session of fixtures) {
    if (sessionById(session.metadata.sessionId)) continue;
    SESSIONS_WITH_ENVIRONMENTS.push(session);
  }
}

export function addUnplacedSamplerSession(executorEnvironmentUid?: string): string {
  const sessionId = "5f1c4a2e-0000-4000-8000-000000000013";
  if (!sessionById(sessionId)) {
    SESSIONS_WITH_ENVIRONMENTS.push(
      sessionView(
        {
          sessionId,
          name: executorEnvironmentUid ? "Sampler session with recorded executor" : "Unplaced Sampler session",
          createdAt: timestampAgo(0),
        },
        {
          executorEnvironmentUids: executorEnvironmentUid ? [executorEnvironmentUid] : [],
          attached: {
            sessionId,
            spec: { placement: { kind: { case: "centralSamplerV1", value: {} } } },
            harnessState: HarnessState.RUNNING,
          },
          feedStatus: FeedStatus.ACTIVE,
        }
      )
    );
    sessionActivityOverrides.set(
      sessionId,
      create(SessionActivitySchema, {
        recordedAt: timestampAgo(0),
        kind: {
          case: "observed",
          value: { sessionId, host: { case: "centralSamplerV1", value: { setup: SetupState.NOT_REQUIRED } } },
        },
      })
    );
  }
  return sessionId;
}

// Historical inventory carries only archive and Session identity. It is independent of the live
// Session watch and hides those rows from that watch after its snapshot has been accepted.
const historicalSessions = new Map<string, HistoricalSession>();

function historicalInventoryFrames() {
  return [
    ...[...historicalSessions.values()].map((session) =>
      create(WatchHistoricalSessionsResponseSchema, {
        frame: { case: "session", value: session },
        resumeToken: "test-historical-snapshot",
      })
    ),
    create(WatchHistoricalSessionsResponseSchema, {
      frame: { case: "caughtUp", value: {} },
      resumeToken: "test-historical-caught-up",
    }),
  ];
}

export function setHistoricalSession(sessionId: string, archived: boolean): void {
  requiredSession(sessionId);
  historicalSessions.set(sessionId, create(HistoricalSessionSchema, { sessionId, archived }));
  publishStreams(SessionDispatcherService.method.watchHistoricalSessions);
  publishStreams(SessionDispatcherService.method.watchSessions);
}

// Session creation has its own Dispatcher inventory until App and History publish the projected
// Session. The visual setup methods keep this state explicit.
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
  const source = SESSIONS[0];
  if (!source) throw new Error("No Session fixture to copy");
  const sourceAttached = source.summary.attached;
  if (!sourceAttached) throw new Error("Queued Session source has no attachment");
  const projected = sessionView(
    {
      ...source.metadata,
      sessionId,
      name: "Waiting Session",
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
  SESSIONS.push(projected);
  SESSIONS_WITH_ENVIRONMENTS.push(projected);
  publishStreams(AppService.method.watchSessionMetadata);
  unrecordedSessions.delete(sessionId);
  publishStreams(SessionDispatcherService.method.watchSessions);
  publishStreams(HistoryService.method.watchSessionSummaries);
}

// Dispatcher creation and App/History recording have separate timestamps. Preserve the
// established fixture order with independent Session creation times.
const fixtureSessionCreatedAt = new Map(
  SESSIONS_WITH_ENVIRONMENTS.map((session, index) => [session.metadata.sessionId, timestampAgo((index + 1) * HOUR)])
);

function sessionInventoryFrames(sessionFixtures: SessionInventoryState) {
  const sessions = SESSIONS_WITH_ENVIRONMENTS.filter((session) => !historicalSessions.has(session.metadata.sessionId))
    .map(sessionFixtures.mapSession)
    .map((session) =>
      create(SessionSchema, {
        sessionId: session.metadata.sessionId,
        placementGeneration: 1n,
        identity:
          frontendConfigFlags.has("authoredThreads") &&
          [frontendConfigFlags.has("runningThread") ? RUNNING_SESSION : IDLE_SESSION, ARCHIVED_SESSION].includes(
            session.metadata.sessionId
          )
            ? { name: "public-coder", uid: "demo-coder" }
            : session.metadata.sessionId === DELETED_ENVIRONMENT_SESSION
              ? { name: "environment-policy-identity", uid: "identity-environment-policy-identity" }
              : undefined,
        createdAt: fixtureSessionCreatedAt.get(session.metadata.sessionId) ?? session.metadata.createdAt,
        placement: session.summary.attached?.spec?.placement ?? {
          kind: {
            case: "environmentHosted",
            value: {
              environmentUid: session.summary.environmentUid,
              harness: Harness.CLAUDE,
            },
          },
        },
        status: {
          materialization: SessionStatus_Materialization.ACCEPTED,
          requiredEnvironment:
            requiredEnvironmentOverrides.get(session.metadata.sessionId) ?? SessionStatus_RequiredEnvironment.AVAILABLE,
          // A stale inventory alone does not establish deletion.
          detached:
            session.metadata.sessionId === DELETED_ENVIRONMENT_SESSION &&
            !sessionFlags.has("deletedEnvironmentUnresolved"),
          acceptsDetachedInput:
            session.metadata.sessionId === DELETED_ENVIRONMENT_SESSION &&
            !sessionFlags.has("deletedEnvironmentUnresolved"),
          hasNativeContinuation:
            session.metadata.sessionId === DELETED_ENVIRONMENT_SESSION &&
            !sessionFlags.has("deletedEnvironmentUnresolved"),
          activity: defaultSessionActivity(session.metadata.sessionId),
          archived: session.metadata.archived,
          admission:
            session.metadata.archived ||
            (sessionFlags.has("closedSession") && session.metadata.sessionId === IDLE_SESSION)
              ? SessionStatus_Admission.CLOSED
              : SessionStatus_Admission.OPEN,
          // Retained HarnessStore volumes in environments/testing/volume_routes.ts, so their rows show the linked Session.
          harnessStoreUid:
            {
              [RUNNING_SESSION]: "de124a9d-f271-4533-a721-b15667023ab2",
              [ARCHIVED_SESSION]: "7b1d9e42-6c3a-4f15-9e8d-2a4b6c8d0e13",
            }[session.metadata.sessionId] ?? "",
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

export function dispatcherInventoryRoutes(sessionFixtures: SessionInventoryState): Route[] {
  return [
    rpcRoute(SessionDispatcherService.method.watchHistoricalSessions, (_input, signal) =>
      liveRpcWatch(
        SessionDispatcherService.method.watchHistoricalSessions,
        historicalInventoryFrames(),
        historicalInventoryFrames,
        signal
      )
    ),
    rpcRoute(SessionDispatcherService.method.watchSessions, (_input, signal) =>
      sessionFlags.droppedBefore("sessionStreamDropped", SessionDispatcherService.method.watchSessions)
        ? rpcWatch([], signal)
        : liveRpcWatch(
            SessionDispatcherService.method.watchSessions,
            sessionInventoryFrames(sessionFixtures),
            () => sessionInventoryFrames(sessionFixtures),
            signal,
            sessionFlags.has("sessionStreamDropped")
          )
    ),
    rpcRoute(SessionDispatcherService.method.listSessions, () =>
      create(ListSessionsResponseSchema, { sessions: [...unrecordedSessions.values()] })
    ),
    rpcRoute(AppService.method.createSession, (input) => {
      if (!queueCreateResponses) throw new Error("No queued Session Create fixture is configured");

      if (!input.sessionId) throw new Error("Create request has no Session ID");
      const override = input.overrides?.placementOverride;
      const placement = override?.case === "placement" ? override.value : undefined;
      if (placement?.kind.case !== "environmentHosted") {
        throw new Error("Queued fixture requires native placement");
      }
      queuedSessionId = input.sessionId;
      return {
        session: {
          sessionId: input.sessionId,
          status: { materialization: SessionStatus_Materialization.WAITING, reason: "waiting for owner" },
          placement,
        },
      };
    }),
  ];
}

export function setRequiredEnvironment(sessionId: string, deleted: boolean): void {
  requiredEnvironmentOverrides.set(
    sessionId,
    deleted ? SessionStatus_RequiredEnvironment.DELETED : SessionStatus_RequiredEnvironment.AVAILABLE
  );
  publishStreams(SessionDispatcherService.method.watchSessions);
}
