import {
  addDispatcherSession,
  setDispatcherActivity,
  addDispatcherActivityHost,
} from "../../testing/dispatcher_inventory_fixtures";
import { CODEX_ACTIVITY_RESTARTING_SESSION, IDLE_SESSION } from "../testing/session_ids";
import { requiredSession } from "../testing/session_fixtures";
import { publishStreams } from "../../testing/network";
import { AppService } from "../../../app/api/app_service_pb";
import { mountApp } from "../../testing/visual_app";

const environmentUid = "0f9c1d2e-0000-4000-8000-00000000a1b2";
const attached = { setup: "SETUP_STATE_SUCCEEDED", harness: { state: "STATE_ATTACHED" } };
function seedSession(
  sessionId: string,
  materialization: "WAITING" | "FAILED" | "UNKNOWN" | "ACCEPTED",
  reason?: string
): void {
  const closed = materialization === "ACCEPTED";
  addDispatcherSession({
    sessionId,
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
      recoverHost: typeof recoverHost;
      renameHost: typeof renameHost;
      IDLE_SESSION: typeof IDLE_SESSION;
      CODEX_ACTIVITY_RESTARTING_SESSION: typeof CODEX_ACTIVITY_RESTARTING_SESSION;
      addDispatcherActivityHost: typeof addDispatcherActivityHost;
      mountApp: typeof mountApp;
    };
  }
}
window.dispatcher = {
  seedSession,
  recoverHost,
  renameHost,
  IDLE_SESSION,
  CODEX_ACTIVITY_RESTARTING_SESSION,
  addDispatcherActivityHost,
  mountApp,
};
