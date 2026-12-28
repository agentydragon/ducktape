import { create, fromJson, toJson, type JsonValue, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  BodyCutSchema,
  BodyField,
  CursorRangeSchema,
  SessionViewCommandOutcome,
  SessionViewFeedStatus,
  type SessionViewEntity,
  SessionViewEntitySchema,
  type SessionViewItem,
  type SessionViewPayloadReference,
} from "../../../history_service/api/history_service_pb";
import golden from "../../../history_service/internal/sessionfold/golden.json";
import { Operation } from "../../../proto/command_pb";
import { type EventSchema, ItemKind, RecoveryDisposition, TurnStatus } from "../../../proto/event_pb";
import { type EventEntry, EventEntrySchema } from "../../../proto/event_log_pb";
import { FoldContractError, ObservationNotUnderstoodError, SessionFold } from "./session_fold";

const SCENARIOS = (golden as unknown as { scenarios: { name: string; batches: { entries: JsonValue[] }[] }[] })
  .scenarios;

type Observation = NonNullable<MessageInitShape<typeof EventSchema>["observation"]>;

function observed(cursor: number, observation: Observation): EventEntry {
  return create(EventEntrySchema, { cursor: BigInt(cursor), event: { observation } });
}

function folded(...entries: EventEntry[]): SessionFold {
  const fold = new SessionFold("test-session");
  fold.add(entries);
  return fold;
}

function row(
  fold: SessionFold,
  kind: NonNullable<SessionViewEntity["entity"]["case"]>,
  entityId: string
): SessionViewEntity {
  const found = fold.rows.find((candidate) => candidate.entity.case === kind && candidate.entityId === entityId);
  if (found === undefined) throw new Error(`no ${kind} row ${entityId}`);
  return found;
}

function item(fold: SessionFold, itemId: string): SessionViewItem {
  const found = row(fold, "item", itemId).entity;
  if (found.case !== "item") throw new Error(`${itemId} is not an item`);
  return found.value;
}

function references(entity: SessionViewEntity): (SessionViewPayloadReference | undefined)[] {
  switch (entity.entity.case) {
    case "item":
      return [entity.entity.value.textRef, entity.entity.value.argumentsRef, entity.entity.value.outputRef];
    case "confirmedInput":
    case "command":
      return [entity.entity.value.inputRef];
    default:
      return [];
  }
}

// What a reader sees of a fold: every row, the bodies its references name, and its evidence.
function seen(fold: SessionFold): Map<string, JsonValue> {
  return new Map(
    fold.rows.map((entity) => {
      const bodies = references(entity).map((reference) => reference && fold.body(reference));
      return [
        `${entity.entity.case}/${entity.entityId}`,
        {
          row: toJson(SessionViewEntitySchema, entity),
          bodies: bodies.map((body) => body ?? null),
          evidence: fold.evidence(entity).map(String),
        },
      ];
    })
  );
}

describe.each(SCENARIOS)("$name", ({ batches }) => {
  const entries = batches.flatMap((batch) => batch.entries.map((raw) => fromJson(EventEntrySchema, raw)));
  const whole = folded(...entries);

  it("folds the same whether entries arrive one by one or out of order", () => {
    for (const order of [entries, [...entries].reverse()]) {
      const fold = new SessionFold("test-session");
      for (const one of order) fold.add([one]);
      expect(seen(fold)).toEqual(seen(whole));
      expect(fold.failure?.cursor).toBe(whole.failure?.cursor);
    }
  });
});

it("ignores entries it already holds", () => {
  const fold = folded(observed(1, { case: "textDelta", value: { itemId: "test-answer", text: "a" } }));
  const rows = fold.rows;
  fold.add([observed(1, { case: "textDelta", value: { itemId: "test-answer", text: "a" } })]);
  expect(fold.rows).toBe(rows);
});

it("folds again without the entries History dropped", () => {
  const completed = observed(3, {
    case: "itemCompleted",
    value: { itemId: "test-answer", outcome: { case: "text", value: "hello" } },
  });
  const fold = folded(
    observed(1, { case: "textDelta", value: { itemId: "test-answer", text: "hel" } }),
    observed(2, { case: "textDelta", value: { itemId: "test-answer", text: "lo" } }),
    completed
  );
  fold.drop([create(CursorRangeSchema, { first: 1n, last: 2n })]);
  expect(seen(fold)).toEqual(seen(folded(completed)));
});

