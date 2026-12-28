import { Button, Stack, Text } from "@mantine/core";
import { type JSX, type ReactNode, useEffect } from "react";

import { UserMessage, VerbatimText } from "../../../../util/frontend/transcript/message";
import { Body, UserInputBubble, pendingSentMessage } from "../history/cards";
import { CommandProgress, receiptProgressStage, type CommandStage, type CommandSubject } from "./command_progress";
import { EvidencePanel, EvidenceToggle, revealEvidenceOnTap } from "../history/evidence";
import { type CommandIssue } from "./command_delivery";
import type { LocalCommands, LocalCommand, PendingCommand } from "./local_commands";
import { useSessionHistorySync } from "../history/sync_context";
import { normalizeDeliveryState } from "../dispatcher_client";
import { deliveryOperationLabel } from "./delivery_labels";
import { DismissNotice, DispatchReceiptProgress, useDispatchOriginals } from "./delivery_notice";
import {
  executionNotice,
  isDeliveryIssue,
  noticeKey,
  type useNoticeAcknowledgements,
} from "./command_notice_attention";
import type { SessionDeliveryState } from "./session_delivery";
import { LastSeen } from "../../ui/last_seen";
import {
  SessionViewCommandOutcome,
  type SessionViewCommand,
  type SessionViewEntity,
} from "../../../history_service/api/history_service_pb";
import { Operation } from "../../../proto/command_pb";
import {
  DeliveryState,
  type DispatchWorksetItem,
} from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";

type CommandEntity = SessionViewEntity & { entity: { case: "command"; value: SessionViewCommand } };
export type LocalNotice = (command: LocalCommand) =>
  | {
      acknowledged: boolean;
      hasDispatcherReceipt: boolean;
      progress?: JSX.Element;
      failed?: boolean;
    }
  | undefined;

function isCommandEntity(entity: SessionViewEntity): entity is CommandEntity {
  return entity.entity.case === "command";
}

/** A projected command's `Operation`, or a local command's operation case. */
function subject(operation: Operation | PendingCommand["operation"]["case"]): CommandSubject {
  if (operation === Operation.SUBMIT_INPUT || operation === "submitInput") return "input";
  if (operation === Operation.CHANGE_MODEL || operation === "changeModel") return "model";
  if (operation === Operation.CHANGE_REASONING_EFFORT || operation === "changeReasoningEffort") return "effort";
  return "other";
}

function commandIssue(value: LocalCommand, errors: ReadonlyMap<string, CommandIssue>): CommandIssue | undefined {
  return errors.get(value.command.commandId);
}

function missingLocalReceipt(receipt: LocalCommand["dispatch"]): boolean {
  return (
    receipt?.reason === "dispatcher_receipt_unavailable" &&
    !receipt.updatedAt &&
    receipt.operation === Operation.UNSPECIFIED
  );
}

function localReceiptReason(receipt: LocalCommand["dispatch"]): string | undefined {
  return missingLocalReceipt(receipt) ? "Dispatcher did not return a receipt for this command" : receipt?.reason;
}

function progressStage(
  outcome: SessionViewCommandOutcome | null,
  admitted: boolean,
  receipt?: LocalCommand["dispatch"],
  issue?: CommandIssue
): CommandStage {
  if (outcome === SessionViewCommandOutcome.EFFECTED) return "effected";
  if (outcome === SessionViewCommandOutcome.FAILED) return "failed";
  if (outcome === SessionViewCommandOutcome.NOOP) return "noop";
  const state = receipt ? normalizeDeliveryState(receipt.state) : undefined;
  if (admitted && state !== DeliveryState.UNKNOWN) return "admitted";
  if (!receipt) return issue?.kind ?? "local";
  if (state === DeliveryState.UNKNOWN && !admitted && missingLocalReceipt(receipt)) return "unconfirmed";
  return receiptProgressStage(state, receipt?.reason, admitted);
}

function CommandOutcome({
  stage,
  subject: commandSubject,
  reason,
  local,
  unsent,
}: {
  stage: CommandStage;
  subject: CommandSubject;
  reason?: string | null;
  local?: boolean;
  unsent?: boolean;
}): JSX.Element {
  return (
    <CommandProgress
      stage={stage}
      subject={commandSubject}
      reason={reason === "sandbox_deleted" ? "Environment was deleted" : reason}
      local={local}
      unsent={unsent}
    />
  );
}

