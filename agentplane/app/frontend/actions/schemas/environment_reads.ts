import { z } from "zod";

type EnvironmentTarget = { namespace?: string | undefined; name?: string | undefined; uid: string };

export const environmentListArgs: z.ZodType<{ limit: number; page_token?: string | undefined }> = z.strictObject({
  limit: z.int().min(1).max(100),
  page_token: z.string().optional(),
});

export const environmentGetArgs: z.ZodType<{ target: EnvironmentTarget }> = z.strictObject({
  target: z.strictObject({
    // CLEANUP(added 2026-12-15): remove with the Action input's `namespace` (PR 2c).
    namespace: z.string().optional(),
    name: z.string().min(1).max(253).optional(),
    uid: z.string().min(1),
  }),
});
