import { Stack, Text } from "@mantine/core";
import * as z from "zod";

import { EventKindSchema, HistoryService } from "../../../../history_service/api/history_service_pb";
import { TurnStatusSchema } from "../../../../proto/event_pb";
import { compactSessionRead, rpcPresentationGroup, rpcRead } from "../session_action_presentation";
import { SessionLink } from "../../../references/links";
import { enumLabel, sentence } from "../session_widgets";
import { definePreview } from "../entry";
import { defineResultPreview } from "../result_entry";
import type { ActionPresentation } from "../presentation";
import {
  eventSelection,
  getSessionSummaryRead,
  listSessionTurnsRead,
  readSessionEventsRead,
  waitForTurnArguments,
} from "../../schemas/session_reads";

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
            {sentence(result.turn.status.replace(/^TURN_STATUS_/, ""))} · turn {result.turn.turn_id}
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
  <Stack gap={4}>
    <SessionLink id={args.session_id} size="sm" />
    <Text size="sm">Wait up to {args.wait_seconds} seconds</Text>
    {args.after_cursor && <Text size="sm">After cursor {args.after_cursor}</Text>}
  </Stack>
));

export const historyPresentationGroup: readonly [string, ReadonlyMap<string, ActionPresentation>] =
  rpcPresentationGroup(
    HistoryService,
    [
      rpcRead(readSessionEventsRead, {
        label: "Read Session events",
        args: ({ args }) => (
          <Stack gap={4}>
            <SessionLink id={args.sessionId} size="sm" />
            <Text size="sm">
              Up to {args.limit} events {eventSelection(args)}
            </Text>
            {args.kinds.length ? (
              <Text size="sm">
                Only {args.kinds.map((kind) => enumLabel(EventKindSchema, kind) ?? "unknown").join(", ")}
              </Text>
            ) : null}
            {args.view?.bodies.length ? <Text size="sm">Long bodies cut</Text> : null}
          </Stack>
        ),
        result: ({ result }) => <Text size="sm">Returned {result.entries.length} events</Text>,
      }),
      rpcRead(listSessionTurnsRead, {
        label: "List Session turns",
        args: ({ args }) => (
          <Stack gap={4}>
            <SessionLink id={args.sessionId} size="sm" />
            <Text size="sm">
              Up to {args.limit} turns{args.beforeTurnId ? ` before turn ${args.beforeTurnId}` : ""}
            </Text>
          </Stack>
        ),
        result: ({ result }) =>
          result.turns.length ? (
            <Stack gap={4}>
              {result.turns.map((turn) => (
                <Text key={turn.turnId} size="sm">
                  {enumLabel(TurnStatusSchema, turn.status) ?? "Unfinished"} · turn {turn.turnId}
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
          const lastTurn =
            summary.lastTurnStatus === undefined ? undefined : enumLabel(TurnStatusSchema, summary.lastTurnStatus);
          return (
            <Stack gap={4}>
              <SessionLink id={summary.sessionId} size="sm" />
              {lastTurn && <Text size="sm">Last turn {lastTurn}</Text>}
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
