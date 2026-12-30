import { QueryClientProvider } from "@tanstack/react-query";
import { type JSX, useState } from "react";

import { RetainedDisclosureProvider } from "../../../../util/frontend/transcript/retained_disclosures";
import { type SessionViewEntity, SessionViewPayloadField } from "../../../history_service/api/history_service_pb";
import { ItemKind } from "../../../proto/event_pb";
import { ChronologicalDebugProvider } from "../history/chronological_debug";
import { HistoryRowView } from "../history/row_views";
import { historyRows } from "../history/rows";
import { ProjectionEpochContext, revealEvidenceOnTap } from "../history/evidence";
import { testItem } from "../testing/entity";
import { reference, serving } from "../testing/state";
import { SessionHistorySyncContext } from "../history/sync_context";
import { createAppQueryClient } from "../../transport/query";
import { IDLE_SESSION } from "../testing/session_ids";

export function HistoryRowVisual({
  entities,
  bodies,
}: {
  entities: SessionViewEntity[];
  bodies: ReadonlyMap<string, string>;
}): JSX.Element {
  // Match the routed page after the desktop sidebar, before the row gutters.
  const width = window.innerWidth - (window.innerWidth <= 560 ? 0 : 240);
  const [client] = useState(createAppQueryClient);
  const [row] = historyRows(entities);
  return (
    <QueryClientProvider client={client}>
      <ChronologicalDebugProvider sessionId={IDLE_SESSION}>
        <SessionHistorySyncContext.Provider value={serving(bodies)}>
          {/* The session page provides its Session summary's epoch; the rows' stands in for it. */}
          <ProjectionEpochContext.Provider value={row.entities[0].projectionEpoch}>
            <RetainedDisclosureProvider>
              <div style={{ width, marginInline: "auto", overflowY: "auto", scrollbarGutter: "stable" }}>
                {/* Keep the shell's side gutters and leave room for the keyboard focus outline. */}
                {/* VirtualizedHistory owns this delegated handler in the app; keep it around the isolated row. */}
                <div data-testid="history-row-frame" onClick={revealEvidenceOnTap} style={{ padding: "6px 16px" }}>
                  <div data-testid="history-row">
                    <HistoryRowView sessionId={IDLE_SESSION} row={row} live={() => true} />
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

/** Consecutive reasoning bodies group through the same historyRows logic as a full session. */
export function ReasoningVisual({
  steps,
}: {
  steps: (
    | string
    | {
        tool: string;
        arguments: string | Record<string, string>;
        output?: string;
        outputPartsJson?: boolean;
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
      return testItem(cursor, ItemKind.REASONING, {}, { textRef: reference(id, SessionViewPayloadField.TEXT) });
    }
    bodies.set(`${id}:arguments`, typeof step.arguments === "string" ? step.arguments : JSON.stringify(step.arguments));
    if (step.output !== undefined) bodies.set(`${id}:output`, step.output);
    return testItem(
      cursor,
      ItemKind.TOOL_CALL,
      {
        toolName: step.tool,
        outputPartsJson: step.outputPartsJson ?? false,
        completion:
          step.complete === false ? { case: undefined } : { case: "tool", value: { succeeded: step.failed !== true } },
      },
      {
        argumentsRef: reference(id, SessionViewPayloadField.ARGUMENTS),
        outputRef: step.output === undefined ? undefined : reference(id, SessionViewPayloadField.OUTPUT),
      }
    );
  });
  return <HistoryRowVisual entities={entities} bodies={bodies} />;
}
