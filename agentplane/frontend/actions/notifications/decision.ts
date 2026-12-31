import type { ActionRequest } from "../../../action_service/api/action_service_pb";
import {
  actionArguments,
  actionIdentity,
  actionPresentation,
  executionPrincipal,
  presentationGroup,
  supportsSessionReadProfile,
} from "../presentation";
import { environmentEntry, environmentReadDecision } from "./environments";
import { historyWaitActionGroup } from "../reads/history_wait";
import { historyEntry, historyReadDecision } from "./history";
import { historyWaitReadDecision } from "./history_wait";
import { ACTION_NOTIFICATION_FORMATTERS } from "./index";
import { sessionEntry, sessionReadDecision } from "./sessions";
import type { ActionReadDecision } from "./types";

const readDecisions: ReadonlyMap<string, (name: string, input: unknown) => ActionReadDecision> = new Map([
  environmentEntry(environmentReadDecision),
  sessionEntry(sessionReadDecision),
  historyEntry(historyReadDecision),
  [historyWaitActionGroup, historyWaitReadDecision],
]);

/** Profiled requests need a recognized read, its complete scope and a verifiable principal. */
export function notificationDecision(request: ActionRequest): { body?: string } | undefined {
  // Review a named operator execution in the app, even when its read scope fits in a notification.
  if (request.runAsIdentityUid) return undefined;

  const action = actionIdentity(request);
  const formatter = actionPresentation(ACTION_NOTIFICATION_FORMATTERS, action);
  if (formatter?.hasCompletePreview?.(request) === false) return undefined;
  if (action.presentationContract) return request.executionProfile ? undefined : {};

  const group = presentationGroup(action);
  if (group === undefined) return undefined;
  const readDecision = readDecisions.get(group)?.(action.name, actionArguments(request));
  if (!readDecision || readDecision.kind === "not-read") return request.executionProfile ? undefined : {};
  if (readDecision.kind === "invalid" || !supportsSessionReadProfile(request.executionProfile)) return undefined;

  // The title names the Action; the body says what it reads and, under a profile, who reads it.
  const body = readDecision.scope;
  if (!request.executionProfile) return { body };
  const principal = executionPrincipal(request);
  if (!principal?.canApprove) return undefined;
  return { body: `${body}\nRuns as ${principal.label}, under profile ${request.executionProfile.id}` };
}
