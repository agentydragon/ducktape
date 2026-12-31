import {
  PolicyBindingSchema,
  PolicySetSchema,
  type PolicyBinding,
  type PolicySet,
} from "../../../policy/api/policy_service_pb";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { create, fromJson } from "@bufbuild/protobuf";
import { HOUR, ago } from "../../testing/clock";

export const TEST_CODER_POLICY_SETS: string[] = [
  "test-basic",
  "test-packages",
  "test-github-writes",
  "test-github-clone",
  "test-github-actions-logs",
  "test-build-cache",
  "test-pr-visuals",
  "test-github-reads",
  "test-github-identity-reads",
  "test-ssh-reads",
  "test-shared-diagnostics",
  "test-environment-access",
  "test-inventory",
  "test-pr-failed-jobs",
];

export const POLICY_SETS: PolicySet[] = [
  create(PolicySetSchema, {
    identity: { namespace: "agentplane-visual", name: "github-public", uid: "set-github" },
    generation: 1n,
    spec: {
      grants: [
        {
          permission: {
            case: "http",
            value: {
              hosts: ["api.github.com", "github.com"],
              methods: ["GET", "POST"],
              credentialRef: { uid: "credential-uid" },
            },
          },
        },
      ],
    },
  }),
  create(PolicySetSchema, {
    identity: { namespace: "agentplane-visual", name: "kube-reader", uid: "set-kube-reader" },
    generation: 1n,
    spec: {
      grants: [
        {
          permission: {
            case: "http",
            value: {
              hosts: ["kubernetes.default.svc"],
              methods: ["GET"],
              credentialRef: { uid: "credential-kube-uid" },
            },
          },
        },
      ],
    },
  }),
  create(PolicySetSchema, {
    identity: { namespace: "agentplane-visual", name: "pypi", uid: "set-pypi" },
    generation: 1n,
    spec: {
      grants: [
        {
          permission: {
            case: "http",
            value: { hosts: ["pypi.org", "files.pythonhosted.org"], methods: ["GET"], paths: ["/simple/**"] },
          },
        },
      ],
    },
  }),
  ...["test-coder", "harness-reviews", "harness-push", "harness-edited"].map((name) =>
    fromJson(PolicySetSchema, {
      identity: { namespace: "agentplane-visual", name, uid: `set-${name}` },
      generation: "1",
      spec: {
        grants: [{ autoApprove: { exactActions: {}, actions: { github: { names: ["get_file_contents"] } } } }],
      },
    })
  ),
];

const setsByName = new Map(POLICY_SETS.map((set) => [set.identity?.name, set]));

export const BINDINGS: PolicyBinding[] = [
  { name: "ready-environment-k2m9x", source: "operator", sets: ["test-coder", "harness-reviews"], state: "True" },
  { name: "ready-environment-github-public", source: "git", sets: ["github-public"], state: "True" },
  { name: "ready-environment-7q4xk", source: "operator", sets: ["pypi"], state: "True", expires: ago(2 * HOUR) },
  {
    name: "ready-environment-stale-refusal",
    source: "operator",
    sets: ["harness-reviews"],
    state: "False",
    generation: 2n,
    expires: ago(-HOUR),
  },
  {
    name: "ready-environment-push-afternoon",
    source: "operator",
    sets: ["harness-push", "harness-edited"],
    state: "False",
    expires: ago(-3 * HOUR),
  },
].map(({ name, source, sets, state, expires, generation = 1n }) => {
  // Every set a binding names exists in PolicyService.
  const pinned = sets.map((setName) => {
    const set = setsByName.get(setName);
    if (!set) throw new Error(`no fixture PolicySet ${setName}`);
    return set;
  });
  return create(PolicyBindingSchema, {
    identity: { namespace: "agentplane-visual", name, uid: `binding-${name}` },
    generation,
    labels: source === "git" ? { "kustomize.toolkit.fluxcd.io/name": "harness" } : {},
    // PolicyService pins the subject and each set by UID alone.
    spec: {
      subject: { selector: { case: "identity", value: { uid: "identity-environment-policy-identity" } } },
      policySetRefs: pinned.map((set) => ({ uid: set.identity?.uid })),
      ...(expires ? { expiresAt: timestampFromDate(new Date(expires)) } : {}),
    },
    // All seeded sets parse.
    egressDiagnostics: {
      resolvedSets: pinned.map((set) => ({
        identity: set.identity,
        generation: set.generation,
        ruleIndices: set.spec?.grants.flatMap((rule, index) => (rule.permission.case === "http" ? [index] : [])) ?? [],
      })),
    },
    status: {
      conditions: state
        ? [
            {
              type: "KubernetesReady",
              status: state,
              reason: "Valid",
              message: "spec accepted",
              observedGeneration: 1n,
            },
          ]
        : [],
    },
  });
});