export function executionNoticeProgress(
  row: SessionViewEntity,
  attention: ReturnType<typeof useNoticeAcknowledgements>
): JSX.Element | undefined {
  if (!isCommandEntity(row)) return;
  const notice = executionNotice(row);
  if (!notice) return;
  if (attention.acknowledged(notice)) return;
  const noop = row.entity.value.outcome === SessionViewCommandOutcome.NOOP;
  return (
    <>
      <CommandProgress
        stage={noop ? "noop" : "failed"}
        subject={subject(row.entity.value.operation)}
        reason={row.entity.value.outcomeReason}
      />
      <DismissNotice
        notice={notice}
        acknowledge={attention.acknowledge}
        label={`Dismiss ${noop ? "no-op" : "execution failure"} for command ${row.entityId}`}
      />
    </>
  );
}

export function LocalControlCommands({
  commands,
  entities,
  store,
  errors,
  deliver,
  localNotice,
}: {
  commands: LocalCommand[];
  entities: SessionViewEntity[];
  store: LocalCommands;
  errors: ReadonlyMap<string, CommandIssue>;
  deliver: (value: LocalCommand) => Promise<void>;
  localNotice: LocalNotice;
}): JSX.Element | null {
  const controls = commands.filter((value) => value.command.operation.case !== "submitInput");
  const rows = useSessionHistorySync().useCommandRows(controls.map((value) => value.command.commandId));
  if (controls.length === 0) return null;
  return (
    <LocalControlRows
      rows={rows}
      entities={entities}
      commands={controls}
      store={store}
      errors={errors}
      deliver={deliver}
      localNotice={localNotice}
    />
  );
}

