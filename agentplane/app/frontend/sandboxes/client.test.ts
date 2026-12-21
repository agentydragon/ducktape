// @vitest-environment happy-dom
import { connectProtoResponse } from "../testing/connect_proto";
import { connectFetch } from "../testing/connect_fetch";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { afterEach, expect, it, vi } from "vitest";

import { EnvironmentRuntimeLifecycleBlockerKind, EnvironmentRuntimeLifecycleMode } from "../../../proto/session_pb";
import {
  CreateEnvironmentRequestSchema,
  RuntimeAdmission,
  CreateVolumeRequestSchema,
  DeleteVolumeRequestSchema,
  ListVolumesRequestSchema,
  ListVolumesResponseSchema,
  VolumeSchema,
} from "../../../environments/v1/environment_service_pb";

import {
  launchEnvironment,
  getRuntimeDiagnostics,
  resumeSandbox,
  suspendEnvironment,
  deleteEnvironment,
  deleteVolume,
  createVolume,
  listVolumes,
  getEnvironmentIdentityRecord,
  setEnvironmentIdentity,
  setEnvironmentIdleSuspend,
  listRuntimeAssignments,
} from "./client";

afterEach(() => vi.unstubAllGlobals());

it("pages through retained volumes and sends mutations once over binary Connect", async () => {
  const volume = create(CreateVolumeRequestSchema, {
    uid: "98f6fba0-f271-4533-a721-b15667023ab1",
    purpose: "Workspace",
    storageClass: "ssd",
    layout: "DirectoryTree",
    capacityBytes: 9007199254740993n,
  });
  const created = create(VolumeSchema, { request: volume, claimUid: "pinned" });
  const first = create(ListVolumesResponseSchema, { volumes: [created], nextAfterUid: volume.uid });
  const second = create(ListVolumesResponseSchema, { volumes: [{ claimUid: "second" }] });
  const fetchMock = vi
    .fn<typeof fetch>()
    .mockResolvedValueOnce(connectProtoResponse(toBinary(VolumeSchema, created)))
    .mockResolvedValueOnce(connectProtoResponse(toBinary(ListVolumesResponseSchema, first)))
    .mockResolvedValueOnce(connectProtoResponse(toBinary(ListVolumesResponseSchema, second)))
    .mockResolvedValueOnce(connectProtoResponse(new Uint8Array()));
  vi.stubGlobal("fetch", connectFetch(fetchMock));
  expect(await createVolume(volume)).toEqual(created);
  expect((await listVolumes()).map((v) => v.claimUid)).toEqual(["pinned", "second"]);
  await deleteVolume(volume.uid);

  const requests = fetchMock.mock.calls.map(([input, init]) => new Request(input, init));
  const prefix = "/upstream/environments/agentplane.environments.v1.EnvironmentService/";
  expect(requests.map((request) => new URL(request.url).pathname)).toEqual(
    ["CreateVolume", "ListVolumes", "ListVolumes", "DeleteVolume"].map((method) => prefix + method)
  );
  for (const request of requests) {
    expect(request.method).toBe("POST");
    expect(request.headers.get("content-type")).toBe("application/proto");
    expect(request.headers.get("Connect-Protocol-Version")).toBe("1");
  }
  const bodies = await Promise.all(requests.map(async (request) => new Uint8Array(await request.arrayBuffer())));
  expect(fromBinary(CreateVolumeRequestSchema, bodies[0]!)).toEqual(volume);
  expect(fromBinary(ListVolumesRequestSchema, bodies[1]!).afterUid).toBe("");
  expect(fromBinary(ListVolumesRequestSchema, bodies[2]!).afterUid).toBe(volume.uid);
  expect(fromBinary(DeleteVolumeRequestSchema, bodies[3]!).uid).toBe(volume.uid);
});

it("surfaces an unconfirmed deletion without replaying it over JSON", async () => {
  const fetchMock = vi
    .fn()
    .mockResolvedValue(Response.json({ code: "unavailable", message: "PVC still terminating" }, { status: 503 }));
  vi.stubGlobal("fetch", connectFetch(fetchMock));
  await expect(deleteVolume("volume-a")).rejects.toMatchObject({ rawMessage: "PVC still terminating" });
  expect(fetchMock).toHaveBeenCalledOnce();
});

