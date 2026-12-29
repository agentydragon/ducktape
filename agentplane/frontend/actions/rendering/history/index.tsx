import { Stack, Text } from "@mantine/core";
import * as z from "zod";

import { name, compactSessionRead } from "../session_action_presentation";
import { SessionLink, sentence } from "../session_widgets";
import { definePreview } from "../entry";
import { defineResultPreview } from "../result_entry";
import { withCompatibilityAliases } from "../../presentation";
import type { ActionPresentation } from "../presentation";
import { eventSelection, historyReads } from "../../schemas/session_reads";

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

const sessionLookup = definePreview(historyReads.GetSessionSummary, ({ args }) => (
  <SessionLink id={args.session_id} label={args.session_id} />
));

const sessionSummary = defineResultPreview(
  z.object({
    summary: z.object({
      session_id: name,
      committed_cursor: z.string().optional(),
      last_turn_status: z.string().optional(),
    }),
  }),
  ({ result: { summary: result } }) => (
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
const historyRenderers: ReadonlyMap<string, ActionPresentation> = withCompatibilityAliases(
  new Map([
    [
      "ReadSessionEvents",
      compactSessionRead(
        "Read Session events",
        definePreview(historyReads.ReadSessionEvents, ({ args }) => (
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
      "ListSessionTurns",
      compactSessionRead(
        "List Session turns",
        definePreview(historyReads.ListSessionTurns, ({ args }) => (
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
    ["GetSessionSummary", compactSessionRead("Read Session summary", sessionLookup, sessionSummary)],
  ]),
  [
    ["read_session_events", "ReadSessionEvents"],
    ["list_session_turns", "ListSessionTurns"],
    ["get_session_summary", "GetSessionSummary"],
  ]
);

export const historyPresentationGroup: readonly [string, typeof historyRenderers] = ["history", historyRenderers];
