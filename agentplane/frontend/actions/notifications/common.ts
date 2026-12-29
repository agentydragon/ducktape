import type { ActionRequest } from "../../../action_service/api/action_service_pb";
import { actionArguments } from "../presentation";
import { type MethodInput, messageDecoder, type NativeRead, type UnaryMethod } from "../rpc";
import type { ActionNotificationFormatter, ActionNotificationParts, ActionReadDecision, RecordNames } from "./types";

/** A notification with the caller's description as its text. */
export function describedNotification(request: ActionRequest, actionTitle: string): ActionNotificationParts {
  return { actionTitle, text: request.description ?? "Action requires approval" };
}

export function fixedActionNotification(actionTitle: string): ActionNotificationFormatter {
  return (request) => describedNotification(request, actionTitle);
}

/** An RPC's notification, titled from its decoded request. A request this build cannot decode gets the fallback
 * notification. */
export function rpcNotification<M extends UnaryMethod>(
  method: M,
  title: (args: MethodInput<M>, records: RecordNames) => string | Promise<string>
): readonly [string, ActionNotificationFormatter] {
  const decoder = messageDecoder<M["input"]>(method.input);
  return [
    method.name,
    async (request, _previews, records) => {
      const parsed = decoder.safeParse(actionArguments(request));
      return parsed.success ? describedNotification(request, await title(parsed.data, records)) : null;
    },
  ];
}

// Without its record, an Environment or Session goes by the start of its ID, as its link does.
export async function environmentReference(uid: string, records: RecordNames): Promise<string> {
  return `environment ${(await records.environmentName(uid)) ?? uid.slice(0, 8)}`;
}

export async function sessionReference(id: string, records: RecordNames): Promise<string> {
  const title = await records.sessionTitle(id);
  return title ? `Session “${title}”` : `Session ${id.slice(0, 8)}`;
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
