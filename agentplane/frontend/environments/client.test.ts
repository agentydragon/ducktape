// @vitest-environment happy-dom
import { VolumeLayout, VolumePurpose } from "../../proto/volume_pb";
import { connectProtoResponse } from "../testing/connect_proto";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import { Code, ConnectError } from "@connectrpc/connect";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { afterEach, expect, it, vi } from "vitest";

import {
  EnvironmentService,
  CreateEnvironmentRequestSchema,
  ResumeOutcome,
  CreateVolumeRequestSchema,
  CreateVolumeResponseSchema,
  DeleteVolumeRequestSchema,
  KubernetesVolumeState as State,
  VolumeSchema,
} from "../../controlplane/environments/api/environment_service_pb";
import { PolicyService } from "../../policy/api/policy_service_pb";

import {
  launchEnvironment,
  resumeEnvironment,
  suspendEnvironment,
  deleteEnvironment,
  deleteVolume,
  createVolume,
  setEnvironmentIdentity,
  setEnvironmentIdleSuspend,
} from "./client";

afterEach(() => vi.unstubAllGlobals());

it("sends retained volume mutations once over binary Connect", async () => {
  const fields = {
    uid: "98f6fba0-f271-4533-a721-b15667023ab1",
    purpose: VolumePurpose.WORKSPACE,
    poolUid: "pool-a",
    layout: VolumeLayout.DIRECTORY_TREE,
    capacityBytes: 9007199254740993n,
  };
  const allocation = create(CreateVolumeRequestSchema, fields);
  const created = create(VolumeSchema, {
    ...fields,
    backing: { case: "kubernetes", value: { claimUid: "pinned", state: State.BOUND } },
  });
  const fetchMock = vi
    .fn<typeof fetch>()
    .mockResolvedValueOnce(
      connectProtoResponse(
        toBinary(CreateVolumeResponseSchema, create(CreateVolumeResponseSchema, { volume: created }))
      )
    )
    .mockResolvedValueOnce(connectProtoResponse(new Uint8Array()));
  vi.stubGlobal("fetch", fetchMock);
  expect(await createVolume(allocation)).toEqual(created);
  await deleteVolume(allocation.uid);

  const requests = fetchMock.mock.calls.map(([input, init]) => new Request(input, init));
  const prefix = "/upstream/environments/agentplane.environments.v1.EnvironmentService/";
  expect(requests.map((request) => new URL(request.url).pathname)).toEqual(
    ["CreateVolume", "DeleteVolume"].map((method) => prefix + method)
  );
  for (const request of requests) {
    expect(request.method).toBe("POST");
    expect(request.headers.get("content-type")).toBe("application/proto");
    expect(request.headers.get("Connect-Protocol-Version")).toBe("1");
  }
  const bodies = await Promise.all(requests.map(async (request) => new Uint8Array(await request.arrayBuffer())));
  expect(fromBinary(CreateVolumeRequestSchema, bodies[0]!)).toEqual(allocation);
  expect(fromBinary(DeleteVolumeRequestSchema, bodies[1]!).uid).toBe(allocation.uid);
});

it.each(["", "other"])("rejects an unconfirmed CreateVolume reply with UID %j", async (uid) => {
  const response = create(CreateVolumeResponseSchema, {
    volume: { uid, backing: { case: "kubernetes", value: { claimUid: "pinned", state: State.BOUND } } },
  });
  const fetchMock = vi.fn().mockResolvedValue(connectProtoResponse(toBinary(CreateVolumeResponseSchema, response)));
  vi.stubGlobal("fetch", fetchMock);
  await expect(createVolume(create(CreateVolumeRequestSchema, { uid: "expected" }))).rejects.toThrow(
    "Unexpected volume UID"
  );
  expect(fetchMock).toHaveBeenCalledOnce();
});

it("surfaces an unconfirmed deletion without replaying it over JSON", async () => {
  const fetchMock = vi
    .fn()
    .mockResolvedValue(Response.json({ code: "unavailable", message: "PVC still terminating" }, { status: 503 }));
  vi.stubGlobal("fetch", fetchMock);
  await expect(deleteVolume("volume-a")).rejects.toMatchObject({ rawMessage: "PVC still terminating" });
  expect(fetchMock).toHaveBeenCalledOnce();
});

