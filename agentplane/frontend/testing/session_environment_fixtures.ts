/** Sessions placed on Environments in a lifecycle state a scene names. */
import { clone, create } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";
import {
  EnvironmentDescriptorSchema,
  EnvironmentPhase,
} from "../../controlplane/environments/api/environment_service_pb";
import { SessionActivitySchema } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { FeedStatus } from "../../history_service/api/history_service_pb";
import { AutosuspendBlockerSchema } from "../../proto/environment_lifecycle_pb";
import {
  CentralSamplerV1PlacementSchema,
  Harness,
  HarnessState,
  SessionPlacementSchema,
  SetupState,
} from "../../proto/session_pb";
import { ENVIRONMENTS, requiredEnvironment, visualNativeSpec } from "../environments/testing/environment_inventory";
import { requiredSession } from "../sessions/testing/session_fixtures";
import { IDLE_SESSION, RUNNING_SESSION, UNNAMED_STOPPED_SESSION } from "../sessions/testing/session_ids";
import { sessionFixtures as state } from "../sessions/testing/session_routes";
import { interleavedRows } from "../sessions/testing/session_rows";
import { timestampAgo } from "./clock";
import { rememberDispatch } from "./dispatch_fixtures";
import { sessionActivityOverrides } from "./dispatcher_inventory_fixtures";

export function autosuspendCountdown(): void {
  const environment = requiredEnvironment("ready-environment");
  environment.configuration!.idleSuspendAfter = create(DurationSchema, { seconds: 900n });
  environment.observedState!.idleSuspendAt = timestampAgo(-12 * 60_000);
  state.sessionViewRows = interleavedRows;
  state.mapSession = (session) =>
    session.metadata.sessionId === IDLE_SESSION
      ? {
          ...session,
          metadata: { ...session.metadata, name: "Idle session awaiting autosuspend" },
          summary: {
            ...session.summary,
            lastModelActivityAt: timestampAgo(13 * 60_000 + 25_000),
            idleSince: timestampAgo(13 * 60_000 + 5_000),
            attached: { ...session.summary.attached!, activeTurnId: "" },
          },
        }
      : session;
}

export function autosuspendBusy(): void {
  autosuspendCountdown();
  const environment = requiredEnvironment("ready-environment");
  // Exercise busy facts taking precedence over a retained idle deadline.
  environment.observedState!.autosuspendBlockers = [
    create(AutosuspendBlockerSchema, { reason: "ActiveTurn", sessionId: RUNNING_SESSION }),
    create(AutosuspendBlockerSchema, { reason: "Setup", sessionId: UNNAMED_STOPPED_SESSION }),
    create(AutosuspendBlockerSchema, { reason: "Admission" }),
  ];
  const countdownSession = state.mapSession;
  state.mapSession = (session) => {
    const mapped = countdownSession(session);
    if (session.metadata.sessionId === IDLE_SESSION)
      return { ...mapped, metadata: { ...mapped.metadata, name: "Idle session sharing a busy Environment" } };
    if (session.metadata.sessionId === RUNNING_SESSION)
      return { ...mapped, metadata: { ...mapped.metadata, name: "Session running a turn" } };
    if (session.metadata.sessionId === UNNAMED_STOPPED_SESSION) {
      return {
        ...mapped,
        metadata: { ...mapped.metadata, name: "Session running setup" },
        summary: { ...mapped.summary, attached: { ...mapped.summary.attached!, setupState: SetupState.RUNNING } },
      };
    }
    return mapped;
  };
}

export async function autosuspendStarting(): Promise<void> {
  autosuspendCountdown();
  const ready = requiredEnvironment("ready-environment");
  ENVIRONMENTS.push(
    Object.assign(clone(EnvironmentDescriptorSchema, ready), {
      name: "starting-environment",
      uid: "0f9c1d2e-0000-4000-8000-000000000077",
      observedState: {
        ...ready.observedState,
        phase: EnvironmentPhase.CREATING,
        idleSuspendAt: undefined,
        autosuspendBlockers: [],
        conditions: [],
      },
      kubernetesDiagnostics: { ...ready.kubernetesDiagnostics, pod: undefined },
    })
  );
  const countdownSession = state.mapSession;
  state.mapSession = (session) => {
    const mapped = countdownSession(session);
    return session.metadata.sessionId === IDLE_SESSION
      ? {
          ...mapped,
          metadata: { ...mapped.metadata, name: "Session waiting for Environment startup" },
          summary: {
            ...mapped.summary,
            environmentName: "starting-environment",
            environmentUid: "0f9c1d2e-0000-4000-8000-000000000077",
            feedStatus: FeedStatus.ENDED,
            attached: {
              ...mapped.summary.attached!,
              spec: visualNativeSpec(Harness.CLAUDE, "starting-environment"),
              harnessState: HarnessState.STOPPED,
            },
          },
        }
      : mapped;
  };
  await rememberDispatch(IDLE_SESSION);
}

export function centralSamplerOnEnvironment(sessionId: string, environmentName: string): void {
  const session = requiredSession(sessionId);
  const target = requiredEnvironment(environmentName);
  const spec = session.summary.attached?.spec;
  if (!spec) throw new Error(`Session fixture ${sessionId} has no attached Session spec`);
  // New central admissions retain the executor UID without a routing name.
  session.summary.environmentName = undefined;
  session.summary.environmentUid = target.uid;
  spec.placement = create(SessionPlacementSchema, {
    kind: {
      case: "centralSamplerV1",
      value: create(CentralSamplerV1PlacementSchema, {
        executorEnvironmentUid: target.uid,
      }),
    },
  });
  spec.model = "harness-codex-model";
  sessionActivityOverrides.set(
    sessionId,
    create(SessionActivitySchema, {
      recordedAt: timestampAgo(1_000),
      kind: {
        case: "observed",
        value: {
          sessionId,
          activeTurnId: "turn-visual",
          pendingCommands: 0,
          host: { case: "centralSamplerV1", value: { setup: SetupState.NOT_REQUIRED } },
        },
      },
    })
  );
}
