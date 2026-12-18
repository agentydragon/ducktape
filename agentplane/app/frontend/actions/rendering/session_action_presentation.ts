import { z } from "zod";

import { supportsSessionReadProfile } from "../presentation";
import { type ActionPresentation, expandsForRejectedArguments } from "./presentation";
import type { ArgumentsPreview } from "./entry";
import type { ResultPreview } from "./result_entry";

export const name: z.ZodString = z.string().min(1);
export const target: z.ZodObject<{ name: z.ZodOptional<z.ZodString>; uid: z.ZodString }> = z.object({
  name: name.optional(),
  uid: name,
});
export const sessionId: z.ZodObject<{ session_id: z.ZodString }> = z.object({ session_id: name });

export const sessionSpec: z.ZodObject<{
  harness: z.ZodString;
  model: z.ZodString;
  cwd: z.ZodString;
  reasoning_effort: z.ZodOptional<z.ZodString>;
}> = z.strictObject({ harness: name, model: name, cwd: name, reasoning_effort: name.optional() });

export const materialization: z.ZodType<{ materialization?: string | undefined; reason?: string | undefined }> =
  z.object({ materialization: name.optional(), reason: z.string().optional() });
// Stored Action results keep the name the dispatcher wrote: `SESSION_MATERIALIZATION_*`, or `MATERIALIZATION_*`
// once the ENUM_VALUE_PREFIX roll's step 2 lands. Old results outlive step 3, so both prefixes stay.
export function materializationLabel(value: string): string {
  return value.replace(/^(SESSION_)?MATERIALIZATION_/, "");
}
export const sessionRecord: z.ZodType<{ session_id: string; status?: z.infer<typeof materialization> | undefined }> =
  sessionId.extend({ status: materialization.optional() });

export const dispatch: z.ZodObject<{
  session_id: z.ZodString;
  state: z.ZodOptional<z.ZodString>;
  reason: z.ZodOptional<z.ZodString>;
}> = sessionId.extend({ state: z.string().optional(), reason: z.string().optional() });

export function presentation(label: string, args: ArgumentsPreview, result: ResultPreview): ActionPresentation {
  return { fallbackLabel: label, pane: { opened: args }, details: { arguments: args, nativeResult: result } };
}

export function compactNativeRead(label: string, args: ArgumentsPreview, result: ResultPreview): ActionPresentation {
  return {
    fallbackLabel: label,
    pane: { collapsed: args },
    details: { arguments: args, nativeResult: result },
    compactCardExpands: expandsForRejectedArguments(args.schema),
    offersCardDecisionButtons: (input) => args.schema.safeParse(input).success,
  };
}

export function compactSessionRead(label: string, args: ArgumentsPreview, result: ResultPreview): ActionPresentation {
  return {
    ...compactNativeRead(label, args, result),
    offersCardDecisionButtons: (input, profile) => {
      if (!supportsSessionReadProfile(profile) || !args.schema.safeParse(input).success) return false;
      return profile ? "with-profile" : true;
    },
  };
}