it("launches through the operator APIs with the exact picked PolicySets, allocating as the new Identity", async () => {
  const request = create(CreateEnvironmentRequestSchema, {
    name: "launched",
    spec: { harnessStoreUid: "test-store" },
    preset: "test-preset",
  });
  const calls: { method: string; request: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(PolicyService.method.createIdentity, (input) => {
        calls.push({ method: "CreateIdentity", request: input });
        return create(PolicyService.method.createIdentity.output, {
          identity: { identity: { namespace: "policies", name: "launched", uid: "identity-uid" } },
        });
      }),
      rpcRoute(PolicyService.method.grantIdentityPolicyBinding, (input) => {
        calls.push({ method: "GrantIdentityPolicyBinding", request: input });
        return create(PolicyService.method.grantIdentityPolicyBinding.output, { binding: {} });
      }),
      rpcRoute(EnvironmentService.method.createEnvironment, (input) => {
        calls.push({ method: "CreateEnvironment", request: input });
        return create(EnvironmentService.method.createEnvironment.output, { name: "launched", uid: "environment-uid" });
      }),
    ])
  );

  const allocate = async (identityUid: string) => {
    calls.push({ method: "allocate", request: { identityUid } });
  };
  await expect(launchEnvironment(request, request.name, ["test-basic", "test-packages"], allocate)).resolves.toEqual({
    name: "launched",
    uid: "environment-uid",
  });

  expect(calls.map(({ method }) => method)).toEqual([
    "CreateIdentity",
    "GrantIdentityPolicyBinding",
    "allocate",
    "CreateEnvironment",
  ]);
  expect(calls.map(({ request }) => request)).toMatchObject([
    { name: "launched", description: "Agent of Environment launched, launched from the app." },
    { identityUid: "identity-uid", policySets: ["test-basic", "test-packages"] },
    { identityUid: "identity-uid" },
    {
      name: "launched",
      spec: { harnessStoreUid: "test-store" },
      preset: "test-preset",
      actingIdentityUid: "identity-uid",
    },
  ]);
});

it.each([Code.DeadlineExceeded, Code.Unavailable, Code.ResourceExhausted])(
  "keeps the Identity after an Environment create RPC failure with code %i",
  async (code) => {
    const request = create(CreateEnvironmentRequestSchema, {
      name: `uncertain-${code}`,
    });
    const calls: string[] = [];
    vi.stubGlobal(
      "fetch",
      rpcFetch([
        rpcRoute(PolicyService.method.createIdentity, () => {
          calls.push("CreateIdentity");
          return create(PolicyService.method.createIdentity.output, {
            identity: { identity: { namespace: "policies", name: request.name, uid: "identity-uid" } },
          });
        }),
        rpcRoute(PolicyService.method.grantIdentityPolicyBinding, () => {
          calls.push("GrantIdentityPolicyBinding");
          return create(PolicyService.method.grantIdentityPolicyBinding.output, { binding: {} });
        }),
        rpcRoute(EnvironmentService.method.createEnvironment, () => {
          calls.push("CreateEnvironment");
          throw new ConnectError("unknown result", code);
        }),
      ])
    );

    await expect(launchEnvironment(request, request.name, ["test-basic"], null)).rejects.toMatchObject({ code });
    expect(calls).toEqual(["CreateIdentity", "GrantIdentityPolicyBinding", "CreateEnvironment"]);
  }
);

it("deletes the Identity after a definite Environment create refusal when the launch allocates nothing", async () => {
  const request = create(CreateEnvironmentRequestSchema, {
    name: "rejected",
  });
  const calls: string[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(PolicyService.method.createIdentity, () => {
        calls.push("CreateIdentity");
        return create(PolicyService.method.createIdentity.output, {
          identity: { identity: { namespace: "policies", name: "rejected", uid: "identity-uid" } },
        });
      }),
      rpcRoute(PolicyService.method.grantIdentityPolicyBinding, () => {
        calls.push("GrantIdentityPolicyBinding");
        return create(PolicyService.method.grantIdentityPolicyBinding.output, { binding: {} });
      }),
      rpcRoute(EnvironmentService.method.createEnvironment, () => {
        calls.push("CreateEnvironment");
        throw new ConnectError("invalid request", Code.InvalidArgument);
      }),
      rpcRoute(PolicyService.method.deleteIdentity, () => {
        calls.push("DeleteIdentity");
        return create(PolicyService.method.deleteIdentity.output, {});
      }),
    ])
  );

  await expect(launchEnvironment(request, request.name, ["test-basic"], null)).rejects.toMatchObject({
    code: Code.InvalidArgument,
  });
  expect(calls).toEqual(["CreateIdentity", "GrantIdentityPolicyBinding", "CreateEnvironment", "DeleteIdentity"]);
});

