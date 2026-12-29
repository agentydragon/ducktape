import { Stack, Text } from "@mantine/core";
import * as z from "zod";

import { HistoryService } from "../../../../history_service/api/history_service_pb";
import { TurnStatus, TurnStatusSchema } from "../../../../proto/event_pb";
import { compactSessionRead, rpcPresentationGroup, rpcRead } from "../session_action_presentation";
import { SessionLink } from "../../../references/links";
import { turnOutcomeLabel } from "../../../sessions/history/rows";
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

// A turn by its ID and how it ended, in the Session view's words. A status this build does not know shows raw.
function turnLine(turnId: string, status: TurnStatus, raw?: string): string {
  return `${turnOutcomeLabel(status) ?? raw ?? "Turn ended with an unknown status"} (${turnId})`;
}

// A Session summary's last turn, as a sentence.
const lastTurnSentences: Record<TurnStatus, string> = {
  [TurnStatus.UNSPECIFIED]: "Its last turn ended without a status.",
  [TurnStatus.COMPLETED]: "Its last turn completed.",
  [TurnStatus.INTERRUPTED]: "Its last turn was interrupted.",
  [TurnStatus.FAILED]: "Its last turn failed.",
  [TurnStatus.PROCESS_LOST]: "Its last turn was lost.",
};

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
            {turnLine(
              result.turn.turn_id,
              TurnStatusSchema.values.find(({ name }) => name === result.turn?.status)?.number ?? -1,
              result.turn.status
            )}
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
                  {turn.completedCursor !== undefined
                    ? turnLine(turn.turnId, turn.status)
                    : `Turn in progress (${turn.turnId})`}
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
          const lastTurn = summary.lastTurnStatus === undefined ? undefined : lastTurnSentences[summary.lastTurnStatus];
          return (
            <Stack gap={4}>
              <SessionLink id={summary.sessionId} size="sm" />
              {lastTurn && <Text size="sm">{lastTurn}</Text>}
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
