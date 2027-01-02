import {
  addDispatcherSession,
  setDispatcherActivity,
  addDispatcherActivityHost,
  setHistoricalSession,
} from "../../testing/dispatcher_inventory_fixtures";
import {
  ARCHIVED_SESSION,
  CODEX_ACTIVITY_RESTARTING_SESSION,
  DELETED_ENVIRONMENT_SESSION,
  IDLE_SESSION,
} from "../testing/session_ids";
import { requiredSession } from "../testing/session_fixtures";
import { publishStreams } from "../../testing/network";
import { AppService } from "../../../app/api/app_service_pb";
import { mountApp } from "../../testing/visual_app";

import { SessionDispatcherService } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { registerRoutes, rpcRoute } from "../../testing/fetch_mock";

let savedOptions = 0;
registerRoutes(
  rpcRoute(SessionDispatcherService.method.updateSessionOptions, (request) => {
    if (request.sessionId !== IDLE_SESSION || !request.options || request.updateMask?.paths.length !== 0) {
      throw new Error("Expected empty Session options and an empty mask for the selected Session");
    }
    savedOptions++;
    return { session: { sessionId: request.sessionId, options: request.options } };
  })
);
function savedOptionsCount(): number {
  return savedOptions;
}

const environmentUid = "0f9c1d2e-0000-4000-8000-00000000a1b2";
const attached = { setup: "SETUP_STATE_SUCCEEDED", harness: { state: "STATE_ATTACHED" } };
function seedSession(
  sessionId: string,
  materialization: "WAITING" | "FAILED" | "UNKNOWN" | "ACCEPTED",
  reason?: string,
  withOptions = false,
  withBoundIdentity = false
): void {
  const closed = materialization === "ACCEPTED";
  addDispatcherSession({
    sessionId,
    ...(withOptions ? { options: {} } : {}),
    ...(withBoundIdentity ? { identity: { uid: "identity-referenced-identity", name: "referenced-identity" } } : {}),
    createdAt: "2026-01-01T12:00:00Z",
    placement: reason
      ? { centralSamplerV1: { executorEnvironmentUid: environmentUid } }
      : { environmentHosted: { environmentUid, harness: "HARNESS_CLAUDE" } },
    status: {
      materialization: "MATERIALIZATION_" + materialization,
      requiredEnvironment: "REQUIRED_ENVIRONMENT_AVAILABLE",
      ...(reason ? { reason } : {}),
      ...(closed
        ? {
            admission: "ADMISSION_CLOSED",
            activity: { observed: { sessionId, activeTurnId: "turn", environmentHosted: attached } },
          }
        : {}),
    },
  });
}
function seedClosedSessionWithoutOptions(): string {
  requiredSession(IDLE_SESSION).metadata.name = "Closed Session without options";
  seedSession(IDLE_SESSION, "ACCEPTED", undefined, true, true);
  return IDLE_SESSION;
}

function recoverHost(): void {
  setDispatcherActivity(CODEX_ACTIVITY_RESTARTING_SESSION, {
    observed: {
      sessionId: CODEX_ACTIVITY_RESTARTING_SESSION,
      activeTurnId: "",
      pendingCommands: 0,
      environmentHosted: attached,
    },
  });
}
function renameHost(): void {
  requiredSession(CODEX_ACTIVITY_RESTARTING_SESSION).metadata.name = "Codex host recovered";
  publishStreams(AppService.method.watchSessionMetadata);
}

declare global {
  interface Window {
    dispatcher: {
      seedSession: typeof seedSession;
      seedClosedSessionWithoutOptions: typeof seedClosedSessionWithoutOptions;
      savedOptionsCount: typeof savedOptionsCount;
      recoverHost: typeof recoverHost;
      renameHost: typeof renameHost;
      ARCHIVED_SESSION: typeof ARCHIVED_SESSION;
      DELETED_ENVIRONMENT_SESSION: typeof DELETED_ENVIRONMENT_SESSION;
      IDLE_SESSION: typeof IDLE_SESSION;
      CODEX_ACTIVITY_RESTARTING_SESSION: typeof CODEX_ACTIVITY_RESTARTING_SESSION;
      addDispatcherActivityHost: typeof addDispatcherActivityHost;
      setHistoricalSession: typeof setHistoricalSession;
      mountApp: typeof mountApp;
    };
  }
}
window.dispatcher = {
  seedSession,
  seedClosedSessionWithoutOptions,
  savedOptionsCount,
  recoverHost,
  renameHost,
  ARCHIVED_SESSION,
  DELETED_ENVIRONMENT_SESSION,
  IDLE_SESSION,
  CODEX_ACTIVITY_RESTARTING_SESSION,
  addDispatcherActivityHost,
  setHistoricalSession,
  mountApp,
};
