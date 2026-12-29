import { EnvironmentService } from "../../../controlplane/environments/api/environment_service_pb";
import { getEnvironmentRead, getVolumeRead, listEnvironmentsRead, listVolumesRead } from "../schemas/environment_reads";
import { actionGroup } from "../rpc";
import { fixedActionNotification, readDecision, uidTargetNotification } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const methods = EnvironmentService.method;

export const environmentActionGroup: string = actionGroup(EnvironmentService);

export const environmentNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  [methods.listEnvironments.name, fixedActionNotification("List environments")],
  [methods.getEnvironment.name, uidTargetNotification("Inspect environment", "environment_uid")],
  [methods.resumeEnvironment.name, uidTargetNotification("Resume environment", "environment_uid")],
  [methods.createEnvironment.name, fixedActionNotification("Create environment")],
  [methods.deleteEnvironment.name, uidTargetNotification("Delete environment", "environment_uid")],
  [methods.listVolumes.name, fixedActionNotification("List volumes")],
  [methods.getVolume.name, uidTargetNotification("Inspect volume", "uid")],
  [methods.createVolume.name, fixedActionNotification("Create volume")],
  [methods.deleteVolume.name, uidTargetNotification("Delete volume", "uid")],
]);

const reads = [listEnvironmentsRead, getEnvironmentRead, listVolumesRead, getVolumeRead];

export function environmentReadDecision(name: string, input: unknown): ActionReadDecision {
  // Resume, the lifecycle calls and unfamiliar operations require full review even without a profile.
  return readDecision(reads, name, input, "invalid");
}
