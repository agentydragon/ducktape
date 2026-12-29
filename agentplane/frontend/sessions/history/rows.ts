/**
 * The Session history's rows. Consecutive tool calls and reasoning steps fold into one run; adjacent
 * reasoning steps inside a run also stay together as a nested group. Consecutive mundane lifecycle
 * observations (turn started, harness started, an ordinary turn completion, ...) fold into one
 * group, so neither a long chain of intermediate steps nor routine housekeeping buries the entities
 * around it. Any other entity (an assistant's answer, confirmed input, a lifecycle observation worth
 * its own line) stands alone and ends whichever it interrupts.
 */
import { ItemKind, TurnStatus, type Event } from "../../../proto/event_pb";
import type { SessionViewEntity } from "../../../history_service/api/history_service_pb";

/** A row is identified by its first entity: its key and reading anchor stay put while later steps
 * stream into a run or group. */
export type HistoryRow =
  | { kind: "entity"; entities: [SessionViewEntity] }
  | { kind: "run"; entities: [SessionViewEntity, ...SessionViewEntity[]]; contents: RunContent[] }
  | { kind: "setup"; entities: [SessionViewEntity, ...SessionViewEntity[]] }
  | { kind: "lifecycle_group"; entities: [SessionViewEntity, ...SessionViewEntity[]] };

/** Ordered content of a run: ordinary tool items and consecutive reasoning items kept together. */
export type RunContent =
  | { kind: "item"; entity: SessionViewEntity }
  | { kind: "reasoning_group"; entities: [SessionViewEntity, ...SessionViewEntity[]] };

function setupObservation(entity: SessionViewEntity) {
  if (entity.entity.case !== "lifecycle") return undefined;
  const observation = entity.entity.value.event?.observation;
  switch (observation?.case) {
    case "setupStarted":
    case "setupOutput":
    case "setupFinished":
    case "setupInterrupted":
      return observation;
    default:
      return undefined;
  }
}

/** Summarize setup while decoding its recent lines. Expansion retains the original events. */
export function setupPreview(entities: readonly SessionViewEntity[]): { summary: string; lines: string[] } {
  const recent: { text: string; order: number }[] = [];
  const streams = {
    stdout: { decoder: new TextDecoder(), line: "", pendingReturn: false, order: 0 },
    stderr: { decoder: new TextDecoder(), line: "", pendingReturn: false, order: 0 },
  };
  let order = 0;
  const complete = (stream: (typeof streams)["stdout"]) => {
    const text = stream.line.trim();
    if (text) {
      recent.push({ text, order: ++order });
      if (recent.length > 3) recent.shift();
    }
    stream.line = "";
  };
  const write = (stream: (typeof streams)["stdout"], text: string) => {
    for (const char of text) {
      if (stream.pendingReturn) {
        stream.pendingReturn = false;
        if (char === "\n") {
          complete(stream); // CRLF is one newline; a bare CR overwrites the current line.
          continue;
        }
        stream.line = "";
      }
      if (char === "\r") stream.pendingReturn = true;
      else if (char === "\n") complete(stream);
      else {
        stream.line += char;
        stream.line = stream.line.slice(-240); // Bound the preview, never the retained output.
        stream.order = ++order;
      }
    }
  };
  let outcome: string | undefined;
  for (const entity of entities) {
    const observation = setupObservation(entity);
    if (!observation) continue;
    if (observation.case === "setupOutput") {
      const { case: channel, value } = observation.value.stream;
      if (channel === "stdout" || channel === "stderr") {
        write(streams[channel], streams[channel].decoder.decode(value, { stream: true }));
      }
    } else if (observation.case === "setupFinished") {
      const { exitCode } = observation.value;
      outcome = exitCode === 0 ? "Session setup complete" : `Session setup failed (exit ${exitCode})`;
    } else if (observation.case === "setupInterrupted") {
      outcome = "Session setup interrupted";
    }
  }
  if (outcome !== undefined) for (const stream of Object.values(streams)) write(stream, stream.decoder.decode());
  const lines = [
    ...recent,
    ...Object.values(streams)
      .filter((stream) => stream.line.trim())
      .map((stream) => ({ text: stream.line.trim(), order: stream.order })),
  ]
    .sort((a, b) => a.order - b.order)
    .slice(-3)
    .map(({ text }) => text);
  return { summary: outcome ?? "Session setup running", lines };
}