it("launches through the operator APIs with the exact picked PolicySets and Identity", async () => {
  const request = create(CreateEnvironmentRequestSchema, {
    name: "launched",
    template: "test-template",
    preset: "test-preset",
    inboxTags: ["test-group"],
  });
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce(
      Response.json({ identity: { identity: { namespace: "policies", name: "launched", uid: "identity-uid" } } })
    )
    .mockResolvedValueOnce(Response.json({ binding: {} }))
    .mockResolvedValueOnce(Response.json({ name: "launched", uid: "sandbox-uid" }));
  vi.stubGlobal("fetch", connectFetch(fetchMock));

  await expect(launchEnvironment(request, request.name, ["test-basic", "test-packages"])).resolves.toEqual({
    name: "launched",
    uid: "sandbox-uid",
  });

  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
    "/upstream/policy/agentplane.policy.v1.PolicyService/CreateIdentity",
    "/upstream/policy/agentplane.policy.v1.PolicyService/GrantIdentityPolicyBinding",
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/CreateEnvironment",
  ]);
  expect(JSON.parse(fetchMock.mock.calls[0]![1].body)).toEqual({
    name: "launched",
    description: "Agent of Sandbox launched, launched from the app.",
  });
  expect(JSON.parse(fetchMock.mock.calls[1]![1].body)).toEqual({
    identityUid: "identity-uid",
    policySets: ["test-basic", "test-packages"],
  });
  expect(JSON.parse(fetchMock.mock.calls[2]![1].body)).toEqual({
    name: "launched",
    template: "test-template",
    preset: "test-preset",
    inboxTags: ["test-group"],
    actingIdentityUid: "identity-uid",
  });
});

it("leaves the Identity when the Environment create outcome is uncertain", async () => {
  const request = create(CreateEnvironmentRequestSchema, {
    name: "uncertain",
    template: "test-template",
  });
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce(
      Response.json({ identity: { identity: { namespace: "policies", name: "uncertain", uid: "identity-uid" } } })
    )
    .mockResolvedValueOnce(Response.json({ binding: {} }))
    .mockResolvedValueOnce(Response.json({ code: 4, message: "unknown result" }, { status: 504 }));
  vi.stubGlobal("fetch", connectFetch(fetchMock));

  await expect(launchEnvironment(request, request.name, ["test-basic"])).rejects.toMatchObject({ code: 4 });
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
    "/upstream/policy/agentplane.policy.v1.PolicyService/CreateIdentity",
    "/upstream/policy/agentplane.policy.v1.PolicyService/GrantIdentityPolicyBinding",
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/CreateEnvironment",
  ]);
});

it.each([408, 429])("keeps the Identity after an Environment create response with status %i", async (status) => {
  const request = create(CreateEnvironmentRequestSchema, {
    name: `uncertain-${status}`,
    template: "test-template",
  });
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce(
      Response.json({
        identity: { identity: { namespace: "policies", name: request.name, uid: "identity-uid" } },
      })
    )
    .mockResolvedValueOnce(Response.json({ binding: {} }))
    .mockResolvedValueOnce(Response.json({ code: 4, message: "unknown result" }, { status }));
  vi.stubGlobal("fetch", connectFetch(fetchMock));

  await expect(launchEnvironment(request, request.name, ["test-basic"])).rejects.toMatchObject({ code: 4 });
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
    "/upstream/policy/agentplane.policy.v1.PolicyService/CreateIdentity",
    "/upstream/policy/agentplane.policy.v1.PolicyService/GrantIdentityPolicyBinding",
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/CreateEnvironment",
  ]);
});

it("deletes the Identity after a definite Environment create refusal", async () => {
  const request = create(CreateEnvironmentRequestSchema, {
    name: "rejected",
    template: "test-template",
  });
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce(
      Response.json({ identity: { identity: { namespace: "policies", name: "rejected", uid: "identity-uid" } } })
    )
    .mockResolvedValueOnce(Response.json({ binding: {} }))
    .mockResolvedValueOnce(Response.json({ code: 3, message: "invalid request" }, { status: 400 }))
    .mockResolvedValueOnce(Response.json({}));
  vi.stubGlobal("fetch", connectFetch(fetchMock));

  await expect(launchEnvironment(request, request.name, ["test-basic"])).rejects.toMatchObject({ code: 3 });
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
    "/upstream/policy/agentplane.policy.v1.PolicyService/CreateIdentity",
    "/upstream/policy/agentplane.policy.v1.PolicyService/GrantIdentityPolicyBinding",
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/CreateEnvironment",
    "/upstream/policy/agentplane.policy.v1.PolicyService/DeleteIdentity",
  ]);
  expect(fetchMock.mock.calls[3]![1].method).toBe("POST");
});

