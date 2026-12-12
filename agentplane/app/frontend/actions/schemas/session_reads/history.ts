import { z } from "zod";

const id = z.string().min(1);
const session = z.strictObject({ session_id: id });
const after_cursor = z
  .string()
  .regex(/^(0|[1-9][0-9]{0,19})$/)
  .optional();

type Session = { session_id: string };
type Page = Session & { after_cursor?: string | undefined };

export const historyReads: {
  get_session_summary: z.ZodType<Session>;
  read_session_events: z.ZodType<Page & { limit: number }>;
  read_turns: z.ZodType<Session & { count: number; page_cursor?: string | undefined }>;
  wait_for_turn: z.ZodType<Page & { wait_seconds: number }>;
} = {
  get_session_summary: session,
  read_session_events: session.extend({ after_cursor, limit: z.int().min(1).max(1000) }),
  read_turns: session.extend({ count: z.int().min(1).max(100), page_cursor: id.optional() }),
  wait_for_turn: session.extend({ after_cursor, wait_seconds: z.number().positive().max(30) }),
};

function scope<T>(schema: z.ZodType<T>, describe: (args: T) => string): (input: unknown) => string | undefined {
  return (input) => {
    const parsed = schema.safeParse(input);
    return parsed.success ? describe(parsed.data) : undefined;
  };
}

const lookup = scope(session, (args) => `Session ${args.session_id}`);
const summaries: Record<keyof typeof historyReads, (input: unknown) => string | undefined> = {
  get_session_summary: lookup,
  read_session_events: scope(
    historyReads.read_session_events,
    (args) => `Session ${args.session_id} · up to ${args.limit} events after ${args.after_cursor ?? "0"}`
  ),
  read_turns: scope(
    historyReads.read_turns,
    (args) => `Session ${args.session_id} · up to ${args.count} turns${args.page_cursor ? " · next page" : ""}`
  ),
  wait_for_turn: scope(
    historyReads.wait_for_turn,
    (args) => `Session ${args.session_id} · wait ${args.wait_seconds}s after ${args.after_cursor ?? "0"}`
  ),
};

export function historyReadScope(name: string, input: unknown): string | undefined {
  if (!Object.hasOwn(summaries, name)) return undefined;
  return summaries[name as keyof typeof historyReads](input);
}
