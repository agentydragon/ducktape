import type * as z from "zod";

import { withCompatibilityAliases } from "../presentation";
import { eventSelection, historyReads } from "../schemas/session_reads";
import { fixedActionNotification, readDecision } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

export const historyNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = withCompatibilityAliases(
  new Map([
    ["GetSessionSummary", fixedActionNotification("Read Session summary")],
    ["ReadSessionEvents", fixedActionNotification("Read Session events")],
    ["ListSessionTurns", fixedActionNotification("List Session turns")],
    ["wait_for_turn", fixedActionNotification("Wait for a Session turn")],
  ]),
  [
    ["get_session_summary", "GetSessionSummary"],
    ["read_session_events", "ReadSessionEvents"],
    ["list_session_turns", "ListSessionTurns"],
  ]
);

const getSessionSummaryScope = historyReads.GetSessionSummary.transform(({ session_id }) => `Session ${session_id}`);
const readSessionEventsScope = historyReads.ReadSessionEvents.transform(
  (args) => `Session ${args.session_id} · up to ${args.limit} events ${eventSelection(args)}`
);
const listSessionTurnsScope = historyReads.ListSessionTurns.transform(
  (args) =>
    `Session ${args.session_id} · up to ${args.limit} turns${args.before_turn_id ? ` before turn ${args.before_turn_id}` : ""}`
);
const scopes: Record<string, z.ZodType<string>> = {
  GetSessionSummary: getSessionSummaryScope,
  get_session_summary: getSessionSummaryScope,
  ReadSessionEvents: readSessionEventsScope,
  read_session_events: readSessionEventsScope,
  ListSessionTurns: listSessionTurnsScope,
  list_session_turns: listSessionTurnsScope,
  wait_for_turn: historyReads.wait_for_turn.transform(
    (args) => `Session ${args.session_id} · wait ${args.wait_seconds}s after ${args.after_cursor ?? "0"}`
  ),
};

export function historyReadDecision(name: string, input: unknown): ActionReadDecision {
  return readDecision(scopes, name, input, "not-read");
}
