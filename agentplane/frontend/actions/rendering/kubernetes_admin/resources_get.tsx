import type { JSX } from "react";
import { Code, Text } from "@mantine/core";
import type * as z from "zod";

import { type ActionPresentation, expandsForRejectedArguments } from "../presentation";
import { definePreview, type ArgumentsPreview } from "../entry";

import { resourcesGetArguments } from "../../schemas/kubernetes_admin/arguments";
import { kubernetesTarget } from "../../schemas/kubernetes_admin/target";
import { kubernetesResourcesResult } from "./resources";

export function offersCardDecisionButtonsResourcesGet(args: unknown): boolean {
  return resourcesGetArguments.safeParse(args).success;
}
function GetSummary({ args }: { args: z.infer<typeof resourcesGetArguments> }): JSX.Element {
  return (
    <Text size="sm" style={{ overflowWrap: "anywhere" }}>
      Read with API version <Code>{args.apiVersion}</Code>
    </Text>
  );
}

function GetLabel({ args }: { args: z.infer<typeof resourcesGetArguments> }): JSX.Element {
  return (
    <Text size="sm" fw={600}>
      Get <Code>{kubernetesTarget(args.kind, args.name, args.namespace)}</Code>
    </Text>
  );
}

export const resourcesGetLabel: ArgumentsPreview = definePreview(resourcesGetArguments, GetLabel);
export const resourcesGetSummary: ArgumentsPreview = definePreview(resourcesGetArguments, GetSummary);

export const resourcesGetPresentation: ActionPresentation = {
  fallbackLabel: "Get Kubernetes resource",
  label: resourcesGetLabel,
  pane: { collapsed: resourcesGetSummary },
  details: { arguments: resourcesGetSummary, result: kubernetesResourcesResult },
  offersCardDecisionButtons: offersCardDecisionButtonsResourcesGet,
  compactCardExpands: expandsForRejectedArguments(resourcesGetArguments),
};
