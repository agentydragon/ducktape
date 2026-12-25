import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  SessionSchema,
  SessionStatus_Admission,
} from "../../../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { HarnessAttachment_State } from "../../../harness_host/harness_host_pb";
import { TurnStatus } from "../../../proto/event_pb";
import { HarnessState, SetupState } from "../../../proto/session_pb";
import { observedHostedSession, threadView, type ObservedHostedSessionInit } from "./testing/state";
import { threadDisplayStatus, archiveBlockReason, observedSession, threadStatusFromSnapshot } from "./thread_status";

const ID = "10000000-0000-4000-8000-000000000001";
type Activity = NonNullable<NonNullable<MessageInitShape<typeof SessionSchema>["status"]>["activity"]>;

const thread = (activity: Activity) =>
  threadView({ metadata: { threadId: ID }, session: { sessionId: ID, status: { activity } } });

const hosted = (init: ObservedHostedSessionInit = {}) =>
  threadView({ metadata: { threadId: ID }, session: observedHostedSession(ID, init) });

describe("Dispatcher activity owns current Thread status", () => {
  it.each([
    [hosted({ activeTurnId: "turn" }), "running"],
    [hosted({ pendingCommands: 2 }), "pending"],
    [hosted({ setup: SetupState.RUNNING }), "setting_up"],
    [hosted({ setup: SetupState.FAILED }), "failed"],
    [hosted({ setup: SetupState.INTERRUPTED }), "failed"],
    [hosted({ harnessState: HarnessAttachment_State.STARTING }), "pending"],
    [hosted({ harnessState: HarnessAttachment_State.DETACHED }), "stopped"],
    [hosted({ harnessState: HarnessAttachment_State.DETACHED, failureCursor: 15n }), "failed"],
    [hosted(), "idle"],
    [thread({ kind: { case: "unknown", value: { reason: 1 } } }), "unknown"],
    [thread({ kind: { case: "unknown", value: { reason: 2 } } }), "unknown"],
    [thread({ kind: { case: "environmentDown", value: { cause: 1 } } }), "suspended"],
    [thread({ kind: { case: "environmentDown", value: { cause: 2 } } }), "environment_down"],
    [thread({ kind: { case: "environmentDown", value: {} } }), "unknown"],
    [hosted({ setup: SetupState.UNSPECIFIED }), "unknown"],
    [hosted({ harnessState: HarnessAttachment_State.UNSPECIFIED }), "unknown"],
    [thread({}), "unknown"],
  ])("maps the authoritative observation to %s", (value, kind) => {
    // History can lag independently and claim the opposite of the host's observation.
    value.summary.attached!.activeTurnId = "old-turn";
    value.summary.attached!.harnessState = HarnessState.STOPPED;
    value.summary.attached!.setupState = SetupState.RUNNING;
    expect(threadStatusFromSnapshot(value, true).kind).toBe(kind);
  });

  it("forgets a live mark immediately when the Dispatcher watch drops", () => {
    const value = hosted({ activeTurnId: "turn" });
    expect(threadStatusFromSnapshot(value, true).kind).toBe("running");
    expect(threadStatusFromSnapshot(value, false)).toMatchObject({ kind: "unknown", tabLabel: "Unknown" });
    expect(threadDisplayStatus(value, false)).toMatchObject({ kind: "running", stale: true });
    expect(threadDisplayStatus(undefined, false).kind).toBe("unobserved");
    expect(observedSession(value, false)).toBeUndefined();
    expect(archiveBlockReason(hosted(), false)).toContain("activity to be known");
  });

  it("shows closed admission alongside live activity and forgets it on a stale watch", () => {
    const value = hosted({ activeTurnId: "turn" });
    value.session!.status!.admission = SessionStatus_Admission.CLOSED;
    expect(threadStatusFromSnapshot(value, true)).toMatchObject({
      kind: "running",
      closed: true,
      label: "Session closed · Turn running",
    });
    expect(threadStatusFromSnapshot(value, false)).toMatchObject({ kind: "unknown" });
    expect(threadStatusFromSnapshot(value, false).closed).toBeUndefined();
  });

  it("does not accept another Session or host's observation", () => {
    const value = hosted();
    value.session!.status!.activity!.kind = {
      case: "observed",
      value: {
        ...observedSession(value, true)!,
        sessionId: "other-session",
      },
    };
    expect(threadStatusFromSnapshot(value, true).kind).toBe("unknown");
    const mismatch = hosted();
    mismatch.session!.placement = create(SessionSchema, {
      placement: { kind: { case: "centralSamplerV1", value: {} } },
    }).placement;
    expect(threadStatusFromSnapshot(mismatch, true).kind).toBe("unknown");
  });

  it("shows archive only while Dispatcher state is current", () => {
    const value = hosted();
    value.metadata.archived = true;
    expect(threadStatusFromSnapshot(value, true).kind).toBe("archived");
    expect(threadStatusFromSnapshot(value, false).kind).toBe("unknown");
  });

  it.each([TurnStatus.FAILED, TurnStatus.PROCESS_LOST])(
    "shows the retained turn outcome only for a currently idle Session",
    (lastTurnStatus) => {
      const idle = hosted();
      idle.summary.lastTurnStatus = lastTurnStatus;
      expect(threadStatusFromSnapshot(idle, true).kind).toBe("turn_error");
      const dormant = hosted({ harnessState: HarnessAttachment_State.DETACHED });
      dormant.summary.lastTurnStatus = lastTurnStatus;
      expect(threadStatusFromSnapshot(dormant, true).kind).toBe("stopped");
    }
  );

  it("shows retry timing only for fresh provider activity", () => {
    const value = hosted();
    value.session!.placement = create(SessionSchema, {
      placement: { kind: { case: "centralSamplerV1", value: {} } },
    }).placement;
    value.session!.status!.activity = create(SessionSchema, {
      status: {
        activity: {
          kind: {
            case: "observed",
            value: {
              sessionId: ID,
              host: {
                case: "centralSamplerV1",
                value: {
                  setup: SetupState.NOT_REQUIRED,
                  providerRetry: { failedAttempt: 2, notBefore: { seconds: 3600n }, reason: "overloaded" },
                },
              },
            },
          },
        },
      },
    }).status!.activity;
    expect(threadStatusFromSnapshot(value, true)).toMatchObject({
      kind: "running",
      label: "Provider attempt 2 failed · retry from 01:00:00 UTC · overloaded",
    });
    expect(threadStatusFromSnapshot(value, false).kind).toBe("unknown");
  });

  it("shows central blocked activity independently of its executor Sandbox", () => {
    const value = hosted();
    value.session!.placement = create(SessionSchema, {
      placement: { kind: { case: "centralSamplerV1", value: {} } },
    }).placement;
    value.session!.status!.activity = create(SessionSchema, {
      status: {
        activity: {
          kind: {
            case: "observed",
            value: {
              sessionId: ID,
              host: {
                case: "centralSamplerV1",
                value: {
                  setup: SetupState.NOT_REQUIRED,
                  blocked: { detail: "Effects unconfirmed", cause: { case: "unconfirmedEffects", value: {} } },
                },
              },
            },
          },
        },
      },
    }).status!.activity;
    expect(threadStatusFromSnapshot(value, true)).toMatchObject({
      kind: "blocked",
      label: "Session blocked · Effects unconfirmed",
    });
  });
});

