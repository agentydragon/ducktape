import { expect, it } from "vitest";

import {
  EnvironmentPhase,
  OperatingMode,
  type EnvironmentDescriptor,
} from "../../controlplane/environments/api/environment_service_pb";

import { testEnvironment } from "../environments/testing/environment";
import { groupSessions } from "./session_groups";
import { sessionListFixture } from "./testing/state";

function environment(name: string, uid = `00000000-0000-4000-8000-${name.padStart(12, "0")}`): EnvironmentDescriptor {
  const value = testEnvironment(name, uid);
  value.observedState!.operatingMode = OperatingMode.RUNNING;
  value.observedState!.phase = EnvironmentPhase.CREATING;
  return value;
}

function sessionItem(id: string, environmentName: string, uid: string, archived = false) {
  return sessionListFixture({
    metadata: { sessionId: id, archived },
    summary: { environment: { name: environmentName, uid } },
  });
}

it("groups Sessions by exact Environment identity, newest Session first fixing each group's order", () => {
  const newest = sessionItem("t-newest", "sb-b", `00000000-0000-4000-8000-${"sb-b".padStart(12, "0")}`);
  const middle = sessionItem("t-middle", "sb-a", `00000000-0000-4000-8000-${"sb-a".padStart(12, "0")}`);
  const oldest = sessionItem("t-oldest", "sb-a", `00000000-0000-4000-8000-${"sb-a".padStart(12, "0")}`);
  const suspended = environment("sb-b");
  suspended.observedState!.operatingMode = OperatingMode.SUSPENDED;
  suspended.observedState!.phase = EnvironmentPhase.SUSPENDED;
  const environments = { "sb-a": environment("sb-a"), "sb-b": suspended };

  const groups = groupSessions([newest, middle, oldest], environments, false, null);

  expect(groups.map((group) => group.environmentName)).toEqual(["sb-b", "sb-a"]);
  expect(groups[1].sessionItems).toEqual([middle, oldest]);
  expect(groups[0].environment?.observedState?.operatingMode).toBe(OperatingMode.SUSPENDED);
});

it("hides archived Sessions without hiding their existing Environment", () => {
  const archived = sessionItem("t-1", "sb-a", `00000000-0000-4000-8000-${"sb-a".padStart(12, "0")}`, true);
  const kept = sessionItem("t-2", "sb-b", `00000000-0000-4000-8000-${"sb-b".padStart(12, "0")}`);
  const environments = { "sb-a": environment("sb-a"), "sb-b": environment("sb-b") };

  const hidden = groupSessions([archived, kept], environments, false, null);
  expect(hidden.map((group) => group.environmentName)).toEqual(["sb-b", "sb-a"]);
  expect(hidden[1].sessionItems).toEqual([]);

  const shown = groupSessions([archived, kept], environments, true, null);
  expect(shown.map((group) => group.environmentName)).toEqual(["sb-a", "sb-b"]);
});

it("keeps the open Session in its group even when it is archived and archived Sessions are hidden", () => {
  const uid = `00000000-0000-4000-8000-${"sb-a".padStart(12, "0")}`;
  const open = sessionItem("t-1", "sb-a", uid, true);
  const other = sessionItem("t-2", "sb-a", uid, true);
  const kept = sessionItem("t-3", "sb-a", uid);

  const groups = groupSessions([open, other, kept], { "sb-a": environment("sb-a") }, false, "t-1");

  expect(groups.map((group) => group.sessionItems)).toEqual([[open, kept]]);
});

it.each([
  ["a recreated Environment with the same name", "old-environment-uid"],
  ["a live Environment when the history has no UID", ""],
])("does not attach retained history to %s", (_case, uid) => {
  const retained = sessionItem("retained", "sb-a", uid);
  const currentEnvironment = environment("sb-a");

  const groups = groupSessions([retained], { "sb-a": currentEnvironment }, false, null);

  expect(groups.map((group) => [group.environmentName, group.environment, group.sessionItems])).toEqual([
    ["sb-a", null, [retained]],
    ["sb-a", currentEnvironment, []],
  ]);
});

it("groups historical Sessions by retained Environment facts without attaching them to a live Environment", () => {
  const uid = `00000000-0000-4000-8000-${"sb-a".padStart(12, "0")}`;
  const retained = sessionListFixture({
    metadata: { sessionId: "historical" },
    summary: { environment: { name: "sb-a", uid } },
    historical: true,
    session: undefined,
  });
  const currentEnvironment = environment("sb-a");

  const groups = groupSessions([retained], { "sb-a": currentEnvironment }, false, null);

  expect(
    groups.map((group) => [group.environmentName, group.environment, group.historical, group.sessionItems])
  ).toEqual([
    ["Historical · sb-a", null, true, [retained]],
    ["sb-a", currentEnvironment, false, []],
  ]);
});

it("gives historical Sessions without a summary an explicit ownerless group", () => {
  const retained = sessionListFixture({
    metadata: { sessionId: "historical-without-summary" },
    summary: { environment: undefined },
    historical: true,
  });

  const groups = groupSessions([retained], { "sb-a": environment("sb-a") }, false, null);

  expect(groups[0]).toMatchObject({ environmentName: "Historical transcripts", environment: null, historical: true });
  expect(groups[0].sessionItems).toEqual([retained]);
  expect(groups[1]).toMatchObject({ environmentName: "sb-a", historical: false, sessionItems: [] });
});
