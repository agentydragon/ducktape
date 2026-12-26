import type * as z from "zod";

import { actionArguments } from "../presentation";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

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

export function readDecision(
  scopes: Readonly<Record<string, z.ZodType<string>>>,
  name: string,
  input: unknown,
  unknownAction: "not-read" | "invalid"
): ActionReadDecision {
  const schema = Object.hasOwn(scopes, name) ? scopes[name] : undefined;
  if (!schema) return { kind: unknownAction };
  const parsed = schema.safeParse(input);
  return parsed.success ? { kind: "scoped", scope: parsed.data } : { kind: "invalid" };
}
