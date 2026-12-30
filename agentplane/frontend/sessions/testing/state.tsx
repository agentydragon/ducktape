import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { act } from "react";

import {
  SessionViewEntitySchema,
  SessionViewFeedStatus,
  SessionViewPayloadField,
  SessionViewPayloadReferenceSchema,
  type SessionViewEntity,
  type SessionViewPayloadReference,
  FeedStatus,
  type SessionSummary,
  SessionSummarySchema,
} from "../../../history_service/api/history_service_pb";
import { SessionMetadataSchema, type SessionMetadata } from "../../../app/api/app_service_pb";
import {
  AttachedSchema,
  type Attached,
  Harness,
  HarnessState,
  LaunchOutcome,
  SessionPlacementSchema,
  SessionSpecSchema,
  SetupState,
} from "../../../proto/session_pb";
import {
  SessionActivity_EnvironmentDown_Cause,
  SessionActivitySchema,
  SessionSchema,
  SessionStatus_Admission,
  SessionStatus_Materialization,
  SessionStatus_RequiredEnvironment,
  SessionStatusSchema,
} from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
// The Dispatcher package also exports Session, so name this host-side Session schema explicitly.
import { HarnessAttachment_State, SessionSchema as HarnessSessionSchema } from "../../../harness_host/harness_host_pb";

import { type SessionListItem } from "../inventory";
import { confirmedCommandIds, type SessionHistoryState, type SessionHistorySync } from "../history/sync_context";

type PartialMessage<T extends { $typeName: string }> = Partial<Omit<T, "$typeName" | "$unknown">>;

export type SessionListItemInit = {
  metadata?: PartialMessage<SessionMetadata> & { archived?: boolean };
  historical?: boolean;
  summary?: PartialMessage<Omit<SessionSummary, "attached" | "environmentName" | "environmentUid">> & {
    attached?:
      | (PartialMessage<Omit<Attached, "spec">> & { spec?: MessageInitShape<typeof SessionSpecSchema> | undefined })
      | undefined;
    /** The recorded environment; absent leaves it unrecorded, omitted uses the composer fixture. */
    environment?: { name?: string; uid?: string } | undefined;
  };
  session?: MessageInitShape<typeof SessionSchema> | undefined;
};

export type ObservedHostedSessionInit = {
  activeTurnId?: string;
  pendingCommands?: number;
  setup?: SetupState;
  harnessState?: HarnessAttachment_State;
  failureCursor?: bigint;
};

/** A minimal Dispatcher activity override for an observed Environment Hosted Session. */
export function observedHostedSession(
  sessionId: string,
  {
    activeTurnId = "",
    pendingCommands = 0,
    setup = SetupState.NOT_REQUIRED,
    harnessState = HarnessAttachment_State.ATTACHED,
    failureCursor,
  }: ObservedHostedSessionInit = {}
): MessageInitShape<typeof SessionSchema> {
  return {
    sessionId,
    status: {
      activity: {
        kind: {
          case: "observed",
          value: {
            sessionId,
            activeTurnId,
            pendingCommands,
            host: {
              case: "environmentHosted",
              value: {
                setup,
                harness: {
                  state: harnessState,
                  failureCursor,
                },
              },
            },
          },
        },
      },
    },
  };
}

/** Dispatcher activity for an Environment Hosted Session whose exact Environment is down. */
export function environmentDownSession(
  sessionId: string,
  cause: SessionActivity_EnvironmentDown_Cause = SessionActivity_EnvironmentDown_Cause.SUSPENDED
): MessageInitShape<typeof SessionSchema> {
  return {
    sessionId,
    status: {
      activity: {
        kind: {
          case: "environmentDown",
          value: { cause },
        },
      },
    },
  };
}

