import { z } from "zod";

import { supportsSessionReadProfile } from "../presentation";
import { type ActionPresentation, expandsForRejectedArguments } from "./presentation";
import type { ArgumentsPreview } from "./entry";
import type { ResultPreview } from "./result_entry";

export const name: z.ZodString = z.string().min(1);
const targetSchema: z.ZodObject<{ name: z.ZodString; namespace: z.ZodString; uid: z.ZodString }> = z.object({
  name,
  namespace: name,
  uid: name,
});
export const target: typeof targetSchema = targetSchema;
const sessionIdSchema: z.ZodObject<{ session_id: z.ZodString }> = z.object({ session_id: name });
export const sessionId: typeof sessionIdSchema = sessionIdSchema;
const sessionCommandSchema: z.ZodObject<{ session_id: z.ZodString; command_id: z.ZodString }> = sessionIdSchema.extend({
  command_id: name,
});
export const sessionCommand: typeof sessionCommandSchema = sessionCommandSchema;
const sourceErrorSchema: z.ZodObject<{ message: z.ZodString }> = z.object({ message: z.string() });
export const sourceError: typeof sourceErrorSchema = sourceErrorSchema;
const dispatchSchema: z.ZodObject<{
  session_id: z.ZodString;
  state: z.ZodOptional<z.ZodString>;
  reason: z.ZodOptional<z.ZodString>;
}> = z.object({ session_id: name, state: z.string().optional(), reason: z.string().optional() });
export const dispatch: typeof dispatchSchema = dispatchSchema;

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
