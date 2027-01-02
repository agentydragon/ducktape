import { EnvironmentService } from "../../../controlplane/environments/api/environment_service_pb";
import { referenceText } from "../../references/names";
import { volumeNoun } from "../../environments/volume_purpose";
import { formatBytes } from "../../ui/format_bytes";
import {
  getEnvironmentByNameRead,
  getEnvironmentIdentityRecordRead,
  getEnvironmentRead,
  getRuntimeDiagnosticsRead,
  getVolumeRead,
  listEnvironmentsRead,
  getStoragePoolRead,
  listStoragePoolsRead,
  listVolumesRead,
} from "../reads/environments";
import { rpcEntry } from "../rpc";
import { environmentReference, readDecision, rpcNotification } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision, RecordNames } from "./types";

const methods = EnvironmentService.method;

export const environmentEntry = <T>(handlers: T): [string, T] => rpcEntry(EnvironmentService, handlers);

export const environmentNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  rpcNotification(methods.listEnvironments, () => "List Environments"),
  rpcNotification(
    methods.getEnvironment,
    async ({ environmentUid }, records) => `Inspect ${await environmentReference(environmentUid, records)}`
  ),
  rpcNotification(methods.getEnvironmentByName, ({ name }) => `Find Environment ${name}`),
  rpcNotification(
    methods.getEnvironmentIdentityRecord,
    async ({ environmentUid }, records) =>
      `Read the workload Identity of ${await environmentReference(environmentUid, records)}`
  ),
  rpcNotification(
    methods.getRuntimeDiagnostics,
    async ({ environmentUid }, records) =>
      `Read live Runtime diagnostics for ${await environmentReference(environmentUid, records)}`
  ),
  rpcNotification(
    methods.resumeEnvironment,
    async ({ environmentUid }, records) => `Resume ${await environmentReference(environmentUid, records)}`
  ),
  rpcNotification(methods.createEnvironment, ({ name }) => `Create Environment ${name}`),
  rpcNotification(
    methods.deleteEnvironment,
    async ({ environmentUid }, records) => `Delete ${await environmentReference(environmentUid, records)}`
  ),
  rpcNotification(methods.listVolumes, () => "List Volumes"),
  rpcNotification(methods.getStoragePool, ({ name }) => `Inspect Storage pool ${name}`),
  rpcNotification(methods.listStoragePools, () => "List Storage pools"),
  rpcNotification(methods.getVolume, async ({ uid }, records) => `Inspect ${await volumeReference(uid, records)}`),
  rpcNotification(methods.createVolume, async ({ capacityBytes, purpose, poolUid }, records) => {
    const volume = `Create a ${formatBytes(capacityBytes)} ${volumeNoun(purpose)}`;
    if (!poolUid) return volume;
    const name = await records.storagePoolName(poolUid);
    return `${volume} in ${referenceText("Storage pool", poolUid, name)}`;
  }),
  rpcNotification(methods.deleteVolume, async ({ uid }, records) => `Delete ${await volumeReference(uid, records)}`),
]);

// A volume has no name of its own: it goes by what it holds and the Environment it is attached to.
async function volumeReference(uid: string, records: RecordNames): Promise<string> {
  const volume = await records.volume(uid);
  if (!volume) return referenceText("Volume", uid);
  const noun = volumeNoun(volume.purpose);
  return volume.environmentUid
    ? `the ${noun} of ${await environmentReference(volume.environmentUid, records)}`
    : `the unattached ${formatBytes(volume.capacityBytes)} ${noun}`;
}

const reads = [
  listEnvironmentsRead,
  getEnvironmentRead,
  getEnvironmentByNameRead,
  getEnvironmentIdentityRecordRead,
  getRuntimeDiagnosticsRead,
  listVolumesRead,
  getVolumeRead,
  getStoragePoolRead,
  listStoragePoolsRead,
];

export function environmentReadDecision(name: string, input: unknown): ActionReadDecision {
  // Resume, the lifecycle calls and unfamiliar operations require full review even without a profile.
  return readDecision(reads, name, input, "invalid");
}