export function sessionListFixture({
  metadata = {},
  summary = {},
  historical,
  ...init
}: SessionListItemInit = {}): SessionListItem {
  const sessionId = metadata.sessionId ?? summary.sessionId ?? "10000000-0000-4000-8000-000000000001";
  const defaultEnvironment = { name: "composer-test", uid: "20000000-0000-4000-8000-000000000001" };
  const { environment, ...summaryFields } = summary;
  const environmentInit = Object.hasOwn(summary, "environment") ? environment : defaultEnvironment;
  const spec = {
    placement: create(SessionPlacementSchema, {
      kind: {
        case: "environmentHosted" as const,
        value: {
          environmentUid: environmentInit?.uid ?? defaultEnvironment.uid,
          harness: Harness.CLAUDE,
        },
      },
    }),
    model: "test-model",
    cwd: "/test-workspace",
    reasoningEffort: "low",
  };
  const attachedInit = Object.hasOwn(summary, "attached") ? summary.attached : {};
  const specInit = attachedInit !== undefined && Object.hasOwn(attachedInit, "spec") ? attachedInit.spec : spec;
  const sessionInit = Object.hasOwn(init, "session") ? init.session : observedHostedSession(sessionId);
  const sessionPlacement =
    sessionInit?.placement !== undefined
      ? create(SessionPlacementSchema, sessionInit.placement)
      : specInit?.placement !== undefined
        ? create(SessionPlacementSchema, specInit.placement)
        : spec.placement;
  const attached =
    attachedInit === undefined
      ? undefined
      : create(AttachedSchema, {
          sessionId,
          lastCursor: 1n,
          harnessState: HarnessState.RUNNING,
          activeTurnId: "",
          setupState: SetupState.NOT_REQUIRED,
          launchOutcome: LaunchOutcome.STARTED,
          ...attachedInit,
          spec: specInit === undefined ? undefined : create(SessionSpecSchema, { ...spec, ...specInit }),
        });
  const defaultHost =
    sessionPlacement.kind.case === "centralSamplerV1"
      ? {
          case: "centralSamplerV1" as const,
          value: { setup: SetupState.NOT_REQUIRED },
        }
      : {
          case: "environmentHosted" as const,
          value: {
            setup: SetupState.NOT_REQUIRED,
            harness: { state: HarnessAttachment_State.ATTACHED },
          },
        };
  const defaultActivity = create(SessionActivitySchema, {
    kind: {
      case: "observed",
      value: create(HarnessSessionSchema, {
        sessionId,
        host: defaultHost,
      }),
    },
  });
  const sessionStatus =
    sessionInit === undefined
      ? undefined
      : create(SessionStatusSchema, {
          materialization: sessionInit.status?.materialization ?? SessionStatus_Materialization.ACCEPTED,
          requiredEnvironment: sessionInit.status?.requiredEnvironment ?? SessionStatus_RequiredEnvironment.AVAILABLE,
          reason: sessionInit.status?.reason,
          archived: sessionInit.status?.archived ?? metadata.archived ?? false,
          admission:
            sessionInit.status?.admission ??
            (metadata.archived ? SessionStatus_Admission.CLOSED : SessionStatus_Admission.OPEN),
          deliveryBlocker: sessionInit.status?.deliveryBlocker,
          wakeAssessment: sessionInit.status?.wakeAssessment,
          detached: sessionInit.status?.detached,
          acceptsDetachedInput: sessionInit.status?.acceptsDetachedInput,
          hasNativeContinuation: sessionInit.status?.hasNativeContinuation,
          harnessStoreUid: sessionInit.status?.harnessStoreUid,
          activity:
            sessionInit.status !== undefined && Object.hasOwn(sessionInit.status, "activity")
              ? sessionInit.status.activity
              : defaultActivity,
        });
  const session =
    sessionInit === undefined
      ? undefined
      : create(SessionSchema, {
          sessionId: sessionInit.sessionId ?? sessionId,
          placement: sessionPlacement,
          status: sessionStatus,
          createdAt: sessionInit.createdAt,
          updatedAt: sessionInit.updatedAt,
          identity: sessionInit.identity,
          handoff: sessionInit.handoff,
        });
  const summaryInit = {
    sessionId,
    foldedThrough: 1n,
    feedStatus: FeedStatus.ACTIVE,
    ...summaryFields,
    environmentName: environmentInit?.name,
    environmentUid: environmentInit?.uid,
    attached,
  };
  return {
    metadata: {
      ...create(SessionMetadataSchema, {
        sessionId,
        createdAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
        ...metadata,
      }),
      archived: metadata.archived ?? false,
    },
    summary: create(SessionSummarySchema, summaryInit),
    session,
    ...(historical === undefined ? {} : { historical }),
  };
}

export const SESSION: SessionListItem = sessionListFixture({
  metadata: { name: "Test Session" },
  summary: { environment: { name: "composer-test", uid: "20000000-0000-4000-8000-000000000001" } },
});

