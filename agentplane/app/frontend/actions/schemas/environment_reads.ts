import { z } from "zod";

type EnvironmentTarget = { namespace: string; name: string; uid: string };

export const environmentListArgs: z.ZodType<{ limit: number; page_token?: string | undefined }> = z.strictObject({
  limit: z.int().min(1).max(100),
  page_token: z.string().optional(),
});

export const environmentGetArgs: z.ZodType<{ target: EnvironmentTarget }> = z.strictObject({
  target: z.strictObject({
    namespace: z
      .string()
      .max(63)
      .regex(/^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/),
    name: z.string().min(1).max(253),
    uid: z.string().min(1),
  }),
});
