/** Public-safe representative policy inventory: the shape and volume of a real coder identity. */
import { fromJson, type JsonObject, type JsonValue } from "@bufbuild/protobuf";
import { PERSONAL_IDENTITY_UID } from "../../connections/testing/fixture";
import { HOUR, ago } from "../../testing/clock";
import {
  IdentitySchema,
  PolicyBindingSchema,
  PolicySetSchema,
  type Identity,
  type PolicyBinding,
  type PolicySet,
} from "../../../policy/api/policy_service_pb";

const githubReads = [
  "actions_get",
  "actions_list",
  "get_commit",
  "get_file_contents",
  "get_job_logs",
  "issue_read",
  "list_branches",
  "list_commits",
  "list_issues",
  "list_pull_requests",
  "list_releases",
  "pull_request_read",
  "search_code",
  "search_issues",
  "search_pull_requests",
];
const definitions: [string, JsonValue[]][] = [
  [
    "basic",
    [
      {
        autoApprove: {
          exactActions: {},
          actions: {
            environments: { names: ["GetEnvironment", "ListEnvironments", "ResumeEnvironment"] },
            sessions: {
              names: [
                "CancelDispatch",
                "CreateSession",
                "GetDispatch",
                "GetSession",
                "InterruptTurn",
                "ListSessions",
                "SubmitInput",
              ],
            },
            history: { names: ["GetSessionSummary", "ListSessionTurns", "ReadSessionEvents"] },
            history_wait: { names: ["wait_for_turn"] },
          },
        },
      },
    ],
  ],
  [
    "build-cache",
    [
      {
        http: {
          hosts: ["build.example.test", "remote-build.example.test"],
          credentialRef: { uid: "credential-build-cache" },
        },
      },
    ],
  ],
  [
    "github-public-read",
    [
      { autoApprove: { githubPublicRepository: {}, actions: { github: { names: githubReads } } } },
      {
        autoApprove: {
          actions: { github: { names: githubReads } },
          githubRepository: { owner: "example-org", repository: "project" },
        },
      },
      {
        autoApprove: {
          actions: { github: { names: githubReads } },
          githubRepository: { owner: "example-agent", repository: "project" },
        },
      },
    ],
  ],
  [
    "rerun-failed-jobs",
    [
      {
        autoApprove: {
          actions: { github: { names: ["actions_run_trigger"] } },
          argumentSchema: {
            type: "object",
            properties: {
              method: { const: "rerun_failed_jobs" },
              owner: { const: "example-org" },
              repo: { const: "project" },
              run_id: { type: "integer", minimum: 1 },
            },
            required: ["method", "owner", "repo", "run_id"],
          },
        },
      },
    ],
  ],
  [
    "source-archive",
    [
      {
        http: {
          hosts: ["api.example.test"],
          methods: ["GET"],
          paths: ["/repos/example-org/private/tarball/*"],
          credentialRef: { uid: "credential-uid" },
        },
      },
      { http: { hosts: ["downloads.example.test"], methods: ["GET"], paths: ["/example-org/private/archive/*"] } },
    ],
  ],
  ["action-logs", [{ http: { hosts: ["*.logs.example.test"], methods: ["GET"] } }]],
  [
    "github-agent",
    [
      {
        http: {
          hosts: ["api.example.test", "git.example.test", "downloads.example.test", "*.content.example.test"],
          methods: ["GET", "POST", "PUT", "PATCH", "DELETE"],
          credentialRef: { uid: "credential-uid" },
        },
      },
    ],
  ],
  [
    "git-clone",
    [
      {
        http: {
          hosts: ["git.example.test"],
          methods: ["GET", "POST"],
          paths: ["/*/*.git/info/refs", "/*/*.git/git-upload-pack", "/*/*/info/refs", "/*/*/git-upload-pack"],
        },
      },
    ],
  ],
  ["identity-reads", [{ autoApprove: { exactActions: {}, actions: { github: { names: ["get_me"] } } } }]],
  [
    "inference",
    [
      {
        http: {
          hosts: ["inference.internal.example.test"],
          methods: ["GET"],
          paths: ["/api/tags", "/api/ps", "/api/version", "/v1/models"],
        },
      },
      {
        http: {
          hosts: ["inference.internal.example.test"],
          methods: ["POST"],
          paths: ["/api/chat", "/api/generate", "/v1/chat/completions", "/v1/responses"],
        },
      },
      {
        http: {
          hosts: ["models.internal.example.test"],
          methods: ["GET"],
          paths: ["/models", "/v1/models", "/model/info"],
        },
      },
      {
        http: {
          hosts: ["models.internal.example.test"],
          methods: ["POST"],
          paths: ["/v1/chat/completions", "/v1/messages", "/v1/embeddings", "/v1/audio/transcriptions"],
        },
      },
    ],
  ],
  [
    "kubernetes-coder",
    [
      {
        http: {
          hosts: ["kubernetes.default.svc"],
          credentialRef: { uid: "credential-kube-uid" },
          clusterInternal: true,
        },
      },
    ],
  ],
  [
    "kubernetes-account-shared-diagnostics-for-coding-environments",
    [
      {
        http: {
          hosts: ["kubernetes.default.svc"],
          methods: ["GET"],
          credentialRef: { uid: "credential-kube-uid" },
          clusterInternal: true,
        },
      },
    ],
  ],
  [
    "packages",
    [
      {
        http: {
          hosts: [
            "packages.example.test",
            "registry.example.test",
            "cache.example.test",
            "releases.example.test",
            "mirror.example.test",
            "downloads.example.test",
            "source.example.test",
            "archive.example.test",
            "python.example.test",
            "node.example.test",
            "rust.example.test",
            "go.example.test",
            "nix.example.test",
            "containers.example.test",
            "blobs.example.test",
            "fonts.example.test",
          ],
          methods: ["GET", "HEAD"],
        },
      },
      { http: { hosts: ["objects.example.test"], methods: ["GET", "HEAD"], paths: ["/proxy-public/**"] } },
    ],
  ],
  ["visual-results", [{ http: { hosts: ["artifacts.example.test"], methods: ["GET"], paths: ["/pr-visuals/**"] } }]],
  [
    "environment-self",
    [
      {
        autoApprove: {
          exactActions: {},
          actions: { environment: { names: ["create", "dispose", "exec", "get", "get_template", "list"] } },
        },
      },
    ],
  ],
  [
    "send-to-coders",
    [
      {
        session: {
          operations: ["OPERATION_SEND_INBOX_MESSAGE"],
          targetIdentity: { uid: "30000000-0000-4000-8000-000000000001" },
        },
      },
    ],
  ],
  ["ssh-reads", [{ autoApprove: { exactActions: {}, actions: { ssh: { names: ["list_targets"] } } } }]],
  [
    "coder-baseline",
    [
      { session: { operations: ["OPERATION_CREATE"], targetIdentity: { self: true } } },
      { environment: { operations: ["OPERATION_BIND_SESSION"], environments: [{ boundIdentity: { self: true } }] } },
      {
        http: {
          hosts: [
            "packages.example.test",
            "registry.example.test",
            "cache.example.test",
            "releases.example.test",
            "mirror.example.test",
            "python.example.test",
            "node.example.test",
            "rust.example.test",
          ],
          methods: ["GET", "HEAD"],
        },
      },
      { http: { hosts: ["objects.example.test"], methods: ["GET", "HEAD"], paths: ["/proxy-public/**"] } },
      { http: { hosts: ["artifacts.example.test"], methods: ["GET"], paths: ["/pr-visuals/**"] } },
      {
        http: {
          hosts: ["git.example.test"],
          methods: ["GET", "POST"],
          paths: ["/*/*.git/info/refs", "/*/*.git/git-upload-pack", "/*/*/info/refs", "/*/*/git-upload-pack"],
        },
      },
      {
        http: {
          hosts: ["alerts.monitoring.svc.cluster.local"],
          methods: ["GET"],
          paths: ["/api/v2/alerts"],
          clusterInternal: true,
        },
      },
      { autoApprove: { exactActions: {}, actions: { github: { names: ["get_me"] } } } },
      { autoApprove: { exactActions: {}, actions: { ssh: { names: ["list_targets"] } } } },
    ],
  ],
];

