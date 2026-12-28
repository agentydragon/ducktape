import { expect, it } from "vitest";

import {
  EnvironmentPhase,
  OperatingMode,
  type EnvironmentDescriptor,
} from "../../controlplane/environments/api/environment_service_pb";

import { testSandbox } from "../environments/testing/environment";
import { groupThreads } from "./session_groups";
import { threadView } from "./testing/state";

function sandbox(name: string, uid = `00000000-0000-4000-8000-${name.padStart(12, "0")}`): EnvironmentDescriptor {
  const value = testSandbox(name, uid);
  value.observedState!.operatingMode = OperatingMode.RUNNING;
  value.observedState!.phase = EnvironmentPhase.CREATING;
  return value;
}

function thread(id: string, sandboxName: string, uid: string, archived = false) {
  return threadView({
    metadata: { sessionId: id, archived },
    summary: { environment: { name: sandboxName, uid } },
  });
}

it("groups threads by exact Environment identity, newest thread first fixing each group's order", () => {
  const newest = thread("t-newest", "sb-b", `00000000-0000-4000-8000-${"sb-b".padStart(12, "0")}`);
  const middle = thread("t-middle", "sb-a", `00000000-0000-4000-8000-${"sb-a".padStart(12, "0")}`);
  const oldest = thread("t-oldest", "sb-a", `00000000-0000-4000-8000-${"sb-a".padStart(12, "0")}`);
  const suspended = sandbox("sb-b");
  suspended.observedState!.operatingMode = OperatingMode.SUSPENDED;
  suspended.observedState!.phase = EnvironmentPhase.SUSPENDED;
  const sandboxes = { "sb-a": sandbox("sb-a"), "sb-b": suspended };

  const groups = groupThreads([newest, middle, oldest], sandboxes, false, null);

  expect(groups.map((group) => group.sandboxName)).toEqual(["sb-b", "sb-a"]);
  expect(groups[1].threads).toEqual([middle, oldest]);
  expect(groups[0].sandbox?.observedState?.operatingMode).toBe(OperatingMode.SUSPENDED);
});

it("hides archived Threads without hiding their existing Environment", () => {
  const archived = thread("t-1", "sb-a", `00000000-0000-4000-8000-${"sb-a".padStart(12, "0")}`, true);
  const kept = thread("t-2", "sb-b", `00000000-0000-4000-8000-${"sb-b".padStart(12, "0")}`);
  const sandboxes = { "sb-a": sandbox("sb-a"), "sb-b": sandbox("sb-b") };

  const hidden = groupThreads([archived, kept], sandboxes, false, null);
  expect(hidden.map((group) => group.sandboxName)).toEqual(["sb-b", "sb-a"]);
  expect(hidden[1].threads).toEqual([]);

  const shown = groupThreads([archived, kept], sandboxes, true, null);
  expect(shown.map((group) => group.sandboxName)).toEqual(["sb-a", "sb-b"]);
});

it("keeps the open Thread in its group even when it is archived and archived Threads are hidden", () => {
  const uid = `00000000-0000-4000-8000-${"sb-a".padStart(12, "0")}`;
  const open = thread("t-1", "sb-a", uid, true);
  const other = thread("t-2", "sb-a", uid, true);
  const kept = thread("t-3", "sb-a", uid);

  const groups = groupThreads([open, other, kept], { "sb-a": sandbox("sb-a") }, false, "t-1");

  expect(groups.map((group) => group.threads)).toEqual([[open, kept]]);
});

it.each([
  ["a recreated Environment with the same name", "old-sandbox-uid"],
  ["a live Environment when the history has no UID", ""],
])("does not attach retained history to %s", (_case, uid) => {
  const retained = thread("retained", "sb-a", uid);
  const currentSandbox = sandbox("sb-a");

  const groups = groupThreads([retained], { "sb-a": currentSandbox }, false, null);

  expect(groups.map((group) => [group.sandboxName, group.sandbox, group.threads])).toEqual([
    ["sb-a", null, [retained]],
    ["sb-a", currentSandbox, []],
  ]);
});

it("groups historical Threads by retained Environment facts without attaching them to a live Environment", () => {
  const uid = `00000000-0000-4000-8000-${"sb-a".padStart(12, "0")}`;
  const retained = threadView({
    metadata: { sessionId: "historical" },
    summary: { environment: { name: "sb-a", uid } },
    historical: true,
    session: undefined,
  });
  const currentSandbox = sandbox("sb-a");

  const groups = groupThreads([retained], { "sb-a": currentSandbox }, false, null);

  expect(groups.map((group) => [group.sandboxName, group.sandbox, group.historical, group.threads])).toEqual([
    ["Historical · sb-a", null, true, [retained]],
    ["sb-a", currentSandbox, false, []],
  ]);
});

it("gives historical Threads without a summary an explicit ownerless group", () => {
  const retained = threadView({
    metadata: { sessionId: "historical-without-summary" },
    summary: { environment: undefined },
    historical: true,
  });

  const groups = groupThreads([retained], { "sb-a": sandbox("sb-a") }, false, null);

  expect(groups[0]).toMatchObject({ sandboxName: "Historical transcripts", sandbox: null, historical: true });
  expect(groups[0].threads).toEqual([retained]);
  expect(groups[1]).toMatchObject({ sandboxName: "sb-a", historical: false, threads: [] });
});
