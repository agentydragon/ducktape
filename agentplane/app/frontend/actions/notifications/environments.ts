import { environmentTargetNotification, fixedActionNotification } from "./common";
import type { ActionNotificationFormatter } from "./types";

export const environmentNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  ["list", fixedActionNotification("List environments")],
  ["get", environmentTargetNotification("Inspect environment")],
  ["resume", environmentTargetNotification("Resume environment")],
]);
