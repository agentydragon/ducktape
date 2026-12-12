import { z } from "zod";

const id = z.string().min(1);
const session = z.strictObject({ session_id: id });
const after_cursor = z
  .string()
  .regex(/^(0|[1-9][0-9]{0,19})$/)
  .optional();

export const sessionReads = {
  "sessions/get_session": session,
  "sessions/get_dispatch": z.strictObject({ command_id: id }),
  "sessions/list_sessions": z.strictObject({
    limit: z.int().min(0).max(100).optional(),
    page_token: z.string().optional(),
  }),
  "history/get_session_summary": session,
  "history/read_session_events": session.extend({ after_cursor, limit: z.int().min(1).max(1000) }),
  "history/read_turns": session.extend({ count: z.int().min(1).max(100), page_cursor: id.optional() }),
  "history/wait_for_turn": session.extend({ after_cursor, wait_seconds: z.number().positive().max(30) }),
};

// Opaque paging tokens stay off the lock screen.
export function sessionReadScope(operation: string, input: unknown): string | undefined {
  if (!Object.hasOwn(sessionReads, operation)) return undefined;
  const parsed = sessionReads[operation as keyof typeof sessionReads].safeParse(input);
  if (!parsed.success) return undefined;
  const args = parsed.data;
  if ("command_id" in args) return `Input ${args.command_id}`;
  if (!("session_id" in args)) return `Sessions · up to ${args.limit || 50}${args.page_token ? " · next page" : ""}`;
  const target = `Session ${args.session_id}`;
  if ("count" in args) return `${target} · up to ${args.count} turns${args.page_cursor ? " · next page" : ""}`;
  if ("limit" in args) return `${target} · up to ${args.limit} events after ${args.after_cursor ?? "0"}`;
  if ("wait_seconds" in args) return `${target} · wait ${args.wait_seconds}s after ${args.after_cursor ?? "0"}`;
  return target;
}
