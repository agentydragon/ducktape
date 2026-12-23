/** Decoding Electric rows into thread entities. */
import { create, fromBinary } from "@bufbuild/protobuf";
import * as z from "zod";
import { displayableError } from "../../transport/client";
import {
  ThreadCommandOutcome,
  ThreadCommandSchema,
  ThreadConfirmedInputSchema,
  ThreadEntitySchema,
  ThreadItemSchema,
  ThreadLifecycleSchema,
  ThreadPayloadField,
  ThreadViewStateSchema,
  ThreadFeedStatus,
  type ThreadPayloadReference,
  type ThreadEntity,
} from "../../../../history_service/api/history/history_service_pb";

type Decimal = string | bigint;

const PG_BIGINT_MAX = 9_223_372_036_854_775_807n;

const pgBigintString = z
  .string()
  .regex(/^\d+$/)
  .refine((value) => BigInt(value) <= PG_BIGINT_MAX, "value exceeds PostgreSQL BIGINT");

const pgBigint = z
  .bigint()
  .refine((value) => value >= 0n && value <= PG_BIGINT_MAX, "value is outside PostgreSQL BIGINT");

export function decimalBigInt(value: Decimal): bigint {
  return typeof value === "bigint" ? value : BigInt(value);
}

function assertPgBigint(value: bigint, field: string): void {
  if (value < 0n || value > PG_BIGINT_MAX) {
    throw new Error(`${field} is outside PostgreSQL BIGINT.`);
  }
}

export const decimal: z.ZodType<Decimal> = z.union([pgBigintString, pgBigint]);

export type PayloadField = ThreadPayloadReference["field"];

export const payloadFieldPaths: Partial<Record<PayloadField, string>> = {
  [ThreadPayloadField.TEXT]: "text",
  [ThreadPayloadField.ARGUMENTS]: "arguments",
  [ThreadPayloadField.OUTPUT]: "output",
  [ThreadPayloadField.CONFIRMED_INPUT]: "confirmed_input",
  [ThreadPayloadField.COMMAND_INPUT]: "command_input",
};

const entityRowSchema = z
  .object({
    threadId: z.string(),
    projectionEpoch: z.string(),
    entityKind: z.enum(["view_state", "item", "confirmed_input", "lifecycle", "command"]),
    entityId: z.string(),
    entityIndex: decimal,
    cursor: decimal,
    revisionCursor: decimal,
    pending: z.boolean(),
    state: z.unknown(),
  })
  .strict();

export class InvalidThreadEntityError extends Error {
  constructor(cause: unknown) {
    super(`Invalid Electric Thread entity: ${displayableError(cause)}`);
  }
}

// Electric transmits PostgreSQL bytea as hex. Accept a parsed byte array too.
function entityBytes(state: unknown): Uint8Array {
  if (state instanceof Uint8Array) return state;
  if (typeof state !== "string" || !/^\\x(?:[0-9a-fA-F]{2})*$/.test(state)) throw new Error("Invalid entity bytea");
  const bytes = new Uint8Array((state.length - 2) / 2);
  for (let i = 0; i < bytes.length; i++) bytes[i] = Number.parseInt(state.slice(2 + i * 2, 4 + i * 2), 16);
  return bytes;
}

