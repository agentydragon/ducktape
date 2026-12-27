import { Stack, Text } from "@mantine/core";
import * as z from "zod";

import {
  dispatch,
  name,
  target,
  sessionId,
  sessionRecord,
  sessionSpec,
  presentation,
  compactSessionRead,
} from "../session_action_presentation";
import { DispatchDetails, EnvironmentName, SessionLink, SessionRecord, SessionSetup } from "../session_widgets";
import { definePreview } from "../entry";
import type { ActionPresentation } from "../presentation";
import { defineResultPreview } from "../result_entry";
import { sessionReads } from "../../schemas/session_reads";
import { TextBlock } from "../../../ui/text_block";

const dispatchResult = defineResultPreview(z.object({ dispatch }), ({ result }) => (
  <DispatchDetails value={result.dispatch} />
));

const createSession = definePreview(
  sessionId.strict().extend({
    identity: target.strict(),
    spec: sessionSpec.omit({ harness: true }).extend({
      instructions: z.string().optional(),
      placement: z.union([
        z.strictObject({ environment_hosted: z.strictObject({ environment_uid: name, harness: name }) }),
        z.strictObject({ central_sampler_v1: z.strictObject({ executor_environment_uid: name }) }),
      ]),
    }),
    setup_script: z.string().nullish(),
  }),
  ({ args }) => {
    const { placement, instructions, ...spec } = args.spec;
    const { environment_uid, harness } =
      "environment_hosted" in placement
        ? placement.environment_hosted
        : {
            environment_uid: placement.central_sampler_v1.executor_environment_uid,
            harness: "HARNESS_CENTRAL_SAMPLER",
          };
    return (
      <Stack gap="xs">
        <Text size="sm">Identity UID {args.identity.uid}</Text>
        <span>Environment UID {environment_uid}</span>
        <SessionSetup spec={{ ...spec, harness }} setupScript={args.setup_script} instructions={instructions} />
      </Stack>
    );
  }
);

function sessionResult(label: string) {
  return defineResultPreview(z.object({ session: sessionRecord }), ({ result }) => (
    <SessionRecord session={result.session} label={label} />
  ));
}

const dispatchLookup = defineResultPreview(
  z.object({ dispatch: dispatch.extend({ command_id: name }) }),
  ({ result }) => (
    <Stack gap={4}>
      <Text size="sm">Input {result.dispatch.command_id.slice(0, 8)}</Text>
      <DispatchDetails value={result.dispatch} />
    </Stack>
  )
);

const sessionList = defineResultPreview(
  z.object({
    sessions: z
      .array(z.object({ session_id: name }))
      .nullable()
      .optional(),
    next_page_token: z.string().optional(),
  }),
  ({ result }) => (
    <Stack gap="sm">
      {result.sessions?.length ? (
        result.sessions.map((item) => (
          <SessionLink key={item.session_id} id={item.session_id} label={item.session_id} />
        ))
      ) : (
        <Text size="sm">No Session records are visible.</Text>
      )}
      {result.next_page_token && (
        <Text size="sm" c="dimmed">
          More Sessions available.
        </Text>
      )}
    </Stack>
  )
);

const sessionLookup = definePreview(sessionReads.get_session, ({ args }) => (
  <SessionLink id={args.session_id} label={args.session_id} />
));

const dispatchLookupArgs = definePreview(sessionReads.get_dispatch, ({ args }) => (
  <Text size="sm">Input {args.command_id}</Text>
));

const sessionListArgs = definePreview(sessionReads.list_sessions, ({ args }) => (
  <Text size="sm">
    {args.limit ? `Up to ${args.limit} Sessions` : "A page of Sessions"}
    {args.page_token ? " · next page" : ""}
  </Text>
));
const sessionCommand = sessionId.strict().extend({ command_id: name });
const targetedCommand = sessionCommand.extend({ target: target.strict() });

const sessionRenderers: ReadonlyMap<string, ActionPresentation> = new Map([
  ["create", presentation("Create Session", createSession, sessionResult("Session created"))],
  [
    "get_session",
    compactSessionRead("Read Dispatcher Session", sessionLookup, sessionResult("Dispatcher Session record")),
  ],
  ["list_sessions", compactSessionRead("List Sessions", sessionListArgs, sessionList)],
  ["get_dispatch", compactSessionRead("Read input delivery", dispatchLookupArgs, dispatchLookup)],
  [
    "submit_input",
    presentation(
      "Submit Session input",
      definePreview(targetedCommand.extend({ text: name }), ({ args }) => (
        <Stack gap="xs">
          <EnvironmentName value={args.target} />
          <SessionLink id={args.session_id} />
          <TextBlock heading="Message" format="prose" text={args.text} />
        </Stack>
      )),
      dispatchResult
    ),
  ],
  [
    "cancel_input",
    presentation(
      "Cancel queued Session input",
      definePreview(sessionCommand, ({ args }) => (
        <Stack gap={4}>
          <SessionLink id={args.session_id} />
          <Text size="sm">Input {args.command_id.slice(0, 8)}</Text>
        </Stack>
      )),
      dispatchResult
    ),
  ],
  [
    "interrupt_turn",
    presentation(
      "Interrupt Session turn",
      definePreview(targetedCommand.extend({ turn_id: name }), ({ args }) => (
        <Stack gap={4}>
          <EnvironmentName value={args.target} />
          <SessionLink id={args.session_id} />
          <Text size="sm">Observed turn {args.turn_id}</Text>
        </Stack>
      )),
      dispatchResult
    ),
  ],
  [
    "change_model",
    presentation(
      "Change Session model",
      definePreview(targetedCommand.extend({ model: name }), ({ args }) => (
        <Stack gap={4}>
          <EnvironmentName value={args.target} />
          <Text size="sm" c="dimmed" style={{ overflowWrap: "anywhere" }}>
            Sandbox UID {args.target.uid}
          </Text>
          <SessionLink id={args.session_id} />
          <Text size="sm">Use {args.model} for future turns</Text>
        </Stack>
      )),
      dispatchResult
    ),
  ],
  [
    "change_reasoning_effort",
    presentation(
      "Change Session reasoning effort",
      definePreview(targetedCommand.extend({ effort: name }), ({ args }) => (
        <Stack gap={4}>
          <EnvironmentName value={args.target} />
          <Text size="sm" c="dimmed" style={{ overflowWrap: "anywhere" }}>
            Sandbox UID {args.target.uid}
          </Text>
          <SessionLink id={args.session_id} />
          <Text size="sm">Set reasoning effort to {args.effort} for future turns</Text>
        </Stack>
      )),
      dispatchResult
    ),
  ],
]);

export const sessionsPresentationGroup: readonly [string, typeof sessionRenderers] = ["sessions", sessionRenderers];
