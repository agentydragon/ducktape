import type { ActionRequest } from "../../../../action_service/api/contracts/action_service_pb";
import { actionArguments } from "../presentation";
import type { ActionNotificationFormatter } from "./types";

export function fixedActionNotification(actionTitle: string): ActionNotificationFormatter {
  return (request) => ({
    actionTitle,
    text: request.description ?? "Action requires approval",
  });
}

export function environmentTargetNotification(actionTitle: string): ActionNotificationFormatter {
  return (request) => {
    const target = actionArguments(request).target;
    const name = target !== null && typeof target === "object" && !Array.isArray(target) ? target.name : undefined;
    return fixedActionNotification(typeof name === "string" && name ? actionTitle + " " + name : actionTitle)(request);
  };
}