/** A set's Action rule as the Action Service reports it, with its groups as a sorted list. */
function actionServicePolicy(rule: JsonValue): JsonObject | null {
  const approve = (rule as JsonObject).autoApprove as JsonObject | undefined;
  if (!approve) return null;
  const actions = Object.entries(approve.actions as Record<string, { names: string[] }>)
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([group, { names }]) => ({ group, names: [...names].sort() }));
  if ("githubPublicRepository" in approve) return { githubPublicRepository: { actions } };
  if ("githubRepository" in approve)
    return { githubRepository: { actions, ...(approve.githubRepository as JsonObject) } };
  if ("argumentSchema" in approve) return { argumentSchema: { actions, argumentSchema: approve.argumentSchema! } };
  return { exactActions: { actions } };
}

export function realisticPolicyGrants(): {
  identity: Identity;
  sets: PolicySet[];
  identityBinding: PolicyBinding;
  operatorBinding: PolicyBinding;
  callerBinding: PolicyBinding;
  environmentBinding: PolicyBinding;
  /** The identity's Action policy rules (`auto_approve_if` as JSON), in evaluation order. */
  actionPolicy: JsonValue[];
} {
  const namespace = "agentplane-visual";
  const sets = definitions.map(([name, rules]) =>
    fromJson(PolicySetSchema, {
      identity: { namespace, name, uid: `set-${name}` },
      generation: "1",
      spec: { grants: rules },
    })
  );
  // PolicyService pins the subject and each set by UID alone.
  const references = sets.map((set) => ({ uid: set.identity!.uid }));
  const resolvedSets = sets.map((set) => ({
    identity: set.identity,
    generation: set.generation,
    ruleIndices: set.spec?.grants.flatMap((rule, index) => (rule.permission.case === "http" ? [index] : [])) ?? [],
  }));
  const identity = fromJson(IdentitySchema, {
    identity: { namespace, name: "coder-identity", uid: "identity-coder" },
    generation: "1",
    spec: { description: "Representative coding environment identity" },
  });
  const binding = (name: string, subjectUid: string, owned = false) =>
    fromJson(PolicyBindingSchema, {
      identity: { namespace, name, uid: `binding-${name}` },
      generation: "1",
      labels: owned ? { "agentplane.allegedly.works/identity-uid": "identity-coder" } : {},
      spec: { subject: { identity: { uid: subjectUid } }, policySetRefs: references },
      egressDiagnostics: {
        resolvedSets: resolvedSets.map(({ identity, generation, ruleIndices }) => ({
          identity: { namespace: identity!.namespace, name: identity!.name, uid: identity!.uid },
          generation: String(generation),
          ruleIndices,
        })),
      },
      status: { conditions: [{ type: "KubernetesReady", status: "True", reason: "Valid", observedGeneration: "1" }] },
    });
  const rulesOf = (bindingName: string, setNames: string[]): JsonValue[] =>
    setNames.flatMap((setName) =>
      definitions
        .find(([name]) => name === setName)![1]
        .flatMap((rule, index) => {
          const policy = actionServicePolicy(rule);
          return policy ? [{ binding: bindingName, policySet: setName, index, policy }] : [];
        })
    );
  return {
    identity,
    sets,
    actionPolicy: [
      ...rulesOf(
        "coder-identity-owned",
        definitions.map(([name]) => name)
      ),
      ...rulesOf("ready-environment-coder-grant", ["github-agent", "rerun-failed-jobs"]),
    ],
    identityBinding: binding("coder-identity-owned", identity.identity!.uid, true),
    operatorBinding: fromJson(PolicyBindingSchema, {
      identity: { namespace, name: "coder-identity-extra", uid: "binding-coder-extra" },
      generation: "1",
      spec: {
        subject: { identity: { uid: "identity-coder" } },
        policySetRefs: [{ uid: "set-github-agent" }],
        expiresAt: ago(-6 * 24 * HOUR),
      },
      egressDiagnostics: {
        resolvedSets: [
          { identity: { namespace, name: "github-agent", uid: "set-github-agent" }, generation: "1", ruleIndices: [0] },
        ],
      },
      status: { conditions: [{ type: "KubernetesReady", status: "True", reason: "Valid", observedGeneration: "1" }] },
    }),
    environmentBinding: fromJson(PolicyBindingSchema, {
      identity: { namespace, name: "ready-environment-coder-grant", uid: "binding-ready-coder" },
      generation: "1",
      spec: {
        subject: { identity: { uid: "identity-coder" } },
        policySetRefs: [{ uid: "set-github-agent" }, { uid: "set-rerun-failed-jobs" }],
      },
      egressDiagnostics: {
        resolvedSets: [
          { identity: { namespace, name: "github-agent", uid: "set-github-agent" }, generation: "1", ruleIndices: [0] },
          {
            identity: { namespace, name: "rerun-failed-jobs", uid: "set-rerun-failed-jobs" },
            generation: "1",
            ruleIndices: [],
          },
        ],
      },
      status: { conditions: [{ type: "KubernetesReady", status: "True", reason: "Valid", observedGeneration: "1" }] },
    }),
    callerBinding: binding("personal-coder-grants", PERSONAL_IDENTITY_UID),
  };
}
