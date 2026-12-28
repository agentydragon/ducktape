import { fromJson, toJson, type JsonObject } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { appServiceClient } from "../transport/app_service_client";
import { required } from "../transport/response_fields";
import { type SessionMetadata } from "../../app/api/app_service_pb";
import { type Session } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import { type EnvironmentRef } from "../environments/client";
import { SessionSpecSchema, type SessionSpec } from "../../proto/session_pb";
import { sessionEnvironmentUid } from "./placement";

/** Submit once; an uncertain response is reconciled by the caller-minted Session ID. */
export async function createSession(
  target: EnvironmentRef,
  identityUid: string,
  sessionId: string,
  spec: SessionSpec,
  setupScript?: string | null
): Promise<Session> {
  const { session } = await appServiceClient.createSession({
    sessionId,
    environmentUid: target.uid,
    identityUid,
    // The app overlays omitted fields from the Environment preset; the form owns every field.
    spec: toJson(SessionSpecSchema, spec, { alwaysEmitImplicit: true }) as JsonObject,
    setupScript: setupScript === undefined ? undefined : fromJson(ValueSchema, setupScript),
  });
  if (!session) throw new Error("App returned no Session");
  if (session.sessionId !== sessionId) {
    throw new Error(`App returned Session ${session.sessionId} for requested Session ${sessionId}`);
  }
  if (sessionEnvironmentUid(session) !== target.uid) {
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
