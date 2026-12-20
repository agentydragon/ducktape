import { create, fromJson, toJsonString, type JsonObject } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";

import { fetchJson, HttpError } from "../transport/client";
import { createIdentity, deleteIdentity, grantIdentityPolicyBinding } from "../identities/client";
import type { Identity } from "../../../proto/identity_pb";
import {
  BatchGetEnvironmentResourceSummariesRequestSchema,
  BatchGetEnvironmentResourceSummariesResponseSchema,
  GetEnvironmentResourcesResponseSchema,
  type GetEnvironmentResourcesResponse,
  type EnvironmentResourceSummary,
  CreateVolumeRequestSchema,
  ListVolumesResponseSchema,
  VolumeSchema,
  type Volume,
  type CreateVolumeRequest,
  CreateEnvironmentRequestSchema,
  CreateEnvironmentResponseSchema,
  type CreateEnvironmentRequest,
  type EnvironmentDescriptor,
  type RuntimeAssignment,
  SuspendEnvironmentRequestSchema,
  GetEnvironmentIdentityRecordResponseSchema,
  GetRuntimeDiagnosticsResponseSchema,
  ListRuntimeAssignmentsResponseSchema,
  ListEnvironmentTemplatesResponseSchema,
  ResumeEnvironmentRequestSchema,
  ResumeEnvironmentResponseSchema,
  ResumeOutcome,
  SetEnvironmentIdleSuspendRequestSchema,
  SetEnvironmentIdentityRequestSchema,
  SetEnvironmentWakeOnSendRequestSchema,
} from "../../../environments/v1/environment_service_pb";
import type { EnvironmentRuntimeStatus } from "../../../proto/session_pb";

export type { RuntimeAssignment };

/** One exact Environment incarnation: the UID selects it, the name labels it. A descriptor is one. */
export type EnvironmentRef = Pick<EnvironmentDescriptor, "uid" | "name">;

export async function getEnvironmentResources(
  target: EnvironmentRef,
  signal: AbortSignal
): Promise<GetEnvironmentResourcesResponse> {
  const result = fromJson(
    GetEnvironmentResourcesResponseSchema,
    await environmentJSON(`${environmentPath(target)}:resources`, {
      signal,
    })
  );
  if (result.environmentUid !== target.uid) {
    throw new Error("EnvironmentService returned mismatched resource readings");
  }
  return result;
}

export async function getResourceSummaries(
  targets: EnvironmentRef[],
  signal: AbortSignal
): Promise<EnvironmentResourceSummary[]> {
  const result = [];
  for (let offset = 0; offset < targets.length; offset += 100) {
    const batch = targets.slice(offset, offset + 100);
    const request = create(BatchGetEnvironmentResourceSummariesRequestSchema, {
      environmentUids: batch.map(({ uid }) => uid),
    });
    const { items } = fromJson(
      BatchGetEnvironmentResourceSummariesResponseSchema,
      await environmentJSON("/upstream/environments/v1/environments:batchGetResourceSummaries", {
        ...environmentPost("POST", toJsonString(BatchGetEnvironmentResourceSummariesRequestSchema, request)),
        signal,
      })
    );
    result.push(...items);
  }
  return result;
}

export async function getRuntimeDiagnostics(target: EnvironmentRef): Promise<EnvironmentRuntimeStatus> {
  if (!target.uid) throw new Error("An Environment UID is required");
  const response = fromJson(
    GetRuntimeDiagnosticsResponseSchema,
    await environmentJSON(`${environmentPath(target)}:runtime-diagnostics`, { headers: { Accept: "application/json" } })
  );
  if (
    response.environmentUid !== target.uid ||
    !response.incarnationUid ||
    !response.observedAt ||
    !response.status?.environmentRuntimeBootId
  )
    throw new Error("EnvironmentService returned incomplete or mismatched Runtime evidence");
  return response.status;
}

/** Read every page of the EnvironmentService Runtime assignment inventory. */
export async function listRuntimeAssignments(signal?: AbortSignal): Promise<{ items: RuntimeAssignment[] }> {
  const items: RuntimeAssignment[] = [];
  const seenTokens = new Set<string>();
  let pageToken = "";
  do {
    const query = new URLSearchParams({ limit: "100" });
    if (pageToken) query.set("page_token", pageToken);
    const page = fromJson(
      ListRuntimeAssignmentsResponseSchema,
      await environmentJSON(`/upstream/environments/v1/runtime-assignments?${query}`, { signal })
    );
    items.push(...page.items);
    pageToken = page.nextPageToken;
    if (pageToken && seenTokens.has(pageToken)) {
      throw new Error("EnvironmentService repeated a Runtime assignment page token");
    }
    if (pageToken) seenTokens.add(pageToken);
  } while (pageToken);
  return { items };
}

const environmentPath = (target: EnvironmentRef): string =>
  `/upstream/environments/v1/environment-uids/${encodeURIComponent(target.uid)}`;

async function environmentJSON(path: string, init?: RequestInit): Promise<JsonObject> {
  const body = await fetchJson(path, init);
  if (typeof body !== "object" || body === null || Array.isArray(body))
    throw new Error("Invalid EnvironmentService response");
  return body;
}

function environmentPost(method: string, body: string): RequestInit {
  return { method, headers: { "Content-Type": "application/json" }, body };
}

export async function listEnvironmentTemplates(): Promise<string[]> {
  return fromJson(
    ListEnvironmentTemplatesResponseSchema,
    await environmentJSON("/upstream/environments/v1/environment-templates")
  ).names;
}

