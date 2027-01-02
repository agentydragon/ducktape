// @vitest-environment happy-dom
import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import type { CallOptions } from "@connectrpc/connect";

import { cleanupMounted, mountWithMantine, renderWithMantine } from "../../../util/frontend/testing/react";

import {
  CallerActionPolicySchema,
  WatchActionPolicyResponseSchema,
  type WatchActionPolicyResponse,
} from "../../action_service/api/action_service_pb";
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

function rows(container: HTMLElement): { group: string | null; rows: (string | null)[] }[] {
  return Array.from(container.querySelectorAll("[data-action-group]"), (section) => ({
    group: section.getAttribute("data-action-group"),
    rows: Array.from(section.querySelectorAll(".policy-set-rule"), (row) => row.textContent),
  }));
}

it("groups rules by Action group and merges rules for the same Actions, joining their conditions", async () => {
  const reads = [{ group: "github", names: ["get_file_contents", "list_issues"] }];
  const policy = fromJson(CallerActionPolicySchema, {
    synced: true,
    autoApproveIf: [
      {
        binding: "test-binding",
        policySet: "test-reads",
        index: 0,
        policy: { githubPublicRepository: { actions: reads } },
      },
      {
        binding: "test-binding",
        policySet: "test-reads",
        index: 1,
        policy: { githubRepository: { actions: reads, owner: "test-owner", repository: "test-repo" } },
      },
      {
        binding: "test-binding",
        policySet: "test-reads",
        index: 2,
        policy: { githubRepository: { actions: reads, owner: "test-owner", repository: "other-repo" } },
      },
      // A second binding of the same set adds nothing.
      {
        binding: "other-binding",
        policySet: "test-reads",
        index: 1,
        policy: { githubRepository: { actions: reads, owner: "test-owner", repository: "test-repo" } },
      },
      {
        binding: "test-binding",
        policySet: "test-writes",
        index: 4,
        policy: {
          executionProfileId: "test-profile",
          argumentSchema: {
            actions: [{ group: "github", names: ["create_issue"] }],
            argumentSchema: { properties: { owner: { const: "test-owner" } } },
          },
        },
      },
      {
        binding: "test-binding",
        policySet: "test-inventory",
        index: 0,
        policy: { exactActions: { actions: [{ group: "inventory", names: ["list"] }] } },
      },
    ],
  });
  const container = await renderWithMantine(<ActionPolicySection policy={policy} />);
  expect(rows(container)).toEqual([
    {
      group: "github",
      rows: [
        "get_file_contents, list_issuesin public repositories or test-owner/other-repo or test-owner/test-repotest-reads #0–2",
        expect.stringContaining("create_issue"),
      ],
    },
    { group: "inventory", rows: ["listany argumentstest-inventory #0"] },
  ]);
  const [, profiled] = container.querySelectorAll("[data-action-group=github] .policy-set-rule");
  expect(profiled?.textContent).toContain("execution profile test-profile");
  expect(profiled?.textContent).toContain("owner");
  expect(profiled?.textContent).toContain("test-writes #4");
});

it("keeps rules for the same Actions apart when their execution profiles differ", async () => {
  const actions = [{ group: "github", names: ["create_issue"] }];
  const policy = fromJson(CallerActionPolicySchema, {
    synced: true,
    autoApproveIf: [
      { binding: "test-binding", policySet: "test-set", index: 0, policy: { exactActions: { actions } } },
      {
        binding: "test-binding",
        policySet: "test-set",
        index: 1,
        policy: { executionProfileId: "test-profile", exactActions: { actions } },
      },
    ],
  });
  const container = await renderWithMantine(<ActionPolicySection policy={policy} />);
  expect(rows(container)).toEqual([
    {
      group: "github",
      rows: [
        "create_issueany argumentstest-set #0",
        "create_issueany argumentsexecution profile test-profiletest-set #1",
      ],
    },
  ]);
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
  expect(container.textContent).toContain("Last seen");
  expect(container.textContent).toContain("watch has not synced");
  await act(async () => second.handlers.onOpen?.());
  expect(container.textContent).toContain("Last seen");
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
  const invalidFrames: JsonValue[] = [{ identity: original }, { identity: { ...replacement, name: "foreign" } }];
  for (const invalid of invalidFrames) {
    expect(() => next.handlers.onFrame(policyFrame({ actionPolicy: invalid }))).toThrow("different subject");
  }
  await rerender(<ActionPolicyWatch subject={{ name: "builder", uid: "" }} />);
  expect(next.stopped).toBe(true);
  expect(watch.calls).toHaveLength(2);
});