describe("a failing entry", () => {
  const ghostNoop = observed(2, { case: "commandNoop", value: { commandId: "test-ghost", reason: "test-reason" } });
  const later = observed(3, { case: "textDelta", value: { itemId: "test-answer", text: "b" } });

  it("leaves the rows the entries before it made and fails the view state's feed", () => {
    const fold = folded(
      observed(1, { case: "textDelta", value: { itemId: "test-answer", text: "a" } }),
      ghostNoop,
      later
    );
    expect(fold.failure).toBeInstanceOf(FoldContractError);
    expect(fold.failure?.cursor).toBe(2n);
    const answer = item(fold, "test-answer");
    expect(answer.textRef && fold.body(answer.textRef)).toBe("a");
    const view = row(fold, "viewState", "current");
    expect(view.cursor).toBe(1n);
    expect(view.entity.case === "viewState" && view.entity.value.operational).toMatchObject({
      status: SessionViewFeedStatus.FAILED,
      lastVerifiedCursor: 1n,
      feedError: { cursor: 2n },
    });
  });

  it("folds once the entry it lacked arrives", () => {
    const fold = folded(ghostNoop, later);
    expect(fold.failure).toBeInstanceOf(FoldContractError);
    fold.add([
      observed(1, {
        case: "commandAdmitted",
        value: { command: { commandId: "test-ghost", operation: { case: "interruptTurn", value: {} } } },
      }),
    ]);
    expect(fold.failure).toBeNull();
    const command = row(fold, "command", "test-ghost").entity;
    expect(command.case === "command" && command.value).toMatchObject({
      outcome: SessionViewCommandOutcome.NOOP,
      outcomeCursor: 2n,
      outcomeReason: "test-reason",
    });
  });

  it("changes nothing it reached before it failed", () => {
    const fold = folded(
      observed(1, { case: "itemStarted", value: { itemId: "test-tool", kind: ItemKind.TOOL_CALL } }),
      observed(2, {
        case: "conversationReconciled",
        value: {
          items: [
            { itemId: "test-tool", disposition: RecoveryDisposition.ABSENT },
            { itemId: "test-other", disposition: 99 as RecoveryDisposition },
          ],
        },
      })
    );
    expect(fold.failure).toBeInstanceOf(ObservationNotUnderstoodError);
    expect(fold.failure?.cursor).toBe(2n);
    expect(item(fold, "test-tool").recovery).toBeUndefined();
    expect(fold.evidence(row(fold, "item", "test-tool"))).toEqual([1n]);
  });
});

// Cases of History's fold tests that its golden scenarios lack.

it("keeps an input's confirmed effect when a blocked queue later fails it", () => {
  const fold = folded(
    observed(1, {
      case: "commandAdmitted",
      value: { command: { commandId: "test-input", operation: { case: "submitInput", value: { text: "hello" } } } },
    }),
    observed(2, {
      case: "harnessUserMessageConfirmed",
      value: { harnessMessageId: "test-message", text: "hello", originCommandIds: ["test-input"], turnId: "test-turn" },
    }),
    observed(3, { case: "turnStarted", value: { turnId: "test-turn" } }),
    observed(4, { case: "turnCompleted", value: { turnId: "test-turn", status: TurnStatus.FAILED } }),
    observed(5, {
      case: "commandFailed",
      value: { commandId: "test-input", reason: "session blocked by unresolved effects" },
    })
  );
  expect(fold.failure).toBeNull();
  const command = row(fold, "command", "test-input");
  expect(command.entity.case === "command" && command.entity.value).toMatchObject({
    operation: Operation.SUBMIT_INPUT,
    outcome: SessionViewCommandOutcome.EFFECTED,
    outcomeCursor: 2n,
  });
  expect(command.entity.case === "command" && command.entity.value.outcomeReason).toBeUndefined();
  expect(fold.evidence(command)).toEqual([1n, 2n, 5n]);
});

const INPUT: Observation = {
  case: "commandAdmitted",
  value: { command: { commandId: "test-command", operation: { case: "submitInput", value: { text: "hello" } } } },
};

