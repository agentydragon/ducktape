import { fromJson, toJson, type JsonObject } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";

import { Code, ConnectError } from "@connectrpc/connect";

import { appServiceClient } from "../transport/app_service_client";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import type { EnvironmentRef } from "../sandboxes/client";
import { SessionPlacementSchema, SessionSpecSchema, type SessionSpec } from "../../proto/session_pb";
import type { Session } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";

/** Submit once; an uncertain response is reconciled by the caller-minted Session ID. */
export async function createSession(
  target: EnvironmentRef,
  identityUid: string,
  sessionId: string,
  spec: SessionSpec,
  setupScript?: string | null
): Promise<Session> {
  // The form overrides preset scalars, but placement must omit empty rollout
  // fields so older app servers can still parse the JSON.
  const values = toJson(SessionSpecSchema, spec, { alwaysEmitImplicit: true }) as JsonObject;
  if (spec.placement) values.placement = toJson(SessionPlacementSchema, spec.placement);
  const { session } = await appServiceClient.createSession({
    sessionId,
    environmentUid: target.uid,
    identityUid,
    spec: values,
    setupScript: setupScript === undefined ? undefined : fromJson(ValueSchema, setupScript),
  });
  if (!session) throw new Error("App returned no Session");
  if (session.sessionId !== sessionId) {
    throw new Error(`App returned Session ${session.sessionId} for requested Session ${sessionId}`);
  }
  const placement = session.placement?.kind;
  const exactTarget =
    placement?.case === "environmentHosted"
      ? placement.value.environment
      : placement?.case === "centralSamplerV1"
        ? placement.value.executorEnvironment
        : undefined;
  const uid =
    placement?.case === "environmentHosted"
      ? placement.value.environmentUid
      : placement?.case === "centralSamplerV1"
        ? placement.value.executorEnvironmentUid
        : "";
  if (
    exactTarget ? uid || exactTarget.name !== target.name || exactTarget.uid !== target.uid : !uid || uid !== target.uid
  ) {
    throw new Error("App acknowledged a different Environment identity");
  }
  return session;
}

export async function getSession(sessionId: string): Promise<Session> {
  const { session } = await sessionDispatcherClient.getSession({ sessionId });
  if (!session) throw new Error("Dispatcher returned no Session");
  if (session.sessionId !== sessionId) {
    throw new Error(`Dispatcher returned Session ${session.sessionId} for requested Session ${sessionId}`);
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

export function sessionNotVisible(error: unknown): boolean {
  return error instanceof ConnectError && (error.code === Code.NotFound || error.code === Code.Unavailable);
}

/** Read every Dispatcher page before claiming that no other Session names an Identity. */
export async function listIdentitySessions(): Promise<Session[]> {
  const sessions: Session[] = [];
  const visited = new Set<string>();
  let token = "";
  do {
    const response = await sessionDispatcherClient.listSessions({ limit: 100, pageToken: token });
    sessions.push(...response.sessions);
    token = response.nextPageToken;
    if (token && visited.has(token)) throw new Error("Dispatcher repeated a Session page token");
    visited.add(token);
  } while (token);
  return sessions;
}
