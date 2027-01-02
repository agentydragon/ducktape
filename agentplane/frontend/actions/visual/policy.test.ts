import { PolicyService } from "../../../policy/api/policy_service_pb";
import { presentations, rpcExample } from "./presentation_cases";
import {
  policyBinding,
  policyBindingIdentity,
  policyExpiry,
  policyIdentity,
  policySetIdentity,
  policySetWithRules,
} from "./policy_fixtures";

const { grantIdentityPolicyBinding, revokeIdentityPolicyBinding } = PolicyService.method;
const methods = PolicyService.method;

presentations("policy", [
  rpcExample(methods.listPolicySetNames, {
    copy: { title: "Find the release review policy", description: "Read the names of available PolicySets." },
    scopedRead: true,
    arguments: {},
    result: { names: [policySetIdentity.name] },
    resultText: policySetIdentity.name,
    compactCardExpands: false,
  }),
  rpcExample(methods.getPolicySet, {
    copy: { title: "Check the release review grants", description: "Read the named PolicySet." },
    scopedRead: true,
    arguments: { name: policySetIdentity.name },
    result: { policySet: policySetWithRules },
    resultDialog: {
      trigger: policySetIdentity.name,
      title: `Policy set: ${policySetIdentity.name}`,
      detail: "inspect_artifacts",
    },
    resultText: policySetIdentity.name,
    compactCardExpands: false,
  }),
  rpcExample(methods.resolvePolicySetReferences, {
    copy: { title: "Find the release review policy UID", description: "Resolve this PolicySet name." },
    scopedRead: true,
    arguments: { names: [policySetIdentity.name] },
    result: { policySetIdentities: [policySetIdentity] },
    resultDialog: {
      trigger: policySetIdentity.name,
      title: `Policy set: ${policySetIdentity.name}`,
      detail: "inspect_artifacts",
    },
    resultText: policySetIdentity.name,
    compactCardExpands: false,
  }),
  rpcExample(methods.getPolicyBinding, {
    copy: { title: "Check the release worker binding", description: "Read the named PolicyBinding." },
    scopedRead: true,
    arguments: { name: policyBindingIdentity.name },
    result: { binding: policyBinding },
    resultText: policyBindingIdentity.name,
    compactCardExpands: false,
  }),
  rpcExample(methods.listPolicyBindings, {
    copy: { title: "Find current release review bindings", description: "Read unexpired bindings for the worker." },
    scopedRead: true,
    arguments: { identityUid: policyIdentity.identityUid, pageSize: 12 },
    result: { bindings: [policyBinding] },
    resultText: policyBindingIdentity.name,
    compactCardExpands: false,
  }),
  rpcExample(methods.getEgressCredential, {
    copy: {
      title: "Check the test egress definition",
      description: "Read the definition without resolving its value.",
    },
    scopedRead: true,
    arguments: { name: "test-credential" },
    result: { record: { identity: { name: "test-credential", uid: "test-credential-uid" } } },
    resultText: "test-credential",
    compactCardExpands: false,
  }),
  rpcExample(methods.getIdentity, {
    copy: { title: "Find the release worker Identity", description: "Read the named Identity." },
    scopedRead: true,
    arguments: { name: policyIdentity.identityName },
    result: { identity: { identity: { uid: policyIdentity.identityUid, name: policyIdentity.identityName } } },
    resultText: policyIdentity.identityName,
    compactCardExpands: false,
  }),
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
