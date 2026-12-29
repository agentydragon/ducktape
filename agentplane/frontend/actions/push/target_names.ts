import type { ActionRequest } from "../../../action_service/api/action_service_pb";
import { AppService } from "../../../app/api/app_service_pb";
import { EnvironmentService, type Volume } from "../../../controlplane/environments/api/environment_service_pb";
import { VolumePurposeSchema } from "../../../proto/volume_pb";
import { binaryClient } from "../../transport/connect";
import { formatBytes } from "../../ui/format_bytes";
import { notificationTarget } from "../notifications";
import { enumValueName } from "../rpc";

// Optional display names must not redirect the browser on a 401.
const environments = binaryClient(EnvironmentService, "/upstream/environments", (input, init) => fetch(input, init));
const app = binaryClient(AppService, "/upstream/app", (input, init) => fetch(input, init));

interface Options {
  signal: AbortSignal;
}

/** The current name of the record the request's notification names, keyed by its ID. Empty if it names none or the
 * record has no name. */
export async function notificationTargetNames(request: ActionRequest): Promise<ReadonlyMap<string, string>> {
  const target = notificationTarget(request);
  if (!target) return new Map();
  const options = { signal: AbortSignal.timeout(3000) };
  const name =
    target.kind === "environment"
      ? await environmentName(target.id, options)
      : target.kind === "volume"
        ? await volumeName(target.id, options)
        : (await app.getSessionMetadata({ sessionId: target.id }, options)).metadata?.name;
  return name ? new Map([[target.id, name]]) : new Map();
}

async function environmentName(uid: string, options: Options): Promise<string | undefined> {
  return (await environments.getEnvironment({ environmentUid: uid }, options)).environment?.name || undefined;
}

// A volume has no name of its own: it reads as its purpose and the Environment it is attached to.
async function volumeName(uid: string, options: Options): Promise<string | undefined> {
  const { volume } = await environments.getVolume({ uid }, options);
  if (!volume) return undefined;
  const purpose = volumePurpose(volume);
  if (!volume.environmentUid) return `unattached ${purpose}, ${formatBytes(volume.capacityBytes)}`;
  return `${purpose} of ${(await environmentName(volume.environmentUid, options)) ?? `environment ${volume.environmentUid}`}`;
}

function volumePurpose(volume: Volume): string {
  return (enumValueName(VolumePurposeSchema, volume.purpose) ?? "volume").toLowerCase().replaceAll("_", " ");
}
