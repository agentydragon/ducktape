import { actionArguments } from "../presentation";
import type { NativeRead, UnaryMethod } from "../rpc";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

export function fixedActionNotification(actionTitle: string): ActionNotificationFormatter {
  return (request) => ({
    actionTitle,
    text: request.description ?? "Action requires approval",
  });
}

/** A fixed title naming the target by the UID in the request's `field` argument. */
export function uidTargetNotification(actionTitle: string, field: string): ActionNotificationFormatter {
  return (request) => {
    const uid = actionArguments(request)[field];
    return fixedActionNotification(typeof uid === "string" && uid ? actionTitle + " " + uid : actionTitle)(request);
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
