import { Stack, Text } from "@mantine/core";
import * as z from "zod";

import { HistoryService } from "../../../../history_service/api/history_service_pb";
import { TurnStatus, TurnStatusSchema } from "../../../../proto/event_pb";
import { compactSessionRead, rpcPresentationGroup, rpcRead } from "../session_action_presentation";
import { SessionLink } from "../../../references/links";
import { definePreview } from "../entry";
import { defineResultPreview } from "../result_entry";
import type { ActionPresentation } from "../presentation";
import {
  getSessionSummaryRead,
  listSessionTurnsRead,
  readSessionEventsRead,
  selectedEvents,
  waitForTurnArguments,
} from "../../reads/history";

const id = z.string().min(1);

// `wait_for_turn` is the Action Service's own wait: its result is the service's JSON, not a generated message.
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

export const historyPresentationGroup: readonly [string, ReadonlyMap<string, ActionPresentation>] =
  rpcPresentationGroup(
    HistoryService,
    [
      rpcRead(readSessionEventsRead, {
        label: "Read Session events",
        args: ({ args }) => (
          <Text size="sm">
            {selectedEvents(args.select)} of <SessionLink id={args.sessionId} />
          </Text>
        ),
        result: ({ result }) => <Text size="sm">Returned {result.entries.length} events</Text>,
      }),
      rpcRead(listSessionTurnsRead, {
        label: "List Session turns",
        args: ({ args }) => (
          <Text size="sm">
            Turns of <SessionLink id={args.sessionId} />
          </Text>
        ),
        result: ({ result }) =>
          result.turns.length ? (
            <Stack gap={4}>
              {result.turns.map((turn) => (
                <Text key={turn.turnId} size="sm">
                  Turn {turn.turnId} {turn.completedCursor !== undefined ? TurnStatus[turn.status] : "in progress"}
                </Text>
              ))}
            </Stack>
          ) : (
            <Text size="sm">No turns returned.</Text>
          ),
      }),
      rpcRead(getSessionSummaryRead, {
        label: "Read Session summary",
        args: ({ args }) => <SessionLink id={args.sessionId} size="sm" />,
        result: ({ result: { summary } }) => {
          if (!summary) return <Text size="sm">No Session summary returned.</Text>;
          return (
            <Stack gap={4}>
              <SessionLink id={summary.sessionId} size="sm" />
              {summary.lastTurnStatus !== undefined && (
                <Text size="sm">Last turn {TurnStatus[summary.lastTurnStatus]}</Text>
              )}
              {summary.committedCursor > 0n && (
                <Text size="sm" c="dimmed">
                  History through cursor {summary.committedCursor}
                </Text>
              )}
            </Stack>
          );
        },
      }),
    ],
    [["wait_for_turn", compactSessionRead("Wait for a Session turn", turnWaitArgs, turnWaitResult)]]
  );
