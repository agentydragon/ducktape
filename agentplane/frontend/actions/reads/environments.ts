import { EnvironmentService } from "../../../controlplane/environments/api/environment_service_pb";
import { nativeRead, type NativeRead } from "../rpc";

export const listEnvironmentsRead: NativeRead<typeof EnvironmentService.method.listEnvironments> = nativeRead(
  EnvironmentService.method.listEnvironments,
  // Pagination and projection only shape the output, so the read names none of them.
  { limit: true, pageToken: true, fieldMask: true },
  () => "All eligible environments"
);

export const getEnvironmentRead: NativeRead<typeof EnvironmentService.method.getEnvironment> = nativeRead(
  EnvironmentService.method.getEnvironment,
  // The projection only shapes the output; the UID identifies the target.
  { environmentUid: true, fieldMask: true },
  ({ environmentUid }) => `Environment ${environmentUid}`
);

export const getEnvironmentByNameRead: NativeRead<typeof EnvironmentService.method.getEnvironmentByName> = nativeRead(
  EnvironmentService.method.getEnvironmentByName,
  { name: true, fieldMask: true },
  ({ name }) => `Environment named ${name}`
);

export const getEnvironmentIdentityRecordRead: NativeRead<
  typeof EnvironmentService.method.getEnvironmentIdentityRecord
> = nativeRead(
  EnvironmentService.method.getEnvironmentIdentityRecord,
  { environmentUid: true },
  ({ environmentUid }) => `Current workload Identity of Environment ${environmentUid}`
);

export const getRuntimeDiagnosticsRead: NativeRead<typeof EnvironmentService.method.getRuntimeDiagnostics> = nativeRead(
  EnvironmentService.method.getRuntimeDiagnostics,
  { environmentUid: true },
  ({ environmentUid }) => `Live Runtime diagnostics for Environment ${environmentUid}`
);

export const listVolumesRead: NativeRead<typeof EnvironmentService.method.listVolumes> = nativeRead(
  EnvironmentService.method.listVolumes,
  { afterUid: true },
  // A later page lists the same volumes, so the card need not say which page.
  () => "All retained volumes"
);

export const getVolumeRead: NativeRead<typeof EnvironmentService.method.getVolume> = nativeRead(
  EnvironmentService.method.getVolume,
  { uid: true },
  ({ uid }) => `Volume ${uid}`
);

export const getStoragePoolRead: NativeRead<typeof EnvironmentService.method.getStoragePool> = nativeRead(
  EnvironmentService.method.getStoragePool,
  { name: true, createIdempotencyKey: false },
  ({ name }) => `Storage pool ${name}`
);

export const listStoragePoolsRead: NativeRead<typeof EnvironmentService.method.listStoragePools> = nativeRead(
  EnvironmentService.method.listStoragePools,
  { afterUid: true },
  () => "All storage pools"
);
