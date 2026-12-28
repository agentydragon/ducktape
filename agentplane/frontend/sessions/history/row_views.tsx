import { Box, Flex, Stack, Text } from "@mantine/core";
import { type JSX, type ReactNode, useCallback, useEffect, useState } from "react";

import { Markdown } from "../../../../util/frontend/markdown";
import { useSessionHistorySync } from "./sync_context";
import {
  type SessionViewEntity,
  type SessionViewPayloadReference,
} from "../../../history_service/api/history_service_pb";
import { sessionViewEntityKind } from "./entity";
import { summarizeLifecycleGroup, summarizeRun, setupPreview, type HistoryRow, type RunContent } from "./rows";
import { RetainedDisclosure, useRetainedDisclosure } from "../../../../util/frontend/transcript/retained_disclosures";
import { EntityCard, itemStatus, pendingSentMessage } from "./cards";
import { StepLine } from "../../../../util/frontend/transcript/step_line";
import { ProjectedControlCommand } from "../commands/outcomes";
import { DisclosureCard } from "../../../../util/frontend/disclosure";

/** A group of history rows, with the disclosure frame shared by runs and lifecycle groups. */
function CollapsibleRows({
  id,
  summary,
  steps,
  children,
}: {
  id: string;
  summary: ReactNode;
  /** Whether the rows are one-line steps, packed together, rather than cards. */
  steps: boolean;
  children: ReactNode;
}): JSX.Element {
  const [open] = useRetainedDisclosure(id);
  return (
    <DisclosureCard open={open}>
      <RetainedDisclosure id={id} summary={summary}>
        <Stack gap={steps ? 0 : "xs"} className={steps ? "transcript-steps" : undefined}>
          {children}
        </Stack>
      </RetainedDisclosure>
    </DisclosureCard>
  );
}

function EntityCards({
  sessionId,
  entities,
  live,
}: {
  sessionId: string;
  entities: SessionViewEntity[];
  live: (entity: SessionViewEntity) => boolean;
}): JSX.Element {
  return (
    <>
      {entities.map((entity) => (
        <EntityCard key={entity.entityId} sessionId={sessionId} entity={entity} live={live(entity)} />
      ))}
    </>
  );
}

function ReasoningSummaryPart({
  entityId,
  reference,
  onText,
}: {
  entityId: string;
  reference: SessionViewPayloadReference;
  onText: (entityId: string, text: string) => void;
}): null {
  const { body } = useSessionHistorySync().usePayload(reference, "preview");
  useEffect(() => onText(entityId, body ?? ""), [body, entityId, onText]);
  return null;
}

function ReasoningGroup({
  sessionId,
  entities,
  live,
}: {
  sessionId: string;
  entities: [SessionViewEntity, ...SessionViewEntity[]];
  live: (entity: SessionViewEntity) => boolean;
}): JSX.Element {
  const first = entities[0];
  const id = `${first.projectionEpoch}:${sessionViewEntityKind(first)}:${first.entityId}:reasoning-group`;
  const [open, setOpen] = useRetainedDisclosure(id);
  const [texts, setTexts] = useState<ReadonlyMap<string, string>>(() => new Map());
  const onText = useCallback((entityId: string, text: string) => {
    setTexts((previous) => {
      if (previous.get(entityId) === text) return previous;
      const next = new Map(previous);
      next.set(entityId, text);
      return next;
    });
  }, []);
  const summary = entities.map((entity) => texts.get(entity.entityId) ?? "").join("");

  return (
    <DisclosureCard open={open}>
      <StepLine
        title="Reasoning"
        preview={
          <>
            <Markdown source={summary} singleLine size="sm" />
            {entities.map(
              (entity) =>
                entity.entity.case === "item" &&
                entity.entity.value.textRef && (
                  <ReasoningSummaryPart
                    key={entity.entityId}
                    entityId={entity.entityId}
                    reference={entity.entity.value.textRef}
                    onText={onText}
                  />
                )
            )}
          </>
        }
        expandable
        open={open}
        onOpenChange={setOpen}
      >
        <Stack gap={0} className="transcript-steps">
          <EntityCards sessionId={sessionId} entities={entities} live={live} />
        </Stack>
      </StepLine>
    </DisclosureCard>
  );
}