it("keeps the Identity after a definite Environment create refusal, since its Volumes belong to it", async () => {
  const request = create(CreateEnvironmentRequestSchema, {
    name: "rejected",
  });
  const calls: string[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(PolicyService.method.createIdentity, () => {
        calls.push("CreateIdentity");
        return create(PolicyService.method.createIdentity.output, {
          identity: { identity: { namespace: "policies", name: "rejected", uid: "identity-uid" } },
        });
      }),
      rpcRoute(PolicyService.method.grantIdentityPolicyBinding, () => {
        calls.push("GrantIdentityPolicyBinding");
        return create(PolicyService.method.grantIdentityPolicyBinding.output, { binding: {} });
      }),
      rpcRoute(EnvironmentService.method.createEnvironment, () => {
        calls.push("CreateEnvironment");
        throw new ConnectError("invalid request", Code.InvalidArgument);
      }),
      rpcRoute(PolicyService.method.deleteIdentity, () => {
        calls.push("DeleteIdentity");
        return create(PolicyService.method.deleteIdentity.output, {});
      }),
    ])
  );

  await expect(launchEnvironment(request, request.name, ["test-basic"], async () => {})).rejects.toMatchObject({
    code: Code.InvalidArgument,
  });
  expect(calls).toEqual(["CreateIdentity", "GrantIdentityPolicyBinding", "CreateEnvironment"]);
});

it("deletes the Identity, allocating nothing, after a definite grant refusal", async () => {
  const request = create(CreateEnvironmentRequestSchema, { name: "ungranted" });
  const calls: string[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(PolicyService.method.createIdentity, () => {
        calls.push("CreateIdentity");
        return create(PolicyService.method.createIdentity.output, {
          identity: { identity: { namespace: "policies", name: "ungranted", uid: "identity-uid" } },
        });
      }),
      rpcRoute(PolicyService.method.grantIdentityPolicyBinding, () => {
        calls.push("GrantIdentityPolicyBinding");
        throw new ConnectError("unknown policy set", Code.FailedPrecondition);
      }),
      rpcRoute(PolicyService.method.deleteIdentity, () => {
        calls.push("DeleteIdentity");
        return create(PolicyService.method.deleteIdentity.output, {});
      }),
    ])
  );

  const allocate = vi.fn(async () => {});
  await expect(launchEnvironment(request, request.name, ["test-basic"], allocate)).rejects.toMatchObject({
    code: Code.FailedPrecondition,
  });
  expect(calls).toEqual(["CreateIdentity", "GrantIdentityPolicyBinding", "DeleteIdentity"]);
  expect(allocate).not.toHaveBeenCalled();
});

it("sends the generated exact target to EnvironmentService over Connect", async () => {
  const target = { name: "box", uid: "opaque-uid" };
  const calls: { method: string; request: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(EnvironmentService.method.suspendEnvironment, (request) => {
        calls.push({ method: "SuspendEnvironment", request });
        return create(EnvironmentService.method.suspendEnvironment.output, {});
      }),
      rpcRoute(EnvironmentService.method.resumeEnvironment, (request) => {
        calls.push({ method: "ResumeEnvironment", request });
        return create(EnvironmentService.method.resumeEnvironment.output, {
          environmentUid: "opaque-uid",
          outcome: ResumeOutcome.REQUESTED,
        });
      }),
      rpcRoute(EnvironmentService.method.setEnvironmentIdleSuspend, (request) => {
        calls.push({ method: "SetEnvironmentIdleSuspend", request });
        return create(EnvironmentService.method.setEnvironmentIdleSuspend.output, {});
      }),
      rpcRoute(EnvironmentService.method.deleteEnvironment, (request) => {
        calls.push({ method: "DeleteEnvironment", request });
        return create(EnvironmentService.method.deleteEnvironment.output, {});
      }),
    ])
  );
  await suspendEnvironment(target);
  await resumeEnvironment(target);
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

it("sets and clears the Identity on the exact stopped Environment", async () => {
  const exact = { name: "box", uid: "opaque-uid" };
  const requests: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(EnvironmentService.method.setEnvironmentIdentity, (request) => {
        requests.push(request);
        return create(EnvironmentService.method.setEnvironmentIdentity.output, {});
      }),
    ])
  );
  await setEnvironmentIdentity(exact, { name: "next", uid: "next-uid" });
  await setEnvironmentIdentity(exact, null);
  expect(requests).toMatchObject([
    { environmentUid: exact.uid, actingIdentityUid: "next-uid" },
    { environmentUid: exact.uid },
  ]);
});
