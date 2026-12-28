/**
 * The browser fold against the scenarios History's Go fold is held to (`golden.json`): after each
 * batch it holds the rows the Go fold has stored by then, with the same bodies and evidence, or
 * fails at the same entry with the same kind of failure. Rows are compared without what History's
 * storage assigns (projection epoch, chunk counts), and the view state without the feed status a
 * batch takes from storage.
 */
import { clone, fromJson, toJson, type JsonValue } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  SessionViewEntitySchema,
  SessionViewPayloadReferenceSchema,
  type SessionViewEntity,
  type SessionViewPayloadReference,
} from "../../../history_service/api/history_service_pb";
import golden from "../../../history_service/internal/sessionfold/golden.json";
import { EventEntrySchema } from "../../../proto/event_log_pb";
import { ObservationNotUnderstoodError, SessionFold } from "./session_fold";

interface Golden {
  session_id: string;
  scenarios: { name: string; batches: Batch[] }[];
}

interface Batch {
  entries: JsonValue[];
  // The feed status storage gave the batch's view state, when it is not the fold's own.
  operational?: JsonValue | null;
  expected?: {
    rows: JsonValue[];
    payload_writes: { base?: JsonValue | null; reference: JsonValue; text: string }[];
    evidence: { entity_cursor: number; observation_cursor: number }[];
  };
  error?: { kind: "not_understood" | "contract"; cursor: number };
}

const VECTORS = golden as unknown as Golden;

// These hold the Go fold to its batch contract, an original-source prefix with no gaps. The
// browser fold holds whatever entries were read.
const BATCH_CONTRACT = new Set(["a skipped cursor", "an entry from another source"]);

function failureOf(fold: SessionFold): Batch["error"] | null {
  const failure = fold.failure;
  if (failure === null) return null;
  return {
    kind: failure instanceof ObservationNotUnderstoodError ? "not_understood" : "contract",
    cursor: Number(failure.cursor),
  };
}

function key(entity: SessionViewEntity): string {
  return `${entity.entity.case}/${entity.entityId}`;
}

function referenceKey(reference: SessionViewPayloadReference): string {
  return JSON.stringify([
    reference.field,
    String(reference.ownerCursor),
    reference.ownerId,
    String(reference.revisionCursor),
    String(reference.generation),
  ]);
}

function references(entity: SessionViewEntity): SessionViewPayloadReference[] {
  switch (entity.entity.case) {
    case "item": {
      const { textRef, argumentsRef, outputRef } = entity.entity.value;
      return [textRef, argumentsRef, outputRef].filter((reference) => reference !== undefined);
    }
    case "confirmedInput":
    case "command":
      return entity.entity.value.inputRef === undefined ? [] : [entity.entity.value.inputRef];
    default:
      return [];
  }
}

function withoutStorage(row: SessionViewEntity, keepOperational: boolean): JsonValue {
  const entity = clone(SessionViewEntitySchema, row);
  entity.projectionEpoch = "";
  for (const reference of references(entity)) {
    reference.projectionEpoch = "";
    reference.chunkCount = 0n;
  }
  if (!keepOperational && entity.entity.case === "viewState") entity.entity.value.operational = undefined;
  return toJson(SessionViewEntitySchema, entity);
}

describe.each(VECTORS.scenarios.filter((scenario) => !BATCH_CONTRACT.has(scenario.name)))("$name", ({ batches }) => {
  it("folds as History does", () => {
    const fold = new SessionFold(VECTORS.session_id);
    const rows = new Map<string, JsonValue>();
    const bodies = new Map<string, string>();
    const evidence = new Map<bigint, Set<bigint>>();
    for (const [number, batch] of batches.entries()) {
      fold.add(batch.entries.map((entry) => fromJson(EventEntrySchema, entry)));
      expect(failureOf(fold), `batch ${number}`).toEqual(batch.error ?? null);
      // A failing batch is a scenario's last.
      if (batch.error !== undefined) return;
      const expected = batch.expected;
      if (expected === undefined) throw new Error(`batch ${number} has neither rows nor an error`);
      const ownOperational = batch.operational === undefined || batch.operational === null;
      for (const raw of expected.rows) {
        const row = fromJson(SessionViewEntitySchema, raw);
        rows.set(key(row), withoutStorage(row, ownOperational));
      }
      for (const write of expected.payload_writes) {
        const base = write.base
          ? bodies.get(referenceKey(fromJson(SessionViewPayloadReferenceSchema, write.base)))
          : "";
        bodies.set(referenceKey(fromJson(SessionViewPayloadReferenceSchema, write.reference)), base + write.text);
      }
      for (const association of expected.evidence) {
        const cursor = BigInt(association.entity_cursor);
        evidence.set(cursor, (evidence.get(cursor) ?? new Set()).add(BigInt(association.observation_cursor)));
      }

      const held = new Map(fold.rows.map((row) => [key(row), row]));
      expect(
        new Map([...held].map(([rowKey, row]) => [rowKey, withoutStorage(row, ownOperational)])),
        `batch ${number} rows`
      ).toEqual(rows);
      for (const row of held.values()) {
        for (const reference of references(row)) {
          expect(fold.body(reference), `batch ${number} ${key(row)} body`).toBe(bodies.get(referenceKey(reference)));
        }
        if (row.entity.case === "viewState") continue;
        expect(fold.evidence(row), `batch ${number} ${key(row)} evidence`).toEqual([
          ...(evidence.get(row.cursor) ?? []),
        ]);
      }
    }
  });
});
