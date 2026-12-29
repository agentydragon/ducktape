import { EnvironmentService } from "../../../controlplane/environments/api/environment_service_pb";
import { nativeRead, type NativeRead } from "../rpc";

export const listEnvironmentsRead: NativeRead<typeof EnvironmentService.method.listEnvironments> = nativeRead(
  EnvironmentService.method.listEnvironments,
  // The limit and page token only shape the returned page, so the read names neither.
  { limit: true, pageToken: true },
  () => "All eligible environments"
);

export const getEnvironmentRead: NativeRead<typeof EnvironmentService.method.getEnvironment> = nativeRead(
  EnvironmentService.method.getEnvironment,
  { environmentUid: true },
  ({ environmentUid }) => `Environment ${environmentUid}`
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
