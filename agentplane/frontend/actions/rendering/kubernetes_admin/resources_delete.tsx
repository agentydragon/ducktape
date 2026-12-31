import type { JSX } from "react";
import { Code, Text } from "@mantine/core";
import * as z from "zod";

import { type ActionPresentation, expandsForRejectedArguments } from "../presentation";
import { defineCallPreview, definePreview, type ArgumentsPreview, type CallPreview } from "../entry";
import type { ResultPreview } from "../result_entry";

import { resourcesDeleteArguments } from "../../schemas/kubernetes_admin/arguments";
import { kubernetesTarget } from "../../schemas/kubernetes_admin/target";

const resourcesDeleteResult = z.literal("Resource deleted successfully");

// The API version and any requested grace period are visible before deciding.
export function offersCardDecisionButtonsResourcesDelete(args: unknown): boolean {
  return resourcesDeleteArguments.safeParse(args).success;
}

function Delete({ args }: { args: z.infer<typeof resourcesDeleteArguments> }): JSX.Element {
  return (
    <Text size="sm" style={{ overflowWrap: "anywhere" }}>
      Use API version <Code>{args.apiVersion}</Code>
      {args.gracePeriodSeconds !== undefined && `; request a ${args.gracePeriodSeconds}s grace period`}
    </Text>
  );
}

function DeleteLabel({ args }: { args: z.infer<typeof resourcesDeleteArguments> }): JSX.Element {
  return (
    <Text size="sm" fw={600}>
      Delete <Code>{kubernetesTarget(args.kind, args.name, args.namespace)}</Code>
    </Text>
  );
}

export const resourcesDeleteLabel: ArgumentsPreview = definePreview(resourcesDeleteArguments, DeleteLabel);
export const resourcesDeletePane: ArgumentsPreview = definePreview(resourcesDeleteArguments, Delete);
export const resourcesDeleteCall: CallPreview = defineCallPreview(
  resourcesDeleteArguments,
  resourcesDeleteResult,
  Delete
);
export const resourcesDeleteResultPreview: ResultPreview = {
  schema: resourcesDeleteResult,
  render: () => null,
};

export const resourcesDeletePresentation: ActionPresentation = {
  fallbackLabel: "Delete Kubernetes resource",
  outcome: (value) =>
    resourcesDeleteResult.safeParse(value).success ? { label: "Deletion accepted", failed: false } : undefined,
  label: resourcesDeleteLabel,
  pane: { collapsed: resourcesDeletePane },
  call: resourcesDeleteCall,
  details: { arguments: resourcesDeletePane, result: resourcesDeleteResultPreview },
  offersCardDecisionButtons: offersCardDecisionButtonsResourcesDelete,
  compactCardExpands: expandsForRejectedArguments(resourcesDeleteArguments),
};