it("sends the generated exact target through the EnvironmentService facade", async () => {
  const target = { name: "box", uid: "opaque-uid" };
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce(Response.json({}))
    .mockResolvedValueOnce(
      Response.json({
        environmentUid: "opaque-uid",
        outcome: "RESUME_OUTCOME_REQUESTED",
      })
    )
    .mockResolvedValueOnce(Response.json({}))
    .mockResolvedValueOnce(Response.json({}));
  vi.stubGlobal("fetch", connectFetch(fetchMock));
  await suspendEnvironment(target);
  await resumeSandbox(target);
  await setEnvironmentIdleSuspend(target, 90);
  await deleteEnvironment(target);
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/SuspendEnvironment",
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/ResumeEnvironment",
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/SetEnvironmentIdleSuspend",
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/DeleteEnvironment",
  ]);
  expect(JSON.parse(fetchMock.mock.calls[0]![1].body)).toEqual({ environmentUid: "opaque-uid" });
  expect(JSON.parse(fetchMock.mock.calls[2]![1].body)).toEqual({
    environmentUid: "opaque-uid",
    idleSuspendAfter: "90s",
  });
});

it("reads the current credential and patches an exact stopped Environment identity", async () => {
  const exact = { name: "box", uid: "opaque-uid" };
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce(Response.json({ identity: { name: "prior", uid: "prior-uid" } }))
    .mockResolvedValueOnce(Response.json({}))
    .mockResolvedValueOnce(Response.json({}));
  vi.stubGlobal("fetch", connectFetch(fetchMock));
  await expect(getEnvironmentIdentityRecord(exact)).resolves.toBe("prior");
  await setEnvironmentIdentity(exact, { name: "next", uid: "next-uid" });
  await setEnvironmentIdentity(exact, null);
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/GetEnvironmentIdentityRecord",
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/SetEnvironmentIdentity",
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/SetEnvironmentIdentity",
  ]);
  expect(fetchMock.mock.calls[1]![1].method).toBe("POST");
  expect(JSON.parse(fetchMock.mock.calls[1]![1].body)).toEqual({
    environmentUid: "opaque-uid",
    actingIdentityUid: "next-uid",
  });
  expect(JSON.parse(fetchMock.mock.calls[2]![1].body)).toEqual({ environmentUid: "opaque-uid" });
});

it("reads exact-target Runtime diagnostics and preserves lifecycle cursors", async () => {
  const fetchMock = vi.fn().mockResolvedValue(
    Response.json({
      environmentUid: "sandbox-uid",
      incarnationUid: "fixture-incarnation",
      observedAt: "2026-01-01T00:00:00Z",
      status: {
        environment_runtime_boot_id: "fixture-boot",
        lifecycle: {
          desired_mode: "ENVIRONMENT_RUNTIME_LIFECYCLE_MODE_QUIESCING",
          desired_generation: "9223372036854775809",
          progress_generation: "7",
          progress_available: true,
          progress_current: false,
          stage: "ENVIRONMENT_RUNTIME_LIFECYCLE_STAGE_FLUSHING",
          blocker: {
            kind: "ENVIRONMENT_RUNTIME_LIFECYCLE_BLOCKER_KIND_INGRESS_ACKNOWLEDGEMENT",
            journal_seal_cursor: "9223372036854775811",
            acknowledgement_cursor: "9223372036854775810",
          },
        },
      },
    })
  );
  vi.stubGlobal("fetch", connectFetch(fetchMock));

  const statusTarget = { name: "test", uid: "sandbox-uid" };
  const status = await getRuntimeDiagnostics(statusTarget);

  expect(fetchMock).toHaveBeenCalledTimes(1);
  const [url, init] = fetchMock.mock.calls[0]!;
  expect(JSON.parse(init.body)).toEqual({ environmentUid: "sandbox-uid" });
  expect(url).toBe("/upstream/environments/agentplane.environments.v1.EnvironmentService/GetRuntimeDiagnostics");
  expect(new Headers(init.headers).get("Accept")).toBe("application/json");
  expect(status.environmentRuntimeBootId).toBe("fixture-boot");
  expect(status.lifecycle?.desiredMode).toBe(EnvironmentRuntimeLifecycleMode.QUIESCING);
  expect(status.lifecycle?.desiredGeneration).toBe(9223372036854775809n);
  expect(status.lifecycle?.blocker?.kind).toBe(EnvironmentRuntimeLifecycleBlockerKind.INGRESS_ACKNOWLEDGEMENT);
  expect(status.lifecycle?.blocker?.journalSealCursor).toBe(9223372036854775811n);
  expect(status.processes).toEqual([]);
});