/** Keep unadmitted input and input outcomes without confirmed messages at the history tail. */
export function PendingInputMessages({
  confirmedCommandIds,
  commands,
  entities,
  localSendRows,
  inputEchoes,
  onInputEchoLoaded,
  errors,
  store,
  deliver,
  localNotice,
  executionProgress,
  dismissedExecutionIds,
}: {
  confirmedCommandIds: ReadonlySet<string>;
  commands: LocalCommand[];
  entities: SessionViewEntity[];
  localSendRows: SessionViewEntity[];
  inputEchoes?: ReadonlyMap<string, string>;
  onInputEchoLoaded?: (commandId: string) => void;
  errors: ReadonlyMap<string, CommandIssue>;
  store: LocalCommands;
  deliver: (value: LocalCommand) => Promise<void>;
  localNotice: LocalNotice;
  executionProgress: ReadonlyMap<string, JSX.Element>;
  dismissedExecutionIds: ReadonlySet<string>;
}): JSX.Element | null {
  const inputCommands = commands.filter((value) => value.command.operation.case === "submitInput");
  const byId = new Map(localSendRows.map((row) => [row.entityId, row]));
  useEffect(
    () => void store.observeCommandIds(new Set(localSendRows.map((row) => row.entityId))),
    [localSendRows, store]
  );
  const localCommandIds = new Set(inputCommands.map((value) => value.command.commandId));
  const historyMessageIds = new Set(entities.filter(pendingSentMessage).map((row) => row.entityId));
  const projectedOutcomes = entities
    .filter(
      (row): row is CommandEntity =>
        isCommandEntity(row) &&
        row.entity.value.operation === Operation.SUBMIT_INPUT &&
        row.entity.value.outcome !== SessionViewCommandOutcome.PENDING &&
        row.entity.value.outcome !== SessionViewCommandOutcome.UNSPECIFIED &&
        !dismissedExecutionIds.has(row.entityId) &&
        !localCommandIds.has(row.entityId) &&
        !confirmedCommandIds.has(row.entityId)
    )
    .sort((left, right) => {
      const leftCursor = left.cursor;
      const rightCursor = right.cursor;
      return leftCursor < rightCursor ? -1 : leftCursor > rightCursor ? 1 : 0;
    });
  const pending = inputCommands.filter(
    (value) =>
      !dismissedExecutionIds.has(value.command.commandId) &&
      !historyMessageIds.has(value.command.commandId) &&
      !confirmedCommandIds.has(value.command.commandId)
  );
  if (pending.length === 0 && projectedOutcomes.length === 0) return null;
  return (
    <Stack role="region" aria-label="Input messages" gap="xs" pt="xs">
      {pending.map((value) => {
        if (value.command.operation.case !== "submitInput") return null;
        const id = value.command.commandId;
        const row = byId.get(id);
        const commandRow = row && isCommandEntity(row) ? row : null;
        const notice = row ? undefined : localNotice(value);
        if (notice?.acknowledged) return null;
        const outcome = commandRow?.entity.value.outcome ?? null;
        const issue = row ? undefined : commandIssue(value, errors);
        const dispatchState = value.dispatch?.state;
        const dispatchAdmitted =
          dispatchState !== undefined && normalizeDeliveryState(dispatchState) === DeliveryState.RUNNER_ADMITTED;
        const admitted = row !== undefined || value.admission !== null || dispatchAdmitted;
        const canAct = !admitted && !notice?.hasDispatcherReceipt && value.dispatch === null;
        const stage = progressStage(outcome, admitted, value.dispatch, issue);
        const failed =
          notice?.failed ||
          outcome === SessionViewCommandOutcome.FAILED ||
          stage === "dispatch_failed" ||
          stage === "runner_refused" ||
          stage === "cancelled" ||
          stage === "unknown" ||
          stage === "delivery_error_unknown" ||
          stage === "admitted_unknown";
        const noop = outcome === SessionViewCommandOutcome.NOOP || stage === "noop";
        const effected = outcome === SessionViewCommandOutcome.EFFECTED;
        const outcomeReason = commandRow?.entity.value.outcomeReason ?? null;
        return (
          <UserInputBubble
            key={id}
            commandId={id}
            text={value.command.operation.value.text}
            phase={failed ? "failed" : noop ? "noop" : effected ? "confirmed" : admitted ? "pending" : "local"}
            pending={(outcome === null || outcome === SessionViewCommandOutcome.PENDING) && !failed && !noop}
            progress={
              effected ? undefined : (
                <>
                  {executionProgress.get(id) ?? notice?.progress ?? (
                    <CommandOutcome
                      stage={stage}
                      subject="input"
                      reason={outcomeReason ?? localReceiptReason(value.dispatch) ?? issue?.message}
                      local
                      unsent={!value.attempted}
                    />
                  )}
                </>
              )
            }
            action={
              canAct
                ? value.attempted
                  ? {
                      label: "Retry",
                      onClick: () => void deliver(value),
                    }
                  : { label: "Cancel", onClick: () => void store.cancelUnsent(id) }
                : undefined
            }
          />
        );
      })}
      {projectedOutcomes.map((row) => {
        const command = row.entity.value;
        const failed = command.outcome === SessionViewCommandOutcome.FAILED;
        const noop = command.outcome === SessionViewCommandOutcome.NOOP;
        return (
          <UserInputBubble
            key={row.entityId}
            sessionId={row.sessionId}
            entity={row}
            fallbackText={inputEchoes?.get(row.entityId)}
            onFallbackLoaded={onInputEchoLoaded ? () => onInputEchoLoaded(row.entityId) : undefined}
            phase={failed ? "failed" : noop ? "noop" : "confirmed"}
            progress={
              executionProgress.get(row.entityId) ?? (
                <CommandOutcome
                  stage={failed ? "failed" : noop ? "noop" : "effected"}
                  subject="input"
                  reason={command.outcomeReason}
                />
              )
            }
          />
        );
      })}
    </Stack>
  );
}

/** Locally retained controls have no place in the server timeline until their projected row
 * arrives. Keep them at the history tail, then let that row take over at its cursor. */
