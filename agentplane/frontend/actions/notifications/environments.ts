import { environmentGetArgs, environmentListArgs } from "../schemas/environment_reads";
import { withCompatibilityAliases } from "../presentation";
import { environmentTargetNotification, fixedActionNotification, readDecision } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

export const environmentNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> =
  withCompatibilityAliases(
    new Map([
      ["ListEnvironments", fixedActionNotification("List environments")],
      ["GetEnvironment", environmentTargetNotification("Inspect environment")],
      ["ResumeEnvironment", environmentTargetNotification("Resume environment")],
    ]),
    [
      ["list", "ListEnvironments"],
      ["get", "GetEnvironment"],
      ["resume", "ResumeEnvironment"],
    ]
  );

const listScope = environmentListArgs.transform(
  ({ limit, page_token }) => `Up to ${limit} environments${page_token ? " · next page" : ""}`
);
const getScope = environmentGetArgs.transform(({ environment_uid }) => `UID ${environment_uid}`);
const scopes = {
  ListEnvironments: listScope,
  GetEnvironment: getScope,
  list: listScope,
  get: getScope,
};

export function environmentReadDecision(name: string, input: unknown): ActionReadDecision {
  // Resume and unfamiliar operations require full review even without a profile.
  return readDecision(scopes, name, input, "invalid");
}
