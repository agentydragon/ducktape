import * as z from "zod";

const id = z.string().min(1);
const session = z.strictObject({ session_id: id });

type Session = { session_id: string };

export const sessionReads: {
  get_session: z.ZodType<Session>;
  get_dispatch: z.ZodType<{ command_id: string }>;
  list_sessions: z.ZodType<{ limit?: number | undefined; page_token?: string | undefined }>;
} = {
  get_session: session,
  get_dispatch: z.strictObject({ command_id: id }),
  list_sessions: z.strictObject({
    limit: z.int().min(0).max(100).optional(),
    page_token: z.string().optional(),
  }),
};

const after_cursor = z
  .string()
  .regex(/^(0|[1-9][0-9]{0,19})$/)
  .optional();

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
