import { z } from "zod";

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

function scope<T>(schema: z.ZodType<T>, describe: (args: T) => string): (input: unknown) => string | undefined {
  return (input) => {
    const parsed = schema.safeParse(input);
    return parsed.success ? describe(parsed.data) : undefined;
  };
}

const lookup = scope(session, (args) => `Session ${args.session_id}`);
const summaries: Record<keyof typeof sessionReads, (input: unknown) => string | undefined> = {
  get_session: lookup,
  get_dispatch: scope(sessionReads.get_dispatch, (args) => `Input ${args.command_id}`),
  list_sessions: scope(
    sessionReads.list_sessions,
    (args) => `Sessions · up to ${args.limit || 50}${args.page_token ? " · next page" : ""}`
  ),
};

export function sessionReadScope(name: string, input: unknown): string | undefined {
  if (!Object.hasOwn(summaries, name)) return undefined;
  return summaries[name as keyof typeof sessionReads](input);
}
