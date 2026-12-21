import { create } from "@bufbuild/protobuf";
import { afterEach, expect, it, vi } from "vitest";

import { Code, ConnectError } from "@connectrpc/connect";
import { ErrorInfoSchema, PreconditionFailureSchema } from "../../../../google/rpc/error_details_pb";
import { PolicyService, IdentitySchema } from "../../../policy/v1/policy_service_pb";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import { checkIdentityDelete, deleteIdentity } from "./client";

const identity = create(IdentitySchema, { identity: { namespace: "fake-policies", name: "fake agent", uid: "uid-1" } });
afterEach(() => vi.unstubAllGlobals());

function answer(error?: ConnectError) {
  const method = PolicyService.method.deleteIdentity;
  const handler = vi.fn(() => {
    if (error) throw error;
    return create(method.output);
  });
  vi.stubGlobal("fetch", rpcFetch([rpcRoute("policy", method, handler)]));
  return handler;
}

it.each([
  ["deletes", deleteIdentity, { case: "deleted" }, false],
  ["dry-runs", checkIdentityDelete, { case: "allowed" }, true],
] as const)("%s the exact incarnation through Connect", async (_, call, outcome, validateOnly) => {
  const handler = answer();
  expect(await call(identity)).toEqual(outcome);
  expect(handler).toHaveBeenCalledWith(
    create(PolicyService.method.deleteIdentity.input, { uid: "uid-1", validateOnly }),
    expect.any(AbortSignal)
  );
});

it("names the bindings and credentials a refusal's PreconditionFailure lists", async () => {
  answer(
    new ConnectError("refused", Code.FailedPrecondition, undefined, [
      { desc: ErrorInfoSchema, value: { reason: "other" } },
      {
        desc: PreconditionFailureSchema,
        value: {
          violations: [
            { type: "PolicyBinding", subject: "standing-grant", description: "names it" },
            { type: "WorkloadCredential", subject: "fake-workloads/standing-agent", description: "acts as it" },
            { type: "Sandbox", subject: "not-a-reference" },
          ],
        },
      },
    ])
  );
  expect(await deleteIdentity(identity)).toEqual({
    case: "referenced",
    references: [
      { kind: "PolicyBinding", name: "standing-grant" },
      { kind: "WorkloadCredential", name: "fake-workloads/standing-agent" },
    ],
  });
});

it.each([
  [Code.FailedPrecondition, "Identity is managed by Flux"],
  [Code.Unavailable, "service unavailable"],
] as const)("reports any other failure", async (code, error) => {
  answer(new ConnectError(error, code));
  expect(await deleteIdentity(identity)).toEqual({ case: "failed", error });
});
