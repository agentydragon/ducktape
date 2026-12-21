// @vitest-environment happy-dom
import { connectProtoResponse } from "../testing/connect_proto";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import { Code, ConnectError } from "@connectrpc/connect";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { afterEach, expect, it, vi } from "vitest";

import {
  EnvironmentRuntimeLifecycleBlockerKind,
  EnvironmentRuntimeLifecycleMode,
  EnvironmentRuntimeLifecycleStage,
  EnvironmentRuntimeStatusSchema,
} from "../../../proto/session_pb";
import {
  EnvironmentService,
  CreateEnvironmentRequestSchema,
  RuntimeAdmission,
  ResumeOutcome,
  CreateVolumeRequestSchema,
  DeleteVolumeRequestSchema,
  ListVolumesRequestSchema,
  ListVolumesResponseSchema,
  VolumeSchema,
} from "../../../environments/v1/environment_service_pb";
import { PolicyService } from "../../../policy/v1/policy_service_pb";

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
  vi.stubGlobal("fetch", fetchMock);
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
  vi.stubGlobal("fetch", fetchMock);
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
  const calls: { method: string; request: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("policy", PolicyService.method.createIdentity, (input) => {
        calls.push({ method: "CreateIdentity", request: input });
        return create(PolicyService.method.createIdentity.output, {
          identity: { identity: { namespace: "policies", name: "launched", uid: "identity-uid" } },
        });
      }),
      rpcRoute("policy", PolicyService.method.grantIdentityPolicyBinding, (input) => {
        calls.push({ method: "GrantIdentityPolicyBinding", request: input });
        return create(PolicyService.method.grantIdentityPolicyBinding.output, { binding: {} });
      }),
      rpcRoute("environments", EnvironmentService.method.createEnvironment, (input) => {
        calls.push({ method: "CreateEnvironment", request: input });
        return create(EnvironmentService.method.createEnvironment.output, { name: "launched", uid: "sandbox-uid" });
      }),
    ])
  );

  await expect(launchEnvironment(request, request.name, ["test-basic", "test-packages"])).resolves.toEqual({
    name: "launched",
    uid: "sandbox-uid",
  });

  expect(calls.map(({ method }) => method)).toEqual([
    "CreateIdentity",
    "GrantIdentityPolicyBinding",
    "CreateEnvironment",
  ]);
  expect(calls.map(({ request }) => request)).toMatchObject([
    { name: "launched", description: "Agent of Sandbox launched, launched from the app." },
    { identityUid: "identity-uid", policySets: ["test-basic", "test-packages"] },
    {
      name: "launched",
      template: "test-template",
      preset: "test-preset",
      inboxTags: ["test-group"],
      actingIdentityUid: "identity-uid",
    },
  ]);
});

it.each([Code.DeadlineExceeded, Code.Unavailable, Code.ResourceExhausted])(
  "keeps the Identity after an Environment create RPC failure with code %i",
  async (code) => {
    const request = create(CreateEnvironmentRequestSchema, {
      name: `uncertain-${code}`,
      template: "test-template",
    });
    const calls: string[] = [];
    vi.stubGlobal(
      "fetch",
      rpcFetch([
        rpcRoute("policy", PolicyService.method.createIdentity, () => {
          calls.push("CreateIdentity");
          return create(PolicyService.method.createIdentity.output, {
            identity: { identity: { namespace: "policies", name: request.name, uid: "identity-uid" } },
          });
        }),
        rpcRoute("policy", PolicyService.method.grantIdentityPolicyBinding, () => {
          calls.push("GrantIdentityPolicyBinding");
          return create(PolicyService.method.grantIdentityPolicyBinding.output, { binding: {} });
        }),
        rpcRoute("environments", EnvironmentService.method.createEnvironment, () => {
          calls.push("CreateEnvironment");
          throw new ConnectError("unknown result", code);
        }),
      ])
    );

    await expect(launchEnvironment(request, request.name, ["test-basic"])).rejects.toMatchObject({ code });
    expect(calls).toEqual(["CreateIdentity", "GrantIdentityPolicyBinding", "CreateEnvironment"]);
  }
);

it("deletes the Identity after a definite Environment create refusal", async () => {
  const request = create(CreateEnvironmentRequestSchema, {
    name: "rejected",
    template: "test-template",
  });
  const calls: string[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("policy", PolicyService.method.createIdentity, () => {
        calls.push("CreateIdentity");
        return create(PolicyService.method.createIdentity.output, {
          identity: { identity: { namespace: "policies", name: "rejected", uid: "identity-uid" } },
        });
      }),
      rpcRoute("policy", PolicyService.method.grantIdentityPolicyBinding, () => {
        calls.push("GrantIdentityPolicyBinding");
        return create(PolicyService.method.grantIdentityPolicyBinding.output, { binding: {} });
      }),
      rpcRoute("environments", EnvironmentService.method.createEnvironment, () => {
        calls.push("CreateEnvironment");
        throw new ConnectError("invalid request", Code.InvalidArgument);
      }),
      rpcRoute("policy", PolicyService.method.deleteIdentity, () => {
        calls.push("DeleteIdentity");
        return create(PolicyService.method.deleteIdentity.output, {});
      }),
    ])
  );

  await expect(launchEnvironment(request, request.name, ["test-basic"])).rejects.toMatchObject({ code: 3 });
  expect(calls).toEqual(["CreateIdentity", "GrantIdentityPolicyBinding", "CreateEnvironment", "DeleteIdentity"]);
});