it.each([
  {
    name: "another failure reason",
    admission: INPUT,
    effect: observed(2, {
      case: "harnessUserMessageConfirmed",
      value: { harnessMessageId: "test-message", text: "hello", originCommandIds: ["test-command"] },
    }),
    reason: "test-reason",
  },
  {
    name: "a command that is not an input",
    admission: {
      case: "commandAdmitted",
      value: {
        command: { commandId: "test-command", operation: { case: "changeModel", value: { model: "test-model" } } },
      },
    } satisfies Observation,
    effect: observed(2, { case: "modelChanged", value: { commandId: "test-command", model: "test-model" } }),
    reason: "session blocked by unresolved effects",
  },
  {
    name: "an input that already failed",
    admission: INPUT,
    effect: observed(2, { case: "commandFailed", value: { commandId: "test-command", reason: "test-reason" } }),
    reason: "session blocked by unresolved effects",
  },
])("fails a command settled twice: $name", ({ admission, effect, reason }) => {
  const fold = folded(
    observed(1, admission),
    effect,
    observed(3, { case: "commandFailed", value: { commandId: "test-command", reason } })
  );
  expect(fold.failure).toBeInstanceOf(FoldContractError);
  expect(fold.failure?.cursor).toBe(3n);
});

it("takes the later of two revisions of an item in one reconciliation", () => {
  const revised = (reason: string) => ({
    itemId: "test-tool",
    disposition: RecoveryDisposition.REVISED,
    reason,
    replacement: { argumentsJson: '{"command":"run"}', output: "interrupted" },
  });
  const fold = folded(
    observed(1, { case: "itemStarted", value: { itemId: "test-tool", kind: ItemKind.TOOL_CALL } }),
    observed(2, { case: "conversationReconciled", value: { items: [revised("first"), revised("second")] } })
  );
  expect(fold.failure).toBeNull();
  const tool = item(fold, "test-tool");
  expect(tool.recoveryReason).toBe("second");
  expect([tool.argumentsRef, tool.outputRef].map((reference) => reference && fold.body(reference))).toEqual([
    '{"command":"run"}',
    "interrupted",
  ]);
  expect(fold.evidence(row(fold, "item", "test-tool"))).toEqual([1n, 2n]);
});

it("advances past boundary records and execution progress without a row", () => {
  const fold = folded(
    observed(1, { case: "boundaryRecord", value: { boundary: "provider", direction: "response" } }),
    observed(2, { case: "executionProgress", value: { operationId: "test-request" } }),
    observed(3, { case: "itemStarted", value: { itemId: "test-answer", kind: ItemKind.ASSISTANT_TEXT } })
  );
  expect(fold.rows.map((entity) => [entity.entity.case, entity.cursor])).toEqual([
    ["item", 3n],
    ["viewState", 3n],
  ]);
});

describe("a cut body", () => {
  const started = observed(1, { case: "itemStarted", value: { itemId: "test-answer", kind: ItemKind.ASSISTANT_TEXT } });
  const completed = (text: string) =>
    observed(2, { case: "itemCompleted", value: { itemId: "test-answer", outcome: { case: "text", value: text } } });
  const delta = (cursor: number, text: string) =>
    observed(cursor, { case: "textDelta", value: { itemId: "test-answer", text } });
  const cut = (cursor: number, keptBytes: number, fullBytes: number) =>
    create(BodyCutSchema, {
      cursor: BigInt(cursor),
      field: BodyField.TEXT,
      keptBytes: BigInt(keptBytes),
      fullBytes: BigInt(fullBytes),
    });
  const text = (fold: SessionFold) => {
    const reference = item(fold, "test-answer").textRef;
    if (reference === undefined) throw new Error("no text reference");
    return { body: fold.body(reference), cut: fold.cut(reference)?.cursor ?? null };
  };

  it("folds the part of a completion that came, until the whole entry replaces it", () => {
    const fold = new SessionFold("test-session");
    fold.add([started, completed("Test")], [cut(2, 4, 11)]);
    expect(text(fold)).toEqual({ body: "Test", cut: 2n });
    fold.add([completed("Test answer")]);
    expect(text(fold)).toEqual({ body: "Test answer", cut: null });
  });

  it("stays cut by a streamed delta until that delta comes whole", () => {
    const fold = new SessionFold("test-session");
    fold.add([started, delta(2, "Te")], [cut(2, 2, 4)]);
    fold.add([delta(3, " answer")]);
    expect(text(fold)).toEqual({ body: "Te answer", cut: 2n });
    fold.add([delta(2, "Test")]);
    expect(text(fold)).toEqual({ body: "Test answer", cut: null });
  });

  it("ignores an entry that comes no longer than the one it holds", () => {
    const fold = new SessionFold("test-session");
    fold.add([started, completed("Test")], [cut(2, 4, 11)]);
    const rows = fold.rows;
    fold.add([completed("Test")], [cut(2, 4, 11)]);
    expect(fold.rows).toBe(rows);
  });
});
