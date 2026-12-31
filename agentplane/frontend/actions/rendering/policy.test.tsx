// @vitest-environment happy-dom

import { act } from "react";
import { expect, it, vi } from "vitest";

import { PolicyService } from "../../../policy/api/policy_service_pb";
import { AdminAccess_Service, EnvironmentAccess_Operation } from "../../../policy/api/policy_types_pb";
import { rpcWatchRoute } from "../../testing/rpc_watch";
import { ActionState } from "../../../action_service/api/action_service_pb";
import { formatActionNotification } from "../notifications/index";
import { actionIdentity } from "../presentation";
import { actionRequest, installActionRpc, mount } from "../testing/harness";
import { rpcInvocation } from "../testing/rpc_fixtures";
import { ActionRendering } from "./dispatch";
import { policyPresentationGroup } from "./policy";

const { grantIdentityPolicyBinding: grant, revokeIdentityPolicyBinding: revoke } = PolicyService.method;
const rendering = new ActionRendering(new Map([policyPresentationGroup]));
const identity = { identityUid: "test-identity-uid", identityName: "test-worker" };
const set = { name: "test-operator-review", uid: "test-set-uid" };
const binding = { name: "test-review-binding", uid: "test-binding-uid" };
const grantArgs = { ...identity, policySets: [set.name] };
const reason = "Finish the test incident review.";

function pendingAction({ group, name, rpcMethod, args }: ReturnType<typeof rpcInvocation>) {
  return actionRequest(ActionState.DECISION_PENDING, 1, group, name, {
    arguments: args,
    rpcMethod,
    title: "",
    description: reason,
  });
}

it("shows a fixed expiry with time remaining, and labels a grant without a deadline", async () => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2030-01-01T12:00:00Z"));
  const temporary = rpcInvocation(grant, { ...grantArgs, expiresAt: { seconds: 1893501000n } });
  const permanent = rpcInvocation(grant, grantArgs);
  const card = await mount(
    <>
      {rendering.renderPaneCollapsed(actionIdentity(pendingAction(temporary)), temporary.args)}
      {rendering.renderPaneCollapsed(actionIdentity(pendingAction(permanent)), permanent.args)}
    </>
  );
  expect(card.querySelector("time")?.getAttribute("datetime")).toBe("2030-01-01T12:30:00.000Z");
  expect(card.textContent).toContain("in 30 min");
  expect(card.textContent).toContain("until revoked");
});

it("shows live set rules and warns about auto-approval and names every service with administrator access", async () => {
  vi.useFakeTimers();
  const setWatch = rpcWatchRoute(PolicyService.method.watchPolicySets, (watch) => {
    watch.send({
      frame: {
        case: "upsert",
        value: {
          identity: set,
          spec: {
            grants: [
              {
                permission: {
                  case: "autoApprove",
                  value: {
                    evaluator: { case: "exactActions", value: {} },
                    actions: { test_group: { names: ["test_action"] } },
                  },
                },
              },
              {
                permission: {
                  case: "admin",
                  value: {
                    services: [
                      AdminAccess_Service.POLICY,
                      AdminAccess_Service.ACTIONS,
                      AdminAccess_Service.ENVIRONMENTS,
                      AdminAccess_Service.SESSIONS,
                    ],
                  },
                },
              },
            ],
          },
        },
      },
    });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  const bindingWatch = rpcWatchRoute(PolicyService.method.watchPolicyBindings, (watch) =>
    watch.send({ frame: { case: "caughtUp", value: {} } })
  );
  installActionRpc([setWatch.route, bindingWatch.route]);
  const action = rpcInvocation(grant, grantArgs);
  const card = await mount(
    rendering.renderDetailsArguments(actionIdentity(pendingAction(action)), action.args, "test-review", true)
  );
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(card.querySelector("[data-policy-rule-preview]")?.textContent).toContain("test_action");
  expect(card.textContent).toContain("Matching Actions may be approved automatically");
  expect(card.textContent).toContain(
    "Service-wide administrator access: PolicyService, Action Service, Environments, Session Dispatcher."
  );
  expect(card.textContent).toContain("can change between review and execution");
});

it.each([
  { operation: EnvironmentAccess_Operation.CREATE, warns: true },
  { operation: EnvironmentAccess_Operation.DELETE, warns: false },
])("shows the unbounded launch warning when the grant allows create: $warns", async ({ operation, warns }) => {
  vi.useFakeTimers();
  const setWatch = rpcWatchRoute(PolicyService.method.watchPolicySets, (watch) => {
    watch.send({
      frame: {
        case: "upsert",
        value: {
          identity: set,
          spec: {
            grants: [
              {
                permission: {
                  case: "environment",
                  value: { operations: [operation], environments: [{ boundIdentity: { self: true } }] },
                },
              },
            ],
          },
        },
      },
    });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  const bindingWatch = rpcWatchRoute(PolicyService.method.watchPolicyBindings, (watch) =>
    watch.send({ frame: { case: "caughtUp", value: {} } })
  );
  installActionRpc([setWatch.route, bindingWatch.route]);
  const action = rpcInvocation(grant, grantArgs);
  const card = await mount(
    rendering.renderDetailsArguments(actionIdentity(pendingAction(action)), action.args, "test-review", true)
  );
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(card.querySelector("[data-policy-rule-preview]")).not.toBeNull();
  expect(card.textContent?.includes("without a launch budget or a maximum lifetime")).toBe(warns);
});

it("does not substitute a recreated set for the UID on a binding being revoked", async () => {
  vi.useFakeTimers();
  const setWatch = rpcWatchRoute(PolicyService.method.watchPolicySets, (watch) => {
    watch.send({
      frame: {
        case: "upsert",
        value: { identity: { name: set.name, uid: "test-replacement-uid" }, spec: { grants: [] } },
      },
    });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  const bindingWatch = rpcWatchRoute(PolicyService.method.watchPolicyBindings, (watch) => {
    watch.send({
      frame: {
        case: "upsert",
        value: {
          identity: binding,
          spec: {
            subject: { selector: { case: "identity", value: { uid: identity.identityUid } } },
            policySetRefs: [{ uid: set.uid }],
          },
        },
      },
    });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  installActionRpc([setWatch.route, bindingWatch.route]);
  const action = rpcInvocation(revoke, { ...identity, bindingUid: binding.uid, bindingName: binding.name });
  const card = await mount(
    rendering.renderDetailsArguments(actionIdentity(pendingAction(action)), action.args, "test-review", true)
  );
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(card.textContent).toContain("until revoked");
  expect(card.textContent).toContain(set.uid);
  expect(card.textContent).toContain("rules could not be loaded");
  expect(card.textContent).not.toContain(set.name);
});

it("describes both Actions in notifications and keeps the request reason", async () => {
  const grantAction = rpcInvocation(grant, grantArgs);
  const revokeAction = rpcInvocation(revoke, { ...identity, bindingUid: binding.uid });
  for (const [action, title] of [
    [grantAction, "Grant test-operator-review to test-worker until revoked"],
    [revokeAction, "Remove binding test-binding-uid from test-worker"],
  ] as const) {
    const request = pendingAction(action);
    expect(rendering.showPaneRequestDescription(actionIdentity(request))).toBe(true);
    expect(await formatActionNotification(request)).toEqual({ title, text: request.description });
  }
});
