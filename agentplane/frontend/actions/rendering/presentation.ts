import type { ComponentType, ReactNode } from "react";
import type * as z from "zod";

import type { ActionProfile } from "../presentation";
import type { Decoder } from "../rpc";
import type { ArgumentsPreview, CallPreview } from "./entry";
import type { ResultPreview } from "./result_entry";

export interface ActionOutcome {
  label: string;
  failed: boolean;
}

export interface CardDecisionProps {
  args: unknown;
  requestId: string;
  buttons: ReactNode;
  fallback: ReactNode;
}

export interface ActionPresentation {
  /** Also resolve this renderer by the recorded contract, regardless of the Action name. */
  presentationContract?: string;
  /** The Action's interpretation of its returned value, separate from successful dispatch. */
  outcome?: (value: unknown) => ActionOutcome | undefined;
  /** A stable human-facing operation name used when `label` cannot decode the arguments. */
  fallbackLabel?: ReactNode;
  /** Omit a slot for the generic fallback, set null to suppress it, or provide its own React DOM. */
  label?: ArgumentsPreview | null;
  /** Action-specific equality when the label is built from arguments and rendered as JSX. */
  requestTitleIsRedundant?: (title: string, args: unknown) => boolean;
  /** A custom view that keeps an Action's arguments and returned value together. */
  call?: CallPreview;
  pane?: {
    collapsed?: ArgumentsPreview | null;
    opened?: ArgumentsPreview | null;
    showRequestDescription?: boolean;
  };
  details?: {
    arguments?: ArgumentsPreview | null;
    /** Live argument enrichment is available while the operator reviews the pending call. */
    pendingPreviewOnly?: boolean;
    result?: ResultPreview | null;
    /** A successful MCP call whose provider returns no content. */
    emptyResult?: ReactNode;
    /** Decode the full MCP envelope when the provider returns different text and structured projections. */
    envelopeResult?: ResultPreview;
    nativeResult?: ResultPreview | null;
  };
  /** A custom view does not grant decision buttons. The Action checks whether the current card shows enough to decide. */
  // A plain true covers unprofiled calls only. Profile-aware predicates must opt in explicitly.
  offersCardDecisionButtons?: (args: unknown, profile: ActionProfile) => boolean | "with-profile";
  /** When a preview depends on live data, use that same lookup to gate the decisions. */
  liveCardDecision?: { component: ComponentType<CardDecisionProps>; collapsed?: boolean };
  /** Whether this invocation's compact card has an expanded version; omitted, it does. Return false only when the
      closed card already shows everything the opened one would, so arguments the schemas reject keep it for their
      recorded-data view. */
  compactCardExpands?: (args: unknown) => boolean;
}

/** Use the same operation names on cards and in React-free push notifications. */
export function withTitles<Name extends string>(
  titles: Readonly<Record<Name, string>>,
  renderers: readonly [NoInfer<Name>, ActionPresentation][]
): [Name, ActionPresentation][] {
  return renderers.map(([name, renderer]) => [name, { ...renderer, fallbackLabel: titles[name] }]);
}

/** `compactCardExpands` for an Action whose closed card shows every argument `schema` accepts: only arguments it
    rejects open, to their recorded data. */
export function expandsForRejectedArguments(schema: Decoder<unknown>): (args: unknown) => boolean {
  return (args) => !schema.safeParse(args).success;
}

/** Open when the preview has additional information, or to show recorded arguments a schema rejects. */
export function expandsForDetails<S extends z.ZodType>(
  schema: S,
  hasDetails: (args: z.infer<S>) => boolean
): (args: unknown) => boolean {
  return (args) => {
    const parsed = schema.safeParse(args);
    return !parsed.success || hasDetails(parsed.data);
  };
}
