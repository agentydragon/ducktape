// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

import { cleanupMounted, renderWithMantine } from "../../../../util/frontend/testing/react";
import * as sandboxClient from "./client";
import { RuntimeAssignments } from "./runtime_assignments";
import {
  RuntimeAssignmentSchema,
  RuntimeAdmission,
  RuntimeDiagnostic,
  RuntimeConnectionState,
} from "../../../environments/v1/environment_service_pb";

afterEach(async () => {
  await cleanupMounted();
  vi.restoreAllMocks();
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
    comparisons: [
      {
        replicaId: "replica",
        diagnostic: RuntimeDiagnostic.CONNECTION_FAILED,
        observed: { state: RuntimeConnectionState.AUTHENTICATION_FAILED },
      },
    ],
    acceptedBootId: "runtime-boot-42",
  });
  vi.spyOn(sandboxClient, "listRuntimeAssignments").mockResolvedValue({ items: [assignment], gateways: [] });
  const onOpen = vi.fn();
  const container = await renderWithMantine(<RuntimeAssignments onOpen={onOpen} />);

  expect(container.textContent).toContain("worker-sandbox");
  expect(container.textContent).toContain("environment-uid");
  expect(container.textContent).toContain("42");
  expect(container.textContent).toContain("SERVING");
  expect(container.textContent).toContain("replica: CONNECTION_FAILED");
  expect(container.textContent).toContain("AUTHENTICATION_FAILED");
  expect(container.textContent).toContain("10.0.0.24:7443");
  expect(container.textContent).toContain("spiffe://agentplane.test/ns/sandboxes/sa/worker");
  expect(container.textContent).toContain("runtime-boot-42");

  const environment = [...container.querySelectorAll("button")].find(
    (button) => button.textContent === "worker-sandbox"
  );
  if (!environment) throw new Error("Missing Runtime assignment Environment link");
  await act(async () => environment.click());
  expect(onOpen).toHaveBeenCalledExactlyOnceWith("worker-sandbox");
});
