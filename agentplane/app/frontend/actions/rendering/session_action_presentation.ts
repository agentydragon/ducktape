import { z } from "zod";

import { supportsSessionReadProfile } from "../presentation";
import { type ActionPresentation, expandsForRejectedArguments } from "./presentation";
import type { ArgumentsPreview } from "./entry";
import type { ResultPreview } from "./result_entry";

export const name = z.string().min(1);
export const target = z.object({ name, namespace: name, uid: name });
export const sessionId = z.object({ session_id: name });
export const sessionCommand = sessionId.extend({ command_id: name });
export const sourceError = z.object({ message: z.string() });
export const dispatch = z.object({ session_id: name, state: z.string().optional(), reason: z.string().optional() });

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
