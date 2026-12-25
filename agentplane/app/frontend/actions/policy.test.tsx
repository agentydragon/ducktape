// @vitest-environment happy-dom
import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import type { CallOptions } from "@connectrpc/connect";

import { cleanupMounted, mountWithMantine, renderWithMantine } from "../../../../util/frontend/testing/react";

import {
  CallerActionPolicySchema,
  WatchActionPolicyResponseSchema,
  type WatchActionPolicyResponse,
} from "../../../action_service/api/contracts/action_service_pb";
import { ActionPolicySection, ActionPolicyWatch } from "./policy";
import type { FrameHandlers } from "../transport/stream_reader";

type PolicyCall = {
  request?: { identityUid: string };
  handlers: FrameHandlers<WatchActionPolicyResponse> & { onOpen?: () => void };
  stopped: boolean;
};

const watch = vi.hoisted(() => ({ calls: [] as PolicyCall[] }));
vi.mock("../transport/connect", () => ({
  binaryClient: () => ({
    watchActionPolicy: (request: { identityUid: string }) => {
      const call = watch.calls.at(-1);
      if (call) call.request = request;
      return (async function* (): AsyncGenerator<WatchActionPolicyResponse> {})();
    },
  }),
  followConnect: <T,>(
    open: (options: CallOptions) => AsyncIterable<T>,
    handlers: FrameHandlers<T> & { onOpen?: () => void }
  ) => {
    const call = { handlers: handlers as PolicyCall["handlers"], stopped: false };
    watch.calls.push(call);
    void open({ signal: new AbortController().signal });
    return () => {
      call.stopped = true;
    };
  },
}));

afterEach(async () => {
  await cleanupMounted();
  watch.calls.length = 0;
});

function policyFrame(value: JsonValue): WatchActionPolicyResponse {
  return fromJson(WatchActionPolicyResponseSchema, value);
}

it("shows the generated effective policy in evaluation order", async () => {
  const policy = fromJson(CallerActionPolicySchema, {
    synced: true,
    autoApproveIf: [
      {
        binding: "sandbox",
        policySet: "reads",
        index: 1,
        policy: {
          executionProfileId: "action_service",
          argumentSchema: {
            actions: [{ group: "github", names: ["create_issue"] }],
            argumentSchema: { properties: { owner: { const: "test-owner" } } },
          },
        },
      },
    ],
  });
  const container = await renderWithMantine(<ActionPolicySection policy={policy} />);
  expect(container.textContent).toContain("sandbox · reads[1]");
  expect(container.textContent).toContain("github: create_issue");
  expect(container.textContent).toContain("Execution profile · action_service");
  expect(container.textContent).toContain('"owner"');
});

it("shows that a policy without a profile selector applies only to unprofiled requests", async () => {
  const policy = fromJson(CallerActionPolicySchema, {
    synced: true,
    autoApproveIf: [
      {
        binding: "sandbox",
        policySet: "reads",
        index: 1,
        policy: {
          exactActions: { actions: [{ group: "github", names: ["create_issue"] }] },
        },
      },
    ],
  });
  const container = await renderWithMantine(<ActionPolicySection policy={policy} />);
  expect(container.textContent).toContain("Unprofiled requests only");
});

it("distinguishes an empty policy, an unsynced policy, and an unavailable watch", async () => {
  const { container, rerender } = await mountWithMantine(
    <ActionPolicySection policy={fromJson(CallerActionPolicySchema, { synced: true })} />
  );
  expect(container.textContent).toContain("No auto-approval rules for this Identity.");
  await rerender(<ActionPolicySection policy={fromJson(CallerActionPolicySchema, {})} />);
  expect(container.textContent).toContain("watch has not synced");
  await rerender(<ActionPolicySection policy={null} error="unavailable" />);
  expect(container.textContent).toContain("unavailable");
});

it("uses the generated watch and drops the old subject when the target changes", async () => {
  const { container, rerender } = await mountWithMantine(
    <ActionPolicyWatch subject={{ uid: "first", name: "old" }} fence="uid-1" />
  );
  const first = watch.calls[0]!;
  expect(first.request).toEqual({ identityUid: "first" });
  await act(async () =>
    first.handlers.onFrame(policyFrame({ actionPolicy: { identity: { uid: "first", name: "old" }, synced: true } }))
  );
  expect(container.textContent).toContain("No auto-approval rules for this Identity.");
  await rerender(<ActionPolicyWatch subject={{ uid: "second", name: "new" }} fence="uid-2" />);
  expect(first.stopped).toBe(true);
  expect(container.textContent).not.toContain("No auto-approval rules for this Identity.");
  const second = watch.calls[1]!;
  expect(second.request).toEqual({ identityUid: "second" });
  expect(() =>
    second.handlers.onFrame(policyFrame({ actionPolicy: { identity: { uid: "first", name: "old" } } }))
  ).toThrow("different subject");
  await act(async () =>
    second.handlers.onFrame(policyFrame({ actionPolicy: { identity: { uid: "second", name: "new" }, synced: false } }))
  );
  expect(container.textContent).toContain("watch has not synced");
  await act(async () =>
    second.handlers.onConnection({ phase: "reconnecting", since: 0, attempt: 1, lastError: "offline" })
  );
  expect(container.textContent).toContain("Last seen Action policy");
  expect(container.textContent).toContain("watch has not synced");
  await act(async () => second.handlers.onOpen?.());
  expect(container.textContent).toContain("Last seen Action policy");
  await act(async () => {
    second.handlers.onConnection({ phase: "live", since: 1 });
    second.handlers.onFrame(policyFrame({ actionPolicy: { identity: { uid: "second", name: "new" }, synced: true } }));
  });
  expect(container.textContent).not.toContain("Last seen");
  expect(container.textContent).not.toContain("watch has not synced");
});

it("requires the exact Identity on every frame and clears the previous incarnation", async () => {
  const original = { name: "builder", uid: "first" };
  const replacement = { ...original, uid: "second" };
  const { container, rerender } = await mountWithMantine(<ActionPolicyWatch subject={original} />);
  const first = watch.calls[0]!;
  expect(first.request).toEqual({ identityUid: "first" });
  await act(async () => first.handlers.onFrame(policyFrame({ actionPolicy: { identity: original, synced: true } })));
  expect(container.textContent).toContain("No auto-approval rules for this Identity.");
  await rerender(<ActionPolicyWatch subject={replacement} />);
  expect(first.stopped).toBe(true);
  expect(container.textContent).not.toContain("No auto-approval rules");
  const next = watch.calls[1]!;
  expect(next.request).toEqual({ identityUid: "second" });
  const invalidFrames: JsonValue[] = [
    { identity: original },
    { identity: { ...replacement, name: "foreign" } },
    { subject: { namespace: "test", name: "builder" }, identity: replacement },
  ];
  for (const invalid of invalidFrames) {
    expect(() => next.handlers.onFrame(policyFrame({ actionPolicy: invalid }))).toThrow("different subject");
  }
  await rerender(<ActionPolicyWatch subject={{ name: "builder", uid: "" }} />);
  expect(next.stopped).toBe(true);
  expect(watch.calls).toHaveLength(2);
});