function LocalControlRows({
  rows,
  entities,
  commands,
  store,
  errors,
  deliver,
  localNotice,
}: {
  rows: SessionViewEntity[];
  entities: SessionViewEntity[];
  commands: LocalCommand[];
  store: LocalCommands;
  errors: ReadonlyMap<string, CommandIssue>;
  deliver: (value: LocalCommand) => Promise<void>;
  localNotice: LocalNotice;
}): JSX.Element {
  useEffect(() => {
    void store.observeCommandIds(new Set(rows.map((row) => row.entityId)));
  }, [rows, store]);
  const projectedIds = new Set([...rows, ...entities.filter(isCommandEntity)].map((row) => row.entityId));
  return (
    <Stack gap="xs">
      {commands
        .filter((value) => !projectedIds.has(value.command.commandId))
        .map((value) => {
          const notice = localNotice(value);
          if (notice?.acknowledged) return null;
          const operation = value.command.operation;
          const admitted = value.admission !== null;
          const issue = commandIssue(value, errors);
          const stage = progressStage(null, admitted, value.dispatch, issue);
          return (
            <ControlCommandBubble
              key={value.command.commandId}
              id={value.command.commandId}
              description={controlDescription(operation)}
              modelChange={operation.case === "changeModel"}
              progress={
                notice?.progress ?? (
                  <CommandOutcome
                    stage={stage}
                    subject={subject(operation.case)}
                    reason={stage === "admitted" ? undefined : (localReceiptReason(value.dispatch) ?? issue?.message)}
                    local
                    unsent={!value.attempted}
                  />
                )
              }
              action={
                !admitted &&
                !notice?.hasDispatcherReceipt &&
                value.dispatch === null && (
                  <Button
                    size="compact-xs"
                    variant="subtle"
                    onClick={() =>
                      value.attempted ? void deliver(value) : void store.cancelUnsent(value.command.commandId)
                    }
                  >
                    {value.attempted ? "Retry" : "Cancel"}
                  </Button>
                )
              }
            />
          );
        })}
    </Stack>
  );
}

function ControlCommandBubble({
  id,
  description,
  modelChange,
  progress,
  action,
  entity,
  children,
}: {
  id: string;
  description: string;
  modelChange: boolean;
  progress?: ReactNode;
  action?: ReactNode;
  entity?: SessionViewEntity;
  children?: ReactNode;
}): JSX.Element {
  return (
    <UserMessage
      rowAttributes={{ "data-command-id": id }}
      bubbleAttributes={{
        className: "agentplane-control-command-bubble transcript-inspection-owner",
        "data-model-change": modelChange ? "true" : undefined,
        onClick: entity ? revealEvidenceOnTap : undefined,
      }}
      aside={
        progress || action ? (
          <>
            {progress}
            {action}
          </>
        ) : undefined
      }
      overlay={entity && <EvidenceToggle entity={entity} />}
    >
      <VerbatimText text={description} />
      {children}
    </UserMessage>
  );
}

/** The projected control is a chronological entry, whether pending or settled. */
export function ProjectedControlCommand({
  sessionId,
  row,
  deliveryProgress,
}: {
  sessionId: string;
  row: SessionViewEntity;
  deliveryProgress?: JSX.Element | null;
}): JSX.Element | null {
  if (!isCommandEntity(row) || row.entity.value.operation === Operation.SUBMIT_INPUT) return null;
  const command = row.entity.value;
  const description =
    command.operation === Operation.CHANGE_MODEL && command.requestedValue
      ? modelChangeDescription(command.requestedValue)
      : command.operation === Operation.CHANGE_REASONING_EFFORT && command.requestedValue
        ? `Set reasoning effort to ${command.requestedValue}`
        : deliveryOperationLabel(command.operation);
  return (
    <Stack gap="xs">
      <ControlCommandBubble
        id={row.entityId}
        entity={row}
        description={description}
        modelChange={command.operation === Operation.CHANGE_MODEL}
        progress={
          deliveryProgress !== undefined ? (
            deliveryProgress
          ) : (
            <CommandOutcome
              stage={progressStage(command.outcome, true)}
              subject={subject(command.operation)}
              reason={command.outcomeReason}
            />
          )
        }
      >
        {command.inputRef && <Body reference={command.inputRef} format="text" />}
      </ControlCommandBubble>
      <EvidencePanel sessionId={sessionId} entity={row} />
    </Stack>
  );
}

function modelChangeDescription(model: string): string {
  return `Set model: ${model}`;
}

function controlDescription(operation: PendingCommand["operation"]): string {
  switch (operation.case) {
    case "changeModel":
      return modelChangeDescription(operation.value.model);
    case "changeReasoningEffort":
      return `Set reasoning effort to ${operation.value.effort}`;
    case "interruptTurn":
      return `Interrupt turn ${operation.value.turnId}`;
    case "compact":
      return "Compact conversation";
    default:
      return "Command";
  }
}

