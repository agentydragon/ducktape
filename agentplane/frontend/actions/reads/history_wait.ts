import * as z from "zod";

// `history_wait` is the Action Service's hand-written group: it reflects no RPC service, so its key and its
// arguments have no generated source.
export const historyWaitActionGroup = "history_wait";

export const waitForTurnArguments: z.ZodType<{
  session_id: string;
  after_cursor?: string | undefined;
  wait_seconds: number;
}> = z.strictObject({
  session_id: z.string().min(1),
  after_cursor: z
    .string()
    .regex(/^(0|[1-9][0-9]{0,19})$/)
    .optional(),
  wait_seconds: z.number().positive().max(30),
});