export async function createEnvironment(request: CreateEnvironmentRequest): Promise<EnvironmentRef> {
  if (!request.actingIdentityUid) throw new Error("An exact Identity is required to create a Sandbox");
  const body = toJsonString(CreateEnvironmentRequestSchema, request);
  const { uid, name } = fromJson(
    CreateEnvironmentResponseSchema,
    await environmentJSON("/upstream/environments/v1/environments", environmentPost("POST", body))
  );
  if (!uid || name !== request.name) throw new Error("EnvironmentService returned an invalid created target");
  return { uid, name };
}

/**
 * Launches a Sandbox as three operations: the Identity it acts as, that Identity's PolicySets, then
 * the Sandbox naming it. If a step is refused, the Identity is deleted, and with it its grant; a
 * failure whose outcome is unknown leaves it for the Identities page.
 */
export async function launchEnvironment(
  request: CreateEnvironmentRequest,
  identityName: string,
  policySets: string[]
): Promise<EnvironmentRef> {
  const identity = await createIdentity(identityName, `Agent of Sandbox ${request.name}, launched from the app.`);
  try {
    if (policySets.length > 0) await grantIdentityPolicyBinding(identity, policySets);
    return await createEnvironment({
      ...request,
      actingIdentityUid: identity.identity?.uid ?? "",
    });
  } catch (failure) {
    if (
      failure instanceof HttpError &&
      failure.status >= 400 &&
      failure.status < 500 &&
      failure.status !== 408 &&
      failure.status !== 429
    ) {
      await deleteIdentity(identity);
    }
    throw failure;
  }
}

export async function suspendEnvironment(target: EnvironmentRef): Promise<void> {
  const request = create(SuspendEnvironmentRequestSchema, {});
  await environmentJSON(
    `${environmentPath(target)}:suspend`,
    environmentPost("POST", toJsonString(SuspendEnvironmentRequestSchema, request))
  );
}

export async function resumeSandbox(target: EnvironmentRef): Promise<void> {
  const request = create(ResumeEnvironmentRequestSchema, {});
  const response = fromJson(
    ResumeEnvironmentResponseSchema,
    await environmentJSON(
      `${environmentPath(target)}:resume`,
      environmentPost("POST", toJsonString(ResumeEnvironmentRequestSchema, request))
    )
  );
  if (response.environmentUid !== target.uid) throw new Error("EnvironmentService returned a different target");
  if (response.outcome === ResumeOutcome.STATE_CHANGED)
    throw new Error("Environment state changed; refresh and try again");
  if (response.outcome !== ResumeOutcome.REQUESTED && response.outcome !== ResumeOutcome.ALREADY_RUNNING)
    throw new Error("EnvironmentService returned no resume outcome");
}

export async function deleteEnvironment(target: EnvironmentRef): Promise<void> {
  await environmentJSON(`${environmentPath(target)}`, {
    method: "DELETE",
  });
}

/** Only the current Environment-owned credential survives; older acting identities are not retained. */
export async function getEnvironmentIdentityRecord(target: EnvironmentRef): Promise<string | null> {
  const record = fromJson(
    GetEnvironmentIdentityRecordResponseSchema,
    await environmentJSON(`${environmentPath(target)}:identity-record`)
  );
  return record.identity?.name || null;
}

export async function setEnvironmentIdentity(
  target: EnvironmentRef,
  identity: Pick<Identity, "name" | "uid"> | null
): Promise<void> {
  if (identity && !identity.uid) throw new Error("An exact Identity is required to bind a Sandbox");
  const request = create(SetEnvironmentIdentityRequestSchema, {
    actingIdentityUid: identity?.uid,
  });
  await environmentJSON(
    `${environmentPath(target)}:identity`,
    environmentPost("PATCH", toJsonString(SetEnvironmentIdentityRequestSchema, request))
  );
}

export async function setEnvironmentWakeOnSend(target: EnvironmentRef, wakeOnSend: boolean): Promise<void> {
  const request = create(SetEnvironmentWakeOnSendRequestSchema, { wakeOnSend });
  await environmentJSON(
    `${environmentPath(target)}:wake-policy`,
    environmentPost("PATCH", toJsonString(SetEnvironmentWakeOnSendRequestSchema, request))
  );
}

export async function setEnvironmentIdleSuspend(target: EnvironmentRef, seconds: number | null): Promise<void> {
  const request = create(SetEnvironmentIdleSuspendRequestSchema, {
    idleSuspendAfter: seconds === null ? undefined : create(DurationSchema, { seconds: BigInt(seconds) }),
  });
  await environmentJSON(
    `${environmentPath(target)}:idle-suspend`,
    environmentPost("PATCH", toJsonString(SetEnvironmentIdleSuspendRequestSchema, request))
  );
}

const volumesPath = "/upstream/environments/v1/volumes";
export async function listVolumes(): Promise<Volume[]> {
  const volumes: Volume[] = [];
  let after = "";
  do {
    const page = fromJson(
      ListVolumesResponseSchema,
      await environmentJSON(volumesPath + (after ? "?after_uid=" + encodeURIComponent(after) : ""))
    );
    volumes.push(...page.volumes);
    after = page.nextAfterUid;
  } while (after);
  return volumes;
}

export async function createVolume(request: CreateVolumeRequest): Promise<Volume> {
  return fromJson(
    VolumeSchema,
    await environmentJSON(volumesPath, environmentPost("POST", toJsonString(CreateVolumeRequestSchema, request)))
  );
}

export async function deleteVolume(uid: string): Promise<void> {
  await environmentJSON(`${volumesPath}/${encodeURIComponent(uid)}`, { method: "DELETE" });
}
