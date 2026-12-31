import { environments } from "../transport/environments_client";
import { required } from "../transport/response_fields";
import { create } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";

import { createIdentity, deleteIdentity, grantIdentityPolicyBinding } from "../identities/client";
import type { Identity } from "../../proto/identity_pb";
import {
  type Volume,
  type StoragePool,
  type CreateVolumeRequest,
  type CreateEnvironmentRequest,
  type EnvironmentDescriptor,
  ResumeOutcome,
} from "../../controlplane/environments/api/environment_service_pb";

/** One exact Environment incarnation: the UID selects it, the name labels it. A descriptor is one. */
export type EnvironmentRef = Pick<EnvironmentDescriptor, "uid" | "name">;

export async function createEnvironment(request: CreateEnvironmentRequest): Promise<EnvironmentRef> {
  if (!request.actingIdentityUid) throw new Error("An exact Identity is required to create an Environment");
  const { uid, name } = await environments.createEnvironment(request);
  if (!uid || name !== request.name) throw new Error("EnvironmentService returned an invalid created target");
  return { uid, name };
}

/**
 * Launches an Environment as a new Identity: the Identity, its PolicySets, the Volumes `allocate` creates for it, then
 * the Environment naming it. `allocate` is null when the launch creates no Volumes. If a step is refused before
 * `allocate` runs, the Identity is deleted, and with it its grant; a failure whose outcome is unknown leaves it for the
 * Identities page. Once `allocate` runs the Identity stays, since Volumes may belong to it, and a retry acts as it.
 */
export async function launchEnvironment(
  request: CreateEnvironmentRequest,
  identityName: string,
  policySets: string[],
  allocate: ((identityUid: string) => Promise<void>) | null
): Promise<EnvironmentRef> {
  const identity = await createIdentity(identityName, `Agent of Environment ${request.name}, launched from the app.`);
  const actingIdentityUid = identity.identity?.uid ?? "";
  let owns = false;
  try {
    if (policySets.length > 0) await grantIdentityPolicyBinding(identity, policySets);
    if (allocate !== null) {
      owns = true;
      await allocate(actingIdentityUid);
    }
    return await createEnvironment({ ...request, actingIdentityUid });
  } catch (failure) {
    if (!owns && isDefiniteRefusal(failure)) await deleteIdentity(identity);
    throw failure;
  }
}

export async function suspendEnvironment(target: EnvironmentRef): Promise<void> {
  await environments.suspendEnvironment({ environmentUid: target.uid });
}

export async function resumeEnvironment(target: EnvironmentRef): Promise<void> {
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

export async function setEnvironmentIdentity(
  target: EnvironmentRef,
  identity: Pick<Identity, "name" | "uid"> | null
): Promise<void> {
  if (identity && !identity.uid) throw new Error("An exact Identity is required to bind an Environment");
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

export async function listStoragePools(): Promise<StoragePool[]> {
  const pools: StoragePool[] = [];
  let afterUid = "";
  do {
    const page = await environments.listStoragePools({ afterUid });
    pools.push(...page.pools);
    afterUid = page.nextAfterUid;
  } while (afterUid);
  return pools;
}

export async function createVolume(request: CreateVolumeRequest): Promise<Volume> {
  const volume = required((await environments.createVolume(request)).volume, "volume");
  if (!volume.uid || volume.uid !== request.uid) throw new Error("Unexpected volume UID");
  return volume;
}

export async function deleteVolume(uid: string): Promise<void> {
  await environments.deleteVolume({ uid });
}
