/** Public-safe representative policy inventory: the shape and volume of a real coder identity. */
import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import { PERSONAL_IDENTITY_UID } from "../connections/testing/fixture";
import { HOUR, ago } from "./clock";
import {
  IdentitySchema,
  PolicyBindingSchema,
  PolicySetSchema,
  type Identity,
  type PolicyBinding,
  type PolicySet,
} from "../../../policy/v1/policy_service_pb";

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
        type: "action_auto_approve",
        policy: {
          type: "exact_actions",
          actions: {
            environments: ["get", "list", "resume"],
            sessions: [
              "cancel_input",
              "create",
              "get_dispatch",
              "get_session",
              "interrupt_turn",
              "list_sessions",
              "submit_input",
            ],
            history: [
              "get_session_summary",
              "list_session_turns",
              "read_session_events",
              "read_turns",
              "wait_for_turn",
            ],
          },
        },
      },
    ],
  ],
  [
    "build-cache",
    [
      {
        type: "egress",
        hosts: ["build.example.test", "remote-build.example.test"],
        credentialRef: { name: "build-cache", uid: "credential-build-cache" },
      },
    ],
  ],
  [
    "github-public-read",
    [
      { type: "action_auto_approve", policy: { type: "github_public_repository", actions: { github: githubReads } } },
      {
        type: "action_auto_approve",
        policy: {
          type: "github_repository",
          actions: { github: githubReads },
          owner: "example-org",
          repository: "project",
        },
      },
      {
        type: "action_auto_approve",
        policy: {
          type: "github_repository",
          actions: { github: githubReads },
          owner: "example-agent",
          repository: "project",
        },
      },
    ],
  ],
  [
    "rerun-failed-jobs",
    [
      {
        type: "action_auto_approve",
        policy: {
          type: "argument_schema",
          actions: { github: ["actions_run_trigger"] },
          schema: {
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
        type: "egress",
        hosts: ["api.example.test"],
        methods: ["GET"],
        paths: ["/repos/example-org/private/tarball/*"],
        credentialRef: { name: "harness-github-pat", uid: "credential-uid" },
      },
      {
        type: "egress",
        hosts: ["downloads.example.test"],
        methods: ["GET"],
        paths: ["/example-org/private/archive/*"],
      },
    ],
  ],
  ["action-logs", [{ type: "egress", hosts: ["*.logs.example.test"], methods: ["GET"] }]],
  [
    "github-agent",
    [
      {
        type: "egress",
        hosts: ["api.example.test", "git.example.test", "downloads.example.test", "*.content.example.test"],
        methods: ["GET", "POST", "PUT", "PATCH", "DELETE"],
        credentialRef: { name: "harness-github-pat", uid: "credential-uid" },
      },
    ],
  ],
  [
    "git-clone",
    [
      {
        type: "egress",
        hosts: ["git.example.test"],
        methods: ["GET", "POST"],
        paths: ["/*/*.git/info/refs", "/*/*.git/git-upload-pack", "/*/*/info/refs", "/*/*/git-upload-pack"],
      },
    ],
  ],
  [
    "identity-reads",
    [{ type: "action_auto_approve", policy: { type: "exact_actions", actions: { github: ["get_me"] } } }],
  ],
  [
    "inference",
    [
      {
        type: "egress",
        hosts: ["inference.internal.example.test"],
        methods: ["GET"],
        paths: ["/api/tags", "/api/ps", "/api/version", "/v1/models"],
      },
      {
        type: "egress",
        hosts: ["inference.internal.example.test"],
        methods: ["POST"],
        paths: ["/api/chat", "/api/generate", "/v1/chat/completions", "/v1/responses"],
      },
      {
        type: "egress",
        hosts: ["models.internal.example.test"],
        methods: ["GET"],
        paths: ["/models", "/v1/models", "/model/info"],
      },
      {
        type: "egress",
        hosts: ["models.internal.example.test"],
        methods: ["POST"],
        paths: ["/v1/chat/completions", "/v1/messages", "/v1/embeddings", "/v1/audio/transcriptions"],
      },
    ],
  ],
  [
    "kubernetes-coder",
    [
      {
        type: "egress",
        hosts: ["kubernetes.default.svc"],
        credentialRef: { name: "harness-kube-token", uid: "credential-kube-uid" },
        clusterInternal: true,
      },
    ],
  ],
  [
    "kubernetes-account-shared-diagnostics-for-coding-environments",
    [
      {
        type: "egress",
        hosts: ["kubernetes.default.svc"],
        methods: ["GET"],
        credentialRef: { name: "harness-kube-token", uid: "credential-kube-uid" },
        clusterInternal: true,
      },
    ],
  ],
  [
    "packages",
    [
      {
        type: "egress",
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
      { type: "egress", hosts: ["objects.example.test"], methods: ["GET", "HEAD"], paths: ["/proxy-public/**"] },
    ],
  ],
  [
    "visual-results",
    [{ type: "egress", hosts: ["artifacts.example.test"], methods: ["GET"], paths: ["/pr-visuals/**"] }],
  ],
  [
    "sandbox-self",
    [
      {
        type: "action_auto_approve",
        policy: {
          type: "exact_actions",
          actions: { sandbox: ["create", "dispose", "exec", "get", "get_template", "list"] },
        },
      },
    ],
  ],
  [
    "send-to-coders",
    [{ type: "session_inbox_access", operations: ["send_message"], targets: { inboxTags: ["public-coder"] } }],
  ],
  [
    "ssh-reads",
    [{ type: "action_auto_approve", policy: { type: "exact_actions", actions: { ssh: ["list_targets"] } } }],
  ],
];

export function realisticPolicyGrants(): {
  identity: Identity;
  sets: PolicySet[];
  identityBinding: PolicyBinding;
  operatorBinding: PolicyBinding;
  callerBinding: PolicyBinding;
  sandboxBinding: PolicyBinding;
} {
  const namespace = "agentplane-visual";
  const sets = definitions.map(([name, rules]) =>
    fromJson(PolicySetSchema, { identity: { namespace, name, uid: `set-${name}` }, generation: "1", spec: { rules } })
  );
  const references = sets.map((set) => ({ name: set.identity!.name, uid: set.identity!.uid }));
  const resolvedSets = sets.map((set) => ({
    identity: set.identity,
    generation: set.generation,
    ruleIndices: set.spec?.rules.flatMap((rule, index) => (rule.type === "egress" ? [index] : [])) ?? [],
  }));
  const identity = fromJson(IdentitySchema, {
    identity: { namespace, name: "coder-identity", uid: "identity-coder" },
    generation: "1",
    spec: { description: "Representative coding environment identity" },
  });
  const binding = (name: string, subject: string, owned = false) =>
    fromJson(PolicyBindingSchema, {
      identity: { namespace, name, uid: `binding-${name}` },
      subjectIdentityUid: subject === "personal" ? PERSONAL_IDENTITY_UID : identity.identity!.uid,
      generation: "1",
      labels: owned ? { "agentplane.allegedly.works/identity-uid": "identity-coder" } : {},
      spec: { subject: { identity: { name: subject } }, policySetRefs: references },
      egressDiagnostics: {
        resolvedSets: resolvedSets.map(({ identity, generation, ruleIndices }) => ({
          identity: { namespace: identity!.namespace, name: identity!.name, uid: identity!.uid },
          generation: String(generation),
          ruleIndices,
        })),
      },
      status: { conditions: [{ type: "KubernetesReady", status: "True", reason: "Valid", observedGeneration: "1" }] },
    });
  return {
    identity,
    sets,
    identityBinding: binding("coder-identity-owned", "coder-identity", true),
    operatorBinding: fromJson(PolicyBindingSchema, {
      identity: { namespace, name: "coder-identity-extra", uid: "binding-coder-extra" },
      subjectIdentityUid: "identity-coder",
      generation: "1",
      spec: {
        subject: { identity: { name: "coder-identity" } },
        policySetRefs: [{ name: "github-agent", uid: "set-github-agent" }],
        expiresAt: ago(-6 * 24 * HOUR),
      },
      egressDiagnostics: {
        resolvedSets: [
          { identity: { namespace, name: "github-agent", uid: "set-github-agent" }, generation: "1", ruleIndices: [0] },
        ],
      },
      status: { conditions: [{ type: "KubernetesReady", status: "True", reason: "Valid", observedGeneration: "1" }] },
    }),
    sandboxBinding: fromJson(PolicyBindingSchema, {
      identity: { namespace, name: "ready-sandbox-coder-grant", uid: "binding-ready-coder" },
      subjectIdentityUid: "identity-coder",
      generation: "1",
      ownerReferences: [
        {
          apiVersion: "agentplane.allegedly.works/v1alpha1",
          kind: "Sandbox",
          name: "ready-sandbox",
          uid: "0f9c1d2e-0000-4000-8000-00000000a1b2",
          controller: false,
        },
      ],
      spec: {
        subject: { identity: { name: "coder-identity" } },
        policySetRefs: [
          { name: "github-agent", uid: "set-github-agent" },
          { name: "rerun-failed-jobs", uid: "set-rerun-failed-jobs" },
        ],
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
    callerBinding: binding("personal-coder-grants", "personal"),
  };
}
