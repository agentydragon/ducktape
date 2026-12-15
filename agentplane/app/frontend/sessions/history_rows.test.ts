import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { EventSchema, ItemKind, TurnStatus } from "../../../proto/event_pb";
import { historyRows, rowKey, summarizeLifecycleGroup, summarizeRun, setupPreview } from "./history_rows";
import { testEntity, testItem } from "./testing/entity";
import type { ThreadEntity } from "../../../history_service/api/history/history_service_pb";

/** A lifecycle entity carrying a real, parseable `Event`: grouping a lifecycle observation depends
 * on what it says, not just its kind. */
function lifecycleItem(cursor: number, value: MessageInitShape<typeof EventSchema>["observation"]): ThreadEntity {
  return testEntity(cursor, { case: "lifecycle", value: { event: create(EventSchema, { observation: value }) } });
}

const TURN_STARTED = (turnId: string) => lifecycleItem(1, { case: "turnStarted", value: { turnId } });
const HARNESS_STARTED = (cursor: number) => lifecycleItem(cursor, { case: "harnessStarted", value: {} });
const TURN_COMPLETED = (cursor: number, status: TurnStatus = TurnStatus.COMPLETED) =>
  lifecycleItem(cursor, { case: "turnCompleted", value: { status } });
const HARNESS_LOST = (cursor: number) => lifecycleItem(cursor, { case: "harnessLost", value: {} });

describe("historyRows", () => {
  it("runs consecutive tool calls and reasoning together, leaving other entities standing alone", () => {
    const segments = [
      testItem(1, ItemKind.TOOL_CALL),
      testItem(2, ItemKind.REASONING),
      testItem(3, ItemKind.REASONING),
      testItem(4, ItemKind.TOOL_CALL),
      testItem(5, ItemKind.ASSISTANT_TEXT),
      testItem(6, ItemKind.REASONING),
    ];
    expect(historyRows(segments)).toEqual([
      {
        kind: "run",
        entities: segments.slice(0, 4),
        contents: [
          { kind: "item", entity: segments[0] },
          { kind: "reasoning_group", entities: segments.slice(1, 3) },
          { kind: "item", entity: segments[3] },
        ],
      },
      { kind: "entity", entities: [segments[4]] },
      { kind: "run", entities: [segments[5]], contents: [{ kind: "reasoning_group", entities: [segments[5]] }] },
    ]);
  });

  it("ends a run at confirmed input and at a mundane lifecycle observation", () => {
    const segments = [
      testItem(1, ItemKind.TOOL_CALL),
      TURN_COMPLETED(2),
      testItem(3, ItemKind.TOOL_CALL),
      testEntity(4, { case: "confirmedInput", value: { harnessMessageId: "test-input", originCommandIds: [] } }),
      testItem(5, ItemKind.TOOL_CALL),
    ];
    expect(historyRows(segments).map((row) => row.kind)).toEqual(["run", "lifecycle_group", "run", "entity", "run"]);
  });

  it("keeps a run's key while later steps stream into it", () => {
    const segments = [
      testItem(1, ItemKind.ASSISTANT_TEXT),
      testItem(2, ItemKind.REASONING),
      testItem(3, ItemKind.TOOL_CALL),
    ];
    const keys = (count: number) => historyRows(segments.slice(0, count)).map(rowKey);
    expect(keys(3)).toEqual(keys(2));
  });

  it("groups consecutive mundane lifecycle observations", () => {
    const segments = [TURN_STARTED("t1"), HARNESS_STARTED(2), TURN_COMPLETED(3)];
    expect(historyRows(segments)).toEqual([{ kind: "lifecycle_group", entities: segments }]);
  });

  it("keeps a prominent lifecycle observation standing alone, breaking a group around it", () => {
    const segments = [TURN_STARTED("t1"), HARNESS_LOST(2), HARNESS_STARTED(3)];
    expect(historyRows(segments).map((row) => ({ kind: row.kind, count: row.entities.length }))).toEqual([
      { kind: "lifecycle_group", count: 1 },
      { kind: "entity", count: 1 },
      { kind: "lifecycle_group", count: 1 },
    ]);
  });

  it("does not group a turn's failed completion, which carries its own diagnostic", () => {
    const segments = [HARNESS_STARTED(1), TURN_COMPLETED(2, TurnStatus.FAILED)];
    expect(historyRows(segments).map((row) => row.kind)).toEqual(["lifecycle_group", "entity"]);
  });

  it("folds setup output into one readable row while retaining every event", () => {
    const segments = [
      lifecycleItem(1, { case: "setupStarted", value: {} }),
      lifecycleItem(2, {
        case: "setupOutput",
        value: { stream: { case: "stdout", value: new Uint8Array([111, 107]) } },
      }),
      lifecycleItem(3, { case: "setupFinished", value: { exitCode: 7 } }),
      HARNESS_STARTED(4),
    ];
    expect(historyRows(segments).map((row) => row.kind)).toEqual(["setup", "lifecycle_group"]);
    expect(historyRows(segments)[0]?.entities).toEqual(segments.slice(0, 3));
    expect(setupPreview(segments.slice(0, 2))).toEqual({ summary: "Thread setup running", lines: ["ok"] });
    expect(setupPreview(segments.slice(0, 3))).toEqual({ summary: "Thread setup failed (exit 7)", lines: ["ok"] });
  });
});

