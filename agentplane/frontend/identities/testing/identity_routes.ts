/** Mock Policy Service, with the Action policy and egress decisions of each Identity. */
import { create, fromJson, type JsonValue } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  ActionService,
  CallerActionPolicySchema,
  WatchActionPolicyResponseSchema,
} from "../../../action_service/api/action_service_pb";
import { EgressAdminService, WatchDecisionsResponseSchema } from "../../../egress/api/egress_admin_pb";
import {
  PolicyService,
  WatchPolicyBindingsResponseSchema,
  WatchPolicySetsResponseSchema,
} from "../../../policy/api/policy_service_pb";
import { bindingSubjectIdentityUid } from "../../policy/metadata";
import { POLICY_SETS } from "../../policy/testing/policies";
import { DECISIONS, actionPolicy } from "../../testing/egress";
import { rpcRoute, type Route } from "../../testing/fetch_mock";
import { liveRpcWatch, publishStreams, rpcWatch } from "../../testing/network";
import { SceneFlags } from "../../testing/scene_flags";
import { addIdentity, deleteIdentity, identities, identityBindings } from "./identities";

export const identityFlags: SceneFlags<"identityStreamDropped"> = new SceneFlags();

/** An Identity's Action policy rules (`auto_approve_if` as JSON) by UID, in place of the shared `actionPolicy`. */
export const identityActionPolicies: Map<string, JsonValue[]> = new Map();

function fail(code: Code, message: string): never {
  throw new ConnectError(message, code);
}

export const identityRoutes: Route[] = [
  rpcRoute(PolicyService.method.watchPolicyBindings, (input, signal) => {
    const identityUid = input.selector.case === "identityUid" ? input.selector.value : null;
    const bindings =
      identityUid === null
        ? identityBindings
        : identityBindings.filter((item) => bindingSubjectIdentityUid(item) === identityUid);
    return rpcWatch(
      [
        ...bindings.map((value) => create(WatchPolicyBindingsResponseSchema, { frame: { case: "upsert", value } })),
        create(WatchPolicyBindingsResponseSchema, { frame: { case: "caughtUp", value: {} } }),
      ],
      signal
    );
  }),
  rpcRoute(PolicyService.method.watchIdentities, (_input, signal) => {
    if (identityFlags.droppedBefore("identityStreamDropped", PolicyService.method.watchIdentities))
      fail(Code.Unavailable, "the harness dropped this stream");
    return liveRpcWatch(
      PolicyService.method.watchIdentities,
      [
        ...identities.map((value) => ({ frame: { case: "upsert" as const, value } })),
        { frame: { case: "caughtUp" as const, value: {} } },
      ],
      () => identities.map((value) => ({ frame: { case: "upsert" as const, value } })),
      signal,
      identityFlags.has("identityStreamDropped")
    );
  }),
  rpcRoute(PolicyService.method.createIdentity, ({ name }) => {
    const identity = addIdentity(name);
    publishStreams(PolicyService.method.watchIdentities);
    return { identity };
  }),
  rpcRoute(PolicyService.method.grantIdentityPolicyBinding, () => ({ binding: {} })),
  rpcRoute(PolicyService.method.deleteIdentity, (input) => deleteIdentity(input.uid, input.validateOnly)),
  rpcRoute(PolicyService.method.watchPolicySets, (_input, signal) =>
    rpcWatch(
      [
        ...POLICY_SETS.map((value) => create(WatchPolicySetsResponseSchema, { frame: { case: "upsert", value } })),
        create(WatchPolicySetsResponseSchema, { frame: { case: "caughtUp", value: {} } }),
      ],
      signal
    )
  ),
  rpcRoute(ActionService.method.watchActionPolicy, (input, signal) => {
    const identity = {
      name: identities.find((item) => item.identity?.uid === input.identityUid)?.identity?.name ?? "",
      uid: input.identityUid ?? "",
    };
    const rules = identityActionPolicies.get(identity.uid);
    return rpcWatch(
      [
        rules
          ? create(WatchActionPolicyResponseSchema, {
              actionPolicy: fromJson(CallerActionPolicySchema, { identity, synced: true, autoApproveIf: rules }),
            })
          : actionPolicy(identity),
      ],
      signal
    );
  }),
  rpcRoute(EgressAdminService.method.watchDecisions, (input, signal) => {
    const uid = input.filter?.scope.case === "identityUid" ? input.filter.scope.value : undefined;
    const identity = identities.find((item) => item.identity?.uid === uid)?.identity;
    if (!identity?.uid) {
      return fail(Code.InvalidArgument, "Expected the exact test Identity");
    }
    return window.matchMedia("(max-width: 600px)").matches
      ? fail(Code.Unavailable, "the egress proxy did not answer: connection refused")
      : rpcWatch(
          [
            ...DECISIONS.map((decision) =>
              create(WatchDecisionsResponseSchema, {
                frame: { case: "upsert", value: { ...decision, identityUid: identity.uid } },
              })
            ),
            create(WatchDecisionsResponseSchema, { frame: { case: "caughtUp", value: {} } }),
          ],
          signal
        );
  }),
];