it("sends the generated exact target to EnvironmentService over Connect", async () => {
  const target = { name: "box", uid: "opaque-uid" };
  const calls: { method: string; request: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("environments", EnvironmentService.method.suspendEnvironment, (request) => {
        calls.push({ method: "SuspendEnvironment", request });
        return create(EnvironmentService.method.suspendEnvironment.output, {});
      }),
      rpcRoute("environments", EnvironmentService.method.resumeEnvironment, (request) => {
        calls.push({ method: "ResumeEnvironment", request });
        return create(EnvironmentService.method.resumeEnvironment.output, {
          environmentUid: "opaque-uid",
          outcome: ResumeOutcome.REQUESTED,
        });
      }),
      rpcRoute("environments", EnvironmentService.method.setEnvironmentIdleSuspend, (request) => {
        calls.push({ method: "SetEnvironmentIdleSuspend", request });
        return create(EnvironmentService.method.setEnvironmentIdleSuspend.output, {});
      }),
      rpcRoute("environments", EnvironmentService.method.deleteEnvironment, (request) => {
        calls.push({ method: "DeleteEnvironment", request });
        return create(EnvironmentService.method.deleteEnvironment.output, {});
      }),
    ])
  );
  await suspendEnvironment(target);
  await resumeSandbox(target);
  await setEnvironmentIdleSuspend(target, 90);
  await deleteEnvironment(target);
  expect(calls.map(({ method }) => method)).toEqual([
    "SuspendEnvironment",
    "ResumeEnvironment",
    "SetEnvironmentIdleSuspend",
    "DeleteEnvironment",
  ]);
  expect(calls.map(({ request }) => request)).toMatchObject([
    { environmentUid: "opaque-uid" },
    { environmentUid: "opaque-uid" },
    { environmentUid: "opaque-uid", idleSuspendAfter: { seconds: 90n } },
    { environmentUid: "opaque-uid" },
  ]);
});

it("reads the current credential and patches an exact stopped Environment identity", async () => {
  const exact = { name: "box", uid: "opaque-uid" };
  const calls: { method: string; request: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("environments", EnvironmentService.method.getEnvironmentIdentityRecord, (request) => {
        calls.push({ method: "GetEnvironmentIdentityRecord", request });
        return create(EnvironmentService.method.getEnvironmentIdentityRecord.output, {
          identity: { name: "prior", uid: "prior-uid" },
        });
      }),
      rpcRoute("environments", EnvironmentService.method.setEnvironmentIdentity, (request) => {
        calls.push({ method: "SetEnvironmentIdentity", request });
        return create(EnvironmentService.method.setEnvironmentIdentity.output, {});
      }),
    ])
  );
  await expect(getEnvironmentIdentityRecord(exact)).resolves.toBe("prior");
  await setEnvironmentIdentity(exact, { name: "next", uid: "next-uid" });
  await setEnvironmentIdentity(exact, null);
  expect(calls.map(({ method }) => method)).toEqual([
    "GetEnvironmentIdentityRecord",
    "SetEnvironmentIdentity",
    "SetEnvironmentIdentity",
  ]);
  expect(calls.map(({ request }) => request)).toMatchObject([
    { environmentUid: "opaque-uid" },
    { environmentUid: "opaque-uid", actingIdentityUid: "next-uid" },
    { environmentUid: "opaque-uid" },
  ]);
});

it("reads exact-target Runtime diagnostics and preserves lifecycle cursors", async () => {
  const requests: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("environments", EnvironmentService.method.getRuntimeDiagnostics, (request) => {
        requests.push(request);
        return create(EnvironmentService.method.getRuntimeDiagnostics.output, {
          environmentUid: "sandbox-uid",
          incarnationUid: "fixture-incarnation",
          observedAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")),
          status: create(EnvironmentRuntimeStatusSchema, {
            environmentRuntimeBootId: "fixture-boot",
            lifecycle: {
              desiredMode: EnvironmentRuntimeLifecycleMode.QUIESCING,
              desiredGeneration: 9223372036854775809n,
              progressGeneration: 7n,
              progressAvailable: true,
              progressCurrent: false,
              stage: EnvironmentRuntimeLifecycleStage.FLUSHING,
              blocker: {
                kind: EnvironmentRuntimeLifecycleBlockerKind.INGRESS_ACKNOWLEDGEMENT,
                journalSealCursor: 9223372036854775811n,
                acknowledgementCursor: 9223372036854775810n,
              },
            },
          }),
        });
      }),
    ])
  );

  const statusTarget = { name: "test", uid: "sandbox-uid" };
  const status = await getRuntimeDiagnostics(statusTarget);

  expect(requests).toMatchObject([{ environmentUid: "sandbox-uid" }]);
  expect(status.environmentRuntimeBootId).toBe("fixture-boot");
  expect(status.lifecycle?.desiredMode).toBe(EnvironmentRuntimeLifecycleMode.QUIESCING);
  expect(status.lifecycle?.desiredGeneration).toBe(9223372036854775809n);
  expect(status.lifecycle?.blocker?.kind).toBe(EnvironmentRuntimeLifecycleBlockerKind.INGRESS_ACKNOWLEDGEMENT);
  expect(status.lifecycle?.blocker?.journalSealCursor).toBe(9223372036854775811n);
  expect(status.processes).toEqual([]);
});

