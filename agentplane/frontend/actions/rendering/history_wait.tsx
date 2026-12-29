import { Stack, Text } from "@mantine/core";
import * as z from "zod";

import { TurnStatusSchema } from "../../../proto/event_pb";
import { SessionLink } from "../../references/links";
import { historyWaitActionGroup, waitForTurnArguments } from "../reads/history_wait";
import { definePreview } from "./entry";
import type { ActionPresentation } from "./presentation";
import { defineResultPreview } from "./result_entry";
import { compactSessionRead } from "./session_action_presentation";

const id = z.string().min(1);

// `wait_for_turn`'s result is the Action Service's own JSON, not a generated message.
const turnWaitResult = defineResultPreview(
  z.object({
    completed: z.boolean(),
    turn: z.object({ turn_id: id, status: id, error: z.string().optional() }).optional(),
    resume_after_cursor: z.string().optional(),
  }),
  ({ result }) => (
    <Stack gap={4}>
      {result.completed && result.turn ? (
        <>
          <Text size="sm">
            Turn {result.turn.turn_id}{" "}
            {TurnStatusSchema.values.find(({ name }) => name === result.turn?.status)?.localName ?? result.turn.status}
          </Text>
          {result.turn.error && <Text size="sm">{result.turn.error}</Text>}
        </>
      ) : (
        <Text size="sm">No turn completed within the wait.</Text>
      )}
      {result.resume_after_cursor && (
        <Text size="sm" c="dimmed">
          Continue after cursor {result.resume_after_cursor}.
        </Text>
      )}
    </Stack>
  )
);

const turnWaitArgs = definePreview(waitForTurnArguments, ({ args }) => (
  <Text size="sm">
    Next turn of <SessionLink id={args.session_id} />
  </Text>
));

export const historyWaitPresentationGroup: readonly [string, ReadonlyMap<string, ActionPresentation>] = [
  historyWaitActionGroup,
  new Map([["wait_for_turn", compactSessionRead("Wait for a Session turn", turnWaitArgs, turnWaitResult)]]),
];
