import { environmentGetArgs, environmentListArgs } from "../schemas/environment_reads";
import { environmentTargetNotification, fixedActionNotification, readDecision } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

export const environmentNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  ["list", fixedActionNotification("List environments")],
  ["get", environmentTargetNotification("Inspect environment")],
  ["resume", environmentTargetNotification("Resume environment")],
]);

const scopes = {
  list: environmentListArgs.transform(
    ({ limit, page_token }) => `Up to ${limit} environments${page_token ? " · next page" : ""}`
  ),
  get: environmentGetArgs.transform(({ target }) => `${target.name ? `${target.name} · ` : ""}UID ${target.uid}`),
};

export function environmentReadDecision(name: string, input: unknown): ActionReadDecision {
  // Resume and unfamiliar operations require full review even without a profile.
  return readDecision(scopes, name, input, "invalid");
}
