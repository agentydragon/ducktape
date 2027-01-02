import { count } from "../../count";
import { Stack, Text } from "@mantine/core";
import { HistoryService } from "../../../../history_service/api/history_service_pb";
import { TurnStatus } from "../../../../proto/event_pb";
import { rpcPresentationGroup, rpcRead } from "../session_action_presentation";
import { EnvironmentLink, SessionLink } from "../../../references/links";
import {
  batchGetSessionSummariesRead,
  evidenceTarget,
  findSessionsRead,
  getSessionSummaryRead,
  listSessionTurnsRead,
  readEntityEvidenceRead,
  readEventBodiesRead,
  readNativeFramesRead,
  readSessionEventsRead,
  readSessionObservationsRead,
  selectedEvents,
} from "../../reads/history";

export const historyPresentationGroup: ReturnType<typeof rpcPresentationGroup> = rpcPresentationGroup(HistoryService, [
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
  rpcRead(readEventBodiesRead, {
    label: "Read selected event bodies",
    args: ({ args }) => (
      <Text size="sm">
        {args.reads.length === 1 ? "One body" : `${args.reads.length} bodies`} from <SessionLink id={args.sessionId} />.
      </Text>
    ),
    result: ({ result }) => (
      <Text size="sm">Returned {result.bodies.length === 1 ? "one body" : `${result.bodies.length} bodies`}.</Text>
    ),
  }),
  rpcRead(readSessionObservationsRead, {
    label: "Read Session observations",
    args: ({ args }) => <SessionLink id={args.sessionId} size="sm" />,
    result: ({ result }) => (
      <Text size="sm">
        Returned {result.observations.length === 1 ? "one observation" : `${result.observations.length} observations`}.
      </Text>
    ),
  }),
  rpcRead(batchGetSessionSummariesRead, {
    label: "Read selected Session summaries",
    args: ({ args }) =>
      args.sessionIds.length === 1 ? (
        <SessionLink id={args.sessionIds[0]!} size="sm" />
      ) : (
        <Text size="sm">{args.sessionIds.length} selected Sessions.</Text>
      ),
    result: ({ result }) => (
      <Stack gap={4}>
        {result.summaries.map(({ sessionId }) => (
          <SessionLink key={sessionId} id={sessionId} size="sm" />
        ))}
      </Stack>
    ),
  }),
  rpcRead(findSessionsRead, {
    label: "Find Sessions by Environment",
    args: ({ args }) => <EnvironmentLink uid={args.environmentUid} size="sm" />,
    result: ({ result }) => (
      <Stack gap={4}>
        {result.sessions.map(({ sessionId }) => (
          <SessionLink key={sessionId} id={sessionId} size="sm" />
        ))}
        {result.sessions.length === 0 && <Text size="sm">No Sessions returned.</Text>}
        {result.nextAfterSessionId && (
          <Text size="sm" c="dimmed">
            More Sessions available.
          </Text>
        )}
      </Stack>
    ),
  }),
  rpcRead(readEntityEvidenceRead, {
    label: "Read History evidence",
    args: ({ args }) => (
      <Text size="sm">
        {evidenceTarget(args.entity)} in <SessionLink id={args.sessionId} />.
      </Text>
    ),
    result: ({ result }) => (
      <Text size="sm">
        Returned {result.observations.length === 1 ? "one observation" : `${result.observations.length} observations`}.
      </Text>
    ),
  }),
  rpcRead(readNativeFramesRead, {
    label: "Read native History frames",
    args: ({ args }) => (
      <Text size="sm">
        {evidenceTarget(args.entity)} in <SessionLink id={args.sessionId} />.
      </Text>
    ),
    result: ({ result }) => <Text size="sm">Returned {count(result.frames.length, "frame")}.</Text>,
  }),
]);
