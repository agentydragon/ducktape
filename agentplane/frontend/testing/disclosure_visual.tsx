import { QueryClientProvider } from "@tanstack/react-query";
import { type JSX, useState } from "react";

import { RetainedDisclosureProvider } from "../../../util/frontend/transcript/retained_disclosures";
import { type ThreadEntity, ThreadPayloadField } from "../../history_service/api/history_service_pb";
import { ItemKind } from "../../proto/event_pb";
import { ChronologicalDebugProvider, useOpenChronologicalDebug } from "../sessions/history/chronological_debug";
import { HistoryRowView } from "../sessions/history/row_views";
import { historyRows } from "../sessions/history/rows";
import { ProjectionEpochContext, revealEvidenceOnTap } from "../sessions/history/evidence";
import { testEntity, testItem } from "../sessions/testing/entity";
import { reference, serving } from "../sessions/testing/state";
import { SessionHistorySyncContext } from "../sessions/history/sync_context";
import { createAppQueryClient } from "../transport/query";
import { shellCallFixtureData, type ShellCallFixtureName } from "./shell_call_data";
import { IDLE_THREAD } from "./thread_ids";

function HistoryRowVisual({
  width,
  entities,
  bodies,
}: {
  width: number;
  entities: ThreadEntity[];
  bodies: ReadonlyMap<string, string>;
}): JSX.Element {
  const [client] = useState(createAppQueryClient);
  const [row] = historyRows(entities);
  return (
    <QueryClientProvider client={client}>
      <ChronologicalDebugProvider threadId={IDLE_THREAD}>
        <SessionHistorySyncContext.Provider value={serving(bodies)}>
          {/* The thread page provides its Session summary's epoch; the rows' stands in for it. */}
          <ProjectionEpochContext.Provider value={row.entities[0].projectionEpoch}>
            <RetainedDisclosureProvider>
              <div style={{ width, marginInline: "auto", overflowY: "auto", scrollbarGutter: "stable" }}>
                {/* Keep the shell's side gutters and leave room for the keyboard focus outline. */}
                {/* VirtualizedHistory owns this delegated handler in the app; keep it around the isolated row. */}
                <div data-testid="history-row-frame" onClick={revealEvidenceOnTap} style={{ padding: "6px 16px" }}>
                  <div data-testid="history-row">
                    <HistoryRowView threadId={IDLE_THREAD} row={row} live={() => true} />
                  </div>
                </div>
              </div>
            </RetainedDisclosureProvider>
          </ProjectionEpochContext.Provider>
        </SessionHistorySyncContext.Provider>
      </ChronologicalDebugProvider>
    </QueryClientProvider>
  );
}

export function MessageVisual({
  width,
  author,
  text,
  streaming = true,
}: {
  width: number;
  author: "user" | "assistant";
  text: string;
  streaming?: boolean;
}): JSX.Element {
  const message =
    author === "user"
      ? testEntity(1, {
          case: "confirmedInput",
          value: {
            harnessMessageId: "test-entity-1",
            inputRef: reference("test-entity-1", ThreadPayloadField.CONFIRMED_INPUT),
          },
        })
      : testItem(1, ItemKind.ASSISTANT_TEXT, streaming ? { completion: { case: undefined } } : {}, {
          textRef: reference("test-entity-1", ThreadPayloadField.TEXT),
        });
  const field = author === "user" ? "confirmed_input" : "text";
  return <HistoryRowVisual width={width} entities={[message]} bodies={new Map([[`test-entity-1:${field}`, text]])} />;
}

/** Consecutive reasoning bodies group through the same historyRows logic as a full thread. */
export function ReasoningVisual({
  width,
  steps,
}: {
  width: number;
  steps: (
    | string
    | {
        tool: string;
        arguments: string | Record<string, string>;
        output?: string;
        failed?: boolean;
        complete?: boolean;
      }
  )[];
}): JSX.Element {
  const bodies = new Map<string, string>();
  const entities = steps.map((step, index) => {
    const cursor = index + 1;
    const id = `test-entity-${cursor}`;
    if (typeof step === "string") {
      bodies.set(`${id}:text`, step);
      return testItem(cursor, ItemKind.REASONING, {}, { textRef: reference(id, ThreadPayloadField.TEXT) });
    }
    bodies.set(`${id}:arguments`, typeof step.arguments === "string" ? step.arguments : JSON.stringify(step.arguments));
    if (step.output !== undefined) bodies.set(`${id}:output`, step.output);
    return testItem(
      cursor,
      ItemKind.TOOL_CALL,
      {
        toolName: step.tool,
        completion:
          step.complete === false ? { case: undefined } : { case: "tool", value: { succeeded: step.failed !== true } },
      },
      {
        argumentsRef: reference(id, ThreadPayloadField.ARGUMENTS),
        outputRef: step.output === undefined ? undefined : reference(id, ThreadPayloadField.OUTPUT),
      }
    );
  });
  return <HistoryRowVisual width={width} entities={entities} bodies={bodies} />;
}

/** One mixed run with a streaming badge and a nested tool control, without a virtualized thread. */
export function ToolRunVisual({ width }: { width: number }): JSX.Element {
  const entities = [
    testItem(
      1,
      ItemKind.TOOL_CALL,
      { toolName: "Bash", completion: { case: "tool", value: { succeeded: true } } },
      {
        argumentsRef: reference("test-entity-1", ThreadPayloadField.ARGUMENTS),
        outputRef: reference("test-entity-1", ThreadPayloadField.OUTPUT),
      }
    ),
    testItem(2, ItemKind.REASONING, {}, { textRef: reference("test-entity-2", ThreadPayloadField.TEXT) }),
    testItem(
      3,
      ItemKind.TOOL_CALL,
      { toolName: "Bash", completion: { case: undefined } },
      { argumentsRef: reference("test-entity-3", ThreadPayloadField.ARGUMENTS) }
    ),
  ];
  const bodies = new Map([
    ["test-entity-1:arguments", JSON.stringify({ command: "git status --short", description: "Check local changes" })],
    ["test-entity-1:output", " M README.md"],
    ["test-entity-2:text", "The changes are ready to review."],
    ["test-entity-3:arguments", JSON.stringify({ command: "git diff --stat" })],
  ]);
  return <HistoryRowVisual width={width} entities={entities} bodies={bodies} />;
}

export type ShellCallVisualStep = ShellCallFixtureName | "reasoning";

export function ShellCallVisual({ width, steps }: { width: number; steps: ShellCallVisualStep[] }): JSX.Element {
  const calls = shellCallFixtureData();
  const visualSteps = steps.map((step) => {
    if (step === "reasoning") {
      return "The containers are up, so the holdings query is next.";
    }

    const call = calls[step];
    return {
      tool: call.tool,
      arguments: call.arguments,
      output: call.output,
      failed: call.failed,
      complete: call.complete,
    };
  });
  return <ReasoningVisual width={width} steps={visualSteps} />;
}

export function DebugHistoryTrigger(): JSX.Element {
  const open = useOpenChronologicalDebug();
  return <button onClick={() => open()}>Debug history</button>;
}
