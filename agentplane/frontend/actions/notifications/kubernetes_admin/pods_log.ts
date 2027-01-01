import { actionArguments } from "../../presentation";

import type { ActionRequest } from "../../../../action_service/api/action_service_pb";
import type { ActionNotificationParts } from "../types";

import { podsLogSource } from "../../schemas/kubernetes_admin/pods_log";
import { podsLogArguments } from "../../schemas/kubernetes_admin/arguments";

export function podsLogNotification(request: ActionRequest): ActionNotificationParts | null {
  const parsed = podsLogArguments.safeParse(actionArguments(request));
  if (!parsed.success) return null;

  const { target, suffix } = podsLogSource(parsed.data);
  return {
    actionTitle: `View logs for ${target}${suffix}`,
    text: request.description ?? "Action requires approval",
  };
}
