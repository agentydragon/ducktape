import { PolicyService } from "../../../policy/api/policy_service_pb";
import { presentations, rpcExample } from "./presentation_cases";
import {
  policyBinding,
  policyBindingIdentity,
  policyExpiry,
  policyIdentity,
  policySetIdentity,
} from "./policy_fixtures";

const { grantIdentityPolicyBinding, revokeIdentityPolicyBinding } = PolicyService.method;

presentations("policy", [
  rpcExample(grantIdentityPolicyBinding, {
    arguments: { ...policyIdentity, policySets: [policySetIdentity.name], expiresAt: policyExpiry },
    result: {
      binding: {
        identity: policyBindingIdentity,
        spec: { policySetRefs: policyBinding.spec?.policySetRefs, expiresAt: policyExpiry },
      },
    },
    copy: { title: "Access for test release review", description: "Review the test release before the handoff." },
    compact: [policyIdentity.identityName, policySetIdentity.name, "Review the test release before the handoff."],
    expanded: [
      "Matching Actions may be approved automatically",
      "Service-wide administrator access: PolicyService, Environments",
    ],
    pendingText: ["PolicySet rules can change", "Sensitive permissions", "inspect_artifacts", "in 30 min"],
    approval: "review",
    resultText: "Grant returned binding",
  }),
  rpcExample(revokeIdentityPolicyBinding, {
    arguments: { ...policyIdentity, bindingUid: policyBindingIdentity.uid, bindingName: policyBindingIdentity.name },
    result: {},
    copy: { title: "Close the test release review", description: "The test release review is finished." },
    compact: [policyIdentity.identityName, policyBindingIdentity.name, "The test release review is finished."],
    expanded: ["until revoked", policySetIdentity.name],
    pendingText: ["Other bindings can still give this Identity the same permissions", policySetIdentity.name],
    approval: "review",
    resultText: "Binding revoked.",
  }),
]);
