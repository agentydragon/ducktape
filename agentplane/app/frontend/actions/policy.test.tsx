// @vitest-environment happy-dom
import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";

import { cleanupMounted, mountWithMantine, renderWithMantine } from "../../../../util/frontend/testing/react";

import { CallerActionPolicySchema } from "../../../action_service/api/contracts/action_service_pb";
import { ActionPolicySection, ActionPolicyWatch } from "./policy";
import type { WatchHandlers } from "../transport/watch_stream";

const watch = vi.hoisted(() => ({ calls: [] as { url: string; handlers: WatchHandlers; stopped: boolean }[] }));
vi.mock("../transport/watch_stream", () => ({
  followWatch: (url: string, handlers: WatchHandlers) => {
    const call = { url, handlers, stopped: false };
    watch.calls.push(call);
    return () => {
      call.stopped = true;
    };
  },
}));

afterEach(async () => {
  await cleanupMounted();
  watch.calls.length = 0;
});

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
  expect(container.textContent).toContain("No auto-approval rules for this ServiceAccount.");
  await rerender(<ActionPolicySection policy={fromJson(CallerActionPolicySchema, {})} />);
  expect(container.textContent).toContain("watch has not synced");
  await rerender(<ActionPolicySection policy={null} error="unavailable" />);
  expect(container.textContent).toContain("unavailable");
});

it("uses the generated watch and drops the old subject when the target changes", async () => {
  const { container, rerender } = await mountWithMantine(
    <ActionPolicyWatch subject={{ namespace: "team", name: "old" }} fence="uid-1" />
  );
  const first = watch.calls[0]!;
  expect(first.url).toContain("subject.namespace=team");
  expect(first.url).toContain("subject.name=old");
  await act(async () =>
    first.handlers.onFrame({ actionPolicy: { subject: { namespace: "team", name: "old" }, synced: true } })
  );
  expect(container.textContent).toContain("No auto-approval rules for this ServiceAccount.");
  await rerender(<ActionPolicyWatch subject={{ namespace: "team", name: "new" }} fence="uid-2" />);
  expect(first.stopped).toBe(true);
  expect(container.textContent).not.toContain("No auto-approval rules for this ServiceAccount.");
  const second = watch.calls[1]!;
  expect(() => second.handlers.onFrame({ actionPolicy: { subject: { namespace: "team", name: "old" } } })).toThrow(
    "different subject"
  );
  await act(async () =>
    second.handlers.onFrame({ actionPolicy: { subject: { namespace: "team", name: "new" }, synced: false } })
  );
  expect(container.textContent).toContain("watch has not synced");
  await act(async () =>
    second.handlers.onConnection({ phase: "reconnecting", since: 0, attempt: 1, lastError: "offline" })
  );
  expect(container.textContent).toContain("Last seen Action policy");
  expect(container.textContent).toContain("watch has not synced");
  await act(async () => second.handlers.onOpen());
  expect(container.textContent).toContain("Last seen Action policy");
  await act(async () => {
    second.handlers.onConnection({ phase: "live", since: 1 });
    second.handlers.onFrame({ actionPolicy: { subject: { namespace: "team", name: "new" }, synced: true } });
  });
  expect(container.textContent).not.toContain("Last seen");
  expect(container.textContent).not.toContain("watch has not synced");
});

it("requires the exact Identity on every frame and clears the previous incarnation", async () => {
  const original = { name: "builder", uid: "first" };
  const replacement = { ...original, uid: "second" };
  const { container, rerender } = await mountWithMantine(<ActionPolicyWatch subject={original} />);
  const first = watch.calls[0]!;
  expect(first.url).toBe("/upstream/actions/v1/action-policy:watch?identity.name=builder&identity.uid=first");
  await act(async () => first.handlers.onFrame({ actionPolicy: { identity: original, synced: true } }));
  expect(container.textContent).toContain("No auto-approval rules for this Identity.");
  await rerender(<ActionPolicyWatch subject={replacement} />);
  expect(first.stopped).toBe(true);
  expect(container.textContent).not.toContain("No auto-approval rules");
  const next = watch.calls[1]!;
  expect(next.url).toContain("identity.uid=second");
  const invalidFrames: JsonValue[] = [
    { identity: original },
    { identity: { ...replacement, name: "foreign" } },
    { subject: { namespace: "test", name: "builder" }, identity: replacement },
  ];
  for (const invalid of invalidFrames) {
    expect(() => next.handlers.onFrame({ actionPolicy: invalid })).toThrow("different subject");
  }
  await rerender(<ActionPolicyWatch subject={{ name: "builder", uid: "" }} />);
  expect(next.stopped).toBe(true);
  expect(watch.calls).toHaveLength(2);
});
