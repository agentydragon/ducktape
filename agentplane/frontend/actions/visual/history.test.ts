import { BodyField, HistoryService, SessionViewEntityKind } from "../../../history_service/api/history_service_pb";
import { TurnStatus } from "../../../proto/event_pb";
import { presentations, rpcExample } from "./presentation_cases";

const EXAMPLE_SESSION = "81000000-0000-4000-8000-000000000001";
const methods = HistoryService.method;
// The gallery mounts no directory, so a Session is named by its short ID.
const SESSION_LABEL = "81000000";
const exampleEntity = { entityKind: SessionViewEntityKind.ITEM, entityId: "test-item" };

presentations("history", [
  rpcExample(methods.readSessionEvents, {
    arguments: { sessionId: EXAMPLE_SESSION, select: { case: "afterCursor", value: 12n }, limit: 50 },
    result: { entries: [], lastCursor: 12n },
    resultText: "Returned 0 events",
    compactCardExpands: false,
  }),
  rpcExample(methods.listSessionTurns, {
    scopedRead: true,
    compact: [`Turns of ${SESSION_LABEL}`],
    arguments: { sessionId: EXAMPLE_SESSION, limit: 20, beforeTurnId: "turn-9" },
    result: {
      turns: [
        { turnId: "turn-8", firstCursor: 40n, completedCursor: 47n, status: TurnStatus.COMPLETED },
        { turnId: "turn-7", firstCursor: 31n },
      ],
      throughCursor: 52n,
    },
    resultText: "Turn turn-8 COMPLETED",
    compactCardExpands: false,
  }),
  rpcExample(methods.getSessionSummary, {
    arguments: { sessionId: EXAMPLE_SESSION },
    result: {
      summary: { sessionId: EXAMPLE_SESSION, committedCursor: 47n, lastTurnStatus: TurnStatus.COMPLETED },
    },
    resultText: "Last turn COMPLETED",
    compactCardExpands: false,
  }),
  rpcExample(methods.readEventBodies, {
    copy: { title: "Read a completed response", description: "Read the retained body of one event." },
    scopedRead: true,
    arguments: { sessionId: EXAMPLE_SESSION, reads: [{ cursor: 47n, field: BodyField.TEXT }], maxBytes: 4096 },
    result: { bodies: [{ cursor: 47n, field: BodyField.TEXT }] },
    resultText: "Returned one body.",
    compactCardExpands: false,
  }),
  rpcExample(methods.readSessionObservations, {
    copy: { title: "Inspect the recent History window", description: "Read observations from the Session." },
    scopedRead: true,
    arguments: { sessionId: EXAMPLE_SESSION, limit: 10 },
    result: { observations: [{ cursor: 47n }] },
    resultText: "Returned one observation.",
    compactCardExpands: false,
  }),
  rpcExample(methods.batchGetSessionSummaries, {
    copy: { title: "Check the review Sessions", description: "Read summaries for the two selected Sessions." },
    scopedRead: true,
    compact: ["2 selected Sessions"],
    arguments: { sessionIds: [EXAMPLE_SESSION, "82000000-0000-4000-8000-000000000001"] },
    result: { summaries: [{ sessionId: EXAMPLE_SESSION }] },
    resultText: SESSION_LABEL,
    compactCardExpands: false,
  }),
  rpcExample(methods.findSessions, {
    copy: { title: "Find Sessions on the review worker", description: "Look up Sessions associated with that worker." },
    scopedRead: true,
    compact: ["test-env"],
    arguments: { environmentUid: "test-environment", limit: 10 },
    result: { sessions: [{ sessionId: EXAMPLE_SESSION }] },
    resultText: SESSION_LABEL,
    compactCardExpands: false,
  }),
  rpcExample(methods.readEntityEvidence, {
    copy: { title: "Inspect the response evidence", description: "Read observations for the selected item." },
    scopedRead: true,
    compact: ["item test-item"],
    arguments: { sessionId: EXAMPLE_SESSION, entity: exampleEntity, projectionEpoch: "test-epoch", limit: 10 },
    result: { observations: [{ observationCursor: 47n, hasNative: true }] },
    resultText: "Returned one observation.",
    compactCardExpands: false,
  }),
  rpcExample(methods.readNativeFrames, {
    copy: { title: "Inspect the original response frames", description: "Read native frames for the selected item." },
    scopedRead: true,
    compact: ["item test-item"],
    arguments: {
      sessionId: EXAMPLE_SESSION,
      entity: exampleEntity,
      projectionEpoch: "test-epoch",
      observationCursor: 47n,
      limit: 10,
    },
    result: { frames: [{}] },
    resultText: "Returned 1 frame.",
    compactCardExpands: false,
  }),
]);
