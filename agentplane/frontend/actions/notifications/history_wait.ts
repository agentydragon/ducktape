import { actionArguments } from "../presentation";
import { waitForTurnArguments } from "../reads/history_wait";
import { describedNotification, sessionReference } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

const waitForTurnNotification: ActionNotificationFormatter = async (request, _previews, records) => {
  const parsed = waitForTurnArguments.safeParse(actionArguments(request));
  if (!parsed.success) return null;
  return describedNotification(
    request,
    `Wait for a turn of ${await sessionReference(parsed.data.session_id, records)}`
  );
};

export const historyWaitNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  ["wait_for_turn", waitForTurnNotification],
]);

export function historyWaitReadDecision(name: string, input: unknown): ActionReadDecision {
  if (name !== "wait_for_turn") return { kind: "not-read" };
  const parsed = waitForTurnArguments.safeParse(input);
  if (!parsed.success) return { kind: "invalid" };
  // How long it waits and from which cursor do not change what it reads.
  return { kind: "scoped", scope: `Next turn of Session ${parsed.data.session_id}` };
}
