import { Badge, Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";
import { z } from "zod";

import { name, target, presentation } from "../session_action_presentation";
import { EnvironmentName, sentence } from "../session_widgets";
import { definePreview } from "../entry";
import type { ActionPresentation } from "../presentation";
import { defineResultPreview } from "../result_entry";

const environment = z.object({
  target,
  configuration: z.object({ template: z.string().optional() }).optional(),
  observed_state: z
    .object({
      phase: z.string().optional(),
      operating_mode: z.string().optional(),
      readiness: z
        .object({ state: z.string().optional(), reason: z.string().optional(), detail: z.string().optional() })
        .optional(),
    })
    .optional(),
});

function Environment({ value }: { value: z.infer<typeof environment> }): ReactNode {
  const state = value.observed_state;
  const readiness = state?.readiness;
  return (
    <Stack gap={4}>
      <EnvironmentName value={value.target} />
      {value.configuration?.template && <Text size="sm">Template {value.configuration.template}</Text>}
      {state?.operating_mode && (
        <Badge variant="light">{sentence(state.operating_mode.replace(/^OPERATING_MODE_/, ""))}</Badge>
      )}
      {readiness?.state ? (
        <Text size="sm">
          {sentence(readiness.state.replace(/^READINESS_STATE_/, ""))}
          {readiness.detail && ` · ${readiness.detail}`}
        </Text>
      ) : (
        state?.phase && <Text size="sm">{sentence(state.phase.replace(/^SANDBOX_PHASE_/, ""))}</Text>
      )}
    </Stack>
  );
}

const environmentList = defineResultPreview(
  z.object({ items: z.array(environment).optional(), next_page_token: z.string().optional() }),
  ({ result }) => (
    <Stack gap="sm">
      {result.items?.length ? (
        result.items.map((item) => <Environment key={item.target.uid} value={item} />)
      ) : (
        <Text size="sm">No eligible environments.</Text>
      )}
      {result.next_page_token && (
        <Text size="sm" c="dimmed">
          More environments available.
        </Text>
      )}
    </Stack>
  )
);
const environmentInspect = definePreview(z.strictObject({ target: target.strict() }), ({ args }) => (
  <EnvironmentName value={args.target} />
));

const resumeLabels: Readonly<Record<string, string>> = {
  RESUME_OUTCOME_REQUESTED: "Resume requested",
  RESUME_OUTCOME_ALREADY_RUNNING: "Already running",
  RESUME_OUTCOME_STATE_CHANGED: "Environment state changed",
};

const environmentRenderers: ReadonlyMap<string, ActionPresentation> = new Map([
  [
    "list",
    presentation(
      "List environments",
      definePreview(z.strictObject({ limit: z.number(), page_token: z.string().optional() }), ({ args }) => (
        <Text size="sm">
          Up to {args.limit} environments{args.page_token ? " · next page" : ""}
        </Text>
      )),
      environmentList
    ),
  ],
  [
    "get",
    presentation(
      "Inspect environment",
      environmentInspect,
      defineResultPreview(environment, ({ result }) => <Environment value={result} />)
    ),
  ],
  [
    "resume",
    presentation(
      "Resume environment",
      definePreview(z.strictObject({ target: target.strict(), resume_token: name }), ({ args }) => (
        <EnvironmentName value={args.target} />
      )),
      defineResultPreview(z.object({ target, outcome: name }), ({ result }) => (
        <Stack gap={4}>
          <EnvironmentName value={result.target} />
          <Text size="sm">{resumeLabels[result.outcome] ?? "Resume outcome unavailable"}</Text>
        </Stack>
      ))
    ),
  ],
]);

export const environmentsPresentationGroup: readonly [string, typeof environmentRenderers] = [
  "environments",
  environmentRenderers,
];