it.each([
  { label: "UID", environmentUid: "replacement-uid" },
  { label: "missing UID", environmentUid: undefined },
  { label: "missing incarnation", incarnationUid: "" },
  { label: "missing observation", observedAt: undefined },
  { label: "invalid observation", observedAt: "not-a-timestamp" },
  { label: "missing boot ID", status: {} },
])("refuses mismatched or incomplete Runtime evidence: $label", async ({ label, ...invalid }) => {
  vi.stubGlobal(
    "fetch",
    connectFetch(
      vi.fn().mockResolvedValue(
        Response.json({
          environmentUid: "sandbox-uid",
          incarnationUid: "fixture-incarnation",
          observedAt: "2026-01-01T00:00:00Z",
          status: { environmentRuntimeBootId: "fixture-boot" },
          ...invalid,
        })
      )
    )
  );
  await expect(getRuntimeDiagnostics({ name: "test", uid: "sandbox-uid" }), label).rejects.toThrow();
});

it("requires the Environment UID before requesting diagnostics", async () => {
  const fetchMock = vi.fn();
  vi.stubGlobal("fetch", connectFetch(fetchMock));
  await expect(getRuntimeDiagnostics({ name: "test", uid: "" })).rejects.toThrow();
  expect(fetchMock).not.toHaveBeenCalled();
});

it("keeps proxy and backend diagnostics failures readable", async () => {
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce(Response.json({ detail: "Runner is unavailable" }, { status: 503 }))
    .mockResolvedValueOnce(Response.json({ code: 14, message: "Runner is unavailable" }, { status: 503 }));
  vi.stubGlobal("fetch", connectFetch(fetchMock));

  const statusTarget = { name: "test", uid: "sandbox-uid" };
  await expect(getRuntimeDiagnostics(statusTarget)).rejects.toMatchObject({ code: 14 });
  await expect(getRuntimeDiagnostics(statusTarget)).rejects.toMatchObject({
    code: 14,
    rawMessage: "Runner is unavailable",
  });
});

it("reads the complete Runtime assignment inventory across tokenized pages", async () => {
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce(
      Response.json({
        items: [
          {
            environmentUid: "first-uid",
            environmentName: "first",
            generation: "9223372036854775809",
            incarnationUid: "first-pod",
            host: "10.0.0.1",
            port: 7443,
            expectedPeerUri: "spiffe://agentplane.test/first",
            admission: "RUNTIME_ADMISSION_SERVING",
            acceptedBootId: "first-boot",
          },
        ],
        nextPageToken: "next/page",
      })
    )
    .mockResolvedValueOnce(
      Response.json({
        items: [
          {
            environmentUid: "second-uid",
            environmentName: "second",
            generation: "3",
            incarnationUid: "second-pod",
            host: "10.0.0.2",
            port: 7443,
            expectedPeerUri: "spiffe://agentplane.test/second",
            admission: "RUNTIME_ADMISSION_DRAINING",
            acceptedBootId: "second-boot",
          },
        ],
        nextPageToken: "",
      })
    );
  vi.stubGlobal("fetch", connectFetch(fetchMock));

  const { items: assignments } = await listRuntimeAssignments();

  expect(assignments).toHaveLength(2);
  expect(assignments[0]?.generation).toBe(9223372036854775809n);
  expect(assignments[1]?.admission).toBe(RuntimeAdmission.DRAINING);
  expect(fetchMock.mock.calls.map(([, init]) => JSON.parse(init.body))).toEqual([
    { limit: 100 },
    { limit: 100, pageToken: "next/page" },
  ]);
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/ListRuntimeAssignments",
    "/upstream/environments/agentplane.environments.v1.EnvironmentService/ListRuntimeAssignments",
  ]);
});

it("stops when the Runtime assignment page token repeats", async () => {
  const fetchMock = vi.fn(() => Promise.resolve(Response.json({ items: [], nextPageToken: "same" })));
  vi.stubGlobal("fetch", connectFetch(fetchMock));

  await expect(listRuntimeAssignments()).rejects.toThrow("repeated a Runtime assignment page token");
  expect(fetchMock).toHaveBeenCalledTimes(2);
});