function RunContentView({
  content,
  sessionId,
  live,
}: {
  content: RunContent;
  sessionId: string;
  live: (entity: SessionViewEntity) => boolean;
}): JSX.Element {
  if (content.kind === "item")
    return <EntityCard sessionId={sessionId} entity={content.entity} live={live(content.entity)} />;
  if (content.entities.length === 1)
    return <EntityCard sessionId={sessionId} entity={content.entities[0]} live={live(content.entities[0])} />;
  return <ReasoningGroup sessionId={sessionId} entities={content.entities} live={live} />;
}

function RunView({
  sessionId,
  entities,
  contents,
  live,
}: {
  sessionId: string;
  entities: SessionViewEntity[];
  contents: RunContent[];
  live: (entity: SessionViewEntity) => boolean;
}): JSX.Element {
  const first = entities[0];
  return (
    <CollapsibleRows
      id={`${first.projectionEpoch}:${sessionViewEntityKind(first)}:${first.entityId}:run`}
      summary={
        <Flex component="span" display="inline-flex" gap="xs" align="center" wrap="wrap">
          <Text size="sm" c="dimmed">
            {summarizeRun(entities)}
          </Text>
          {itemStatus(entities, entities.some(live))}
        </Flex>
      }
      steps
    >
      {contents.map((content) => (
        <RunContentView
          key={content.kind === "item" ? content.entity.entityId : content.entities[0].entityId}
          content={content}
          sessionId={sessionId}
          live={live}
        />
      ))}
    </CollapsibleRows>
  );
}

function SetupSummary({ entities }: { entities: SessionViewEntity[] }): JSX.Element {
  const { summary, lines } = setupPreview(entities);
  return (
    <Box component="span" style={{ display: "grid", gap: 2 }}>
      <Text span size="xs" c="dimmed">
        {summary}
      </Text>
      {lines.map((line, index) => (
        <Text span size="xs" lineClamp={1} key={index} style={{ overflowWrap: "anywhere" }}>
          {line}
        </Text>
      ))}
    </Box>
  );
}

export interface HistoryRowViewProps {
  sessionId: string;
  row: HistoryRow;
  live: (entity: SessionViewEntity) => boolean;
  inputEchoes?: ReadonlyMap<string, string>;
  onInputEchoLoaded?: (commandId: string) => void;
  deliveryProgress?: JSX.Element | null;
}

export function HistoryRowView({
  sessionId,
  row,
  live,
  inputEchoes,
  onInputEchoLoaded,
  deliveryProgress,
}: HistoryRowViewProps): JSX.Element {
  const [first] = row.entities;
  if (row.kind === "setup" || (row.kind === "lifecycle_group" && row.entities.length > 1)) {
    const setup = row.kind === "setup";
    return (
      <CollapsibleRows
        id={`${first.projectionEpoch}:${sessionViewEntityKind(first)}:${first.entityId}:${setup ? "setup" : "lifecycle"}`}
        summary={
          setup ? (
            <SetupSummary entities={row.entities} />
          ) : (
            // A block label wraps below the disclosure chevron.
            <Text span size="xs" c="dimmed">
              {summarizeLifecycleGroup(row.entities)}
            </Text>
          )
        }
        steps={false}
      >
        <EntityCards sessionId={sessionId} entities={row.entities} live={live} />
      </CollapsibleRows>
    );
  }
  if (row.kind === "run" && row.entities.length > 1) {
    return <RunView sessionId={sessionId} entities={row.entities} contents={row.contents} live={live} />;
  }

  const echoCommandId = pendingSentMessage(first)
    ? first.entityId
    : first.entity.case === "confirmedInput"
      ? first.entity.value.originCommandIds.find((id) => inputEchoes?.has(id))
      : undefined;
  const fallbackText = echoCommandId === undefined ? undefined : inputEchoes?.get(echoCommandId);
  return first.entity.case === "command" && !pendingSentMessage(first) ? (
    <ProjectedControlCommand sessionId={sessionId} row={first} deliveryProgress={deliveryProgress} />
  ) : (
    <EntityCard
      sessionId={sessionId}
      entity={first}
      live={live(first)}
      fallbackText={fallbackText}
      deliveryProgress={deliveryProgress}
      onFallbackLoaded={
        fallbackText === undefined || echoCommandId === undefined || !onInputEchoLoaded
          ? undefined
          : () => onInputEchoLoaded(echoCommandId)
      }
    />
  );
}
