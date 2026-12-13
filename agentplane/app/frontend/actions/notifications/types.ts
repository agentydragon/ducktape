import type { ActionRequest } from "../../../../action_service/api/contracts/action_service_pb";

export interface ActionNotificationContent {
  title: string;
  text: string;
}

/** The notification-specific contribution; the service worker combines it with the caller title. */
export interface ActionNotificationParts {
  actionTitle: string;
  text: string;
}

export type ActionNotificationFormatter = (
  request: ActionRequest,
  names?: ReadonlyMap<string, string>
) => ActionNotificationParts | null;

export type ActionReadDecision = { kind: "not-read" } | { kind: "invalid" } | { kind: "scoped"; scope: string };
