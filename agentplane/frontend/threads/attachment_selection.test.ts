import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { expect, it } from "vitest";
import {
  MailboxSubscriptionSchema,
  SessionSchema,
  SessionStatus_Admission as Admission,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { selectThreadAttachments } from "./attachment_selection";

const ID = "author";
const THREAD = "discussion";
const NOW = 10_000;
const identity = { uid: ID, name: "Author" };

function subscription(fields: Omit<MessageInitShape<typeof MailboxSubscriptionSchema>, "$typeName" | "$unknown"> = {}) {
  return create(MailboxSubscriptionSchema, {
    source: { provider: { case: "threads", value: { threadId: THREAD } } },
    ...fields,
  });
}

it("keeps accepted and pending Sessions in inventory order and counts each Session once", () => {
  const pending = create(SessionSchema, { sessionId: "pending", identity, status: { admission: Admission.CLOSED } });
  const accepted = create(SessionSchema, { sessionId: "accepted", identity });
  const declined = create(SessionSchema, { sessionId: "declined", identity });
  const subscriptions = new Map([
    ["pending", [subscription()]],
    ["accepted", [subscription({ accepted: false }), subscription({ accepted: true }), subscription()]],
    ["declined", [subscription({ accepted: false })]],
  ]);
  expect(selectThreadAttachments(THREAD, ID, [pending, declined, accepted], subscriptions, NOW)).toEqual({
    current: [pending, accepted],
    messenger: [pending, accepted],
    indicator: "sessions",
    confirmClose: true,
  });
  expect(selectThreadAttachments(THREAD, ID, [pending], subscriptions, NOW).confirmClose).toBe(false);
  expect(selectThreadAttachments(THREAD, ID, [accepted], subscriptions, NOW).confirmClose).toBe(true);
});

it("requires the same Thread ID and Identity UID for all three views", () => {
  const otherIdentity = create(SessionSchema, { sessionId: "other", identity: { ...identity, uid: "other" } });
  const sameIdentity = create(SessionSchema, { sessionId: "same", identity });
  const subscriptions = new Map([
    ["other", [subscription({ accepted: true })]],
    [
      "same",
      [
        subscription({ source: undefined }),
        subscription({ source: { provider: { case: "threads", value: { threadId: "other" } } } }),
      ],
    ],
  ]);
  const unlinked = { current: [], messenger: [], indicator: "unlinked", confirmClose: false };
  expect(selectThreadAttachments(THREAD, ID, [otherIdentity, sameIdentity], subscriptions, NOW)).toEqual(unlinked);
  expect(selectThreadAttachments(THREAD, undefined, [otherIdentity], subscriptions, NOW)).toEqual(unlinked);
});

it("uses a sole declined or stopped Session to explain delivery without treating it as current or previous", () => {
  const declined = create(SessionSchema, { sessionId: "declined", identity, status: { archived: true } });
  const stopped = create(SessionSchema, { sessionId: "stopped", identity, status: { archived: true } });
  const subscriptions = new Map([
    ["declined", [subscription({ accepted: false }), subscription({ accepted: false, cancelled: true })]],
    ["stopped", [subscription({ cancelled: true })]],
  ]);
  for (const session of [declined, stopped]) {
    expect(selectThreadAttachments(THREAD, ID, [session], subscriptions, NOW)).toEqual({
      current: [],
      messenger: [session],
      indicator: "unlinked",
      confirmClose: false,
    });
  }
  expect(selectThreadAttachments(THREAD, ID, [declined, stopped], subscriptions, NOW).messenger).toEqual([]);
});

it("shows the archive indicator only when every previously accepted Session is archived", () => {
  const archived = create(SessionSchema, {
    sessionId: "archived",
    identity,
    status: { archived: true, admission: Admission.CLOSED },
  });
  const previous = create(SessionSchema, { sessionId: "previous", identity });
  const declined = create(SessionSchema, { sessionId: "declined", identity });
  const subscriptions = new Map([
    ["archived", [subscription({ accepted: true, expiresAt: { seconds: 10n } })]],
    ["previous", [subscription({ accepted: true, cancelled: true })]],
    ["declined", [subscription({ accepted: false })]],
  ]);
  expect(selectThreadAttachments(THREAD, ID, [archived, previous], subscriptions, NOW - 1).current).toEqual([archived]);
  expect(selectThreadAttachments(THREAD, ID, [archived], subscriptions, NOW)).toEqual({
    current: [],
    messenger: [archived],
    indicator: "archived",
    confirmClose: false,
  });
  expect(selectThreadAttachments(THREAD, ID, [archived, declined], subscriptions, NOW).indicator).toBe("archived");
  expect(selectThreadAttachments(THREAD, ID, [archived, previous], subscriptions, NOW).indicator).toBe("inactive");
});
