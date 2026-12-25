import { resourceListResult } from "./list_result";
import type { JSX } from "react";
import { Text } from "@mantine/core";
import type * as z from "zod";
import { resourcesListArguments } from "../../schemas/kubernetes_admin/arguments";

import { resourceListTitle, resourceListOptions } from "../../schemas/kubernetes_admin/resource_list";
import { type ActionPresentation, expandsForRejectedArguments } from "../presentation";
import { definePreview, type ArgumentsPreview } from "../entry";

export function offersCardDecisionButtonsResourcesList(args: unknown): boolean {
  return resourcesListArguments.safeParse(args).success;
}

function ListOptions({ args }: { args: z.infer<typeof resourcesListArguments> }): JSX.Element {
  return (
    <Text size="sm" style={{ overflowWrap: "anywhere" }}>
      {resourceListOptions(args).join(" · ")}
    </Text>
  );
}

function ListLabel({ args }: { args: z.infer<typeof resourcesListArguments> }): JSX.Element {
  return (
    <Text size="sm" fw={600} style={{ overflowWrap: "anywhere" }}>
      {resourceListTitle(args)}
    </Text>
  );
}

export const resourcesListLabel: ArgumentsPreview = definePreview(resourcesListArguments, ListLabel);
export const resourcesListPane: ArgumentsPreview = definePreview(resourcesListArguments, ListOptions);

export const resourcesListPresentation: ActionPresentation = {
  label: resourcesListLabel,
  pane: { collapsed: resourcesListPane },
  details: { arguments: resourcesListPane, envelopeResult: resourceListResult },
  offersCardDecisionButtons: offersCardDecisionButtonsResourcesList,
  compactCardExpands: expandsForRejectedArguments(resourcesListArguments),
};
