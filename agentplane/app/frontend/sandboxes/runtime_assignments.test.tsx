// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

import { cleanupMounted, renderWithMantine } from "../../../../util/frontend/testing/react";
import { stubRpcWatchFetch } from "../testing/rpc_watch";
import { RuntimeAssignments } from "./runtime_assignments";
import {
  EnvironmentService,
  RuntimeAssignmentSchema,
  RuntimeAdmission,
} from "../../../controlplane/environments/v1/environment_service_pb";

afterEach(async () => {
  await cleanupMounted();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("shows the EnvironmentService Runtime assignment fields and opens its Sandbox", async () => {
  const assignment = create(RuntimeAssignmentSchema, {
    environmentUid: "environment-uid",
    environmentName: "worker-sandbox",
    generation: 42n,
    incarnationUid: "pod-incarnation-uid",
    host: "10.0.0.24",
    port: 7443,
    expectedPeerUri: "spiffe://agentplane.test/ns/sandboxes/sa/worker",
    admission: RuntimeAdmission.SERVING,
    acceptedBootId: "runtime-boot-42",
  });
  vi.useFakeTimers();
  const { served } = stubRpcWatchFetch(EnvironmentService.method.watchRuntimeAssignments, (watch) => {
    if (served.length > 1) return;
    watch.send({ frame: { case: "snapshot", value: { assignments: [assignment] } } });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  const onOpen = vi.fn();
  const container = await renderWithMantine(<RuntimeAssignments onOpen={onOpen} />);

  expect(container.textContent).toContain("worker-sandbox");
  expect(container.textContent).toContain("environment-uid");
  expect(container.textContent).toContain("42");
  expect(container.textContent).toContain("SERVING");
  expect(container.textContent).toContain("10.0.0.24:7443");
  expect(container.textContent).toContain("spiffe://agentplane.test/ns/sandboxes/sa/worker");
  expect(container.textContent).toContain("runtime-boot-42");

  const environment = [...container.querySelectorAll("button")].find(
    (button) => button.textContent === "worker-sandbox"
  );
  if (!environment) throw new Error("Missing Runtime assignment Environment link");
  await act(async () => environment.click());
  expect(onOpen).toHaveBeenCalledExactlyOnceWith("worker-sandbox");
  const chunk = {
    frame: { case: "snapshot" as const, value: { assignments: [{ ...assignment, acceptedBootId: "next-boot" }] } },
  };
  await act(async () => served[0]!.send(chunk));
  expect(container.textContent).toContain("runtime-boot-42");
  await act(async () => served[0]!.drop());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  await act(async () => served[1]!.send(chunk));
  expect(container.textContent).toContain("Last seen");
  expect(environment.disabled).toBe(true);
  await act(async () => served[1]!.send({ frame: { case: "caughtUp", value: {} } }));
  expect(container.textContent).toContain("next-boot");
  expect(container.querySelectorAll("tbody tr")).toHaveLength(1);
  await act(async () => served[1]!.send({ frame: { case: "caughtUp", value: {} } }));
  expect(container.textContent).toContain("No Runtime assignments");
});

it("follows a stream that opens with upserts and then sends changes", async () => {
  const assignment = (environmentUid: string, environmentName: string) =>
    create(RuntimeAssignmentSchema, {
      environmentUid,
      environmentName,
      generation: 1n,
      admission: RuntimeAdmission.SERVING,
    });
  const { served } = stubRpcWatchFetch(EnvironmentService.method.watchRuntimeAssignments);
  const container = await renderWithMantine(<RuntimeAssignments onOpen={vi.fn()} />);
  const watch = served[0]!;

  await act(async () => watch.send({ frame: { case: "upsert", value: assignment("uid-a", "test-sandbox-a") } }));
  expect(container.textContent).toContain("Loading Runtime assignments");
  await act(async () => watch.send({ frame: { case: "caughtUp", value: {} } }));
  expect(container.textContent).toContain("test-sandbox-a");
  await act(async () => watch.send({ frame: { case: "upsert", value: assignment("uid-b", "test-sandbox-b") } }));
  await act(async () => watch.send({ frame: { case: "removed", value: { environmentUid: "uid-a" } } }));
  expect(container.textContent).toContain("test-sandbox-b");
  expect(container.textContent).not.toContain("test-sandbox-a");
  await act(async () => watch.send({ frame: { case: "caughtUp", value: {} } }));
  expect(container.querySelectorAll("tbody tr")).toHaveLength(1);
});
