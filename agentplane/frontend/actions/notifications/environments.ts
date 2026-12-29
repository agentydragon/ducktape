import { EnvironmentService } from "../../../controlplane/environments/api/environment_service_pb";
import { getEnvironmentRead, listEnvironmentsRead, listVolumesRead } from "../schemas/environment_reads";
import { actionGroup } from "../rpc";
import { environmentTargetNotification, fixedActionNotification, readDecision } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const methods = EnvironmentService.method;

export const environmentActionGroup: string = actionGroup(EnvironmentService);

export const environmentNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  [methods.listEnvironments.name, fixedActionNotification("List environments")],
  [methods.getEnvironment.name, environmentTargetNotification("Inspect environment")],
  [methods.resumeEnvironment.name, environmentTargetNotification("Resume environment")],
  [methods.listVolumes.name, fixedActionNotification("List volumes")],
]);

const reads = [listEnvironmentsRead, getEnvironmentRead, listVolumesRead];

export function environmentReadDecision(name: string, input: unknown): ActionReadDecision {
  // Resume and unfamiliar operations require full review even without a profile.
  return readDecision(reads, name, input, "invalid");
}
