import { actionArguments } from "../../presentation";

import type { ActionRequest } from "../../../../../action_service/api/contracts/action_service_pb";
import type { ActionNotificationParts } from "../types";

import { resourcesListArguments } from "../../schemas/kubernetes_admin/arguments";

import { resourceListTitle, resourceListOptions } from "../../schemas/kubernetes_admin/resource_list";

export function resourcesListNotification(request: ActionRequest): ActionNotificationParts | null {
  const parsed = resourcesListArguments.safeParse(actionArguments(request));
  if (!parsed.success) return null;
  return { actionTitle: resourceListTitle(parsed.data), text: resourceListOptions(parsed.data).join(" · ") };
}
