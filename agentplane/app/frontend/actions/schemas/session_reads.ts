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

const cursor = z.string().regex(/^(0|[1-9][0-9]{0,19})$/);
const after_cursor = cursor.optional();
const ids = z.array(id).min(1).max(32);

type Page = Session & { after_cursor?: string | undefined };

// History's ReadSessionEvents request in its proto JSON form, as the Action Service's schema names it.
export type EventsRead = Page & {
  limit: number;
  before_cursor?: string | undefined;
  turns?: { turn_ids: string[] } | undefined;
  items?: { item_ids: string[]; after_cursor?: string | undefined } | undefined;
  commands?: { command_ids: string[]; after_cursor?: string | undefined } | undefined;
  kinds?: string[] | undefined;
  view?:
    | {
        skip_superseded_deltas?: boolean | undefined;
        bodies?:
          { field: string; item_kinds?: string[] | undefined; max_bytes: number; prefix_bytes: number }[] | undefined;
        follow_items?: { item_id: string }[] | undefined;
        window_context?: boolean | undefined;
      }
    | undefined;
};

export const historyReads: {
  get_session_summary: z.ZodType<Session>;
  read_session_events: z.ZodType<EventsRead>;
  list_session_turns: z.ZodType<Session & { limit: number; before_turn_id?: string | undefined }>;
  read_turns: z.ZodType<Session & { count: number; page_cursor?: string | undefined }>;
  wait_for_turn: z.ZodType<Page & { wait_seconds: number }>;
} = {
  get_session_summary: session,
  read_session_events: session.extend({
    after_cursor,
    before_cursor: cursor.optional(),
    turns: z.strictObject({ turn_ids: z.array(id).min(1).max(20) }).optional(),
    items: z.strictObject({ item_ids: ids, after_cursor }).optional(),
    commands: z.strictObject({ command_ids: ids, after_cursor }).optional(),
    limit: z.int().min(1).max(1000),
    kinds: z.array(id).optional(),
    view: z
      .strictObject({
        skip_superseded_deltas: z.boolean().optional(),
        bodies: z
          .array(
            z.strictObject({
              field: id,
              item_kinds: z.array(id).optional(),
              max_bytes: z.int().min(0),
              prefix_bytes: z.int().min(0),
            })
          )
          .max(16)
          .optional(),
        follow_items: z
          .array(z.strictObject({ item_id: id }))
          .max(32)
          .optional(),
        window_context: z.boolean().optional(),
      })
      .optional(),
  }),
  list_session_turns: session.extend({ limit: z.int().min(1).max(100), before_turn_id: id.optional() }),
  read_turns: session.extend({ count: z.int().min(1).max(100), page_cursor: id.optional() }),
  wait_for_turn: session.extend({ after_cursor, wait_seconds: z.number().positive().max(30) }),
};

function count(n: number, noun: string): string {
  return n === 1 ? `1 ${noun}` : `${n} ${noun}s`;
}

// Where a ReadSessionEvents page starts, in a few words.
export function eventSelection(args: EventsRead): string {
  if (args.turns) return `from ${count(args.turns.turn_ids.length, "turn")}`;
  if (args.items) return `from ${count(args.items.item_ids.length, "item")}`;
  if (args.commands) return `from ${count(args.commands.command_ids.length, "command")}`;
  if (args.before_cursor) return `before cursor ${args.before_cursor}`;
  return `after cursor ${args.after_cursor ?? "0"}`;
}