it.each([
  { label: "UID", environmentUid: "replacement-uid" },
  { label: "missing UID", environmentUid: "" },
  { label: "missing incarnation", incarnationUid: "" },
  { label: "missing observation", missingObservation: true },
  { label: "missing boot ID", missingBootId: true },
])("refuses mismatched or incomplete Runtime evidence: $label", async (invalid) => {
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("environments", EnvironmentService.method.getRuntimeDiagnostics, () => {
        return create(EnvironmentService.method.getRuntimeDiagnostics.output, {
          environmentUid: invalid.environmentUid ?? "sandbox-uid",
          incarnationUid: invalid.incarnationUid ?? "fixture-incarnation",
          observedAt: invalid.missingObservation ? undefined : timestampFromDate(new Date("2026-01-01T00:00:00Z")),
          status: invalid.missingBootId
            ? create(EnvironmentRuntimeStatusSchema, {})
            : create(EnvironmentRuntimeStatusSchema, { environmentRuntimeBootId: "fixture-boot" }),
        });
      }),
    ])
  );
  await expect(getRuntimeDiagnostics({ name: "test", uid: "sandbox-uid" }), invalid.label).rejects.toThrow(
    "incomplete or mismatched Runtime evidence"
  );
});

it("rejects a truncated binary diagnostics response", async () => {
  vi.stubGlobal("fetch", async () => connectProtoResponse(new Uint8Array([10, 5, 1])));
  await expect(getRuntimeDiagnostics({ name: "test", uid: "sandbox-uid" })).rejects.toThrow();
});

it("requires the Environment UID before requesting diagnostics", async () => {
  const fetchMock = vi.fn<typeof fetch>();
  vi.stubGlobal("fetch", fetchMock);
  await expect(getRuntimeDiagnostics({ name: "test", uid: "" })).rejects.toThrow();
  expect(fetchMock).not.toHaveBeenCalled();
});

it("keeps backend diagnostics failures readable", async () => {
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("environments", EnvironmentService.method.getRuntimeDiagnostics, () => {
        throw new ConnectError("Runner is unavailable", Code.Unavailable);
      }),
    ])
  );
  await expect(getRuntimeDiagnostics({ name: "test", uid: "sandbox-uid" })).rejects.toMatchObject({
    code: Code.Unavailable,
    rawMessage: "Runner is unavailable",
  });
});

it("reads the complete Runtime assignment inventory across tokenized pages", async () => {
  const requests: unknown[] = [];
  let page = 0;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("environments", EnvironmentService.method.listRuntimeAssignments, (request) => {
        requests.push(request);
        const response =
          page++ === 0
            ? {
                items: [
                  {
                    environmentUid: "first-uid",
                    environmentName: "first",
                    generation: 9223372036854775809n,
                    incarnationUid: "first-pod",
                    host: "10.0.0.1",
                    port: 7443,
                    expectedPeerUri: "spiffe://agentplane.test/first",
                    admission: RuntimeAdmission.SERVING,
                    acceptedBootId: "first-boot",
                  },
                ],
                nextPageToken: "next/page",
              }
            : {
                items: [
                  {
                    environmentUid: "second-uid",
                    environmentName: "second",
                    generation: 3n,
                    incarnationUid: "second-pod",
                    host: "10.0.0.2",
                    port: 7443,
                    expectedPeerUri: "spiffe://agentplane.test/second",
                    admission: RuntimeAdmission.DRAINING,
                    acceptedBootId: "second-boot",
                  },
                ],
              };
        return create(EnvironmentService.method.listRuntimeAssignments.output, response);
      }),
    ])
  );

  const { items: assignments } = await listRuntimeAssignments();

  expect(assignments).toHaveLength(2);
  expect(assignments[0]?.generation).toBe(9223372036854775809n);
  expect(assignments[1]?.admission).toBe(RuntimeAdmission.DRAINING);
  expect(requests).toMatchObject([{ limit: 100 }, { limit: 100, pageToken: "next/page" }]);
});

it("stops when the Runtime assignment page token repeats", async () => {
  let calls = 0;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("environments", EnvironmentService.method.listRuntimeAssignments, () => {
        calls++;
        return create(EnvironmentService.method.listRuntimeAssignments.output, { nextPageToken: "same" });
      }),
    ])
  );

  await expect(listRuntimeAssignments()).rejects.toThrow("repeated a Runtime assignment page token");
  expect(calls).toBe(2);
});
