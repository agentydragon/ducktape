import { create, fromJson, toJsonString, type JsonObject } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";

import { fetchJson, HttpError } from "../transport/client";
import { createIdentity, deleteIdentity, grantIdentityPolicyBinding } from "../identities/client";
import {
  EnvironmentTargetSchema,
  IdentitySelectorSchema,
  type EnvironmentTarget,
  type Identity,
} from "../../../proto/identity_pb";
import {
  BatchGetEnvironmentResourceSummariesRequestSchema,
  BatchGetEnvironmentResourceSummariesResponseSchema,
  EnvironmentResourcesSchema,
  type EnvironmentResources,
  type EnvironmentResourceSummary,
  CreateVolumeRequestSchema,
  ListVolumesResponseSchema,
  VolumeSchema,
  type Volume,
  type CreateVolumeRequest,
  CreateEnvironmentRequestSchema,
  type CreateEnvironmentRequest,
  EnvironmentMutationRequestSchema,
  EnvironmentIdentityRecordSchema,
  GetRuntimeDiagnosticsResponseSchema,
  ListEnvironmentTemplatesResponseSchema,
  ResumeEnvironmentRequestSchema,
  ResumeEnvironmentResponseSchema,
  ResumeOutcome,
  SetEnvironmentIdleSuspendRequestSchema,
  SetEnvironmentIdentityRequestSchema,
  SetEnvironmentWakeOnSendRequestSchema,
} from "../../../environments/v1/environment_service_pb";
import type { EnvironmentRuntimeStatus } from "../../../proto/session_pb";

export async function getEnvironmentResources(
  target: EnvironmentTarget,
  signal: AbortSignal
): Promise<EnvironmentResources> {
  const result = fromJson(
    EnvironmentResourcesSchema,
    await environmentJSON(`${environmentPath(target)}:resources`, {
      signal,
    })
  );
  if (
    result.target?.namespace !== target.namespace ||
    result.target.name !== target.name ||
    result.target.uid !== target.uid
  ) {
    throw new Error("EnvironmentService returned mismatched resource readings");
  }
  return result;
}

export async function getResourceSummaries(
  targets: EnvironmentTarget[],
  signal: AbortSignal
): Promise<EnvironmentResourceSummary[]> {
  const result = [];
  for (let offset = 0; offset < targets.length; offset += 100) {
    const batch = targets.slice(offset, offset + 100);
    const request = create(BatchGetEnvironmentResourceSummariesRequestSchema, {
      environments: batch.map(({ uid }) => ({ uid })),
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

export async function getRuntimeDiagnostics(target: EnvironmentTarget): Promise<EnvironmentRuntimeStatus> {
  if (!target.namespace || !target.name || !target.uid) throw new Error("Complete Environment target is required");
  const response = fromJson(
    GetRuntimeDiagnosticsResponseSchema,
    await environmentJSON(`${environmentPath(target)}:runtime-diagnostics`, { headers: { Accept: "application/json" } })
  );
  if (
    response.target?.namespace !== target.namespace ||
    response.target.name !== target.name ||
    response.target.uid !== target.uid ||
    !response.incarnationUid ||
    !response.observedAt ||
    !response.status?.environmentRuntimeBootId
  )
    throw new Error("EnvironmentService returned incomplete or mismatched Runtime evidence");
  return response.status;
}

const environmentPath = (target: EnvironmentTarget): string =>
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

export async function createEnvironment(request: CreateEnvironmentRequest): Promise<EnvironmentTarget> {
  if (!request.actingIdentity?.uid) throw new Error("An exact Identity is required to create a Sandbox");
  const body = toJsonString(CreateEnvironmentRequestSchema, request);
  const target = fromJson(
    EnvironmentTargetSchema,
    await environmentJSON("/upstream/environments/v1/environments", environmentPost("POST", body))
  );
  if (!target.namespace || !target.uid || target.name !== request.name)
    throw new Error("EnvironmentService returned an invalid created target");
  return target;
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
): Promise<EnvironmentTarget> {
  const identity = await createIdentity(identityName, `Agent of Sandbox ${request.name}, launched from the app.`);
  try {
    if (policySets.length > 0) await grantIdentityPolicyBinding(identity, policySets);
    return await createEnvironment({
      ...request,
      actingIdentity: create(IdentitySelectorSchema, { uid: identity.identity?.uid ?? "" }),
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

export async function suspendEnvironment(target: EnvironmentTarget): Promise<void> {
  const request = create(EnvironmentMutationRequestSchema, {});
  await environmentJSON(
    `${environmentPath(target)}:suspend`,
    environmentPost("POST", toJsonString(EnvironmentMutationRequestSchema, request))
  );
}

export async function resumeSandbox(target: EnvironmentTarget): Promise<void> {
  const request = create(ResumeEnvironmentRequestSchema, {});
  const response = fromJson(
    ResumeEnvironmentResponseSchema,
    await environmentJSON(
      `${environmentPath(target)}:resume`,
      environmentPost("POST", toJsonString(ResumeEnvironmentRequestSchema, request))
    )
  );
  if (
    response.target?.namespace !== target.namespace ||
    response.target.name !== target.name ||
    response.target.uid !== target.uid
  )
    throw new Error("EnvironmentService returned a different target");
  if (response.outcome === ResumeOutcome.STATE_CHANGED)
    throw new Error("Environment state changed; refresh and try again");
  if (response.outcome !== ResumeOutcome.REQUESTED && response.outcome !== ResumeOutcome.ALREADY_RUNNING)
    throw new Error("EnvironmentService returned no resume outcome");
}

export async function deleteEnvironment(target: EnvironmentTarget): Promise<void> {
  await environmentJSON(`${environmentPath(target)}`, {
    method: "DELETE",
  });
}

/** Only the current Sandbox-owned credential survives; older acting identities are not retained. */
export async function getEnvironmentIdentityRecord(target: EnvironmentTarget): Promise<string | null> {
  const record = fromJson(
    EnvironmentIdentityRecordSchema,
    await environmentJSON(`${environmentPath(target)}:identity-record`)
  );
  return record.identity?.name || null;
}

export async function setEnvironmentIdentity(
  target: EnvironmentTarget,
  identity: Pick<Identity, "name" | "uid"> | null
): Promise<void> {
  if (identity && !identity.uid) throw new Error("An exact Identity is required to bind a Sandbox");
  const request = create(SetEnvironmentIdentityRequestSchema, {
    actingIdentity: identity ? { uid: identity.uid } : undefined,
  });
  await environmentJSON(
    `${environmentPath(target)}:identity`,
    environmentPost("PATCH", toJsonString(SetEnvironmentIdentityRequestSchema, request))
  );
}

export async function setEnvironmentWakeOnSend(target: EnvironmentTarget, wakeOnSend: boolean): Promise<void> {
  const request = create(SetEnvironmentWakeOnSendRequestSchema, { wakeOnSend });
  await environmentJSON(
    `${environmentPath(target)}:wake-policy`,
    environmentPost("PATCH", toJsonString(SetEnvironmentWakeOnSendRequestSchema, request))
  );
}

export async function setEnvironmentIdleSuspend(target: EnvironmentTarget, seconds: number | null): Promise<void> {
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
