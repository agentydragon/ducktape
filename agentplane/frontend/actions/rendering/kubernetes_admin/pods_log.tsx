import type { JSX } from "react";
import { Code, Text } from "@mantine/core";
import type * as z from "zod";

import { type ActionPresentation, expandsForDetails } from "../presentation";
import { definePreview, type ArgumentsPreview } from "../entry";
import { podsLogArguments } from "../../schemas/kubernetes_admin/arguments";
import { podsLogLimit, podsLogSource } from "../../schemas/kubernetes_admin/pods_log";
import { kubernetesTextResult } from "./text_result";

export function offersCardDecisionButtonsPodsLog(args: unknown): boolean {
  return podsLogArguments.safeParse(args).success;
}

function PodsLogLabel({ args }: { args: z.infer<typeof podsLogArguments> }): JSX.Element {
  const { target, suffix } = podsLogSource(args);
  return (
    <Text size="sm" fw={600}>
      View logs for <Code>{target}</Code>
      {suffix}
    </Text>
  );
}

export const podsLogLabel: ArgumentsPreview = definePreview(podsLogArguments, PodsLogLabel);
const podsLogPreview = definePreview(podsLogArguments, ({ args }) => {
  const tail = podsLogLimit(args.tail);
  return tail ? <Text size="sm">Read {tail}</Text> : null;
});

export const podsLogPresentation: ActionPresentation = {
  label: podsLogLabel,
  pane: { opened: podsLogPreview },
  details: {
    arguments: podsLogPreview,
    envelopeResult: kubernetesTextResult(
      "Container logs",
      "The provider reported no container logs.",
      /^The pod \S+ in namespace \S+ has not logged any message yet$/
    ),
  },
  offersCardDecisionButtons: offersCardDecisionButtonsPodsLog,
  compactCardExpands: expandsForDetails(podsLogArguments, (args) => args.tail !== undefined),
};
