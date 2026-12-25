import { clone, create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { SessionSummarySchema } from "../../../../history_service/api/history/history_service_pb";
import { AttachedSchema, SessionSpecSchema } from "../../../../proto/session_pb";
import { maskSessionSummary } from "./session_summary_mask";

function fixtureSummary() {
  return create(SessionSummarySchema, {
    sessionId: "session-1",
    committedCursor: 17n,
    foldedThrough: 12n,
    feedError: "retained for an unmasked summary",
    attached: create(AttachedSchema, {
      lastCursor: 17n,
      activeTurnId: "turn-1",
      spec: create(SessionSpecSchema, {
        model: "test-model",
        cwd: "/workspace",
        instructions: "test instructions",
      }),
    }),
  });
}

describe("maskSessionSummary", () => {
  it("keeps every field when the mask is empty", () => {
    const source = fixtureSummary();

    const got = maskSessionSummary(source, []);

    expect(got).toEqual(source);
    expect(got).not.toBe(source);
    expect(got.attached).not.toBe(source.attached);
  });

  it("always keeps the session ID alongside selected fields", () => {
    const got = maskSessionSummary(fixtureSummary(), ["committed_cursor"]);

    expect(got.sessionId).toBe("session-1");
    expect(got.committedCursor).toBe(17n);
    expect(got.foldedThrough).toBe(0n);
    expect(got.attached).toBeUndefined();
  });

  it("keeps nested paths and requested siblings while clearing other fields", () => {
    const got = maskSessionSummary(fixtureSummary(), [
      "attached.spec.model",
      "attached.spec.cwd",
      "attached.active_turn_id",
    ]);

    expect(got.sessionId).toBe("session-1");
    expect(got.committedCursor).toBe(0n);
    expect(got.attached).toEqual(
      create(AttachedSchema, {
        activeTurnId: "turn-1",
        spec: create(SessionSpecSchema, { model: "test-model", cwd: "/workspace" }),
      })
    );
  });

  it("does not mutate the source summary when pruning nested fields", () => {
    const source = fixtureSummary();
    const before = clone(SessionSummarySchema, source);

    const got = maskSessionSummary(source, ["attached.spec.model"]);

    expect(source).toEqual(before);
    expect(got).not.toBe(source);
    expect(got.attached).not.toBe(source.attached);
  });
});
