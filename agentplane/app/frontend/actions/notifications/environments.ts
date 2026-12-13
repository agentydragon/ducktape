import { environmentGetArgs, environmentListArgs } from "../schemas/environment_reads";
import { environmentTargetNotification, fixedActionNotification } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

export const environmentNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  ["list", fixedActionNotification("List environments")],
  ["get", environmentTargetNotification("Inspect environment")],
  ["resume", environmentTargetNotification("Resume environment")],
]);

export function environmentReadDecision(name: string, input: unknown): ActionReadDecision {
  if (name === "list") {
    const parsed = environmentListArgs.safeParse(input);
    if (!parsed.success) return { kind: "invalid" };
    const { limit, page_token } = parsed.data;
    return { kind: "scoped", scope: `Up to ${limit} environments${page_token ? " · next page" : ""}` };
  }
  if (name === "get") {
    const parsed = environmentGetArgs.safeParse(input);
    if (!parsed.success) return { kind: "invalid" };
    const { target } = parsed.data;
    return { kind: "scoped", scope: `${target.namespace}/${target.name} · UID ${target.uid}` };
  }
  // Resume and unfamiliar operations require full review even without a profile.
  return { kind: "invalid" };
}
