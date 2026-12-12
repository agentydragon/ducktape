import { Stack, Text } from "@mantine/core";
import { z } from "zod";

import {
  dispatch,
  name,
  target,
  sessionId,
  sessionCommand,
  presentation,
  compactSessionRead,
} from "../session_action_presentation";
import { DispatchDetails, EnvironmentName, SessionLink, sentence } from "../session_widgets";
import { definePreview } from "../entry";
import type { ActionPresentation } from "../presentation";
import { defineResultPreview } from "../result_entry";
import { sessionReads } from "../../schemas/session_reads/sessions";
import { ShellCommandView } from "../../../ui/shell_command_view";
import { TextBlock } from "../../../ui/text_block";

const dispatchResult = defineResultPreview(z.object({ dispatch }), ({ result }) => (
  <DispatchDetails value={result.dispatch} />
));

const sessionSpec = z.strictObject({ harness: name, model: name, cwd: name, reasoning_effort: name.optional() });
const createSession = definePreview(
  sessionId.strict().extend({
    target: target.strict(),
    spec: sessionSpec,
    setup_script: z.string().nullable().optional(),
    additional_instructions: z.string().optional(),
  }),
  ({ args }) => (
    <Stack gap="xs">
      <EnvironmentName value={args.target} />
      <Text size="sm">
        {sentence(args.spec.harness.replace(/^HARNESS_/, ""))} · {args.spec.model}
        {args.spec.reasoning_effort && ` · ${args.spec.reasoning_effort} effort`}
      </Text>
      <Text size="sm" style={{ overflowWrap: "anywhere" }}>
        Working directory {args.spec.cwd}
      </Text>
      {args.setup_script && (
        <ShellCommandView command={args.setup_script} notes={["Runs before the Session starts"]} surface="framed" />
      )}
      {args.additional_instructions && (
        <TextBlock heading="Standing instructions" format="prose" text={args.additional_instructions} />
      )}
      <Text size="sm" c="dimmed">
        Creates a Session without starting a turn.
      </Text>
    </Stack>
  )
);
const materialization = z.object({ materialization: name.optional(), reason: z.string().optional() });
const createdSession = defineResultPreview(
  z.object({ session: z.object({ session_id: name, status: materialization.optional() }) }),
  ({ result }) => (
    <Stack gap={4}>
      <Text size="sm">
        Session created
        {result.session.status?.materialization &&
          ` · ${sentence(result.session.status.materialization.replace(/^SESSION_MATERIALIZATION_/, ""))}`}
      </Text>
      {result.session.status?.reason && <Text size="sm">{result.session.status.reason}</Text>}
      <SessionLink id={result.session.session_id} />
    </Stack>
  )
);

const sessionRecord = defineResultPreview(
  z.object({ session: z.object({ session_id: name, status: materialization.optional() }) }),
  ({ result }) => (
    <Stack gap={4}>
      <Text size="sm">
        Dispatcher Session record
        {result.session.status?.materialization &&
          ` · ${sentence(result.session.status.materialization.replace(/^SESSION_MATERIALIZATION_/, ""))}`}
      </Text>
      {result.session.status?.reason && <Text size="sm">{result.session.status.reason}</Text>}
      <SessionLink id={result.session.session_id} />
    </Stack>
  )
);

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
const sessionRenderers: ReadonlyMap<string, ActionPresentation> = new Map([
  ["create", presentation("Create Session", createSession, createdSession)],
  ["get_session", compactSessionRead("Read Dispatcher Session", sessionLookup, sessionRecord)],
  ["list_sessions", compactSessionRead("List Sessions", sessionListArgs, sessionList)],
  ["get_dispatch", compactSessionRead("Read input delivery", dispatchLookupArgs, dispatchLookup)],
  [
    "submit_input",
    presentation(
      "Submit Session input",
      definePreview(sessionCommand.strict().extend({ target: target.strict(), text: name }), ({ args }) => (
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
      definePreview(sessionCommand.strict(), ({ args }) => (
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
      definePreview(sessionCommand.strict().extend({ target: target.strict(), turn_id: name }), ({ args }) => (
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
      definePreview(sessionCommand.strict().extend({ target: target.strict(), model: name }), ({ args }) => (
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
      definePreview(sessionCommand.strict().extend({ target: target.strict(), effort: name }), ({ args }) => (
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
