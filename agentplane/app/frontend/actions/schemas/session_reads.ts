import { z } from "zod";

const id = z.string().min(1);
const session = z.strictObject({ session_id: id });
const after_cursor = z
  .string()
  .regex(/^(0|[1-9][0-9]{0,19})$/)
  .optional();

const schemas = {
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

type Session = { session_id: string };
type Page = Session & { after_cursor?: string | undefined };
export const sessionReads: {
  "sessions/get_session": z.ZodType<Session>;
  "sessions/get_dispatch": z.ZodType<{ command_id: string }>;
  "sessions/list_sessions": z.ZodType<{ limit?: number | undefined; page_token?: string | undefined }>;
  "history/get_session_summary": z.ZodType<Session>;
  "history/read_session_events": z.ZodType<Page & { limit: number }>;
  "history/read_turns": z.ZodType<Session & { count: number; page_cursor?: string | undefined }>;
  "history/wait_for_turn": z.ZodType<Page & { wait_seconds: number }>;
} = schemas;

// Opaque paging tokens stay off the lock screen.
function scope<T>(schema: z.ZodType<T>, describe: (args: T) => string): (input: unknown) => string | undefined {
  return (input) => {
    const parsed = schema.safeParse(input);
    return parsed.success ? describe(parsed.data) : undefined;
  };
}

const lookup = scope(session, (args) => `Session ${args.session_id}`);
const summaries: Record<keyof typeof schemas, (input: unknown) => string | undefined> = {
  "sessions/get_session": lookup,
  "history/get_session_summary": lookup,
  "sessions/get_dispatch": scope(schemas["sessions/get_dispatch"], (args) => `Input ${args.command_id}`),
  "sessions/list_sessions": scope(
    schemas["sessions/list_sessions"],
    (args) => `Sessions · up to ${args.limit || 50}${args.page_token ? " · next page" : ""}`
  ),
  "history/read_turns": scope(
    schemas["history/read_turns"],
    (args) => `Session ${args.session_id} · up to ${args.count} turns${args.page_cursor ? " · next page" : ""}`
  ),
  "history/read_session_events": scope(
    schemas["history/read_session_events"],
    (args) => `Session ${args.session_id} · up to ${args.limit} events after ${args.after_cursor ?? "0"}`
  ),
  "history/wait_for_turn": scope(
    schemas["history/wait_for_turn"],
    (args) => `Session ${args.session_id} · wait ${args.wait_seconds}s after ${args.after_cursor ?? "0"}`
  ),
};

export function sessionReadScope(operation: string, input: unknown): string | undefined {
  if (!Object.hasOwn(summaries, operation)) return undefined;
  return summaries[operation as keyof typeof schemas](input);
}
