import { create } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";

import { binaryClient } from "../transport/connect";
import { createIdentity, deleteIdentity, grantIdentityPolicyBinding } from "../identities/client";
import type { Identity } from "../../../proto/identity_pb";
import {
  type GetEnvironmentResourcesResponse,
  type EnvironmentResourceSummary,
  EnvironmentService,
  type Volume,
  type CreateVolumeRequest,
  type CreateEnvironmentRequest,
  type EnvironmentDescriptor,
  type RuntimeAssignment,
  ResumeOutcome,
} from "../../../environments/v1/environment_service_pb";
import type { EnvironmentRuntimeStatus } from "../../../proto/session_pb";

export type { RuntimeAssignment };

/** One exact Environment incarnation: the UID selects it, the name labels it. A descriptor is one. */
export type EnvironmentRef = Pick<EnvironmentDescriptor, "uid" | "name">;

export async function getEnvironmentResources(
  target: EnvironmentRef,
  signal: AbortSignal
): Promise<GetEnvironmentResourcesResponse> {
  const result = await environments.getEnvironmentResources({ environmentUid: target.uid }, { signal });
  if (result.environmentUid !== target.uid) {
    throw new Error("EnvironmentService returned mismatched resource readings");
  }
  return result;
}

export async function getResourceSummaries(
  targets: EnvironmentRef[],
  signal: AbortSignal
): Promise<EnvironmentResourceSummary[]> {
  const result: EnvironmentResourceSummary[] = [];
  for (let offset = 0; offset < targets.length; offset += 100) {
    const batch = targets.slice(offset, offset + 100);
    const { items } = await environments.batchGetEnvironmentResourceSummaries(
      { environmentUids: batch.map(({ uid }) => uid) },
      { signal }
    );
    result.push(...items);
  }
  return result;
}

export async function getRuntimeDiagnostics(target: EnvironmentRef): Promise<EnvironmentRuntimeStatus> {
  if (!target.uid) throw new Error("An Environment UID is required");
  const response = await environments.getRuntimeDiagnostics({ environmentUid: target.uid });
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
    const page = await environments.listRuntimeAssignments({ limit: 100, pageToken }, { signal });
    items.push(...page.items);
    pageToken = page.nextPageToken;
    if (pageToken && seenTokens.has(pageToken)) {
      throw new Error("EnvironmentService repeated a Runtime assignment page token");
    }
    if (pageToken) seenTokens.add(pageToken);
  } while (pageToken);
  return { items };
}

export async function listEnvironmentTemplates(): Promise<string[]> {
  return (await environments.listEnvironmentTemplates({})).names;
}

export async function createEnvironment(request: CreateEnvironmentRequest): Promise<EnvironmentRef> {
  if (!request.actingIdentityUid) throw new Error("An exact Identity is required to create a Sandbox");
  const { uid, name } = await environments.createEnvironment(request);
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
    if (isDefiniteRefusal(failure)) {
      await deleteIdentity(identity);
    }
    throw failure;
  }
}

export async function suspendEnvironment(target: EnvironmentRef): Promise<void> {
  await environments.suspendEnvironment({ environmentUid: target.uid });
}

export async function resumeSandbox(target: EnvironmentRef): Promise<void> {
  const response = await environments.resumeEnvironment({ environmentUid: target.uid });
  if (response.environmentUid !== target.uid) throw new Error("EnvironmentService returned a different target");
  if (response.outcome === ResumeOutcome.STATE_CHANGED)
    throw new Error("Environment state changed; refresh and try again");
  if (response.outcome !== ResumeOutcome.REQUESTED && response.outcome !== ResumeOutcome.ALREADY_RUNNING)
    throw new Error("EnvironmentService returned no resume outcome");
}

export async function deleteEnvironment(target: EnvironmentRef): Promise<void> {
  await environments.deleteEnvironment({ environmentUid: target.uid });
}

/** Only the current Environment-owned credential survives; older acting identities are not retained. */
export async function getEnvironmentIdentityRecord(target: EnvironmentRef): Promise<string | null> {
  const record = await environments.getEnvironmentIdentityRecord({ environmentUid: target.uid });
  return record.identity?.name || null;
}

export async function setEnvironmentIdentity(
  target: EnvironmentRef,
  identity: Pick<Identity, "name" | "uid"> | null
): Promise<void> {
  if (identity && !identity.uid) throw new Error("An exact Identity is required to bind a Sandbox");
  await environments.setEnvironmentIdentity({ environmentUid: target.uid, actingIdentityUid: identity?.uid });
}

export async function setEnvironmentWakeOnSend(target: EnvironmentRef, wakeOnSend: boolean): Promise<void> {
  await environments.setEnvironmentWakeOnSend({ environmentUid: target.uid, wakeOnSend });
}

export async function setEnvironmentIdleSuspend(target: EnvironmentRef, seconds: number | null): Promise<void> {
  await environments.setEnvironmentIdleSuspend({
    environmentUid: target.uid,
    idleSuspendAfter: seconds === null ? undefined : create(DurationSchema, { seconds: BigInt(seconds) }),
  });
}

const environments = binaryClient(EnvironmentService, "/upstream/environments");

function isDefiniteRefusal(error: unknown): error is ConnectError {
  if (!(error instanceof ConnectError)) return false;
  return [
    Code.InvalidArgument,
    Code.NotFound,
    Code.AlreadyExists,
    Code.PermissionDenied,
    Code.FailedPrecondition,
    Code.Aborted,
    Code.OutOfRange,
    Code.Unauthenticated,
    Code.Unimplemented,
  ].includes(error.code);
}

export async function listVolumes(): Promise<Volume[]> {
  const volumes: Volume[] = [];
  let afterUid = "";
  do {
    const page = await environments.listVolumes({ afterUid });
    volumes.push(...page.volumes);
    afterUid = page.nextAfterUid;
  } while (afterUid);
  return volumes;
}

export function createVolume(request: CreateVolumeRequest): Promise<Volume> {
  return environments.createVolume(request);
}

export async function deleteVolume(uid: string): Promise<void> {
  await environments.deleteVolume({ uid });
}
