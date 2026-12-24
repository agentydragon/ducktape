import { Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";
import * as z from "zod";

import { name, sessionId, compactSessionRead } from "../session_action_presentation";
import { SessionLink, TurnList, sentence, sessionTurn } from "../session_widgets";
import { definePreview } from "../entry";
import { defineResultPreview } from "../result_entry";
import type { ActionPresentation } from "../presentation";
import { eventSelection, historyReads } from "../../schemas/session_reads";

const coverage = z.object({
  gaps: z.array(z.unknown()).nullish(),
  error: z.object({ message: z.string() }).optional(),
});
function Coverage({ value }: { value: z.infer<typeof coverage> }): ReactNode {
  return (
    <>
      {Boolean(value.gaps?.length) && <Text size="sm">Some history is missing.</Text>}
      {value.error && <Text size="sm">{value.error.message}</Text>}
    </>
  );
}
const turns = defineResultPreview(
  sessionId
    .extend(coverage.shape)
    .extend({ turns: z.array(sessionTurn).nullable(), next_cursor: z.string().optional() }),
  ({ result }) => (
    <Stack gap="sm">
      <SessionLink id={result.session_id} />
      <TurnList turns={result.turns} />
      <Coverage value={result} />
      {result.next_cursor && (
        <Text size="sm" c="dimmed">
          More turns available.
        </Text>
      )}
    </Stack>
  )
);

const turnCompletion = z.object({ turn_id: name, status: name, error: z.string().optional() });

const turnWaitResult = defineResultPreview(
  z.object({ completed: z.boolean(), turn: turnCompletion.optional(), resume_after_cursor: z.string().optional() }),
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

const listedTurns = defineResultPreview(
  z.object({
    turns: z.array(z.object({ turn_id: name, status: name.optional() })).nullish(),
  }),
  ({ result }) =>
    result.turns?.length ? (
      <Stack gap={4}>
        {result.turns.map((turn) => (
          <Text key={turn.turn_id} size="sm">
            {turn.status ? sentence(turn.status.replace(/^TURN_STATUS_/, "")) : "Unfinished"} · turn {turn.turn_id}
          </Text>
        ))}
      </Stack>
    ) : (
      <Text size="sm">No turns returned.</Text>
    )
);

const sessionLookup = definePreview(historyReads.get_session_summary, ({ args }) => (
  <SessionLink id={args.session_id} label={args.session_id} />
));

const sessionSummary = defineResultPreview(
  z.object({
    session_id: name,
    committed_cursor: z.string().optional(),
    last_turn_status: z.string().optional(),
  }),
  ({ result }) => (
    <Stack gap={4}>
      <SessionLink id={result.session_id} />
      {result.last_turn_status && (
        <Text size="sm">Last turn {sentence(result.last_turn_status.replace(/^TURN_STATUS_/, ""))}</Text>
      )}
      {result.committed_cursor && (
        <Text size="sm" c="dimmed">
          History through cursor {result.committed_cursor}
        </Text>
      )}
    </Stack>
  )
);

const turnWaitArgs = definePreview(historyReads.wait_for_turn, ({ args }) => (
  <Stack gap={4}>
    <SessionLink id={args.session_id} label={args.session_id} />
    <Text size="sm">Wait up to {args.wait_seconds} seconds</Text>
    {args.after_cursor && <Text size="sm">After cursor {args.after_cursor}</Text>}
  </Stack>
));
const historyRenderers: ReadonlyMap<string, ActionPresentation> = new Map([
  [
    "read_turns",
    compactSessionRead(
      "Read Session turns",
      definePreview(historyReads.read_turns, ({ args }) => (
        <Stack gap={4}>
          <SessionLink id={args.session_id} label={args.session_id} />
          <Text size="sm">
            Up to {args.count} turns from History{args.page_cursor ? " · next page" : ""}
          </Text>
        </Stack>
      )),
      turns
    ),
  ],
  [
    "read_session_events",
    compactSessionRead(
      "Read Session events",
      definePreview(historyReads.read_session_events, ({ args }) => (
        <Stack gap={4}>
          <SessionLink id={args.session_id} label={args.session_id} />
          <Text size="sm">
            Up to {args.limit} events {eventSelection(args)}
          </Text>
          {args.kinds?.length ? (
            <Text size="sm">
              Only {args.kinds.map((kind) => sentence(kind.replace(/^EVENT_KIND_/, ""))).join(", ")}
            </Text>
          ) : null}
          {args.view?.bodies?.length ? <Text size="sm">Long bodies cut</Text> : null}
        </Stack>
      )),
      defineResultPreview(z.object({ entries: z.array(z.unknown()) }), ({ result }) => (
        <Text size="sm">Returned {result.entries.length} events</Text>
      ))
    ),
  ],
  [
    "list_session_turns",
    compactSessionRead(
      "List Session turns",
      definePreview(historyReads.list_session_turns, ({ args }) => (
        <Stack gap={4}>
          <SessionLink id={args.session_id} label={args.session_id} />
          <Text size="sm">
            Up to {args.limit} turns{args.before_turn_id ? ` before turn ${args.before_turn_id}` : ""}
          </Text>
        </Stack>
      )),
      listedTurns
    ),
  ],
  ["wait_for_turn", compactSessionRead("Wait for a Session turn", turnWaitArgs, turnWaitResult)],
  ["get_session_summary", compactSessionRead("Read Session summary", sessionLookup, sessionSummary)],
]);

export const historyPresentationGroup: readonly [string, typeof historyRenderers] = ["history", historyRenderers];
