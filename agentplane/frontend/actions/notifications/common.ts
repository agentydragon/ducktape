import type { ActionRequest } from "../../../action_service/api/action_service_pb";
import { actionArguments } from "../presentation";
import type { NativeRead, UnaryMethod } from "../rpc";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

export function fixedActionNotification(actionTitle: string): ActionNotificationFormatter {
  return (request) => ({
    actionTitle,
    text: request.description ?? "Action requires approval",
  });
}

/** The argument holding the ID of an existing record a notification names. The service worker looks up the record's
 * current name before it shows the notification. */
export interface NotificationTarget {
  kind: "environment" | "volume" | "session";
  field: string;
}

/** One group's notification titles by Action name, with the record each Action names. */
export type NotificationTitles = ReadonlyMap<string, readonly [title: string, target?: NotificationTarget]>;

export function titledNotifications(titles: NotificationTitles): ReadonlyMap<string, ActionNotificationFormatter> {
  return new Map(
    Array.from(titles, ([name, [title, target]]) => [
      name,
      target ? targetNotification(title, target) : fixedActionNotification(title),
    ])
  );
}

export function notificationTargets(titles: NotificationTitles): ReadonlyMap<string, NotificationTarget> {
  return new Map(Array.from(titles).flatMap(([name, [, target]]) => (target ? [[name, target] as const] : [])));
}

/** The ID in the request's target argument, if it sets one. */
export function targetId(request: ActionRequest, target: NotificationTarget): string | undefined {
  const id = actionArguments(request)[target.field];
  return typeof id === "string" && id ? id : undefined;
}

// Without a resolved name, an Environment or volume is named by its UID; a Session ID is too long for a title.
function targetNotification(actionTitle: string, target: NotificationTarget): ActionNotificationFormatter {
  return (request, names) => {
    const id = targetId(request, target);
    const name = id && names?.get(id);
    const title = name
      ? `${actionTitle} · ${name}`
      : id && target.kind !== "session"
        ? `${actionTitle} ${id}`
        : actionTitle;
    return fixedActionNotification(title)(request);
  };
}

export function readDecision(
  reads: readonly NativeRead<UnaryMethod>[],
  name: string,
  input: unknown,
  unknownAction: "not-read" | "invalid"
): ActionReadDecision {
  const read = reads.find(({ method }) => method.name === name);
  if (!read) return { kind: unknownAction };
  const args = read.decidable(input);
  return args === undefined ? { kind: "invalid" } : { kind: "scoped", scope: read.scope(args) };
}