/** Converts Electric's flattened storage row into History's generated canonical entity oneof. */
function decodeThreadEntity(value: unknown): ThreadEntity {
  const row = entityRowSchema.parse(value);
  const base = {
    sessionId: row.threadId,
    projectionEpoch: row.projectionEpoch,
    entityId: row.entityId,
    entityIndex: BigInt(row.entityIndex),
    cursor: BigInt(row.cursor),
    revisionCursor: BigInt(row.revisionCursor),
  };
  const entityCursor = base.cursor;
  const entityRevisionCursor = base.revisionCursor;
  if (entityRevisionCursor < entityCursor) {
    throw new Error(`Invalid revision cursor on ${row.entityKind}/${row.entityId}.`);
  }
  const stateBytes = entityBytes(row.state);
  const variant = <T extends ThreadPayloadReference | undefined>(
    reference: T,
    field: ThreadPayloadField,
    expectedOwner: string,
    requireCurrentRevision = false
  ): void => {
    if (reference === undefined) return;
    assertPgBigint(reference.ownerCursor, "payload owner cursor");
    assertPgBigint(reference.generation, "payload generation");
    assertPgBigint(reference.revisionCursor, "payload revision cursor");
    if (reference.chunkCount < 0n) throw new Error("Payload chunk count cannot be negative.");
    if (
      reference.projectionEpoch !== row.projectionEpoch ||
      reference.field !== field ||
      reference.ownerId !== expectedOwner ||
      reference.ownerCursor !== entityCursor ||
      reference.ownerCursor > reference.generation ||
      reference.generation > reference.revisionCursor ||
      reference.revisionCursor > entityRevisionCursor ||
      (requireCurrentRevision && reference.revisionCursor !== entityCursor)
    ) {
      throw new Error(`Invalid ${field} payload reference on ${row.entityKind}/${row.entityId}.`);
    }
  };
  switch (row.entityKind) {
    case "view_state": {
      if (row.pending) throw new Error(`Invalid view state row ${row.entityId}.`);
      const state = fromBinary(ThreadViewStateSchema, stateBytes);
      if (!state.controls || !state.operational) throw new Error(`Invalid view state row ${row.entityId}.`);
      if (
        ![ThreadFeedStatus.ACTIVE, ThreadFeedStatus.ENDED, ThreadFeedStatus.FAILED].includes(state.operational.status)
      ) {
        throw new Error(`Invalid feed status on view state row ${row.entityId}.`);
      }
      assertPgBigint(state.operational.lastVerifiedCursor, "last verified cursor");
      if (state.operational.feedError?.cursor !== undefined) {
        assertPgBigint(state.operational.feedError.cursor, "feed error cursor");
      }
      return create(ThreadEntitySchema, {
        ...base,
        entity: {
          case: "viewState",
          value: state,
        },
      });
    }
    case "item": {
      if (row.pending) throw new Error(`Invalid item row ${row.entityId}.`);
      const state = fromBinary(ThreadItemSchema, stateBytes);
      variant(state.textRef, ThreadPayloadField.TEXT, row.entityId);
      variant(state.argumentsRef, ThreadPayloadField.ARGUMENTS, row.entityId);
      variant(state.outputRef, ThreadPayloadField.OUTPUT, row.entityId);
      return create(ThreadEntitySchema, {
        ...base,
        entity: {
          case: "item",
          value: state,
        },
      });
    }
    case "confirmed_input": {
      if (row.pending) throw new Error(`Invalid confirmed input row ${row.entityId}.`);
      const state = fromBinary(ThreadConfirmedInputSchema, stateBytes);
      variant(
        state.inputRef,
        ThreadPayloadField.CONFIRMED_INPUT,
        state.harnessMessageId || `confirmed:${row.cursor}`,
        true
      );
      return create(ThreadEntitySchema, {
        ...base,
        entity: {
          case: "confirmedInput",
          value: state,
        },
      });
    }
    case "lifecycle": {
      if (row.pending) throw new Error(`Invalid lifecycle row ${row.entityId}.`);
      const state = fromBinary(ThreadLifecycleSchema, stateBytes);
      const observation = state.event?.observation.case;
      if (observation === undefined) {
        throw new Error(`Invalid lifecycle observation on ${row.entityId}.`);
      }
      return create(ThreadEntitySchema, {
        ...base,
        entity: {
          case: "lifecycle",
          value: state,
        },
      });
    }
    case "command": {
      const state = fromBinary(ThreadCommandSchema, stateBytes);
      if (
        ![
          ThreadCommandOutcome.PENDING,
          ThreadCommandOutcome.EFFECTED,
          ThreadCommandOutcome.FAILED,
          ThreadCommandOutcome.NOOP,
        ].includes(state.outcome)
      ) {
        throw new Error(`Invalid command outcome on row ${row.entityId}.`);
      }
      if (row.pending !== (state.outcome === ThreadCommandOutcome.PENDING)) {
        throw new Error(`Invalid command row ${row.entityId}.`);
      }
      if (state.outcomeCursor !== undefined) {
        assertPgBigint(state.outcomeCursor, "command outcome cursor");
      }
      variant(state.inputRef, ThreadPayloadField.COMMAND_INPUT, row.entityId, true);
      return create(ThreadEntitySchema, {
        ...base,
        entity: {
          case: "command",
          value: state,
        },
      });
    }
  }
}

export function parseThreadEntity(value: unknown): ThreadEntity {
  try {
    return decodeThreadEntity(value);
  } catch (error) {
    if (error instanceof InvalidThreadEntityError) throw error;
    throw new InvalidThreadEntityError(error);
  }
}
