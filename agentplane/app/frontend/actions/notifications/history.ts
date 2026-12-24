import type * as z from "zod";

import { eventSelection, historyReads } from "../schemas/session_reads";
import { fixedActionNotification, readDecision } from "./common";
import type { ActionNotificationFormatter, ActionReadDecision } from "./types";

export const historyNotificationFormatters: ReadonlyMap<string, ActionNotificationFormatter> = new Map([
  ["get_session_summary", fixedActionNotification("Read Session summary")],
  ["read_session_events", fixedActionNotification("Read Session events")],
  ["list_session_turns", fixedActionNotification("List Session turns")],
  ["read_turns", fixedActionNotification("Read Session turns")],
  ["wait_for_turn", fixedActionNotification("Wait for a Session turn")],
]);

const scopes: Record<keyof typeof historyReads, z.ZodType<string>> = {
  get_session_summary: historyReads.get_session_summary.transform(({ session_id }) => `Session ${session_id}`),
  read_session_events: historyReads.read_session_events.transform(
    (args) => `Session ${args.session_id} · up to ${args.limit} events ${eventSelection(args)}`
  ),
  list_session_turns: historyReads.list_session_turns.transform(
    (args) =>
      `Session ${args.session_id} · up to ${args.limit} turns${args.before_turn_id ? ` before turn ${args.before_turn_id}` : ""}`
  ),
  read_turns: historyReads.read_turns.transform(
    (args) => `Session ${args.session_id} · up to ${args.count} turns${args.page_cursor ? " · next page" : ""}`
  ),
  wait_for_turn: historyReads.wait_for_turn.transform(
    (args) => `Session ${args.session_id} · wait ${args.wait_seconds}s after ${args.after_cursor ?? "0"}`
  ),
};

export function historyReadDecision(name: string, input: unknown): ActionReadDecision {
  return readDecision(scopes, name, input, "not-read");
}