export function viewState({
  harness = "running",
  status = SessionViewFeedStatus.ACTIVE,
  model = "test-model",
  activeTurn = null,
  feedError,
}: {
  harness?: string | null;
  status?: SessionViewFeedStatus;
  model?: string | null;
  activeTurn?: string | null;
  /** The event the fold rejected, past the verified cursor 1. */
  feedError?: { cursor: bigint; message: string };
} = {}): SessionViewEntity {
  return create(SessionViewEntitySchema, {
    sessionId: SESSION.metadata.sessionId,
    projectionEpoch: "test-epoch",
    entityId: "current",
    cursor: 1n,
    revisionCursor: 1n,
    entity: {
      case: "viewState",
      value: {
        controls: {
          appliedModel: model ?? undefined,
          activeTurnId: activeTurn ?? undefined,
          harnessState: harness ?? undefined,
        },
        operational: {
          status,
          lastVerifiedCursor: 1n,
          feedError,
        },
      },
    },
  });
}

export function sessionPageState({
  rows = [viewState()],
  held = rows,
  caughtUp = true,
  catchingUpFor = 0,
  reconnectingFor = null,
  windowError = null,
  error = null,
}: {
  rows?: SessionViewEntity[];
  held?: SessionViewEntity[];
  caughtUp?: boolean;
  /** How long a window that has not caught up has been catching up, when its reads are not failing. */
  catchingUpFor?: number;
  /** How long the Session's reads have been failing, if they are. */
  reconnectingFor?: number | null;
  windowError?: string | null;
  error?: string | null;
} = {}): SessionHistoryState {
  return {
    window: {
      rows,
      confirmedIds: confirmedCommandIds(held),
      caughtUp,
      olderAvailable: false,
      loadingOlderSince: null,
      loadOlder: () => {},
      connection:
        reconnectingFor !== null
          ? { phase: "reconnecting", since: Date.now() - reconnectingFor, attempt: 1, lastError: "HTTP 503" }
          : caughtUp
            ? { phase: "live", since: Date.now() }
            : { phase: "connecting", since: Date.now() - catchingUpFor },
      error: windowError,
      retry: () => {},
    },
    error,
  };
}

export function reference(ownerId: string, field: SessionViewPayloadField): SessionViewPayloadReference {
  return create(SessionViewPayloadReferenceSchema, {
    projectionEpoch: "test-epoch",
    ownerCursor: 1n,
    ownerId,
    field,
    revisionCursor: 1n,
    generation: 1n,
    chunkCount: 1n,
  });
}

export function entity(value: MessageInitShape<typeof SessionViewEntitySchema>["entity"]): SessionViewEntity {
  return create(SessionViewEntitySchema, {
    sessionId: "test-session",
    projectionEpoch: "test-epoch",
    entityId: "test-entity",
    entityIndex: 1n,
    cursor: 1n,
    revisionCursor: 1n,
    entity: value,
  });
}

/** Serves every body at once, over an empty Session with no command rows, except the `stopped` ones
 * (by `owner:field`), whose reads failed before any of them arrived and which `retry` reads again. */
export function serving(
  bodies: ReadonlyMap<string, string>,
  stopped: ReadonlyMap<string, () => void> = new Map(),
  loading: ReadonlySet<string> = new Set()
): SessionHistorySync {
  const empty = sessionPageState({ rows: [] });
  return {
    HistoryProvider: ({ children }) => <>{children}</>,
    useHistory: () => empty,
    useCommandRows: () => [],
    usePayload: ({ ownerId, field }) => {
      const storedField = SessionViewPayloadField[field].toLowerCase();
      const key = `${ownerId}:${storedField}`;
      const retry = stopped.get(key);
      if (retry) return { body: null, error: "test read failure", retry };
      if (loading.has(key)) return { body: null, error: null, retry: () => {} };
      const body = bodies.get(key);
      if (body === undefined) throw new Error(`test fixture has no ${storedField} body for ${ownerId}`);
      return { body, error: null, retry: () => {} };
    },
  };
}

/** The status badges within `container`, by label. */
export function badgeLabels(container: Element): string[] {
  return [...container.querySelectorAll(".mantine-Badge-root")].map((badge) => badge.getAttribute("aria-label") ?? "");
}

export async function toggle(summary: Element): Promise<void> {
  await act(async () => (summary as HTMLButtonElement).click());
}
