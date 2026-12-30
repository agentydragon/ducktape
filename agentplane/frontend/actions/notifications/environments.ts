import { EnvironmentService } from "../../../controlplane/environments/api/environment_service_pb";
import { volumeNoun } from "../../environments/volume_purpose";
import { formatBytes } from "../../ui/format_bytes";
import { getEnvironmentRead, getVolumeRead, listEnvironmentsRead, listVolumesRead } from "../reads/environments";
import { rpcEntries } from "../rpc";
import { environmentReference, readDecision, rpcNotification } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision, RecordNames } from "./types";

const methods = EnvironmentService.method;

export const environmentEntries = <T>(handlers: T): [string, T][] => rpcEntries(EnvironmentService, handlers);

export const environmentNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  rpcNotification(methods.listEnvironments, () => "List environments"),
  rpcNotification(
    methods.getEnvironment,
    async ({ environmentUid }, records) => `Inspect ${await environmentReference(environmentUid, records)}`
  ),
  rpcNotification(
    methods.resumeEnvironment,
    async ({ environmentUid }, records) => `Resume ${await environmentReference(environmentUid, records)}`
  ),
  rpcNotification(methods.createEnvironment, ({ name }) => `Create environment ${name}`),
  rpcNotification(
    methods.deleteEnvironment,
    async ({ environmentUid }, records) => `Delete ${await environmentReference(environmentUid, records)}`
  ),
  rpcNotification(methods.listVolumes, () => "List volumes"),
  rpcNotification(methods.getVolume, async ({ uid }, records) => `Inspect ${await volumeReference(uid, records)}`),
  rpcNotification(
    methods.createVolume,
    ({ capacityBytes, purpose }) => `Create a ${formatBytes(capacityBytes)} ${volumeNoun(purpose)}`
  ),
  rpcNotification(methods.deleteVolume, async ({ uid }, records) => `Delete ${await volumeReference(uid, records)}`),
]);

// A volume has no name of its own: it goes by what it holds and the Environment it is attached to.
async function volumeReference(uid: string, records: RecordNames): Promise<string> {
  const volume = await records.volume(uid);
  if (!volume) return `volume ${uid.slice(0, 8)}`;
  const noun = volumeNoun(volume.purpose);
  return volume.environmentUid
    ? `the ${noun} of ${await environmentReference(volume.environmentUid, records)}`
    : `the unattached ${formatBytes(volume.capacityBytes)} ${noun}`;
}

const reads = [listEnvironmentsRead, getEnvironmentRead, listVolumesRead, getVolumeRead];

export function environmentReadDecision(name: string, input: unknown): ActionReadDecision {
  // Resume, the lifecycle calls and unfamiliar operations require full review even without a profile.
  return readDecision(reads, name, input, "invalid");
}