function itemKind(entity: SessionViewEntity): ItemKind | null {
  return entity.entity.case === "item" ? entity.entity.value.kind : null;
}

function runStep(entity: SessionViewEntity): boolean {
  const kind = itemKind(entity);
  return kind === ItemKind.TOOL_CALL || kind === ItemKind.REASONING;
}

function appendRunContent(contents: RunContent[], entity: SessionViewEntity): void {
  if (itemKind(entity) !== ItemKind.REASONING) {
    contents.push({ kind: "item", entity });
    return;
  }
  const last = contents.at(-1);
  if (last?.kind === "reasoning_group") last.entities.push(entity);
  else contents.push({ kind: "reasoning_group", entities: [entity] });
}

// An interrupt is usually the operator's own doing, so an interrupted turn reads as ordinary. What is
// prominent here is also what marks an idle Session as `turn_error` (turnErrorLabel).
const TURN_OUTCOMES: Record<TurnStatus, { label: string; prominent: boolean }> = {
  [TurnStatus.UNSPECIFIED]: { label: "Turn ended without a status", prominent: true },
  [TurnStatus.COMPLETED]: { label: "Turn completed", prominent: false },
  [TurnStatus.INTERRUPTED]: { label: "Turn interrupted", prominent: false },
  [TurnStatus.FAILED]: { label: "Turn failed", prominent: true },
  [TurnStatus.PROCESS_LOST]: { label: "Turn lost", prominent: true },
};

/** How a turn ended, as the Session view words it; `undefined` for a status this build does not know. */
export function turnOutcomeLabel(status: TurnStatus): string | undefined {
  return TURN_OUTCOMES[status]?.label;
}

export type TurnErrorLabel = { kind: "error"; label: string } | { kind: "ordinary" } | { kind: "unrecognised" };

/** Whether a generated TurnStatus is prominent or ordinary; unknown numeric values remain unrecognised. */
export function turnErrorLabel(status: TurnStatus): TurnErrorLabel {
  const outcome = TURN_OUTCOMES[status];
  if (!outcome) return { kind: "unrecognised" };
  return outcome.prominent ? { kind: "error", label: outcome.label } : { kind: "ordinary" };
}

export interface LifecyclePresentation {
  label: string;
  /** A prominent observation is an alert on its own row; any other reads as dimmed text and groups
   * with its mundane neighbors. */
  prominent: boolean;
  diagnostic: string | null;
}

