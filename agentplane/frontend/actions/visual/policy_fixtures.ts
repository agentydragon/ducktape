import type { MessageInitShape } from "@bufbuild/protobuf";

import { PolicyService, type PolicyBindingSchema, type PolicySetSchema } from "../../../policy/api/policy_service_pb";
import { AdminAccess_Service } from "../../../policy/api/policy_types_pb";
import { rpcRoute, RpcStream, type RpcRoute } from "../../testing/connect_fetch";

export const policyIdentity = {
  identityUid: "70000000-0000-4000-8000-000000000120",
  identityName: "test-release-worker",
};
// Thirty minutes after the shared visual clock starts.
export const policyExpiry = { seconds: 1738413000n };
export const policySetIdentity = { name: "test-release-review", uid: "70000000-0000-4000-8000-000000000121" };

export const policySetWithRules: MessageInitShape<typeof PolicySetSchema> = {
  identity: policySetIdentity,
  spec: {
    grants: [
      {
        permission: {
          case: "autoApprove",
          value: {
            evaluator: { case: "exactActions", value: {} },
            actions: { "test-releases": { names: ["inspect_artifacts"] } },
          },
        },
      },
      {
        permission: {
          case: "admin",
          value: { services: [AdminAccess_Service.POLICY, AdminAccess_Service.ENVIRONMENTS] },
        },
      },
    ],
  },
};

export const policyBindingIdentity = {
  name: "test-release-grant",
  uid: "70000000-0000-4000-8000-000000000122",
};
export const policyBinding: MessageInitShape<typeof PolicyBindingSchema> = {
  identity: policyBindingIdentity,
  spec: {
    subject: { selector: { case: "identity", value: { uid: policyIdentity.identityUid } } },
    policySetRefs: [{ uid: policySetIdentity.uid }],
  },
};

function snapshot<T>(signal: AbortSignal, ...frames: T[]): RpcStream<T> {
  const body = new ReadableStream<T>({
    start(controller) {
      for (const frame of frames) controller.enqueue(frame);
      signal.addEventListener("abort", () => controller.error(signal.reason), { once: true });
    },
  });
  return new RpcStream(body);
}

const { watchPolicySets, watchPolicyBindings } = PolicyService.method;
export const policyRoutes: RpcRoute[] = [
  rpcRoute(watchPolicySets, (_request, signal) =>
    snapshot<MessageInitShape<typeof watchPolicySets.output>>(
      signal,
      { frame: { case: "upsert", value: policySetWithRules } },
      { frame: { case: "caughtUp", value: {} } }
    )
  ),
  rpcRoute(watchPolicyBindings, (_request, signal) =>
    snapshot<MessageInitShape<typeof watchPolicyBindings.output>>(
      signal,
      { frame: { case: "upsert", value: policyBinding } },
      { frame: { case: "caughtUp", value: {} } }
    )
  ),
];
