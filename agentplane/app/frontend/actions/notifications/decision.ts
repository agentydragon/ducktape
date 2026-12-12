import type { ActionRequest } from "../../../../action_service/api/contracts/action_service_pb";
import { actionArguments, actionIdentity, executionPrincipal, supportsSessionReadProfile } from "../presentation";
import { historyReadDecision } from "./history";
import { sessionReadDecision } from "./sessions";
import type { ActionReadDecision } from "./types";

const sessionReadDecisions: ReadonlyMap<string, (name: string, input: unknown) => ActionReadDecision> = new Map([
  ["sessions", sessionReadDecision],
  ["history", historyReadDecision],
]);

/** Profiled requests need a recognized read, its complete scope and a verifiable principal. */
export function notificationDecision(request: ActionRequest): { body?: string } | undefined {
  const action = actionIdentity(request);
  if (action.presentationContract) return request.executionProfile ? undefined : {};

  const readDecision = sessionReadDecisions.get(action.group)?.(action.name, actionArguments(request));
  if (!readDecision || readDecision.kind === "not-read") return request.executionProfile ? undefined : {};
  if (readDecision.kind === "invalid" || !supportsSessionReadProfile(request.executionProfile)) return undefined;

  const body = action.group + "/" + action.name + " · " + readDecision.scope;
  if (!request.executionProfile) return { body };
  const principal = executionPrincipal(request);
  if (!principal?.canApprove) return undefined;
  return { body: `${body} · ${request.executionProfile.id} · ${principal.label}` };
}
