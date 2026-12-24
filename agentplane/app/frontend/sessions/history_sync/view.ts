/** What a thread view asks History for: the kinds the fold reads, and the budgets for bodies. */
import { clone, create, type MessageInitShape } from "@bufbuild/protobuf";

import {
  BodyField,
  EventKind,
  ViewFilterSchema,
  type FollowedItemSchema,
  type ViewFilter,
} from "../../../../history_service/api/history/history_service_pb";
import { EventEntrySchema, type EventEntry } from "../../../../proto/event_log_pb";
import { ItemKind } from "../../../../proto/event_pb";

/** Every kind the fold reads. It ignores native frames, stderr, checkpoints, reopenings, boundary
 * records and execution progress, so a view leaves them out. */
export const VIEW_KINDS: readonly EventKind[] = [
  EventKind.HARNESS_STARTED,
  EventKind.HARNESS_EXITED,
  EventKind.HARNESS_LOST,
  EventKind.COMMAND_ADMITTED,
  EventKind.COMMAND_FAILED,
  EventKind.COMMAND_NOOP,
  EventKind.HARNESS_USER_MESSAGE_CONFIRMED,
  EventKind.TURN_STARTED,
  EventKind.TURN_COMPLETED,
  EventKind.ITEM_STARTED,
  EventKind.TEXT_DELTA,
  EventKind.TOOL_ARGUMENTS_DELTA,
  EventKind.TOOL_ARGUMENTS,
  EventKind.TOOL_OUTPUT_DELTA,
  EventKind.ITEM_COMPLETED,
  EventKind.MODEL_CHANGED,
  EventKind.CONVERSATION_RECONCILED,
  EventKind.REASONING_EFFORT_CHANGED,
  EventKind.SETUP_STARTED,
  EventKind.SETUP_OUTPUT,
  EventKind.SETUP_FINISHED,
  EventKind.SETUP_INTERRUPTED,
  EventKind.HARNESS_LAUNCH_FAILED,
];

const KIB = 1024;

// The first budget matching a body applies. A folded row shows reasoning by its first line and a
// tool call by its arguments; a tool's output shows only once opened, so only its size comes.
const BUDGETS = [
  { field: BodyField.TEXT, itemKinds: [ItemKind.REASONING], maxBytes: 512, prefixBytes: 512 },
  { field: BodyField.TEXT, maxBytes: 64 * KIB, prefixBytes: 64 * KIB },
  { field: BodyField.TOOL_ARGUMENTS, maxBytes: 2 * KIB, prefixBytes: 2 * KIB },
  { field: BodyField.TOOL_OUTPUT, maxBytes: 0, prefixBytes: 0 },
  { field: BodyField.INPUT, maxBytes: 16 * KIB, prefixBytes: 16 * KIB },
];

/** The view filter of every read, following `followItems` whole. */
export function viewFilter(followItems: readonly MessageInitShape<typeof FollowedItemSchema>[] = []): ViewFilter {
  return create(ViewFilterSchema, {
    skipSupersededDeltas: true,
    bodies: BUDGETS,
    followItems: [...followItems],
    windowContext: true,
  });
}

/** The item an entry belongs to, if it is one of an item's entries. */
export function itemOf(entry: EventEntry): string | null {
  const observation = entry.event?.observation;
  switch (observation?.case) {
    case "itemStarted":
    case "textDelta":
    case "toolArgumentsDelta":
    case "toolOutputDelta":
    case "toolArguments":
    case "itemCompleted":
      return observation.value.itemId;
    default:
      return null;
  }
}

/** Whether an entry streams part of an item's body. */
export function isDelta(entry: EventEntry): boolean {
  const kind = entry.event?.observation.case;
  return kind === "textDelta" || kind === "toolArgumentsDelta" || kind === "toolOutputDelta";
}

/** The text of an entry's body of `field`; null if it has none. */
export function bodyText(entry: EventEntry, field: BodyField): string | null {
  return bodyAccess(entry, field)?.text ?? null;
}

/** A copy of `entry` whose body of `field` is `text`. */
export function withBodyText(entry: EventEntry, field: BodyField, text: string): EventEntry {
  const copy = clone(EventEntrySchema, entry);
  const access = bodyAccess(copy, field);
  if (access === null) throw new Error(`entry ${entry.cursor} has no ${BodyField[field]} body`);
  access.set(text);
  return copy;
}

function bodyAccess(entry: EventEntry, field: BodyField): { text: string; set: (text: string) => void } | null {
  const observation = entry.event?.observation;
  switch (observation?.case) {
    case "textDelta": {
      const value = observation.value;
      return field === BodyField.TEXT ? { text: value.text, set: (text) => (value.text = text) } : null;
    }
    case "toolArgumentsDelta": {
      const value = observation.value;
      return field === BodyField.TOOL_ARGUMENTS
        ? { text: value.partialJson, set: (text) => (value.partialJson = text) }
        : null;
    }
    case "toolOutputDelta": {
      const value = observation.value;
      return field === BodyField.TOOL_OUTPUT ? { text: value.text, set: (text) => (value.text = text) } : null;
    }
    case "toolArguments": {
      const value = observation.value;
      return field === BodyField.TOOL_ARGUMENTS
        ? { text: value.argumentsJson, set: (text) => (value.argumentsJson = text) }
        : null;
    }
    case "itemCompleted": {
      const completed = observation.value;
      const outcome = completed.outcome;
      if (outcome.case === "text" && field === BodyField.TEXT)
        return { text: outcome.value, set: (text) => (completed.outcome = { case: "text", value: text }) };
      if (outcome.case === "tool" && field === BodyField.TOOL_OUTPUT) {
        const tool = outcome.value;
        return { text: tool.output, set: (text) => (tool.output = text) };
      }
      return null;
    }
    case "commandAdmitted": {
      const operation = observation.value.command?.operation;
      if (operation?.case !== "submitInput" || field !== BodyField.INPUT) return null;
      const input = operation.value;
      return { text: input.text, set: (text) => (input.text = text) };
    }
    case "harnessUserMessageConfirmed": {
      const value = observation.value;
      return field === BodyField.INPUT ? { text: value.text, set: (text) => (value.text = text) } : null;
    }
    default:
      return null;
  }
}

const encoder = new TextEncoder();

/** The UTF-8 size of `text`, as History counts body bytes. */
export function utf8Bytes(text: string): number {
  return encoder.encode(text).length;
}
