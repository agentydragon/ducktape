import { Badge, Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";
import * as z from "zod";

import { name, target, presentation, compactSessionRead } from "../session_action_presentation";
import { environmentGetArgs, environmentListArgs } from "../../schemas/environment_reads";
import { EnvironmentName, sentence } from "../session_widgets";
import { definePreview } from "../entry";
import type { ActionPresentation } from "../presentation";
import { defineResultPreview } from "../result_entry";

const environment = z.object({
  uid: name,
  name,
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
      <EnvironmentName value={value} />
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
        state?.phase && <Text size="sm">{sentence(state.phase.replace(/^ENVIRONMENT_PHASE_/, ""))}</Text>
      )}
    </Stack>
  );
}

const environmentList = defineResultPreview(
  z.object({ items: z.array(environment).optional(), next_page_token: z.string().optional() }),
  ({ result }) => (
    <Stack gap="sm">
      {result.items?.length ? (
        result.items.map((item) => <Environment key={item.uid} value={item} />)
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
const environmentInspect = definePreview(environmentGetArgs, ({ args }) => (
  <Stack gap={2}>
    <EnvironmentName value={args.target} />
    <Text size="sm">UID {args.target.uid}</Text>
  </Stack>
));

const resumeLabels: Readonly<Record<string, string>> = {
  RESUME_OUTCOME_REQUESTED: "Resume requested",
  RESUME_OUTCOME_ALREADY_RUNNING: "Already running",
  RESUME_OUTCOME_STATE_CHANGED: "Environment state changed",
};

const environmentRenderers: ReadonlyMap<string, ActionPresentation> = new Map([
  [
    "list",
    compactSessionRead(
      "List environments",
      definePreview(environmentListArgs, ({ args }) => (
        <Text size="sm">
          Up to {args.limit} environments{args.page_token ? " · next page" : ""}
        </Text>
      )),
      environmentList
    ),
  ],
  [
    "get",
    compactSessionRead(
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
      defineResultPreview(z.object({ environment_uid: name, outcome: name }), ({ result }) => (
        <Stack gap={4}>
          <EnvironmentName value={{ uid: result.environment_uid }} />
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
