import type { MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { appServiceClient } from "../transport/app_service_client";
import { required } from "../transport/response_fields";
import { type SessionMetadata, type SessionOverridesSchema } from "../../app/api/app_service_pb";
import { type Session, type SessionOptions } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { type EnvironmentRef } from "../environments/client";
import type { SessionSpec } from "../../proto/session_pb";
import { sessionEnvironmentUid } from "./placement";

/** Submit once; an uncertain response is reconciled by the caller-minted Session ID. */
export async function createSession(
  target: EnvironmentRef | undefined,
  identityUid: string,
  sessionId: string,
  spec: SessionSpec,
  setupScript?: string | null,
  options?: SessionOptions,
  sessionPreset?: string
): Promise<Session> {
  const setupScriptOverride: MessageInitShape<typeof SessionOverridesSchema>["setupScriptOverride"] =
    setupScript === undefined
      ? { case: undefined }
      : setupScript === null
        ? { case: "clearSetupScript", value: {} }
        : { case: "setupScript", value: setupScript };
  const { session } = await appServiceClient.createSession({
    sessionId,
    environmentUid: target?.uid,
    sessionPreset,
    identityUid,
    options,
    overrides: {
      // The form owns all the scalar fields. Send an empty value explicitly to clear a preset value.
      cwd: target ? spec.cwd : undefined,
      model: spec.model,
      reasoningEffort: spec.reasoningEffort,
      instructions: spec.instructions,
      placementOverride: spec.placement ? { case: "placement", value: spec.placement } : { case: undefined },
      setupScriptOverride,
    },
  });
  if (!session) throw new Error("App returned no Session");
  if (session.sessionId !== sessionId) {
    throw new Error(`App returned Session ${session.sessionId} for requested Session ${sessionId}`);
  }
  if (sessionEnvironmentUid(session) !== target?.uid) {
    throw new Error("App acknowledged a different Environment identity");
  }
  return session;
}

/** Classify explicit create rejections; transport failures remain uncertain. */
export function sessionCreateRejected(error: unknown): boolean {
  return (
    error instanceof ConnectError &&
    [
      Code.InvalidArgument,
      Code.NotFound,
      Code.AlreadyExists,
      Code.PermissionDenied,
      Code.FailedPrecondition,
      Code.Aborted,
      Code.Unauthenticated,
    ].includes(error.code)
  );
}

export async function getSessionMetadata(sessionId: string, signal?: AbortSignal): Promise<SessionMetadata> {
  return required((await appServiceClient.getSessionMetadata({ sessionId }, { signal })).metadata, "metadata");
}

/** Set or clear the operator-managed name. */
export async function renameSession(sessionId: string, name: string | null): Promise<SessionMetadata> {
  return required((await appServiceClient.renameSession({ sessionId, name: name ?? undefined })).metadata, "metadata");
}
