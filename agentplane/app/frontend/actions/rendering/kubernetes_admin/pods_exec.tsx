import { Code, Text } from "@mantine/core";
import type { JSX } from "react";
import * as z from "zod";

import { type ActionPresentation, expandsForRejectedArguments } from "../presentation";
import { argvText } from "../../../ui/argv_text";
import { ShellCommandView, ShellCommandSummary } from "../../../ui/shell_command_view";
import { useShellCommandRedraw } from "../shell_command_preview";

import { definePreview, type ArgumentsPreview, type PreviewProps } from "../entry";
import type { ResultPreview } from "../result_entry";
import { podsDeleteArguments, podsExecArguments } from "../../schemas/kubernetes_admin/arguments";
import { podsExecNotes } from "../../schemas/kubernetes_admin/pods_exec";
import { kubernetesTarget } from "../../schemas/kubernetes_admin/target";
import { kubernetesTextResult } from "./text_result";

type PodsExecArguments = z.infer<typeof podsExecArguments>;

function Collapsed({ args, requestId }: PreviewProps<PodsExecArguments>): JSX.Element {
  const redrawn = useShellCommandRedraw(requestId);
  return <ShellCommandSummary text={argvText(args.command)} redrawn={redrawn} />;
}

function PodsExecLabel({ args }: { args: PodsExecArguments }): JSX.Element {
  return (
    <Text size="sm" fw={600}>
      Run command in <Code>{kubernetesTarget("Pod", args.name, args.namespace)}</Code>
    </Text>
  );
}

function Opened({ args, requestId }: PreviewProps<PodsExecArguments>): JSX.Element {
  const redrawn = useShellCommandRedraw(requestId);
  return (
    <ShellCommandView
      argv={args.command}
      redrawn={redrawn}
      notes={podsExecNotes(args)}
      releaseWhenFar
      surface="framed"
    />
  );
}

const podExecOutput = kubernetesTextResult(
  "Output",
  "The provider reported no command output.",
  /^The executed command in pod \S+ in namespace \S+ has not produced any output$/
);

/** These are action-owned DOM renderers; the target is already in the action title. */
export const podsExecCollapsed: ArgumentsPreview = definePreview(podsExecArguments, Collapsed);
export const podsExecPane: ArgumentsPreview = definePreview(podsExecArguments, Opened);
export const podsExecLabel: ArgumentsPreview = definePreview(podsExecArguments, PodsExecLabel);

const podsDeleteResult = z.literal("Pod deleted successfully");

export function offersCardDecisionButtonsPodsDelete(args: unknown): boolean {
  return podsDeleteArguments.safeParse(args).success;
}

function PodsDeleteLabel({ args }: { args: z.infer<typeof podsDeleteArguments> }): JSX.Element {
  return (
    <Text size="sm" fw={600}>
      Delete <Code>{kubernetesTarget("Pod", args.name, args.namespace)}</Code>
    </Text>
  );
}

export const podsDeleteLabel: ArgumentsPreview = definePreview(podsDeleteArguments, PodsDeleteLabel);
export const podsDeletePane: ArgumentsPreview = definePreview(podsDeleteArguments, () => (
  <Text size="sm">For MCP-managed Pods, this may also remove matching Services.</Text>
));
const podsDeleteDetails: ArgumentsPreview = definePreview(podsDeleteArguments, () => (
  <Text size="sm">
    For a Pod managed by the Kubernetes MCP server, this can also remove matching Services and OpenShift Routes.
  </Text>
));
const podsDeleteResultPreview: ResultPreview = { schema: podsDeleteResult, render: () => null };

export const podsDeletePresentation: ActionPresentation = {
  outcome: (value) =>
    podsDeleteResult.safeParse(value).success ? { label: "Deletion accepted", failed: false } : undefined,
  label: podsDeleteLabel,
  pane: { collapsed: podsDeletePane },
  details: {
    arguments: podsDeleteDetails,
    result: podsDeleteResultPreview,
  },
  offersCardDecisionButtons: offersCardDecisionButtonsPodsDelete,
  compactCardExpands: expandsForRejectedArguments(podsDeleteArguments),
};

export const podsExecPresentation: ActionPresentation = {
  presentationContract: "shell.pods_exec",
  label: podsExecLabel,
  pane: { collapsed: podsExecCollapsed, opened: podsExecPane },
  details: { arguments: podsExecPane, envelopeResult: podExecOutput },
};