export function receiptProgress(delivery: SessionDeliveryState, item: DispatchWorksetItem): JSX.Element {
  return (
    <DispatchReceiptProgress key={noticeKey(item)} delivery={delivery} item={item} subject={subject(item.operation)} />
  );
}

const MAX_INLINE_ACTIVE = 20;

export function inlineDispatches(delivery: SessionDeliveryState): DispatchWorksetItem[] {
  const snapshot = delivery.workset.snapshot;
  if (!snapshot) return [];
  return [...snapshot.active.slice(0, MAX_INLINE_ACTIVE), ...snapshot.recentIssues].sort((a, b) => {
    const secondsA = a.updatedAt?.seconds ?? 0n;
    const secondsB = b.updatedAt?.seconds ?? 0n;
    return secondsA === secondsB ? (a.updatedAt?.nanos ?? 0) - (b.updatedAt?.nanos ?? 0) : secondsA < secondsB ? -1 : 1;
  });
}

export function selectedHistoryCommands(entities: readonly SessionViewEntity[]): Set<string> {
  return new Set(
    entities.flatMap((row) => {
      if (row.entity.case === "confirmedInput") return row.entity.value.originCommandIds;
      return row.entity.case === "command" && row.entity.value.outcome !== SessionViewCommandOutcome.UNSPECIFIED
        ? [row.entityId]
        : [];
    })
  );
}

export function OutstandingDispatchCommands({
  delivery,
  items,
  onOpenDeliveryHistory,
}: {
  delivery: SessionDeliveryState;
  items: readonly DispatchWorksetItem[];
  onOpenDeliveryHistory: () => void;
}): JSX.Element {
  const { attention, workset } = delivery;
  const visible = items.filter((item) => !isDeliveryIssue(item.state) || !attention.acknowledged(item));
  const originals = useDispatchOriginals(
    delivery.readReceipts,
    visible.map((item) => item.commandId)
  );
  const snapshot = workset.snapshot;
  const olderIssues = snapshot?.moreRecentIssuesAvailable;
  const moreCommands = snapshot && (snapshot.active.length > MAX_INLINE_ACTIVE || snapshot.moreActiveAvailable);
  const rows = visible.map((item) => {
    const id = item.commandId;
    const original = originals.commands?.get(id)?.command?.operation;
    const progress = receiptProgress(delivery, item);
    if (item.operation === Operation.SUBMIT_INPUT) {
      const issue = isDeliveryIssue(item.state) || item.state === DeliveryState.CANCELLED_IN_DISPATCHER;
      return (
        <UserInputBubble
          key={id}
          commandId={id}
          text={
            original?.case === "submitInput"
              ? original.value.text
              : originals.complete
                ? "Original input unavailable"
                : null
          }
          phase={issue ? "failed" : "pending"}
          pending={!issue}
          progress={progress}
        />
      );
    }
    return (
      <ControlCommandBubble
        key={id}
        id={id}
        description={original ? controlDescription(original) : deliveryOperationLabel(item.operation)}
        modelChange={item.operation === Operation.CHANGE_MODEL}
        progress={progress}
      />
    );
  });
  return (
    <>
      {/* Rows from a watch that is out stay, under Last seen; wrapping no rows would add an empty item to the tail. */}
      {rows.length > 0 &&
        (delivery.worksetStream ? (
          <LastSeen status={delivery.worksetStream}>
            {/* Spaced like the Stack the caller renders the rows in, whose gap variable this inherits. */}
            <div style={{ display: "flex", flexDirection: "column", gap: "var(--stack-gap)" }}>{rows}</div>
          </LastSeen>
        ) : (
          rows
        ))}
      {workset.coverageLost && (
        <Text size="xs" c="dimmed" role="status">
          Some earlier Dispatcher changes may be unavailable.
        </Text>
      )}
      {attention.error && (
        <Text size="xs" role="alert">
          {attention.error}
        </Text>
      )}
      {(olderIssues || moreCommands) && (
        <Button size="compact-xs" variant="subtle" onClick={onOpenDeliveryHistory}>
          {olderIssues ? "Older delivery issues" : "More commands in Delivery history"}
        </Button>
      )}
    </>
  );
}
