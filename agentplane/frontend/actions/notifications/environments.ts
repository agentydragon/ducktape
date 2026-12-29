import { EnvironmentService } from "../../../controlplane/environments/api/environment_service_pb";
import { getEnvironmentRead, getVolumeRead, listEnvironmentsRead, listVolumesRead } from "../schemas/environment_reads";
import { actionGroup } from "../rpc";
import {
  type NotificationTarget,
  type NotificationTitles,
  notificationTargets,
  readDecision,
  titledNotifications,
} from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const methods = EnvironmentService.method;

export const environmentActionGroup: string = actionGroup(EnvironmentService);

const environment: NotificationTarget = { kind: "environment", field: "environment_uid" };
const volume: NotificationTarget = { kind: "volume", field: "uid" };

const titles: NotificationTitles = new Map([
  [methods.listEnvironments.name, ["List environments"]],
  [methods.getEnvironment.name, ["Inspect environment", environment]],
  [methods.resumeEnvironment.name, ["Resume environment", environment]],
  [methods.createEnvironment.name, ["Create environment"]],
  [methods.deleteEnvironment.name, ["Delete environment", environment]],
  [methods.listVolumes.name, ["List volumes"]],
  [methods.getVolume.name, ["Inspect volume", volume]],
  // The UID is the one the new volume will take, so there is no record to name yet.
  [methods.createVolume.name, ["Create volume"]],
  [methods.deleteVolume.name, ["Delete volume", volume]],
]);

export const environmentNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> =
  titledNotifications(titles);
export const environmentNotificationTargets: ReadonlyMap<string, NotificationTarget> = notificationTargets(titles);

const reads = [listEnvironmentsRead, getEnvironmentRead, listVolumesRead, getVolumeRead];

export function environmentReadDecision(name: string, input: unknown): ActionReadDecision {
  // Resume, the lifecycle calls and unfamiliar operations require full review even without a profile.
  return readDecision(reads, name, input, "invalid");
}