it.each([
  [hosted({ activeTurnId: "turn" }), "active turn"],
  [hosted({ pendingCommands: 1 }), "pending commands"],
  [hosted({ setup: SetupState.RUNNING }), "setup"],
  [hosted({ harnessState: HarnessAttachment_State.STARTING }), "harness to start"],
  [thread({ kind: { case: "unknown", value: {} } }), "activity to be known"],
])("blocks archiving for authoritative unfinished work", (value, reason) => {
  expect(archiveBlockReason(value, true)).toContain(reason);
});

it.each([
  hosted(),
  hosted({ harnessState: HarnessAttachment_State.DETACHED }),
  thread({ kind: { case: "environmentDown", value: { cause: 1 } } }),
])("allows archiving confirmed idle, dormant or down Sessions", (value) => {
  value.summary.attached!.activeTurnId = "stale-history-turn";
  expect(archiveBlockReason(value, true)).toBeNull();
});

it("presents a historical record as read only without requiring a current Dispatcher watch", () => {
  const historical = threadView({
    metadata: { threadId: ID },
    summary: { environment: undefined },
    historical: true,
    session: undefined,
  });

  expect(threadStatusFromSnapshot(historical, false)).toMatchObject({
    kind: "stopped",
    label: "Historical Thread · read only",
    tabLabel: "Historical",
  });
  expect(archiveBlockReason(historical, false)).toBeNull();
  historical.metadata.archived = true;
  expect(threadStatusFromSnapshot(historical, false)).toMatchObject({ kind: "archived", tabLabel: "Archived history" });
});
