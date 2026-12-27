import * as z from "zod";

export const environmentListArgs: z.ZodType<{ limit: number; page_token?: string | undefined }> = z.strictObject({
  limit: z.int().min(1).max(100),
  page_token: z.string().optional(),
});

export const environmentGetArgs: z.ZodType<{ environment_uid: string }> = z.strictObject({
  environment_uid: z.string().min(1),
});