export function lifecyclePresentation(event: Event): LifecyclePresentation {
  const parsed = event.observation;
  switch (parsed.case) {
    case "turnStarted":
      return { label: "Turn started", prominent: false, diagnostic: null };
    case "turnCompleted": {
      const { status, error } = parsed.value;
      const diagnostic = error || (status === TurnStatus.FAILED ? "The harness reported no error details." : null);
      return { ...TURN_OUTCOMES[status], diagnostic };
    }
    case "modelChanged":
      return { label: `Model changed to ${parsed.value.model}`, prominent: false, diagnostic: null };
    case "reasoningEffortChanged":
      return { label: `Reasoning effort changed to ${parsed.value.effort}`, prominent: false, diagnostic: null };
    case "harnessStarted":
      return { label: "Harness started", prominent: false, diagnostic: null };
    case "harnessExited":
      return {
        label: parsed.value.exitCode ? `Harness exited with code ${parsed.value.exitCode}` : "Harness exited",
        prominent: false,
        diagnostic: null,
      };
    case "harnessLost":
      return { label: "Harness lost", prominent: true, diagnostic: null };
    case "harnessLaunchFailed":
      return { label: "Harness launch failed", prominent: true, diagnostic: parsed.value.reason };
    case "setupStarted":
      return { label: "Setup started", prominent: false, diagnostic: null };
    case "setupOutput": {
      const stream = parsed.value.stream;
      return {
        label: stream.case === "stderr" ? "Setup stderr" : "Setup stdout",
        prominent: false,
        diagnostic: stream.value ? new TextDecoder().decode(stream.value) : null,
      };
    }
    case "setupFinished":
      return {
        label: parsed.value.exitCode === 0 ? "Setup completed" : `Setup failed (exit ${parsed.value.exitCode})`,
        prominent: parsed.value.exitCode !== 0,
        diagnostic: null,
      };
    case "setupInterrupted":
      return { label: "Setup interrupted", prominent: true, diagnostic: null };
    default:
      return {
        label: (parsed.case ?? "Unknown lifecycle event").replace(/[A-Z]/g, (letter) => ` ${letter.toLowerCase()}`),
        prominent: false,
        diagnostic: null,
      };
  }
}

/** A lifecycle entity plain enough to fold into a group: no alert to show and nothing beyond its
 * one-line label. */
function groupableLifecycle(entity: SessionViewEntity): boolean {
  if (entity.entity.case !== "lifecycle" || !entity.entity.value.event) return false;
  const { prominent, diagnostic } = lifecyclePresentation(entity.entity.value.event);
  return !prominent && diagnostic === null;
}

/** `segments` in cursor order. */
export function historyRows(segments: readonly SessionViewEntity[]): HistoryRow[] {
  const rows: HistoryRow[] = [];
  for (const entity of segments) {
    const last = rows.at(-1);
    if (setupObservation(entity)) {
      if (last?.kind === "setup") last.entities.push(entity);
      else rows.push({ kind: "setup", entities: [entity] });
    } else if (runStep(entity)) {
      if (last?.kind === "run") {
        last.entities.push(entity);
        appendRunContent(last.contents, entity);
      } else {
        const contents: RunContent[] = [];
        appendRunContent(contents, entity);
        rows.push({ kind: "run", entities: [entity], contents });
      }
    } else if (groupableLifecycle(entity)) {
      if (last?.kind === "lifecycle_group") last.entities.push(entity);
      else rows.push({ kind: "lifecycle_group", entities: [entity] });
    } else {
      rows.push({ kind: "entity", entities: [entity] });
    }
  }
  return rows;
}

/** The key of the row an entity starts. */
export function entityRowKey(entity: SessionViewEntity): string {
  return `${entity.entity.case}:${entity.entityId}`;
}

export function rowKey(row: HistoryRow): string {
  return entityRowKey(row.entities[0]);
}

/** "12 tool calls, 3 reasoning steps": each kind counted separately, so a mixed run reads at a
 * glance without claiming a false total. */
export function summarizeRun(entities: readonly SessionViewEntity[]): string {
  const toolCalls = entities.filter((entity) => itemKind(entity) === ItemKind.TOOL_CALL).length;
  const reasoning = entities.filter((entity) => itemKind(entity) === ItemKind.REASONING).length;
  const parts: string[] = [];
  if (toolCalls > 0) parts.push(`${toolCalls} tool call${toolCalls === 1 ? "" : "s"}`);
  if (reasoning > 0) parts.push(`${reasoning} reasoning step${reasoning === 1 ? "" : "s"}`);
  return parts.join(", ");
}

/** "Turn started, Harness started, Turn completed": each grouped entity's own label, comma-joined
 * in the order they happened. */
export function summarizeLifecycleGroup(entities: readonly SessionViewEntity[]): string {
  return entities
    .map((entity) =>
      entity.entity.case === "lifecycle" && entity.entity.value.event
        ? lifecyclePresentation(entity.entity.value.event).label
        : ""
    )
    .join(", ");
}
