import { Stack, Text } from "@mantine/core";
import { HistoryService } from "../../../../history_service/api/history_service_pb";
import { TurnStatus } from "../../../../proto/event_pb";
import { rpcPresentationGroup, rpcRead } from "../session_action_presentation";
import { SessionLink } from "../../../references/links";
import type { ActionPresentation } from "../presentation";
import {
  getSessionSummaryRead,
  listSessionTurnsRead,
  readSessionEventsRead,
  selectedEvents,
} from "../../reads/history";

export const historyPresentationGroup: readonly [string, ReadonlyMap<string, ActionPresentation>] =
  rpcPresentationGroup(HistoryService, [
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
  ]);