describe("setupPreview", () => {
  const started = lifecycleItem(1, { case: "setupStarted", value: {} });
  const output = (cursor: number, channel: "stdout" | "stderr", bytes: Uint8Array) =>
    lifecycleItem(cursor, {
      case: "setupOutput",
      value: { stream: { case: channel, value: bytes } },
    });
  const bytes = (text: string) => new TextEncoder().encode(text);

  it("overwrites carriage-return progress across chunks, preserves other steps and replays deterministically", () => {
    const partial = [
      started,
      output(2, "stderr", bytes("Cloning into repo...\r\nUpdating files: 10%\r")),
      output(3, "stdout", bytes("Preparing workspace\n")),
      output(4, "stderr", bytes("Updating files: 90%\rUpdating files: 100%\n")),
    ];
    expect(setupPreview(partial.slice(0, 2)).lines).toEqual(["Cloning into repo...", "Updating files: 10%"]);
    expect(setupPreview(partial).lines).toEqual([
      "Cloning into repo...",
      "Preparing workspace",
      "Updating files: 100%",
    ]);
    const finished = [...partial, lifecycleItem(5, { case: "setupFinished", value: { exitCode: 7 } })];
    expect(setupPreview(finished)).toEqual({
      summary: "Thread setup failed (exit 7)",
      lines: setupPreview(partial).lines,
    });
    expect(historyRows(finished)[0]?.entities).toEqual(finished); // Raw evidence remains available on expansion.
  });

  it("keeps stdout and stderr UTF-8 decoders independent across event boundaries", () => {
    const euro = bytes("€");
    const partial = [
      started,
      output(2, "stderr", euro.slice(0, 1)),
      output(3, "stdout", bytes("Ready\n")),
      output(4, "stderr", euro.slice(1)),
    ];
    expect(setupPreview(partial).lines).toEqual(["Ready", "€"]);
    expect(setupPreview([...partial, lifecycleItem(5, { case: "setupInterrupted", value: {} })])).toEqual({
      summary: "Thread setup interrupted",
      lines: ["Ready", "€"],
    });
  });
});

describe("summarizeRun", () => {
  it("counts tool calls and reasoning steps separately", () => {
    const tool = testItem(1, ItemKind.TOOL_CALL);
    const reasoning = testItem(2, ItemKind.REASONING);
    expect(summarizeRun([tool, tool, reasoning])).toBe("2 tool calls, 1 reasoning step");
    expect(summarizeRun([tool])).toBe("1 tool call");
    expect(summarizeRun([reasoning, reasoning])).toBe("2 reasoning steps");
  });
});

describe("summarizeLifecycleGroup", () => {
  it("comma-joins each entity's own label in order", () => {
    const segments = [TURN_STARTED("t1"), HARNESS_STARTED(2), TURN_COMPLETED(3)];
    expect(summarizeLifecycleGroup(segments)).toBe("Turn started, Harness started, Turn completed");
  });
});
