import { routes, UNANSWERED } from "./fetch_mock";
import {
  SessionActivitySchema,
  SessionSchema,
  SessionStatus_Materialization,
  SessionStatus_RequiredEnvironment,
  WatchMailboxStatusResponseSchema,
  WatchSessionsResponseSchema,
  type SessionActivity,
  type Session,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { AutosuspendBlockerSchema } from "../../../proto/environment_lifecycle_pb";
/**
 * Visual-test harness: Python configures canned data and explicitly mounts the app. No scene registry.
 * `fetch` (stubbed by fetch_mock.ts, imported first) answers API, Electric Shape, event stream and watch routes.
 */
import {
  electricLive,
  electricShape,
  electricSubset,
  eventStream,
  liveNdjsonWatch,
  ndjsonWatch,
  publishStreams,
} from "./network";
import {
  ActionGroupSchema,
  ActionSchema,
  ActionIdentitySchema,
  ActionRequestSchema,
  ListActionRequestHistoryResponseSchema,
  ActionState,
  ExecutorKind,
  InputSchemaValidationStatus,
  InputSchemaValidationReason,
  McpLifecycle,
  McpHealthSchema,
  McpUnavailableReason,
  GetActionPolicyResponseSchema,
  Verdict,
  type ActionGroup,
  type ActionRequest,
} from "../../../action_service/api/contracts/action_service_pb";
import {
  McpLinkageStatus,
  McpRefreshAction,
  McpServerLinkageSchema,
  type McpServerLinkage,
} from "../../../action_service/api/contracts/operator_action_service_pb";
import {
  IdentitySchema,
  PolicyBindingSchema,
  PolicySetSchema,
  WatchIdentitiesResponseSchema,
  WatchPolicyBindingsResponseSchema,
  WatchPolicySetsResponseSchema,
  type Identity,
  type PolicyBinding,
} from "../../../policy/v1/policy_service_pb";
import {
  Decision_Outcome,
  Decision_Reason,
  WatchCredentialsResponseSchema,
  WatchDecisionsResponseSchema,
  type Decision,
} from "../../../egress/api/admin/egress_admin_pb";
import { decisionFixture, type DecisionFixture } from "../egress/decision_fixture";
import { DurationSchema, TimestampSchema, ValueSchema, timestampFromDate } from "@bufbuild/protobuf/wkt";
import { SubjectSchema } from "../../../policy/api/v1alpha1/policy_types_pb";
import {
  EnvironmentTargetSchema,
  IdentitySchema as PrincipalIdentitySchema,
  ServiceAccountIdentitySchema,
  ServiceAccountSchema,
} from "../../../proto/identity_pb";
import {
  ConnectionSchema,
  GrantSchema,
  GrantStatus,
  ListConnectionIdentitiesResponseSchema,
  type Connection,
} from "../../../mcp_edge/api/connection/connection_service_pb";
import { OwnerReferenceSchema } from "../../../proto/kubernetes_pb";
import {
  SandboxPhase,
  EnvironmentDescriptorSchema,
  OperatingMode,
  ReadinessSchema,
  ReadinessState,
  type EnvironmentDescriptor,
} from "../../../environments/v1/environment_service_pb";

import { TEST_REASONING_EFFORTS } from "../sessions/testing/model_catalog";
import { testSandbox } from "../testing/sandbox";
import { acknowledgedQuiescingLifecycleFixture, runtimeDiagnosticsFixture } from "../testing/runtime_diagnostics";
import "@mantine/core/styles.css";

import {
  clone,
  create,
  fromJson,
  toJson,
  type JsonObject,
  type JsonValue,
  type MessageInitShape,
} from "@bufbuild/protobuf";

import App from "../shell/app";
import {
  actionGroupsSnapshotCompleteProtoJson,
  actionGroupsSnapshotProtoJson,
  actionGroupUpsertProtoJson,
  actionRequestsSnapshotCompleteProtoJson,
  actionRequestsSnapshotProtoJson,
  actionRequestUpsertProtoJson,
  actionStateProtoJson,
  decideActionRequestProtoJson,
  getActionRequestProtoJson,
  listActionGroupsProtoJson,
  listActionHistoryProtoJson,
  listActionRequestsProtoJson,
  mcpLinkagesSnapshotCompleteProtoJson,
  mcpLinkagesSnapshotProtoJson,
  mcpLinkageUpsertProtoJson,
} from "../actions/testing/proto_fixtures";
import { sampleConnection } from "../connections/testing/fixture";

import { type ThreadView, dispatchFromJson } from "../sessions/client";
import { ThreadMetadataSchema } from "../../app_service_pb";
import {
  WatchInboxResponseSchema,
  WatchInboxEntriesResponseSchema,
  WatchSubscriptionsResponseSchema,
} from "../../../notification_service/api/notifications/notifications_pb";
import { EventSchema, ItemKind, RecoveryDisposition, TurnStatus, type Event } from "../../../proto/event_pb";
import { CommandSchema, Operation } from "../../../proto/command_pb";
import { EventEntrySchema } from "../../../proto/event_log_pb";
import {
  AttachedSchema,
  CentralSamplerV1PlacementSchema,
  EnvironmentHostedPlacementSchema,
  Harness,
  HarnessState,
  LaunchOutcome,
  ProcessState,
  SessionPlacementSchema,
  SessionSpecSchema,
  SetupState,
} from "../../../proto/session_pb";
import {
  ReadThreadEntitiesRequestSchema,
  ReadThreadEntitiesResponseSchema,
  ThreadCommandOutcome,
  ThreadCommandSchema,
  ThreadEntityKind,
  ThreadConfirmedInputSchema,
  ThreadFeedStatus,
  ThreadItemSchema,
  ThreadItemToolCompletionSchema,
  ThreadItemTextCompletionSchema,
  ThreadLifecycleSchema,
  ThreadPayloadField,
  ThreadPayloadReferenceSchema,
  ThreadViewStateSchema,
  FeedStatus,
  SandboxRefSchema,
  SessionSummarySchema,
  WatchSessionSummariesResponseSchema,
  type ThreadEntity,
  type ThreadPayloadReference,
} from "../../../history_service/api/history/history_service_pb";
import {
  actionIntegrationSummaryRoute,
  actionPreview,
  actionReceipt,
  COMPACT_POD_ACTION,
  SSH_COMPLETED_ACTION,
  SSH_EXEC_RESULT,
  SSH_PENDING_ACTION,
} from "../actions/testing/visual_fixtures";
import { mount } from "./mount";
import { DisclosureVisual } from "./disclosure_visual";
import { LocalCommands } from "../sessions/local_commands";
import { electricEntityVariant } from "../sessions/testing/electric_entity";
import { rememberRowHeight } from "../../../../util/frontend/transcript/history_sizes";
import { streamRegistry } from "../transport/stream_status";
import rollout from "./realistic_rollout.json";
import reportedRollout from "./reported_rollout.json";

const COMMAND_TARGET = { sandbox: "ready-sandbox", sandboxUid: "0f9c1d2e-0000-4000-8000-00000000a1b2" };

// Each test owns its local-command fixtures.
localStorage.clear();

// The visual harness freezes the wall clock before this bundle runs, so relative ages stay put.
const NOW = Date.now();
const HOUR = 3_600_000;

function ago(ms: number): string {
  return new Date(NOW - ms).toISOString();
}

function threadView(
  metadata: MessageInitShape<typeof ThreadMetadataSchema>,
  summary: MessageInitShape<typeof SessionSummarySchema>
): ThreadView {
  return {
    metadata: create(ThreadMetadataSchema, metadata),
    summary: create(SessionSummarySchema, {
      sessionId: metadata.threadId,
      foldedThrough: 0n,
      feedStatus: FeedStatus.UNSPECIFIED,
      ...summary,
    }),
  };
}

type ThreadFixture = {
  id: string;
  name?: string;
  createdAgo: number;
  archived?: boolean;
  foldedThrough: bigint;
  firstEventAgo?: number;
  lastEventAgo?: number;
  feedStatus?: FeedStatus;
  sandbox: { name: string; harness?: Harness; historicalHarness?: Harness };
  harnessState: HarnessState;
  activeTurnId?: string;
  setupState?: SetupState;
  launchOutcome?: LaunchOutcome;
};

const CONVERSATION_EPOCH = "20260921";

function threadFixture(fixture: ThreadFixture): ThreadView {
  const { id, name, createdAgo, archived, foldedThrough, firstEventAgo, lastEventAgo, sandbox, harnessState } = fixture;
  const at = (msAgo: number) => timestampFromDate(new Date(ago(msAgo)));
  return threadView(
    {
      threadId: id,
      createdAt: at(createdAgo),
      ...(name === undefined ? {} : { name }),
      archived: archived ?? false,
    },
    {
      projectionEpoch: CONVERSATION_EPOCH,
      foldedThrough,
      ...(firstEventAgo === undefined ? {} : { firstEventAt: at(firstEventAgo) }),
      ...(lastEventAgo === undefined ? {} : { lastEventAt: at(lastEventAgo) }),
      feedStatus: fixture.feedStatus ?? FeedStatus.ACTIVE,
      sandbox: { namespace: "agentplane-visual", name: sandbox.name },
      attached: {
        sessionId: id,
        ...(sandbox.harness ? { spec: visualNativeSpec(sandbox.harness, sandbox.name) } : {}),
        ...(sandbox.historicalHarness ? { historicalHarness: sandbox.historicalHarness } : {}),
        lastCursor: foldedThrough,
        harnessState,
        ...(fixture.activeTurnId ? { activeTurnId: fixture.activeTurnId } : {}),
        ...(fixture.setupState ? { setupState: fixture.setupState } : {}),
        ...(fixture.launchOutcome ? { launchOutcome: fixture.launchOutcome } : {}),
      },
    }
  );
}

function visualSandbox(
  init: MessageInitShape<typeof EnvironmentDescriptorSchema>,
  ready = false
): EnvironmentDescriptor {
  const result = create(EnvironmentDescriptorSchema, init);
  const target = result.target;
  if (!target?.namespace || !target.name || !target.uid) throw new Error("Visual Environment needs an exact target");
  const base = testSandbox(target.name, target.uid, target.namespace);
  if (result.executionAccount && !result.executionAccount.uid) result.executionAccount.uid = base.executionAccount!.uid;
  result.observedState!.readiness = create(ReadinessSchema, {
    state: ready ? ReadinessState.READY : ReadinessState.NOT_READY,
    reason: ready ? "PodReady" : "NotReady",
  });
  return result;
}

const SANDBOXES: EnvironmentDescriptor[] = [
  visualSandbox(
    {
      target: { name: "ready-sandbox", uid: "0f9c1d2e-0000-4000-8000-00000000a1b2", namespace: "agentplane-visual" },
      observedState: {
        createdAt: timestampFromDate(new Date(ago(3 * HOUR))),
        operatingMode: OperatingMode.RUNNING,
        phase: SandboxPhase.RUNNING,
      },
      executionAccount: { account: { namespace: "agentplane-visual", name: "ready-sandbox" } },
      identityName: "referenced-identity",
      configuration: { wakeOnSend: true, idleSuspendAfter: { seconds: 3600n } },
      kubernetesDiagnostics: {
        sandboxStatus: {
          conditions: [{ type: "Ready", status: "True", reason: "PodReady", lastTransitionTime: ago(HOUR) }],
        },
        pod: {
          name: "ready-sandbox",
          namespace: "agentplane-visual",
          uid: "visual-pod-a1b2",
          deleting: false,
          ownerReferences: [
            {
              apiVersion: "agentplane.allegedly.works/v1alpha1",
              kind: "Sandbox",
              name: "ready-sandbox",
              uid: "0f9c1d2e-0000-4000-8000-00000000a1b2",
              controller: true,
            },
          ],
          nodeName: "harness-node",
          status: {
            phase: "Running",
            podIP: "10.0.0.7",
            startTime: ago(2 * HOUR),
            qosClass: "Burstable",
            conditions: [
              { type: "PodScheduled", status: "True", lastTransitionTime: ago(2 * HOUR) },
              { type: "Ready", status: "True", lastTransitionTime: ago(HOUR) },
            ],
            containerStatuses: [
              { name: "runner", state: { running: { startedAt: ago(HOUR) } }, ready: true, restartCount: 0 },
            ],
          },
        },
      },
    },
    true
  ),
  visualSandbox({
    target: { name: "pending-sandbox", uid: "0f9c1d2e-0000-4000-8000-00000000c3d4", namespace: "agentplane-visual" },
    observedState: {
      createdAt: timestampFromDate(new Date(ago(2 * 60_000))),
      operatingMode: OperatingMode.RUNNING,
      phase: SandboxPhase.RUNNING,
    },
    executionAccount: { account: { namespace: "agentplane-visual", name: "pending-sandbox" } },
    configuration: { wakeOnSend: false },
    kubernetesDiagnostics: {
      sandboxStatus: { conditions: [{ type: "Ready", status: "False", reason: "PodPending" }] },
      pod: {
        name: "pending-sandbox",
        namespace: "agentplane-visual",
        uid: "visual-pod-c3d4",
        deleting: false,
        ownerReferences: [
          {
            apiVersion: "agentplane.allegedly.works/v1alpha1",
            kind: "Sandbox",
            name: "pending-sandbox",
            uid: "0f9c1d2e-0000-4000-8000-00000000c3d4",
            controller: true,
          },
        ],
        nodeName: "harness-node",
        status: {
          phase: "Pending",
          conditions: [{ type: "Ready", status: "False", reason: "ContainersNotReady" }],
          containerStatuses: [
            {
              name: "runner",
              state: {
                waiting: {
                  reason: "ImagePullBackOff",
                  message: 'Back-off pulling image "registry.test/runner:harness"',
                },
              },
              ready: false,
              restartCount: 0,
            },
          ],
        },
      },
    },
  }),
  visualSandbox({
    target: { name: "suspended-sandbox", uid: "0f9c1d2e-0000-4000-8000-00000000e5f6", namespace: "agentplane-visual" },
    observedState: {
      createdAt: timestampFromDate(new Date(ago(48 * HOUR))),
      operatingMode: OperatingMode.SUSPENDED,
      phase: SandboxPhase.SUSPENDED,
      stopStage: "Stopped",
    },
    identityName: "referenced-identity",
    executionAccount: { account: { namespace: "agentplane-visual", name: "suspended-sandbox" } },
    configuration: { wakeOnSend: false },
    kubernetesDiagnostics: {
      sandboxStatus: { conditions: [{ type: "Ready", status: "False", reason: "Suspended" }] },
    },
  }),
];

/** One Sandbox suspended because its runner was idle, and one because a requester suspended it. */
function addSuspendedSandboxes(): void {
  SANDBOXES.push(
    visualSandbox({
      target: {
        name: "idle-suspended-sandbox",
        uid: "0f9c1d2e-0000-4000-8000-00000000b7c8",
        namespace: "agentplane-visual",
      },
      observedState: {
        createdAt: timestampFromDate(new Date(ago(30 * HOUR))),
        operatingMode: OperatingMode.SUSPENDED,
        suspendedBy: "Idle",
        phase: SandboxPhase.SUSPENDED,
      },
      executionAccount: { account: { namespace: "agentplane-visual", name: "idle-suspended-sandbox" } },
      configuration: { wakeOnSend: true, idleSuspendAfter: { seconds: 1800n } },
      kubernetesDiagnostics: { sandboxStatus: { conditions: [{ type: "Ready", status: "False", reason: "Stopped" }] } },
    }),
    visualSandbox({
      target: {
        name: "requested-suspended-sandbox",
        uid: "0f9c1d2e-0000-4000-8000-00000000d9e0",
        namespace: "agentplane-visual",
      },
      observedState: {
        createdAt: timestampFromDate(new Date(ago(26 * HOUR))),
        operatingMode: OperatingMode.SUSPENDED,
        suspendedBy: "Requested",
        phase: SandboxPhase.SUSPENDED,
      },
      executionAccount: { account: { namespace: "agentplane-visual", name: "requested-suspended-sandbox" } },
      configuration: { wakeOnSend: false, idleSuspendAfter: { seconds: 7200n } },
      kubernetesDiagnostics: { sandboxStatus: { conditions: [{ type: "Ready", status: "False", reason: "Stopped" }] } },
    })
  );
}

function addProvisioningSandbox(): void {
  SANDBOXES.push(
    visualSandbox({
      target: {
        name: "test-provisioning",
        uid: "0f9c1d2e-0000-4000-8000-000000000007",
        namespace: "agentplane-visual",
      },
      observedState: {
        createdAt: timestampFromDate(new Date(ago(30_000))),
        operatingMode: OperatingMode.RUNNING,
        phase: SandboxPhase.CREATING,
      },
      executionAccount: { account: { namespace: "agentplane-visual", name: "test-provisioning" } },
      configuration: { wakeOnSend: false },
      kubernetesDiagnostics: { sandboxStatus: {} },
    })
  );
}

const TEST_CODER_POLICY_SETS = [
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

const POLICY_SETS = [
  create(PolicySetSchema, {
    identity: { namespace: "agentplane-visual", name: "github-public", uid: "set-github" },
    generation: 1n,
    spec: {
      rules: [
        {
          type: "egress",
          hosts: ["api.github.com", "github.com"],
          methods: ["GET", "POST"],
          credentialRef: { name: "harness-github-pat" },
        },
      ],
    },
  }),
  create(PolicySetSchema, {
    identity: { namespace: "agentplane-visual", name: "kube-reader", uid: "set-kube-reader" },
    generation: 1n,
    spec: {
      rules: [
        {
          type: "egress",
          hosts: ["kubernetes.default.svc"],
          methods: ["GET"],
          credentialRef: { name: "harness-kube-token" },
        },
      ],
    },
  }),
  create(PolicySetSchema, {
    identity: { namespace: "agentplane-visual", name: "pypi", uid: "set-pypi" },
    generation: 1n,
    spec: {
      rules: [
        { type: "egress", hosts: ["pypi.org", "files.pythonhosted.org"], methods: ["GET"], paths: ["/simple/**"] },
      ],
    },
  }),
  ...["test-coder", "harness-reviews", "harness-push", "harness-edited"].map((name) =>
    fromJson(PolicySetSchema, {
      identity: { namespace: "agentplane-visual", name, uid: `set-${name}` },
      generation: "1",
      spec: {
        rules: [
          {
            type: "action_auto_approve",
            policy: { type: "exact_actions", actions: { github: ["get_file_contents"] } },
          },
        ],
      },
    })
  ),
];

const BINDINGS = [
  { name: "ready-sandbox-k2m9x", source: "sandbox", sets: ["test-coder", "harness-reviews"], state: "True" },
  { name: "ready-sandbox-github-public", source: "git", sets: ["github-public"], state: "True" },
  { name: "ready-sandbox-7q4xk", source: "operator", sets: ["pypi"], state: "True", expires: ago(2 * HOUR) },
  {
    name: "ready-sandbox-stale-refusal",
    source: "operator",
    sets: ["harness-reviews"],
    state: "False",
    generation: 2n,
    expires: ago(-HOUR),
  },
  {
    name: "ready-sandbox-push-afternoon",
    source: "operator",
    sets: ["harness-push", "harness-edited", "harness-release"],
    state: "False",
    expires: ago(-3 * HOUR),
  },
].map(({ name, source, sets, state, expires, generation = 1n }) =>
  create(PolicyBindingSchema, {
    identity: { namespace: "agentplane-visual", name, uid: `binding-${name}` },
    generation,
    labels: source === "git" ? { "kustomize.toolkit.fluxcd.io/name": "harness" } : {},
    ownerReferences:
      source === "sandbox"
        ? [
            {
              apiVersion: "agentplane.allegedly.works/v1alpha1",
              kind: "Sandbox",
              name: "ready-sandbox",
              uid: "sandbox-uid",
              controller: true,
            },
          ]
        : [],
    spec: {
      subject: { namespace: "agentplane-visual", name: "ready-sandbox" },
      policySets: sets,
      ...(expires ? { expiresAt: timestampFromDate(new Date(expires)) } : {}),
    },
    status: {
      conditions: state
        ? [{ type: "ActionsReady", status: state, reason: "Valid", message: "spec accepted", observedGeneration: 1n }]
        : [],
    },
  })
);

function identityFixture(name: string, description: string, gitOrigin = false): Identity {
  return create(IdentitySchema, {
    identity: { namespace: "agentplane-visual", name, uid: `identity-${name}` },
    generation: 1n,
    labels: gitOrigin ? { "kustomize.toolkit.fluxcd.io/name": "harness" } : {},
    spec: { description },
  });
}

/** Each identity is named after the state the identities screens show it in. */
let identities: Identity[] = [
  identityFixture("unreferenced-identity", "Unreferenced identity: no binding names it"),
  identityFixture("git-origin-identity", "Git-origin identity, applied by Flux", true),
  identityFixture("identity-with-an-expiring-binding", "Identity with an expiring binding it owns"),
  identityFixture("referenced-identity", "Referenced identity: an operator binding names it"),
  identityFixture("credential-referenced-identity", "Credential-referenced identity: a workload credential acts as it"),
];

let identityBindings: PolicyBinding[] = [
  { name: "personal-kube-reader", identity: "personal", source: "operator", sets: ["kube-reader"] },
  {
    name: "git-origin-identity-github-public",
    identity: "git-origin-identity",
    source: "git",
    sets: ["github-public"],
  },
  {
    name: "identity-with-an-expiring-binding-kube-reader",
    identity: "identity-with-an-expiring-binding",
    source: "identity",
    sets: ["kube-reader"],
    expires: ago(-2 * HOUR),
  },
  { name: "referenced-identity-operator-grant", identity: "referenced-identity", source: "operator", sets: ["pypi"] },
].map(({ name, identity, source, sets, expires }) =>
  create(PolicyBindingSchema, {
    identity: { namespace: "agentplane-visual", name, uid: `binding-${name}` },
    generation: 1n,
    labels: source === "git" ? { "kustomize.toolkit.fluxcd.io/name": "harness" } : {},
    ownerReferences:
      source === "identity"
        ? [
            {
              apiVersion: "agentplane.allegedly.works/v1alpha1",
              kind: "Identity",
              name: identity,
              uid: `identity-${identity}`,
            },
          ]
        : [],
    spec: {
      subject: { identity: { name: identity } },
      policySets: sets,
      ...(expires ? { expiresAt: timestampFromDate(new Date(expires)) } : {}),
    },
    status: {
      conditions: [
        { type: "ActionsReady", status: "True", reason: "Valid", message: "spec accepted", observedGeneration: 1n },
      ],
    },
  })
);

/** The WorkloadCredentials acting as an identity, which the page cannot see but the Policy Service refuses on. */
const identityCredentials = [
  { credential: "agentplane-visual/standing-agent", identity: "credential-referenced-identity" },
];

/**
 * The Policy Service's DeleteIdentity: its Flux, unowned-binding and credential refusals, then garbage collection.
 * `validateOnly` runs the same refusals and deletes nothing.
 */
function deleteIdentity(name: string, uid: string | null, validateOnly: boolean): unknown {
  const identity = identities.find((item) => item.identity?.name === name);
  if (!identity) return undefined;
  if (identity.identity?.uid !== uid)
    return Response.json({ code: 10, message: "Identity changed; refresh the identities view" }, { status: 409 });
  if ("kustomize.toolkit.fluxcd.io/name" in identity.labels)
    return Response.json({ code: 9, message: "Identity is managed by Flux" }, { status: 400 });
  const owned = (binding: PolicyBinding): boolean => binding.ownerReferences.some((owner) => owner.uid === uid);
  const referencing = identityBindings.filter(
    (binding) => binding.spec?.subject?.identity?.name === name && !owned(binding)
  );
  const credentials = identityCredentials.filter((item) => item.identity === name);
  if (referencing.length || credentials.length)
    return Response.json(
      {
        code: 9,
        message: "Identity is named by PolicyBindings it does not own or WorkloadCredentials",
        details: [
          {
            "@type": "type.googleapis.com/google.rpc.PreconditionFailure",
            violations: [
              ...referencing.map((binding) => ({
                type: "PolicyBinding",
                subject: binding.identity?.name,
                description: "names this Identity and is not owned by it",
              })),
              ...credentials.map(({ credential }) => ({
                type: "WorkloadCredential",
                subject: credential,
                description: "acts as this Identity",
              })),
            ],
          },
        ],
      },
      { status: 400 }
    );
  if (validateOnly) return {};
  identities = identities.filter((item) => item !== identity);
  identityBindings = identityBindings.filter((binding) => !owned(binding));
  return {};
}

/** What the Action Service auto-decides for ready-sandbox, from the sets those bindings name. */
function actionPolicy(namespace: string, name: string) {
  const policy = (binding: string, policySet: string, index: number, actionNames: string[]) => ({
    binding,
    policySet,
    index,
    policy: { kind: { case: "exactActions" as const, value: { actions: [{ group: "github", names: actionNames }] } } },
  });
  return create(GetActionPolicyResponseSchema, {
    actionPolicy: {
      subject: { namespace, name },
      synced: true,
      autoApproveIf: [
        policy("ready-sandbox-k2m9x", "test-coder", 0, ["get_file_contents", "list_commits", "search_code"]),
        {
          binding: "ready-sandbox-k2m9x",
          policySet: "test-coder",
          index: 1,
          policy: {
            kind: {
              case: "argumentSchema",
              value: {
                actions: [{ group: "github", names: ["create_issue"] }],
                argumentSchema: {
                  properties: { owner: { const: "harness-owner" }, repo: { const: "harness-repo" } },
                  required: ["owner", "repo"],
                },
              },
            },
          },
        },
        policy("ready-sandbox-k2m9x", "harness-reviews", 0, ["pull_request_read", "list_pull_requests"]),
        {
          binding: "ready-sandbox-push-afternoon",
          policySet: "harness-push",
          index: 0,
          policy: {
            kind: {
              case: "argumentSchema",
              value: {
                actions: [{ group: "github", names: ["push_files"] }],
                argumentSchema: { properties: { branch: { pattern: "^harness/" } }, required: ["branch"] },
              },
            },
          },
        },
      ],
    },
  });
}

const GITHUB_ADMITTED = {
  host: "api.github.com",
  outcome: Decision_Outcome.ALLOW,
  address: "140.82.116.5",
  binding: "ready-sandbox-github-public",
  policy: "github-public",
  rule: 0,
} satisfies Omit<DecisionFixture, "at">;

const PYPI_REFUSED = {
  host: "pypi.org",
  outcome: Decision_Outcome.DENY,
  reason: Decision_Reason.NO_RULE,
} satisfies Omit<DecisionFixture, "at">;

// Oldest first, as the proxy sends the whole retained log.
const DECISIONS: Decision[] = [
  decisionFixture({ ...GITHUB_ADMITTED, at: ago(9 * 60_000), method: "CONNECT" }),
  decisionFixture({ ...GITHUB_ADMITTED, at: ago(9 * 60_000 - 200), substituted: true }),
  decisionFixture({ ...GITHUB_ADMITTED, at: ago(7 * 60_000), substituted: true }),
  decisionFixture({ ...GITHUB_ADMITTED, at: ago(6 * 60_000), substituted: true }),
  decisionFixture({ ...PYPI_REFUSED, at: ago(5 * 60_000) }),
  decisionFixture({ ...PYPI_REFUSED, at: ago(4 * 60_000) }),
  decisionFixture({ ...PYPI_REFUSED, at: ago(3 * 60_000) }),
  decisionFixture({
    at: ago(60_000),
    host: "example.invalid",
    method: "CONNECT",
    outcome: Decision_Outcome.DENY,
    reason: Decision_Reason.NO_BINDING,
  }),
];

const IDLE_THREAD = "5f1c4a2e-0000-4000-8000-000000000001";
const UNNAMED_STOPPED_THREAD = "5f1c4a2e-0000-4000-8000-000000000000";
const RUNNING_THREAD = "5f1c4a2e-0000-4000-8000-000000000002";
const SUSPENDED_THREAD = "5f1c4a2e-0000-4000-8000-000000000004";
const DELETED_SANDBOX_THREAD = "5f1c4a2e-0000-4000-8000-000000000005";
const CODEX_ACTIVITY_HISTORY_IDLE_THREAD = "5f1c4a2e-0000-4000-8000-000000000010";
const CODEX_ACTIVITY_HISTORY_RUNNING_THREAD = "5f1c4a2e-0000-4000-8000-000000000011";
const CODEX_ACTIVITY_RESTARTING_THREAD = "5f1c4a2e-0000-4000-8000-000000000012";
const THREE_UNPROCESSED_THREAD = "5f1c4a2e-0000-4000-8000-000000000007";
const ONE_UNPROCESSED_THREAD = "5f1c4a2e-0000-4000-8000-000000000008";
const DELIVERY_FAILED_THREAD = "5f1c4a2e-0000-4000-8000-000000000009";
const ARCHIVED_THREAD = "5f1c4a2e-0000-4000-8000-000000000006";

const ACTION_REQUEST_ID = "d49b85b5-849f-4e7d-a644-d4a8b8c16127";
const inboxOverrides = new Map<string, JsonValue>();
const requiredEnvironmentOverrides = new Map<string, SessionStatus_RequiredEnvironment>();

// The Dispatcher's mailbox status for each thread that shows a badge, as `WatchMailboxStatus` frames: the same
// notice states the Notification Service fixtures below describe.
function mailboxStatusFrames(session: string): unknown[] {
  const extra = flags.has("notificationExtraEntry") && session === IDLE_THREAD;
  const admitted = { throughCursor: "7", state: "DELIVERY_STATE_RUNNER_ADMITTED" };
  const mailbox = (cursors: { last: number; acknowledged?: number; covered?: number }) => ({
    sessionId: session,
    mailboxId: `mailbox-${session}`,
    lastCursor: String(cursors.last),
    acknowledged: String(cursors.acknowledged ?? 0),
    covered: String(cursors.covered ?? 0),
  });
  const statusBySession: Record<string, object> = {
    [IDLE_THREAD]: {
      mailbox: mailbox({ last: extra ? 10 : 9, acknowledged: 4, covered: 7 }),
      unannouncedCount: extra ? "3" : "2",
      unacknowledgedCount: extra ? "6" : "5",
      latestNotice: admitted,
      noticeDueAt: ago(-5000),
      wait: "MAILBOX_NOTICE_WAIT_DEBOUNCE",
    },
    [UNNAMED_STOPPED_THREAD]: {
      mailbox: mailbox({ last: 3, acknowledged: 1, covered: 1 }),
      unannouncedCount: "2",
      unacknowledgedCount: "2",
      noticeDueAt: ago(-60000),
      wait: "MAILBOX_NOTICE_WAIT_DEBOUNCE",
    },
    [RUNNING_THREAD]: {
      mailbox: mailbox({ last: 2, covered: 2 }),
      unacknowledgedCount: "2",
      latestNotice: { throughCursor: "2", state: "DELIVERY_STATE_FAILED", reason: "runner unavailable" },
    },
    [THREE_UNPROCESSED_THREAD]: {
      mailbox: mailbox({ last: 3 }),
      unannouncedCount: "2",
      unacknowledgedCount: "3",
      latestNotice: admitted,
    },
    [ONE_UNPROCESSED_THREAD]: {
      mailbox: mailbox({ last: 1, covered: 1 }),
      unacknowledgedCount: "1",
      latestNotice: admitted,
    },
    [DELIVERY_FAILED_THREAD]: {
      mailbox: mailbox({ last: 1 }),
      unannouncedCount: "1",
      unacknowledgedCount: "1",
      latestNotice: { throughCursor: "1", state: "DELIVERY_STATE_FAILED", reason: "runner unreachable" },
    },
  };
  return [
    toJson(
      WatchMailboxStatusResponseSchema,
      fromJson(WatchMailboxStatusResponseSchema, JSON.parse(JSON.stringify({ status: statusBySession[session] ?? {} })))
    ),
  ];
}

// Each fake watch emits the actual generated resource and watch messages.
function notificationFrames(session: string, kind: string, delta: boolean): unknown[] {
  const extra = flags.has("notificationExtraEntry") && session === IDLE_THREAD;
  const badge =
    session === THREE_UNPROCESSED_THREAD
      ? { unannouncedCount: 2, pendingAcknowledgementCount: 3 }
      : session === ONE_UNPROCESSED_THREAD
        ? { pendingAcknowledgementCount: 1 }
        : session === DELIVERY_FAILED_THREAD
          ? { unannouncedCount: 1, pendingAcknowledgementCount: 1 }
          : undefined;
  const first = session === IDLE_THREAD;
  const second = session === UNNAMED_STOPPED_THREAD;
  const third = session === RUNNING_THREAD;
  if (kind === "inbox:watch") {
    const defaultInbox = first
      ? {
          id: "inbox-one",
          sessionId: session,
          lastCursor: extra ? "10" : "9",
          acknowledged: "4",
          covered: "7",
          latestNotice: { throughCursor: "7", attempted: true, admitted: true },
          delivery: {
            unannouncedCount: extra ? 3 : 2,
            pendingAcknowledgementCount: extra ? 6 : 5,
            waitReason: "NOTICE_WAIT_REASON_AWAITING_CONFIRMATION",
            nextWorkAt: ago(-5000),
          },
        }
      : second
        ? {
            id: "inbox-two",
            sessionId: session,
            lastCursor: "3",
            acknowledged: "1",
            covered: "1",
            delivery: {
              unannouncedCount: 2,
              pendingAcknowledgementCount: 2,
              waitReason: "NOTICE_WAIT_REASON_DEBOUNCING",
              noticeDueAt: ago(-60000),
              quietUntil: ago(-60000),
              maxWaitAt: ago(-120000),
            },
          }
        : third
          ? {
              id: "inbox-three",
              sessionId: session,
              lastCursor: "2",
              covered: "2",
              deliveryError: "runner unavailable",
              latestNotice: { throughCursor: "2", attempted: true },
              delivery: { pendingAcknowledgementCount: 2, waitReason: "NOTICE_WAIT_REASON_DELIVERY_RETRY" },
            }
          : badge
            ? {
                id: `inbox-${session}`,
                sessionId: session,
                delivery: badge,
                ...(session === DELIVERY_FAILED_THREAD
                  ? { deliveryError: "runner unreachable" }
                  : { latestNotice: { confirmed: true } }),
              }
            : undefined;
    const inbox = inboxOverrides.has(session) ? inboxOverrides.get(session) : defaultInbox;
    return [
      toJson(
        WatchInboxResponseSchema,
        fromJson(WatchInboxResponseSchema, JSON.parse(JSON.stringify(inbox ? { inbox } : { noInbox: {} })))
      ),
    ];
  }
  if (kind === "inbox/entries:watch") {
    const action = (cursor: number, state: string) => ({
      cursor: String(cursor),
      createdAt: ago(0),
      event: { actions: { requestId: ACTION_REQUEST_ID, sequence: cursor } },
      actionState: `ACTION_STATE_${state}`,
    });
    const github = (cursor: number, event: string, actionName: string, conclusion?: string) => ({
      cursor: String(cursor),
      createdAt: ago(0),
      event: { github: { event: `GITHUB_EVENT_NAME_${event}`, action: actionName } },
      githubConclusion: conclusion,
    });
    const entries = first
      ? [
          action(5, "DECISION_PENDING"),
          github(6, "CHECK_RUN", "completed", "success"),
          github(7, "ISSUE_COMMENT", "created"),
          action(8, "RUNNING"),
          action(9, "SUCCEEDED"),
          ...(extra ? [github(10, "WORKFLOW_RUN", "completed")] : []),
        ]
      : second
        ? [github(2, "CHECK_RUN", "completed", "failure"), github(3, "PULL_REQUEST", "synchronize")]
        : third
          ? [action(1, "DECISION_PENDING"), action(2, "RUNNING")]
          : [];
    const frame = delta ? { delta: { upserted: entries } } : { snapshot: { entries } };
    return [
      toJson(
        WatchInboxEntriesResponseSchema,
        fromJson(WatchInboxEntriesResponseSchema, JSON.parse(JSON.stringify(frame)))
      ),
    ];
  }
  const githubSubscription = (id: string, repository: string, number: number, kind?: string, cancelled = false) => ({
    id,
    source: { github: { repository, subject: { pullRequest: { number } } } },
    cancelled,
    expiresAt: ago(cancelled ? HOUR : -HOUR),
    lastSuccessAt: ago(60000),
    github: {
      access: [
        {
          appId: "42",
          installationId: "11",
          repositoryId: "102",
          lastSuccessAt: ago(60000),
          ...(kind
            ? {
                errorKind: `SOURCE_FAILURE_KIND_${kind}`,
                error:
                  kind === "RATE_LIMITED"
                    ? "GitHub rate limited (HTTP 429)"
                    : "GitHub App access unavailable (HTTP 403)",
                errorSince: ago(30000),
                errorObservedAt: ago(10000),
                retryAt: ago(-60000),
              }
            : {}),
        },
      ],
      subject: { repositoryId: "102", subject: { pullRequest: { number } }, lastSuccessAt: ago(60000) },
    },
  });
  const subscriptions = first
    ? [
        {
          id: "subscription-one",
          source: { actions: { requestId: ACTION_REQUEST_ID } },
          expiresAt: ago(-HOUR),
          lastSuccessAt: ago(60000),
          nextSourceCheckAt: ago(-30000),
        },
        githubSubscription("subscription-two", "test-owner/test-repository", 42, undefined, true),
        githubSubscription("subscription-failure-1", "owner/repo", 1, "RATE_LIMITED"),
        githubSubscription("subscription-failure-2", "owner/repo", 2, "ACCESS_DENIED"),
      ]
    : [];
  const frame = delta ? { delta: { upserted: subscriptions } } : { snapshot: { subscriptions } };
  return [
    toJson(
      WatchSubscriptionsResponseSchema,
      fromJson(WatchSubscriptionsResponseSchema, JSON.parse(JSON.stringify(frame)))
    ),
  ];
}

function visualNativeSpec(harness: Harness, sandboxName: string) {
  const target = SANDBOXES.find((candidate) => candidate.target?.name === sandboxName)?.target;
  if (!target) throw new Error(`Missing Sandbox fixture ${sandboxName}`);
  return create(SessionSpecSchema, {
    placement: {
      kind: {
        case: "environmentHosted",
        value: { environment: { name: target.name, uid: target.uid }, harness },
      },
    },
    model: harness === Harness.CODEX ? "harness-codex-model" : "harness-claude-model",
    cwd: "/state/work",
  });
}

/** The store's copy of the sessions: the idle one named, the stopped one not, so both renderings are on the page. */
const THREADS: ThreadView[] = [
  threadFixture({
    id: IDLE_THREAD,
    name: "Idle thread",
    createdAgo: HOUR,
    foldedThrough: 14n,
    firstEventAgo: HOUR,
    lastEventAgo: 60_000,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.RUNNING,
  }),
  threadFixture({
    id: UNNAMED_STOPPED_THREAD,
    createdAgo: 2 * HOUR,
    foldedThrough: 31n,
    firstEventAgo: 2 * HOUR,
    lastEventAgo: 90 * 60_000,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
  }),
  threadFixture({
    id: RUNNING_THREAD,
    name: "Running thread",
    createdAgo: 30 * 60_000,
    foldedThrough: 23n,
    firstEventAgo: 30 * 60_000,
    lastEventAgo: 10_000,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.RUNNING,
    activeTurnId: "t2",
  }),
];

/**
 * The sidebar's cross-sandbox fixture: the three THREADS above and one per notice badge state
 * (all `ready-sandbox`), one each for the pending and suspended sandboxes, one archived, and one whose
 * `sandbox` names no live EnvironmentDescriptor at all -- the struck-through, read-only group.
 */
const THREADS_WITH_SANDBOXES: ThreadView[] = [
  ...THREADS,
  threadFixture({
    id: THREE_UNPROCESSED_THREAD,
    name: "Three unprocessed thread",
    createdAgo: 3 * HOUR,
    foldedThrough: 7n,
    firstEventAgo: 3 * HOUR,
    lastEventAgo: 2 * 60_000,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.RUNNING,
  }),
  threadFixture({
    id: ONE_UNPROCESSED_THREAD,
    name: "One unprocessed thread",
    createdAgo: 3 * HOUR,
    foldedThrough: 7n,
    firstEventAgo: 3 * HOUR,
    lastEventAgo: 3 * 60_000,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.RUNNING,
  }),
  threadFixture({
    id: DELIVERY_FAILED_THREAD,
    name: "Delivery-failed thread",
    createdAgo: 3 * HOUR,
    foldedThrough: 7n,
    firstEventAgo: 3 * HOUR,
    lastEventAgo: 4 * 60_000,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
  }),
  threadFixture({
    id: "5f1c4a2e-0000-4000-8000-000000000003",
    name: "Pending thread",
    createdAgo: 5 * 60_000,
    foldedThrough: 2n,
    feedStatus: FeedStatus.UNSPECIFIED,
    sandbox: { name: "pending-sandbox", harness: Harness.CODEX },
    harnessState: HarnessState.STOPPED,
  }),
  threadFixture({
    id: SUSPENDED_THREAD,
    name: "Suspended thread",
    createdAgo: 47 * HOUR,
    foldedThrough: 9n,
    firstEventAgo: 47 * HOUR,
    lastEventAgo: 46 * HOUR,
    sandbox: { name: "suspended-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
    setupState: SetupState.SUCCEEDED,
    launchOutcome: LaunchOutcome.STARTED,
  }),
  threadFixture({
    id: DELETED_SANDBOX_THREAD,
    name: "Read-only thread",
    createdAgo: 72 * HOUR,
    foldedThrough: 18n,
    firstEventAgo: 72 * HOUR,
    lastEventAgo: 70 * HOUR,
    sandbox: { name: "deleted-sandbox", historicalHarness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
  }),
  threadFixture({
    id: ARCHIVED_THREAD,
    name: "Archived thread",
    createdAgo: 96 * HOUR,
    archived: true,
    foldedThrough: 3n,
    firstEventAgo: 96 * HOUR,
    lastEventAgo: 95 * HOUR,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
  }),
];

for (const thread of THREADS_WITH_SANDBOXES) {
  const sandbox = SANDBOXES.find((candidate) => candidate.target?.name === thread.summary.sandbox?.name);
  if (sandbox?.target?.uid && thread.summary.sandbox) thread.summary.sandbox.uid = sandbox.target.uid;
}

function addDispatcherActivityHost(): void {
  const fixtures: ThreadView[] = [
    // A shared Codex host reports current attachment and turn state for Sessions whose retained
    // History snapshots say the opposite. The final Session starts at STREAM_LOST and recovers
    // through a later Dispatcher watch upsert.
    threadFixture({
      id: CODEX_ACTIVITY_HISTORY_IDLE_THREAD,
      name: "Codex host reports a running turn",
      createdAgo: 20 * HOUR,
      foldedThrough: 3n,
      firstEventAgo: 20 * HOUR,
      lastEventAgo: 19 * HOUR,
      sandbox: { name: "ready-sandbox", harness: Harness.CODEX },
      harnessState: HarnessState.RUNNING,
    }),
    threadFixture({
      id: CODEX_ACTIVITY_HISTORY_RUNNING_THREAD,
      name: "Codex host reports a dormant harness",
      createdAgo: 21 * HOUR,
      foldedThrough: 3n,
      firstEventAgo: 21 * HOUR,
      lastEventAgo: 20 * HOUR,
      sandbox: { name: "ready-sandbox", harness: Harness.CODEX },
      harnessState: HarnessState.RUNNING,
      activeTurnId: "history-stale-turn",
    }),
    threadFixture({
      id: CODEX_ACTIVITY_RESTARTING_THREAD,
      name: "Codex host restarting",
      createdAgo: 22 * HOUR,
      foldedThrough: 3n,
      firstEventAgo: 22 * HOUR,
      lastEventAgo: 21 * HOUR,
      sandbox: { name: "ready-sandbox", harness: Harness.CODEX },
      harnessState: HarnessState.RUNNING,
    }),
  ];
  for (const thread of fixtures) {
    if (THREADS_WITH_SANDBOXES.some((candidate) => candidate.metadata.threadId === thread.metadata.threadId)) continue;
    const sandbox = SANDBOXES.find((candidate) => candidate.target?.name === thread.summary.sandbox?.name);
    if (sandbox?.target?.uid && thread.summary.sandbox) thread.summary.sandbox.uid = sandbox.target.uid;
    THREADS_WITH_SANDBOXES.push(thread);
  }
}

function withDormantSession(thread: ThreadView): ThreadView {
  return thread.metadata.threadId === RUNNING_THREAD
    ? {
        ...thread,
        metadata: { ...thread.metadata, name: "Dormant harness thread" },
        summary: {
          ...thread.summary,
          attached: { ...thread.summary.attached!, harnessState: HarnessState.STOPPED, activeTurnId: "" },
        },
      }
    : thread;
}

/** The `failedTurn` scenarios: the idle thread's history ends in a failed turn, which is also its last completed one. */
function withFailedTurn(thread: ThreadView): ThreadView {
  return thread.metadata.threadId === IDLE_THREAD
    ? {
        ...thread,
        metadata: { ...thread.metadata, name: "Failed-turn thread" },
        summary: { ...thread.summary, lastTurnStatus: TurnStatus.FAILED },
      }
    : thread;
}

function autosuspendCountdown(): void {
  const sandbox = SANDBOXES.find((candidate) => candidate.target?.name === "ready-sandbox");
  if (!sandbox) throw new Error("Missing ready Sandbox fixture");
  sandbox.configuration!.idleSuspendAfter = create(DurationSchema, { seconds: 900n });
  sandbox.observedState!.idleSuspendAt = timestampFromDate(new Date(ago(-12 * 60_000)));
  threadEntityRows = interleavedRows;
  mapThread = (thread) =>
    thread.metadata.threadId === IDLE_THREAD
      ? {
          ...thread,
          metadata: { ...thread.metadata, name: "Idle thread awaiting autosuspend" },
          summary: {
            ...thread.summary,
            lastModelActivityAt: timestampFromDate(new Date(ago(13 * 60_000 + 25_000))),
            idleSince: timestampFromDate(new Date(ago(13 * 60_000 + 5_000))),
            attached: { ...thread.summary.attached!, activeTurnId: "" },
          },
        }
      : thread;
}

function autosuspendBusy(): void {
  autosuspendCountdown();
  const sandbox = SANDBOXES.find((candidate) => candidate.target?.name === "ready-sandbox");
  if (!sandbox) throw new Error("Missing ready Sandbox fixture");
  // Exercise busy facts taking precedence over a retained idle deadline.
  sandbox.observedState!.autosuspendBlockers = [
    create(AutosuspendBlockerSchema, { reason: "ActiveTurn", sessionId: RUNNING_THREAD }),
    create(AutosuspendBlockerSchema, { reason: "Setup", sessionId: UNNAMED_STOPPED_THREAD }),
    create(AutosuspendBlockerSchema, { reason: "Bootstrap" }),
  ];
  const countdownThread = mapThread;
  mapThread = (thread) => {
    const mapped = countdownThread(thread);
    if (thread.metadata.threadId === IDLE_THREAD)
      return { ...mapped, metadata: { ...mapped.metadata, name: "Idle thread sharing a busy Sandbox" } };
    if (thread.metadata.threadId === RUNNING_THREAD)
      return { ...mapped, metadata: { ...mapped.metadata, name: "Session running a turn" } };
    if (thread.metadata.threadId === UNNAMED_STOPPED_THREAD) {
      return {
        ...mapped,
        metadata: { ...mapped.metadata, name: "Session running setup" },
        summary: { ...mapped.summary, attached: { ...mapped.summary.attached!, setupState: SetupState.RUNNING } },
      };
    }
    return mapped;
  };
}

function autosuspendStarting(): void {
  autosuspendCountdown();
  const ready = SANDBOXES.find((candidate) => candidate.target?.name === "ready-sandbox");
  if (!ready) throw new Error("Missing ready Sandbox fixture");
  SANDBOXES.push(
    Object.assign(clone(EnvironmentDescriptorSchema, ready), {
      target: { ...ready.target!, name: "starting-sandbox", uid: "0f9c1d2e-0000-4000-8000-000000000077" },
      executionAccount: create(ServiceAccountIdentitySchema, {
        account: { namespace: ready.target!.namespace, name: "starting-sandbox" },
        uid: "starting-account",
      }),
      observedState: {
        ...ready.observedState,
        phase: SandboxPhase.CREATING,
        idleSuspendAt: undefined,
        autosuspendBlockers: [],
      },
      kubernetesDiagnostics: { ...ready.kubernetesDiagnostics, pod: undefined, sandboxStatus: {} },
    })
  );
  const countdownThread = mapThread;
  mapThread = (thread) => {
    const mapped = countdownThread(thread);
    return thread.metadata.threadId === IDLE_THREAD
      ? {
          ...mapped,
          metadata: { ...mapped.metadata, name: "Thread waiting for Sandbox startup" },
          summary: {
            ...mapped.summary,
            sandbox: {
              ...mapped.summary.sandbox!,
              name: "starting-sandbox",
              uid: "0f9c1d2e-0000-4000-8000-000000000077",
            },
            feedStatus: FeedStatus.ENDED,
            attached: {
              ...mapped.summary.attached!,
              spec: visualNativeSpec(Harness.CLAUDE, "starting-sandbox"),
              harnessState: HarnessState.STOPPED,
            },
          },
        }
      : mapped;
  };
  rememberDispatch(IDLE_THREAD);
}

let mapThread = (thread: ThreadView): ThreadView => thread;

// A 32x32 checkerboard, 95 bytes: a real image, small enough to inline.
const DIAGRAM_PNG =
  "iVBORw0KGgoAAAANSUhEUgAAACAAAAAgAQMAAABJtOi3AAAABlBMVEX///8ii+b/FUc9AAAAFElEQVR42mNg+A+ERBBEKmOgsnkA7b0/wU6R7xwAAAAASUVORK5CYII=";

const ACTIONS: ActionRequest[] = [
  fromJson(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000001",
    action: { group: "everything", name: "echo" },
    arguments: { repository: "test-owner/test-repository", token: "test-token" },
    title: "echo the test repository handle back",
    description: "Confirms the fixture connection still reaches the echo Action before the demo run.",
    idempotencyKey: "visual-pending",
    callerIdentity: { name: "visual-test-identity", uid: "visual-test-identity-uid" },
    state: "ACTION_STATE_DECISION_PENDING",
    version: "1",
    createdAt: ago(3 * 60_000),
    updatedAt: ago(3 * 60_000),
  }),
  SSH_PENDING_ACTION,
  SSH_COMPLETED_ACTION,
  fromJson(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000002",
    // An MCP group in MCP_GROUPS below, so its stored result is the tool's whole CallToolResult.
    action: { group: "example_docs", name: "render_diagram" },
    arguments: { path: "docs/test-diagram.mmd" },
    title: "render the test diagram",
    idempotencyKey: "visual-completed",
    caller: { namespace: "test-agentplane", name: "test-workload" },
    state: "ACTION_STATE_SUCCEEDED",
    version: "4",
    createdAt: ago(40 * 60_000),
    updatedAt: ago(39 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000002",
      verdict: "VERDICT_ALLOW",
      operator: {
        operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
      },
      idempotencyKey: "visual-allow",
      decidedAt: ago(39 * 60_000),
    },
    execution: {
      id: "72000000-0000-4000-8000-000000000002",
      state: "EXECUTION_STATE_SUCCEEDED",
      result: {
        content: [
          { type: "text", text: "Rendered docs/test-diagram.mmd as a 32x32 PNG." },
          { type: "image", data: DIAGRAM_PNG, mimeType: "image/png" },
          {
            type: "resource_link",
            uri: "https://docs-mcp.example.test/diagrams/test-diagram",
            name: "test-diagram",
            title: "Test diagram page",
          },
        ],
        structuredContent: { path: "docs/test-diagram.mmd", width: 32, height: 32 },
        isError: false,
      },
      createdAt: ago(39 * 60_000),
      startedAt: ago(39 * 60_000 - 500),
      completedAt: ago(39 * 60_000 - 900),
    },
  }),
  fromJson(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000003",
    action: { group: "everything", name: "echo" },
    arguments: { repository: "test-owner/other-repository" },
    title: "echo a repository outside the binding",
    description: "Reads test-owner/other-repository, which this workload has no binding for.",
    idempotencyKey: "visual-denied",
    caller: { namespace: "agentplane-visual", name: "test-coder" },
    state: "ACTION_STATE_DENIED",
    version: "2",
    createdAt: ago(80 * 60_000),
    updatedAt: ago(79 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000003",
      verdict: "VERDICT_DENY",
      operator: {
        operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
        decisionNote: "Out of scope for this workload's binding.",
      },
      idempotencyKey: "visual-deny",
      decidedAt: ago(79 * 60_000),
    },
  }),
  fromJson(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000004",
    action: { group: "github", name: "search_code" },
    arguments: { repository: "test-owner/test-repository", query: "auto_allow" },
    title: "search test-repository for auto_allow",
    idempotencyKey: "visual-auto-approved",
    caller: { namespace: "agentplane-visual", name: "ready-sandbox" },
    state: "ACTION_STATE_SUCCEEDED",
    version: "3",
    createdAt: ago(15 * 60_000),
    updatedAt: ago(14 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000004",
      verdict: "VERDICT_ALLOW",
      policy: {
        reasonCode: "REASON_CODE_AUTO_APPROVE",
        evidence: {
          bindings: [{ namespace: "agentplane-visual", name: "ready-sandbox-github-public", resourceVersion: "12345" }],
          policySets: [{ namespace: "agentplane-visual", name: "fixture_auto_allow", generation: 1 }],
          matched: {
            namespace: "agentplane-visual",
            policySet: "fixture_auto_allow",
            source: "POLICY_SOURCE_RULES",
            index: 0,
            type: "POLICY_KIND_EXACT_ACTIONS",
          },
        },
      },
      idempotencyKey: "visual-policy-allow",
      decidedAt: ago(14 * 60_000),
    },
    execution: {
      id: "72000000-0000-4000-8000-000000000004",
      state: "EXECUTION_STATE_SUCCEEDED",
      result: { matches: 3 },
      createdAt: ago(14 * 60_000),
      startedAt: ago(14 * 60_000 - 500),
      completedAt: ago(14 * 60_000 - 900),
    },
  }),
  fromJson(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000005",
    // A tool's error answer: the Action succeeded, and the CallToolResult says the tool failed.
    action: { group: "example_notes", name: "get_note" },
    arguments: { note_id: "test-missing-note" },
    title: "read the missing test note",
    idempotencyKey: "visual-tool-error",
    caller: { namespace: "agentplane-visual", name: "ready-sandbox" },
    state: "ACTION_STATE_SUCCEEDED",
    version: "4",
    createdAt: ago(10 * 60_000),
    updatedAt: ago(9 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000005",
      verdict: "VERDICT_ALLOW",
      operator: {
        operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
      },
      idempotencyKey: "visual-allow-tool-error",
      decidedAt: ago(9 * 60_000),
    },
    execution: {
      id: "72000000-0000-4000-8000-000000000005",
      state: "EXECUTION_STATE_SUCCEEDED",
      result: { content: [{ type: "text", text: "No note has the id test-missing-note." }], isError: true },
      createdAt: ago(9 * 60_000),
      startedAt: ago(9 * 60_000 - 500),
      completedAt: ago(9 * 60_000 - 900),
    },
  }),
];

const COMPACT_RESOURCE_ACTION = clone(ActionRequestSchema, COMPACT_POD_ACTION);
COMPACT_RESOURCE_ACTION.id = "70000000-0000-4000-8000-000000000011";
COMPACT_RESOURCE_ACTION.action = create(ActionIdentitySchema, { group: "kubernetes_admin", name: "resources_get" });
COMPACT_RESOURCE_ACTION.arguments = {
  apiVersion: "v1",
  kind: "ConfigMap",
  namespace: "test-apps",
  name: "test-demo-config",
};
COMPACT_RESOURCE_ACTION.title = "read the demo config";
COMPACT_RESOURCE_ACTION.description = "Read-only inspection of the demo configuration.";
COMPACT_RESOURCE_ACTION.idempotencyKey = "visual-resource-compact-pending";

const GMAIL_DRAFT_ACTION: ActionRequest = fromJson(ActionRequestSchema, {
  id: "70000000-0000-4000-8000-000000000010",
  action: { group: "gmail", name: "drafts_create" },
  arguments: {
    to: ["reviewer@example.com"],
    cc: ["release-team@example.com"],
    subject: "Release notes",
    body: "The release is ready.\nPlease review it before sending.",
    thread_id: "release-thread-123",
  },
  title: "prepare the release email",
  description: "Check the recipients and body before approving.",
  idempotencyKey: "visual-gmail-draft-completed",
  caller: { namespace: "agentplane-visual", name: "ready-sandbox" },
  state: "ACTION_STATE_SUCCEEDED",
  version: "4",
  createdAt: ago(7 * 60_000),
  updatedAt: ago(6 * 60_000),
  decision: {
    id: "71000000-0000-4000-8000-000000000010",
    verdict: "VERDICT_ALLOW",
    operator: {
      operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
    },
    idempotencyKey: "visual-allow-gmail-draft",
    decidedAt: ago(6 * 60_000),
  },
  execution: {
    id: "72000000-0000-4000-8000-000000000010",
    state: "EXECUTION_STATE_SUCCEEDED",
    result: {
      content: [],
      structuredContent: {
        id: "draft-release-123",
        message: { payload: { headers: [{ name: "Subject", value: "Release notes" }] } },
      },
      isError: false,
    },
    createdAt: ago(6 * 60_000),
    startedAt: ago(6 * 60_000 - 500),
    completedAt: ago(6 * 60_000 - 1_500),
  },
});

const CONVERSATION_SOURCE = "visual-runner";
const payloadBodies = new Map<string, string>();

function payloadKey(ownerId: string, field: ThreadPayloadField, generation: string): string {
  return `${ownerId}:${ThreadPayloadField[field].toLowerCase()}:${generation}`;
}

function payload(
  ownerCursor: number,
  ownerId: string,
  field: ThreadPayloadField,
  body: string,
  revisionCursor = ownerCursor
): ThreadPayloadReference {
  const reference = create(ThreadPayloadReferenceSchema, {
    projectionEpoch: CONVERSATION_EPOCH,
    ownerCursor: BigInt(ownerCursor),
    ownerId,
    field,
    generation: BigInt(ownerCursor),
    revisionCursor: BigInt(revisionCursor),
    chunkCount: 1n,
  });
  payloadBodies.set(payloadKey(ownerId, field, ownerCursor.toString()), body);
  return reference;
}

function entity(
  id: string,
  cursor: number,
  entity: ThreadEntity["entity"],
  extra: { threadId?: string } = {}
): Record<string, unknown> {
  const { kind, pending, state } = electricEntityVariant(entity);
  return {
    thread_id: extra.threadId ?? THREADS[0].metadata.threadId,
    projection_epoch: CONVERSATION_EPOCH,
    entity_kind: kind,
    entity_id: id,
    cursor: String(cursor),
    revision_cursor: String(cursor),
    pending,
    state,
  };
}

function viewState(
  throughCursor: number,
  activeTurn: string | null,
  status: ThreadFeedStatus = ThreadFeedStatus.ACTIVE,
  appliedModel: string | null = "harness-claude-model"
): Record<string, unknown> {
  return entity("current", throughCursor, {
    case: "viewState",
    value: create(ThreadViewStateSchema, {
      controls: {
        appliedModel: appliedModel ?? undefined,
        activeTurnId: activeTurn ?? undefined,
        harnessState: activeTurn === null ? "stopped" : "running",
      },
      operational: {
        status,
        lastVerifiedCursor: BigInt(throughCursor),
      },
    }),
  });
}

function scopeToThread(threadId: string, rows: Record<string, unknown>[]): Record<string, unknown>[] {
  return rows.map((row) => (row.entity_kind === "view_state" ? { ...row, thread_id: threadId } : row));
}

function fixtureEvent(observation: MessageInitShape<typeof EventSchema>["observation"]): Event {
  return create(EventSchema, { observation });
}

function lifecycle(cursor: number, event: Event, threadId?: string): Record<string, unknown> {
  return entity(
    String(cursor),
    cursor,
    { case: "lifecycle", value: create(ThreadLifecycleSchema, { event }) },
    { threadId }
  );
}

function item(
  cursor: number,
  id: string,
  kind: ItemKind,
  text: string | null,
  extra: {
    tool?: string;
    arguments?: string;
    output?: string;
    failed?: boolean;
    recovery?: RecoveryDisposition;
    recoveryReason?: string;
    complete?: boolean;
    turn?: string;
    threadId?: string;
  } = {}
): Record<string, unknown> {
  const completion =
    extra.complete === false
      ? undefined
      : kind === ItemKind.TOOL_CALL
        ? {
            case: "tool" as const,
            value: create(ThreadItemToolCompletionSchema, { succeeded: extra.failed !== true }),
          }
        : { case: "text" as const, value: create(ThreadItemTextCompletionSchema, {}) };
  return entity(
    id,
    cursor,
    {
      case: "item",
      value: create(ThreadItemSchema, {
        kind,
        toolName: extra.tool ?? "",
        completion,
        recovery: extra.recovery,
        recoveryReason: extra.recoveryReason,
        turnId: extra.turn,
        textRef: text === null ? undefined : payload(cursor, id, ThreadPayloadField.TEXT, text),
        argumentsRef:
          extra.arguments === undefined
            ? undefined
            : payload(cursor, id, ThreadPayloadField.ARGUMENTS, extra.arguments),
        outputRef:
          extra.output === undefined ? undefined : payload(cursor, id, ThreadPayloadField.OUTPUT, extra.output),
      }),
    },
    {
      threadId: extra.threadId,
    }
  );
}

function command(
  cursor: number,
  id: string,
  operation: Operation,
  outcome: ThreadCommandOutcome,
  options: { reason?: string; text?: string; requestedValue?: string } = {}
): Record<string, unknown> {
  return entity(id, cursor, {
    case: "command",
    value: create(ThreadCommandSchema, {
      operation,
      outcome,
      outcomeCursor: outcome === ThreadCommandOutcome.PENDING ? undefined : BigInt(cursor),
      outcomeReason: options.reason,
      requestedValue: options.requestedValue,
      inputRef:
        options.text === undefined ? undefined : payload(cursor, id, ThreadPayloadField.COMMAND_INPUT, options.text),
    }),
  });
}

function confirmedInput(
  cursor: number,
  entityId: string,
  harnessMessageId: string,
  originCommandIds: string[],
  text: string,
  { threadId, turnId }: { threadId?: string; turnId?: string } = {}
): Record<string, unknown> {
  const ownerId = harnessMessageId || `confirmed:${cursor}`;
  return entity(
    entityId,
    cursor,
    {
      case: "confirmedInput",
      value: create(ThreadConfirmedInputSchema, {
        harnessMessageId,
        originCommandIds,
        turnId,
        inputRef: payload(cursor, ownerId, ThreadPayloadField.CONFIRMED_INPUT, text),
      }),
    },
    { threadId }
  );
}

const LONG_REASONING_BODY = Array.from(
  { length: 18 },
  (_, index) =>
    `Pass ${index + 1}: I compare the stored body with the event projection, check each boundary for lost formatting, and keep the complete note available as ordinary Markdown. This section is deliberately long to exercise scrolling inside one disclosure.`
).join("\n\n");

function standardRows(
  threadId: string,
  longReasoningPreview: boolean,
  longReasoningBody: boolean
): Record<string, unknown>[] {
  const suspended = threadId === SUSPENDED_THREAD;
  const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === threadId);
  if (!thread) throw new Error(`Unknown fixture Thread: ${threadId}`);
  const rows = [
    viewState(
      34,
      suspended ? null : "turn-visual",
      suspended ? ThreadFeedStatus.ENDED : ThreadFeedStatus.ACTIVE,
      thread.summary.attached?.spec?.model
    ),
    confirmedInput(4, "user-1", "user-1", ["input-1"], "List the repository files.", {
      threadId,
      turnId: "turn-visual",
    }),
    item(10, "tool-0", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Read",
      arguments: '{"path":"README.md"}',
      output: "# test-repository\n\nRepository instructions are available.",
    }),
    item(
      20,
      "r-1",
      ItemKind.REASONING,
      longReasoningBody
        ? LONG_REASONING_BODY
        : longReasoningPreview
          ? "I will compare the projected row with its source payload. **The streamed body must retain its Markdown formatting** while the one-line preview clips what does not fit. I will verify the fetch path and expanded content before changing behavior. ".repeat(
              2
            )
          : "I will inspect the repository structure, compare **the relevant implementation and tests**, then confirm which path preserves the existing behavior before proposing a change.",
      { threadId }
    ),
    item(28, "m-1", ItemKind.ASSISTANT_TEXT, "I found the project files and the relevant tests.", { threadId }),
    lifecycle(
      31,
      fixtureEvent({ case: "harnessStderr", value: { data: new TextEncoder().encode("warning: fixture stderr") } }),
      threadId
    ),
    item(34, "m-2", ItemKind.ASSISTANT_TEXT, "Next I will read the focused implementation.", {
      threadId,
      complete: false,
    }),
  ];
  return scopeToThread(threadId, rows);
}

/** A tool run with a consecutive group of empty reasoning summaries between its calls. */
function consecutiveReasoningRows(threadId: string): Record<string, unknown>[] {
  const rows = [
    viewState(70, null),
    item(10, "reasoning-group-tool-before", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: JSON.stringify({ command: "agentplane actions submit sandbox/exec" }),
    }),
    item(20, "reasoning-group-empty-1", ItemKind.REASONING, "", { threadId }),
    item(30, "reasoning-group-empty-2", ItemKind.REASONING, "", { threadId }),
    item(40, "reasoning-group-empty-3", ItemKind.REASONING, "", { threadId }),
    item(50, "reasoning-group-tool-after", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: JSON.stringify({ command: "agentplane actions submit kubernetes_admin/pods_log" }),
    }),
    item(60, "reasoning-group-answer", ItemKind.ASSISTANT_TEXT, "The log check is complete.", { threadId }),
  ];
  return scopeToThread(threadId, rows);
}

function failedRows(threadId: string, afterContent: boolean): Record<string, unknown>[] {
  const error = "Test model request failed: HTTP 429. Quota exhausted for this fixture.";
  const event = fixtureEvent({
    case: "turnCompleted",
    value: { turnId: "failed-turn", status: TurnStatus.FAILED, error },
  });
  const rows = [
    viewState(afterContent ? 8 : 6, null),
    confirmedInput(4, "failed-input", "failed-input", ["input-failed"], "Inspect the test repository.", {
      threadId,
      turnId: "failed-turn",
    }),
    ...(afterContent
      ? [
          item(
            6,
            "partial",
            ItemKind.ASSISTANT_TEXT,
            "The first test files are present. Checking the remaining files…",
            { threadId }
          ),
        ]
      : []),
    lifecycle(afterContent ? 8 : 6, event, threadId),
  ];
  return scopeToThread(threadId, rows);
}

function interleavedRows(threadId: string): Record<string, unknown>[] {
  const rows = [
    viewState(18, null),
    item(3, "tool-1", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Read",
      arguments: '{"path":"README.md"}',
      output: "README opened",
    }),
    item(
      8,
      "before-input",
      ItemKind.ASSISTANT_TEXT,
      "I checked the current files before processing the queued messages.",
      {
        threadId,
        turn: "interleaved-turn",
      }
    ),
    confirmedInput(
      10,
      "coalesced-message",
      "coalesced-message",
      ["input-B", "input-C"],
      "Also inspect tests.\nKeep the patch small.",
      { threadId, turnId: "interleaved-turn" }
    ),
    item(15, "after-input", ItemKind.ASSISTANT_TEXT, "Continuing with the new model…", {
      threadId,
      turn: "interleaved-turn",
    }),
    lifecycle(
      18,
      fixtureEvent({
        case: "turnCompleted",
        value: { turnId: "interleaved-turn", status: TurnStatus.INTERRUPTED, interruptedByCommandId: "interrupt" },
      }),
      threadId
    ),
  ];
  return scopeToThread(threadId, rows);
}

/** Close-packed command states so the semaphore and its real labels can be inspected on a phone. */
function commandProgressRows(threadId: string): Record<string, unknown>[] {
  const model = command(2, "progress-model", Operation.CHANGE_MODEL, ThreadCommandOutcome.PENDING, {
    requestedValue: "test-model-next",
  });
  const effort = command(3, "progress-effort", Operation.CHANGE_REASONING_EFFORT, ThreadCommandOutcome.FAILED, {
    reason: "Not supported by harness",
    requestedValue: "high",
  });
  const noop = command(4, "progress-noop", Operation.CHANGE_MODEL, ThreadCommandOutcome.NOOP, {
    reason: "Model already selected",
    requestedValue: "current-model",
  });
  const effected = command(5, "progress-effected", Operation.CHANGE_MODEL, ThreadCommandOutcome.EFFECTED, {
    requestedValue: "applied-model",
  });
  const input =
    "Please review this change before it goes out. Check the tests and report any unexpected results or regressions.";
  return [
    { ...viewState(5, "t-progress"), thread_id: threadId },
    model,
    effort,
    noop,
    effected,
    command(9, "progress-applied-input", Operation.SUBMIT_INPUT, ThreadCommandOutcome.EFFECTED, {
      text: input,
    }),
    command(6, "progress-input", Operation.SUBMIT_INPUT, ThreadCommandOutcome.PENDING, {
      text: input,
    }),
    command(8, "progress-failed-input", Operation.SUBMIT_INPUT, ThreadCommandOutcome.FAILED, {
      text: input,
      reason: "The harness stopped before processing the message.",
    }),
    command(7, "progress-noop-input", Operation.SUBMIT_INPUT, ThreadCommandOutcome.NOOP, {
      reason: "Nothing to do",
      text: "Already handled.",
    }),
  ];
}

/** Local and remote pending inputs whose payload references are present but bodies are withheld. */
function pendingInputEchoRows(threadId: string): Record<string, unknown>[] {
  const local = command(15, "locally-retained", Operation.SUBMIT_INPUT, ThreadCommandOutcome.PENDING, {
    text: "This browser already knows the text it sent.",
  });
  const remote = command(16, "remote-pending", Operation.SUBMIT_INPUT, ThreadCommandOutcome.PENDING, {
    text: "This text is still unknown here.",
  });
  payloadBodies.delete(payloadKey("locally-retained", ThreadPayloadField.COMMAND_INPUT, "15"));
  payloadBodies.delete(payloadKey("remote-pending", ThreadPayloadField.COMMAND_INPUT, "16"));
  return [{ ...viewState(16, "t-input-echo"), thread_id: threadId }, local, remote];
}

/**
 * The statuses the main thread fixture does not produce on its own: a standalone failed tool call, a
 * run whose reasoning is still streaming beside a tool call, and queued commands. Both runs render
 * folded, which is the point: a run's summary is where its streaming and failed indicators show.
 * The run's first step, at cursor 16, is its anchor. The existing nav/header chrome leaves little
 * vertical room at phone width, so the queued-input dot at the bottom falls off the page; the desktop
 * capture is where every state here is visible.
 */
function statesRows(threadId: string, outcomes = false): Record<string, unknown>[] {
  const suspended = threadId === SUSPENDED_THREAD;
  const rows = [
    viewState(28, suspended ? null : "t2", suspended ? ThreadFeedStatus.ENDED : ThreadFeedStatus.ACTIVE),
    item(7, "tool-0", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: '{"command":"git branch -d stale"}',
      output: "fatal: branch 'stale' not found.",
      failed: true,
    }),
    item(10, "m-0", ItemKind.ASSISTANT_TEXT, "That branch does not exist.", { threadId, turn: "t1" }),
    item(16, "r-0", ItemKind.REASONING, "Running the suite twice exposes flaky failures.", {
      threadId,
      complete: false,
      turn: "t2",
    }),
    item(19, "tool-1", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: '{"command":"bazel test //..."}',
      output: "42 passed",
      turn: "t2",
    }),
    command(
      24,
      "queued-model",
      Operation.CHANGE_MODEL,
      outcomes ? ThreadCommandOutcome.FAILED : ThreadCommandOutcome.PENDING,
      {
        reason: outcomes ? "Model unavailable" : undefined,
      }
    ),
    command(
      25,
      "queued-interrupt",
      Operation.INTERRUPT_TURN,
      outcomes ? ThreadCommandOutcome.NOOP : ThreadCommandOutcome.PENDING,
      { reason: outcomes ? "Target turn already ended" : undefined }
    ),
    // Admitted and still pending, so it renders inline as a pending message bubble rather than in
    // the pending-commands box below -- see conversation.tsx's pendingSentMessage.
    command(26, "queued-submit", Operation.SUBMIT_INPUT, ThreadCommandOutcome.PENDING, {
      text: "Continue past the failing test once it lands.",
    }),
    command(27, "failed-submit", Operation.SUBMIT_INPUT, ThreadCommandOutcome.FAILED, {
      reason: "Runner could not start this turn.",
      text: "Run the rejected input.",
    }),
    command(28, "noop-submit", Operation.SUBMIT_INPUT, ThreadCommandOutcome.NOOP, {
      reason: "The harness was already stopping.",
      text: "Run the input that was not applied.",
    }),
  ];
  return scopeToThread(threadId, rows);
}

/** Mirror the screenshot's order: assistant text, a folded run, then an unfinished assistant-text
 * item whose streaming badge renders before its body. Copy is synthetic; only the row states matter. */
function streamingInterleavedRows(threadId: string): Record<string, unknown>[] {
  const activeTurn = "streaming-turn";
  let cursor = 1;
  const rows: Record<string, unknown>[] = [];

  const appendAssistantText = (id: string, text: string, streaming: boolean): void => {
    rows.push(
      item(cursor++, id, ItemKind.ASSISTANT_TEXT, text, {
        threadId,
        complete: !streaming,
        turn: activeTurn,
      })
    );
  };

  const appendRun = (prefix: string, toolCalls: number, reasoningSteps: number, failedTool?: number): void => {
    for (let index = 0; index < Math.max(toolCalls, reasoningSteps); index++) {
      if (index < toolCalls) {
        const failed = index === failedTool;
        rows.push(
          item(cursor++, `${prefix}-tool-${index}`, ItemKind.TOOL_CALL, null, {
            threadId,
            tool: "Search",
            output: failed ? "The fixture marks this tool call as failed." : undefined,
            failed,
            turn: activeTurn,
          })
        );
      }
      if (index < reasoningSteps)
        rows.push(
          item(cursor++, `${prefix}-reasoning-${index}`, ItemKind.REASONING, "Evaluating the latest results.", {
            threadId,
            turn: activeTurn,
          })
        );
    }
  };

  appendAssistantText(
    "previous-response",
    "Understood — fold it into basic itself, not into default_policies alongside it. That's the better shape: basic is \"what every agent can do\", and the API server is part of that. Let me look at basic's construction and every reference to KUBERNETES_POLICY, because folding it in makes the separate policy a lie unless I delete it too.",
    false
  );
  appendRun("large-run", 32, 17);
  appendAssistantText(
    "streaming-response-1",
    "Understood — folding it into basic rather than defaulting a separate policy. Let me check what asserts on the policy set before I move the rule.",
    true
  );
  appendRun("small-run-1", 2, 1);
  appendAssistantText(
    "streaming-response-2",
    'Understood — that\'s a different and better shape: basic is "the self-identity plumbing every agent needs", and the API server belongs in it. Let me check what merging it would touch, then do it.',
    true
  );
  appendRun("failed-run", 2, 1, 0);
  appendAssistantText(
    "streaming-response-3",
    "Understood — that's a different and better shape: basic is the floor, and Kubernetes reach is part of the floor. Let me check what that implies before editing.",
    true
  );
  appendRun("small-run-2", 3, 2);
  appendAssistantText(
    "streaming-response-4",
    'Understood — the rule belongs in basic, and the separate Kubernetes policy should be removed with it. I\'ll make the change and verify the result.\n\n```python\nanswer = "ready"\nprint(answer)',
    true
  );
  rows.unshift(viewState(cursor - 1, activeTurn));
  return scopeToThread(threadId, rows);
}

/** Three mundane observations that collapse into one comma-joined row, then a prominent one
 * (harness lost) that stands alone, then one final mundane one -- lone, so it groups with nothing. */
function lifecycleGroupRows(threadId: string): Record<string, unknown>[] {
  const rows = [
    viewState(50, null),
    lifecycle(10, fixtureEvent({ case: "turnStarted", value: { turnId: "turn-visual" } }), threadId),
    lifecycle(20, fixtureEvent({ case: "harnessStarted", value: {} }), threadId),
    lifecycle(
      30,
      fixtureEvent({ case: "turnCompleted", value: { turnId: "turn-visual", status: TurnStatus.COMPLETED } }),
      threadId
    ),
    lifecycle(40, fixtureEvent({ case: "harnessLost", value: {} }), threadId),
    lifecycle(50, fixtureEvent({ case: "harnessStarted", value: {} }), threadId),
  ];
  return scopeToThread(threadId, rows);
}

function shortThreadSwitchRows(threadId: string): Record<string, unknown>[] {
  if (threadId !== IDLE_THREAD && threadId !== UNNAMED_STOPPED_THREAD) {
    return [{ ...viewState(80, null), thread_id: threadId }];
  }
  const rekey = (row: Record<string, unknown>, id: string) => ({ ...row, entity_id: id });
  return [
    { ...viewState(80, null), thread_id: threadId },
    rekey(lifecycle(1, fixtureEvent({ case: "setupStarted", value: {} }), threadId), "visual-setup"),
    rekey(
      lifecycle(
        2,
        fixtureEvent({
          case: "setupOutput",
          value: { stream: { case: "stdout", value: new TextEncoder().encode("Workspace sync complete\n") } },
        }),
        threadId
      ),
      "visual-setup-output"
    ),
    rekey(
      lifecycle(3, fixtureEvent({ case: "setupFinished", value: { exitCode: 0 } }), threadId),
      "visual-setup-finished"
    ),
    rekey(
      lifecycle(10, fixtureEvent({ case: "turnStarted", value: { turnId: "visual-turn" } }), threadId),
      "visual-lifecycle-before"
    ),
    rekey(lifecycle(11, fixtureEvent({ case: "harnessStarted", value: {} }), threadId), "visual-harness-before"),
    confirmedInput(20, "visual-input", "visual-input", [], "Check the short thread after switching.", { threadId }),
    rekey(
      lifecycle(
        30,
        fixtureEvent({ case: "turnCompleted", value: { turnId: "visual-turn", status: TurnStatus.COMPLETED } }),
        threadId
      ),
      "visual-lifecycle-after"
    ),
    rekey(lifecycle(31, fixtureEvent({ case: "harnessStarted", value: {} }), threadId), "visual-harness-after"),
    item(40, "visual-reasoning", ItemKind.REASONING, "The history has seven compact rows.", { threadId }),
    item(50, "visual-answer", ItemKind.ASSISTANT_TEXT, "The short thread is ready.", { threadId }),
    item(60, "visual-tool", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Read",
      arguments: '{"path":"notes.txt"}',
      output: "No additional history is needed.",
    }),
  ];
}

/** Finished long Bash calls amid variable-height messages, matching the browser integration
 * history's content and virtualizer load. Tests choose geometry and perform every gesture. */
function collapsibleCommandRows(threadId: string, below: number): Record<string, unknown>[] {
  let cursor = 0;
  const message = (prefix: string, index: number) =>
    item(
      ++cursor,
      `${prefix}-${index}`,
      ItemKind.ASSISTANT_TEXT,
      `Window message ${String(index).padStart(3, "0")}: ` + "measured variable-height text ".repeat((index % 4) + 1),
      { threadId }
    );
  const rows = [
    item(++cursor, "retained-prefix", ItemKind.ASSISTANT_TEXT, "Test retained prefix", { threadId }),
    ...Array.from({ length: 25 }, (_, index) => message("above", index)),
    ...["a", "b", "c"].map((name) =>
      item(++cursor, `resize-tool-${name}`, ItemKind.TOOL_CALL, null, {
        threadId,
        tool: "Bash",
        arguments: JSON.stringify({
          command: Array.from({ length: 24 }, (_, index) => `echo command line ${index}`).join("\n"),
          description: `Run tool ${name}`,
        }),
        output: Array.from({ length: 60 }, (_, index) => `output line ${index}`).join("\n"),
      })
    ),
    ...Array.from({ length: below }, (_, index) => message("below", index)),
  ];
  return [{ ...viewState(cursor, null), thread_id: threadId }, ...rows];
}

function setupRows(threadId: string, running = false): Record<string, unknown>[] {
  const output = (cursor: number, channel: "stdout" | "stderr", text: string) =>
    lifecycle(
      cursor,
      fixtureEvent({
        case: "setupOutput",
        value: { stream: { case: channel, value: new TextEncoder().encode(text) } },
      }),
      threadId
    );
  return [
    { ...viewState(7, null), thread_id: threadId },
    lifecycle(1, fixtureEvent({ case: "setupStarted", value: {} }), threadId),
    output(2, "stderr", "Cloning into project...\nUpdating files: 10%\r"),
    output(3, "stdout", "Workspace ready\n"),
    output(4, "stderr", "Updating files: 80%\r"),
    output(5, "stderr", "Updating files: 100%\n"),
    ...(running
      ? []
      : [
          lifecycle(6, fixtureEvent({ case: "setupFinished", value: { exitCode: 0 } }), threadId),
          lifecycle(7, fixtureEvent({ case: "harnessStarted", value: {} }), threadId),
        ]),
  ];
}

/** One user turn answered with a fenced Python code block, so Markdown's syntax highlighting of a
 * registered language renders the way tool-call Arguments/Output already do. */
function codeFenceRows(threadId: string): Record<string, unknown>[] {
  const rows = [
    viewState(20, null),
    confirmedInput(4, "user-1", "user-1", ["input-1"], "Add type hints to the greet function.", {
      threadId,
      turnId: "turn-visual",
    }),
    item(
      20,
      "m-code",
      ItemKind.ASSISTANT_TEXT,
      'Done. The signature now declares its types explicitly:\n\n```python\ndef greet(name: str) -> str:\n    return f"Hello, {name}!"\n```\n',
      { threadId }
    ),
  ];
  return scopeToThread(threadId, rows);
}

/** A reasoning step with no neighboring tool call, so `historyRows` never folds it into a run and
 * `EntityCard` renders it directly -- the standalone case, distinct from `standardRows`'s reasoning
 * step, which sits right after a tool call and so is always part of a run. */
function standaloneReasoningRows(
  threadId: string,
  longPreview: boolean,
  codeFence: boolean,
  longBody: boolean
): Record<string, unknown>[] {
  const reasoning = codeFence
    ? [
        "> Check",
        "",
        "| State | Count |",
        "| --- | --- |",
        "| Ready | 2 |",
        "",
        "- Parsed",
        "- Complete",
        "",
        "```python",
        "def greet(name: str) -> str:",
        '    return f"Hello, {name}!"',
        "```",
        "",
        "The complete result remains available when expanded.",
      ].join("\n")
    : longBody
      ? LONG_REASONING_BODY
      : longPreview
        ? "The [projection path](https://example.test/projection) may explain this result. I should **verify it** before adding a retry or changing client behavior. The latest observations still disagree, so I need to compare the source payload with its projected row before changing the client."
        : "Weighing which path to try next.";
  const rows = [
    viewState(24, null),
    confirmedInput(4, "user-1", "user-1", ["input-1"], "What should we try next?", {
      threadId,
      turnId: "turn-visual",
    }),
    item(20, "r-solo", ItemKind.REASONING, reasoning, { threadId }),
    item(24, "m-1", ItemKind.ASSISTANT_TEXT, "Let's fix the root cause.", { threadId }),
  ];
  return scopeToThread(threadId, rows);
}

/** The command Codex records for a script it ran through a shell: the argv, joined, with the script
 * double-quoted. */
function codexShellCommand(script: string): string {
  return `/bin/bash -lc "${script.replace(/["\\$`]/g, "\\$&")}"`;
}

const LONG_QUERY_SCRIPT = [
  `curl -sS -u 'test-user:test-credential' --data-urlencode "query=WITH latest AS (SELECT DISTINCT ON (account_id, security_id) account_id, security_id, institution_value, captured_at FROM holding_snapshots ORDER BY account_id, security_id, captured_at DESC, id DESC)`,
  `SELECT l.institution_name, a.name AS account, s.name AS security, round(sum(h.institution_value)::numeric, 2) AS market_value FROM latest h JOIN accounts a ON a.account_id = h.account_id JOIN links l ON l.item_id = a.item_id LEFT JOIN securities s ON s.security_id = h.security_id GROUP BY 1, 2, 3 ORDER BY market_value DESC" http://test-pgweb.example/api/query`,
].join(" ");

const LONG_SCRIPT = [
  "set -euo pipefail",
  ...Array.from({ length: 16 }, (_, index) => `echo "step ${index + 1}: $(date -Is)" >> /tmp/test-progress.log`),
  "tail -n 3 /tmp/test-progress.log",
].join("\n");

/** Shell tool calls in the shapes the two harnesses record them: Claude's `Bash` with the model's
 * description, a script past the input's cap, and Codex's joined `bash -lc` command with output past
 * the output's. Neighbouring reasoning keeps them one run. */
function shellCallRows(threadId: string): Record<string, unknown>[] {
  const rows = [
    viewState(60, null),
    confirmedInput(4, "user-1", "user-1", ["input-1"], "Check the containers and the holdings.", {
      threadId,
      turnId: "turn-visual",
    }),
    item(10, "claude-bash", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: JSON.stringify({
        command: "docker ps --all --format 'table {{.Names}}\\t{{.Status}}'",
        description: "List every container and its status",
      }),
      output: "NAMES\tSTATUS\ntest-web\tUp 3 hours\ntest-db\tUp 3 hours (healthy)",
    }),
    item(20, "r-1", ItemKind.REASONING, "The containers are up, so the holdings query is next.", { threadId }),
    item(30, "codex-command", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "commandExecution",
      arguments: JSON.stringify({ command: codexShellCommand(LONG_QUERY_SCRIPT), cwd: "/test-workspace" }),
      output: JSON.stringify(
        Array.from({ length: 24 }, (_, index) => ({
          institution_name: "Test Bank",
          account: `Test Account ${index + 1}`,
          market_value: (1000 - index * 17.5).toFixed(2),
        })),
        null,
        2
      ),
    }),
    item(40, "claude-script", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: JSON.stringify({ command: LONG_SCRIPT, timeout: 120000 }),
      output: "step 14\nstep 15\nstep 16",
      failed: true,
    }),
    item(50, "claude-streaming", ItemKind.TOOL_CALL, null, {
      threadId,
      tool: "Bash",
      arguments: '{"command": "bazel test //agentplane/...", "descri',
      complete: false,
    }),
    item(60, "m-1", ItemKind.ASSISTANT_TEXT, "The holdings query returned 24 rows.", { threadId }),
  ];
  return scopeToThread(threadId, rows);
}

/** Two reasoning steps with no neighbouring tool call, so each stands alone, both unfinished: one in
 * the turn the harness is running, which is streaming, and one in an earlier turn that ended without
 * finishing it, which is incomplete. */
function unfinishedReasoningRows(threadId: string): Record<string, unknown>[] {
  const rows = [
    viewState(30, "turn-visual"),
    item(10, "r-stalled", ItemKind.REASONING, "A step its turn ended without finishing.", {
      threadId,
      complete: false,
      turn: "turn-earlier",
    }),
    item(20, "m-1", ItemKind.ASSISTANT_TEXT, "Between the two steps.", { threadId, turn: "turn-earlier" }),
    item(30, "r-running", ItemKind.REASONING, "A step the running turn is still working through.", {
      threadId,
      complete: false,
      turn: "turn-visual",
    }),
  ];
  return scopeToThread(threadId, rows);
}

/** What a recovery leaves on most of a finished turn: every item retained and finished, none badged. */
function quietRecoveryRows(threadId: string): Record<string, unknown>[] {
  const retained = { threadId, recovery: RecoveryDisposition.RETAINED };
  const retainedTool = (cursor: number, id: string) =>
    item(cursor, id, ItemKind.TOOL_CALL, null, {
      ...retained,
      tool: "Retained tool",
      arguments: '{"outcome":"succeeded","context":"retained"}',
      output: "Succeeded and retained: no badge",
    });
  return [
    { ...viewState(50, null), thread_id: threadId },
    retainedTool(10, "retained-tool-1"),
    item(20, "retained-reasoning-in-run", ItemKind.REASONING, "Retained reasoning in a run: no badge", retained),
    retainedTool(30, "retained-tool-2"),
    item(40, "retained-text", ItemKind.ASSISTANT_TEXT, "Retained assistant text: no badge row above it", retained),
    item(50, "retained-reasoning-alone", ItemKind.REASONING, "Retained reasoning on its own: no badge", retained),
  ];
}

function recoveryRows(threadId: string, kind: "messages" | "tools" | "quiet"): Record<string, unknown>[] {
  if (kind === "quiet") return quietRecoveryRows(threadId);
  const rows =
    kind === "tools"
      ? [
          item(10, "revised-tool", ItemKind.TOOL_CALL, null, {
            threadId,
            tool: "Bash",
            complete: false,
            recovery: RecoveryDisposition.REVISED,
            arguments: '{"command":"write-report"}',
          }),
          item(20, "discarded-tool", ItemKind.TOOL_CALL, null, {
            threadId,
            tool: "Bash",
            output: "Succeeded, then discarded from context",
            recovery: RecoveryDisposition.ABSENT,
          }),
          item(30, "failed-tool", ItemKind.TOOL_CALL, null, {
            threadId,
            tool: "Retained tool",
            output: "Failed, still in context",
            failed: true,
            recovery: RecoveryDisposition.RETAINED,
          }),
          item(40, "unknown-tool", ItemKind.TOOL_CALL, null, {
            threadId,
            tool: "Bash",
            complete: false,
            recovery: RecoveryDisposition.UNKNOWN,
            recoveryReason: "The harness history could not be inspected.",
          }),
        ]
      : [
          item(10, "retained-text", ItemKind.ASSISTANT_TEXT, "Retained text, interrupted mid-reply", {
            threadId,
            complete: false,
            recovery: RecoveryDisposition.RETAINED,
          }),
          item(20, "discarded-text", ItemKind.ASSISTANT_TEXT, "Remember the name in the margin", {
            threadId,
            complete: false,
            recovery: RecoveryDisposition.ABSENT,
          }),
          item(30, "revised-text", ItemKind.ASSISTANT_TEXT, "This is the text retained for the next turn.", {
            threadId,
            complete: false,
            recovery: RecoveryDisposition.REVISED,
          }),
          item(
            40,
            "unknown-text",
            ItemKind.ASSISTANT_TEXT,
            "Then she heard the bells of her city, ringing under the floor.",
            {
              threadId,
              complete: false,
              recovery: RecoveryDisposition.UNKNOWN,
              recoveryReason: "The harness history could not be inspected.",
            }
          ),
        ];
  if (kind === "tools") {
    const state = fromJson(ThreadItemSchema, rows[0].state as JsonValue);
    rows[0].state = toJson(
      ThreadItemSchema,
      create(ThreadItemSchema, {
        ...state,
        outputRef: payload(10, "revised-tool", ThreadPayloadField.OUTPUT, "aborted"),
      })
    );
  }
  return [{ ...viewState(40, null), thread_id: threadId }, ...rows];
}

let threadEntityRows = (threadId: string): Record<string, unknown>[] =>
  threadId === THREADS[2].metadata.threadId ? statesRows(threadId) : standardRows(threadId, false, false);

function realisticRolloutRows(
  threadId: string,
  entries: typeof rollout | typeof reportedRollout
): Record<string, unknown>[] {
  const rows = entries.map((entry, index) => {
    const cursor = index + 1;
    const id = `rollout-${cursor}`;
    const turn = `rollout-turn-${entry.turn}`;
    if (entry.kind === "input") {
      if (entry.text === null) throw new Error("Rollout input requires text");
      return confirmedInput(cursor, id, id, [], entry.text, { threadId, turnId: turn });
    }
    let kind: ItemKind;
    switch (entry.kind) {
      case "tool":
        kind = ItemKind.TOOL_CALL;
        break;
      case "reasoning":
        kind = ItemKind.REASONING;
        break;
      case "assistant":
        kind = ItemKind.ASSISTANT_TEXT;
        break;
      default:
        throw new Error(`Unknown rollout item kind: ${entry.kind}`);
    }
    return item(cursor, id, kind, entry.text, {
      threadId,
      turn,
      tool: entry.tool ?? undefined,
      arguments: entry.arguments ?? undefined,
      output: entry.output ?? undefined,
      failed: entry.failed,
    });
  });
  return [{ ...viewState(entries.length, null), thread_id: threadId }, ...rows];
}

/** Serves the idle Thread as a finished Codex run named `name`, whose history is `entries`. */
function serveRollout(name: string, entries: typeof rollout | typeof reportedRollout): void {
  mapThread = (thread) =>
    thread.metadata.threadId === IDLE_THREAD
      ? {
          ...thread,
          metadata: { ...thread.metadata, name },
          summary: {
            ...thread.summary,
            lastTurnStatus: TurnStatus.COMPLETED,
            attached: {
              ...thread.summary.attached!,
              spec: visualNativeSpec(Harness.CODEX, "ready-sandbox"),
              activeTurnId: "",
            },
          },
        }
      : thread;
  threadEntityRows = (id) => realisticRolloutRows(id, entries);
}

function threadScope(threadId: string): Record<string, unknown> {
  const through = threadEntityRows(threadId).find((row) => row.entity_kind === "view_state")?.revision_cursor ?? "0";
  return toJson(
    ReadThreadEntitiesResponseSchema,
    create(ReadThreadEntitiesResponseSchema, {
      projectionEpoch: CONVERSATION_EPOCH,
      throughCursor: BigInt(String(through)),
    })
  ) as Record<string, unknown>;
}

function rememberInput(text: string): void {
  new LocalCommands(THREADS[2].metadata.threadId).remember(
    create(CommandSchema, { commandId: "locally-retained", operation: { case: "submitInput", value: { text } } })
  );
}

function rememberSettledCommands(): void {
  // A settled command shows while the browser that sent it still holds it.
  const local = new LocalCommands(THREADS[2].metadata.threadId);
  local.remember(
    create(CommandSchema, {
      commandId: "queued-model",
      operation: { case: "changeModel", value: { model: "next-model" } },
    })
  );
  local.remember(
    create(CommandSchema, {
      commandId: "queued-interrupt",
      operation: { case: "interruptTurn", value: { turnId: "t2" } },
    })
  );
}

function enableSuspendedSandboxWakeOnMessage(): void {
  const sandbox = SANDBOXES.find((candidate) => candidate.target?.name === "suspended-sandbox");
  if (!sandbox) throw new Error("Missing suspended Sandbox fixture");
  sandbox.configuration!.wakeOnSend = true;
  sandbox.observedState!.suspendedBy = "Requested";
}

/** An input `commandId` this browser sent to `threadId`, and the state and reason the Dispatcher reports for it. */
function rememberDispatched(
  threadId: string,
  commandId: string,
  text: string,
  { state, reason }: { state: string; reason: string }
): void {
  const command = create(CommandSchema, { commandId, operation: { case: "submitInput", value: { text } } });
  const local = new LocalCommands(threadId);
  local.remember(command);
  local.acknowledgeDispatch(
    command,
    dispatchFromJson({
      commandId,
      sessionId: threadId,
      ...COMMAND_TARGET,
      operation: "OPERATION_SUBMIT_INPUT",
      state,
      reason,
      updatedAt: ago(1_000),
      admission: null,
    })
  );
}

function rememberDispatch(threadId = RUNNING_THREAD): void {
  rememberDispatched(threadId, "queued-dispatch", "Continue when the Sandbox is ready.", {
    state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
    reason: "sandbox_resuming",
  });
}

// What the mock Dispatcher's stream reports for a queued command, where a scene gives it a reason of
// its own.
const queuedReasons = new Map<string, string>();
const LEGACY_DISPATCH_WITH_LONG_REASON = "5034baaf-0000-4000-8000-000000000001";
const dispatchWorksets = new Map<string, Record<string, unknown>>();
const dispatchDetails = new Map<string, Record<string, unknown>>();
type NoticeRevision = { commandId: string; receiptVersion?: string; outcomeCursor?: string };
const noticeAcknowledgements = new Map<string, Array<{ notice: NoticeRevision; acknowledgedAt: string }>>();

function dispatchWorkset(withNoticeVersions = false): void {
  const reason =
    "Runner connection was lost while setting the model. The Runtime recorded the command, but the Dispatcher could not obtain an outcome before the Sandbox became unavailable. A later History update may still establish the result. The last response mentioned the disconnected execution stream.";
  const issue = {
    commandId: LEGACY_DISPATCH_WITH_LONG_REASON,
    operation: "OPERATION_CHANGE_MODEL",
    state: "DELIVERY_STATE_UNKNOWN",
    updatedAt: ago(1_000),
    ...(withNoticeVersions ? { receiptVersion: "9007199254740993" } : {}),
  };
  const failed = {
    commandId: "ef4ce91a-0000-4000-8000-000000000004",
    operation: "OPERATION_CHANGE_REASONING_EFFORT",
    state: "DELIVERY_STATE_FAILED",
    reason: "Runner refused the reasoning effort change.",
    updatedAt: ago(2_000),
    receiptVersion: "9007199254740992",
  };
  dispatchWorksets.set(RUNNING_THREAD, {
    active: [
      {
        commandId: "7988d401-0000-4000-8000-000000000002",
        operation: "OPERATION_SUBMIT_INPUT",
        state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
        reason: "sandbox_resuming",
      },
    ],
    recentIssues: [
      { ...issue, journalAdmitted: true, reason: reason.slice(0, 256), reasonTruncated: true },
      ...(withNoticeVersions ? [failed] : []),
    ],
    recentAdmittedOrCancelled: [
      {
        commandId: "2e08b63a-0000-4000-8000-000000000003",
        operation: "OPERATION_INTERRUPT_TURN",
        state: "DELIVERY_STATE_CANCELLED_IN_DISPATCHER",
      },
    ],
    moreRecentIssuesAvailable: true,
  });
  dispatchDetails.set("7988d401-0000-4000-8000-000000000002", {
    sessionId: RUNNING_THREAD,
    commandId: "7988d401-0000-4000-8000-000000000002",
    operation: "OPERATION_SUBMIT_INPUT",
    state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
    command: {
      commandId: "7988d401-0000-4000-8000-000000000002",
      submitInput: { text: "Continue when the Sandbox is ready." },
    },
  });
  dispatchDetails.set(issue.commandId, { ...issue, reason, sessionId: RUNNING_THREAD });
  if (withNoticeVersions) dispatchDetails.set(failed.commandId, { ...failed, sessionId: RUNNING_THREAD });
}

function outstandingCommandConversation(): void {
  const cannotApply = "runner FailedPrecondition: session cannot apply this operation";
  const descriptions = [
    { text: ".", reason: cannotApply },
    { text: ".", reason: cannotApply },
    { text: "continue", reason: cannotApply },
    { text: ".", reason: "sandbox_deleted" },
    {
      text: ".",
      reason:
        "runner FailedPrecondition: selected model is no longer configured; the conversation cannot continue with this model",
    },
    { model: "chatgpt-sub/oai-responses/gpt-6-astra", reason: cannotApply },
    { model: "chatgpt-sub/oai-responses/gpt-6.2-astra", reason: cannotApply },
    { model: "chatgpt-sub/oai-responses/gpt-6.2-sol", reason: cannotApply },
    { model: "chatgpt-sub/oai-responses/gpt-6.2-sol", reason: cannotApply },
    {
      model: "chatgpt-sub/oai-responses/gpt-6.2-sol",
      reason:
        "runner FailedPrecondition: cannot change model: the current model configuration is no longer available for compatibility checking",
    },
  ];
  const issues = descriptions.map(({ text, model, reason }, index) => {
    const commandId = `4d396206-d814-4443-8978-${String(index + 1).padStart(12, "0")}`;
    const row = {
      commandId,
      operation: text === undefined ? "OPERATION_CHANGE_MODEL" : "OPERATION_SUBMIT_INPUT",
      state: "DELIVERY_STATE_UNKNOWN",
      reason,
      updatedAt: ago((10 - index) * 1000),
      receiptVersion: String(index + 1),
      journalAdmitted: index === 0,
    };
    dispatchDetails.set(commandId, {
      ...row,
      sessionId: RUNNING_THREAD,
      command: { commandId, ...(text === undefined ? { changeModel: { model } } : { submitInput: { text } }) },
    });
    return row;
  });
  const queuedId = "4d396206-d814-4443-8978-000000000011";
  const projectedId = "4d396206-d814-4443-8978-000000000012";
  const queued = {
    commandId: queuedId,
    operation: "OPERATION_SUBMIT_INPUT",
    state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
    reason: "sandbox_resuming",
    updatedAt: ago(500),
  };
  const archiveTestInput =
    "Review the deployment once the Sandbox is ready. Include build status and the last deployment result in the report.";
  dispatchDetails.set(queuedId, {
    ...queued,
    sessionId: RUNNING_THREAD,
    command: { commandId: queuedId, submitInput: { text: archiveTestInput } },
  });
  const pendingHistoryIssue = {
    commandId: projectedId,
    operation: "OPERATION_SUBMIT_INPUT",
    state: "DELIVERY_STATE_UNKNOWN",
    reason: "Dispatcher did not receive an outcome before the runner disconnected.",
    updatedAt: ago(12_000),
    receiptVersion: "25",
    journalAdmitted: true,
  };
  dispatchDetails.set(projectedId, {
    ...pendingHistoryIssue,
    sessionId: RUNNING_THREAD,
    command: { commandId: projectedId, submitInput: { text: "Save a deployment summary." } },
  });
  const admissions = Array.from({ length: 7 }, (_, index) => ({
    commandId: `ad710000-0000-4000-8000-${String(index + 1).padStart(12, "0")}`,
    operation: "OPERATION_SUBMIT_INPUT",
    state: "DELIVERY_STATE_RUNNER_ADMITTED",
    updatedAt: ago(15_000 + index * 1000),
  }));
  dispatchWorksets.set(RUNNING_THREAD, {
    active: [queued],
    recentIssues: [...issues, pendingHistoryIssue],
    recentAdmittedOrCancelled: admissions,
    moreRecentAdmittedOrCancelledAvailable: true,
  });
  const original = threadEntityRows;
  threadEntityRows = (id) =>
    id === RUNNING_THREAD
      ? [
          viewState(45, "turn-visual"),
          confirmedInput(
            34,
            "user-earlier",
            "user-earlier",
            admissions.slice(0, 3).map((row) => row.commandId),
            "Continue the repository review."
          ),
          item(
            35,
            "last-reply",
            ItemKind.ASSISTANT_TEXT,
            "The previous deployment is healthy. I can check the pending changes next."
          ),
          command(37, projectedId, Operation.SUBMIT_INPUT, ThreadCommandOutcome.PENDING, {
            text: "Save a deployment summary.",
          }),
        ]
      : original(id);
}

// Real reason from a staging Dispatcher whose Role lacked a verb, on a message short enough that
// its indicator sits near the right edge of the page.
function rememberShortRefusedWake(): void {
  const commandId = "short-wake-refused";
  const reason =
    'sandbox_wake_failed: sandboxes.agentplane.allegedly.works "box" is forbidden: User "system:serviceaccount:agentplane-staging:runner-gateway" cannot update resource "sandboxes" in API group "agentplane.allegedly.works" in the namespace "agentplane-staging"';
  queuedReasons.set(commandId, reason);
  rememberDispatched(RUNNING_THREAD, commandId, "Short", { state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER", reason });
}

function rememberFailedAndUnknownDispatches(): void {
  rememberDispatched(RUNNING_THREAD, "wake-deadline-dispatch", "Please start the Sandbox when capacity is available.", {
    state: "DELIVERY_STATE_FAILED",
    reason: "wake_deadline_expired: Ready=False/Unschedulable: 0/2 nodes are available: PVC is not bound",
  });
  rememberDispatched(RUNNING_THREAD, "unknown-dispatch", "Continue when you can.", {
    state: "DELIVERY_STATE_UNKNOWN",
    reason: "Connection to the runner closed before it returned a receipt",
  });
}

function savedDeliveryIssueOutsideWorkset(): void {
  const commandId = "73343335-0000-4000-8000-000000000001";
  const state = "DELIVERY_STATE_FAILED";
  const reason = "Dispatcher could not deliver the saved input.";
  rememberDispatched(RUNNING_THREAD, commandId, "Please keep the original text.", { state, reason });
  dispatchWorksets.set(RUNNING_THREAD, { moreRecentIssuesAvailable: true });
  dispatchDetails.set(commandId, {
    commandId,
    sessionId: RUNNING_THREAD,
    operation: "OPERATION_SUBMIT_INPUT",
    state,
    reason,
    updatedAt: ago(1_000),
    receiptVersion: "9007199254740993",
  });
}

// One MCP server per row state the MCP servers page draws: linked and connected, a link whose token
// lapsed while its refresh keeps failing, a refresh the provider refused, never linked, and
// bearer-only backends that are up or unreachable.
const MCP_LINKAGES: McpServerLinkage[] = [
  create(McpServerLinkageSchema, {
    serverId: "example_docs",
    serverUrl: "https://docs-mcp.example.test/mcp",
    status: McpLinkageStatus.LINKED,
    scopes: ["openid", "offline_access"],
  }),
  create(McpServerLinkageSchema, {
    serverId: "example_cluster",
    serverUrl: "https://cluster-mcp.example.test/mcp",
    status: McpLinkageStatus.EXPIRED,
    scopes: ["openid", "email", "profile", "offline_access"],
    refreshFailure: {
      action: McpRefreshAction.RETRYING,
      error: "the token endpoint answered HTTP 503 Service Unavailable",
      attempts: 6,
      retryAt: fromJson(TimestampSchema, new Date(NOW + 4 * 60_000).toISOString()),
    },
  }),
  create(McpServerLinkageSchema, {
    serverId: "example_calendar",
    serverUrl: "https://calendar-mcp.example.test/mcp",
    status: McpLinkageStatus.DEGRADED,
    scopes: ["openid", "offline_access"],
    refreshFailure: {
      action: McpRefreshAction.RECONNECT,
      error: "the OAuth provider refused the token request: invalid_grant: Token is not active",
      attempts: 1,
    },
  }),
  create(McpServerLinkageSchema, {
    serverId: "example_pantry",
    serverUrl: "https://pantry-mcp.example.test/mcp",
    status: McpLinkageStatus.UNLINKED,
    scopes: [],
  }),
  create(McpServerLinkageSchema, {
    serverId: "example_future",
    serverUrl: "https://future-mcp.example.test/mcp",
    status: 91 as McpLinkageStatus,
    scopes: [],
    refreshFailure: {
      action: 91 as McpRefreshAction,
      error: "The provider returned an unrecognized refresh action.",
      attempts: 1,
    },
  }),
];

type McpFailure = {
  reason: McpUnavailableReason;
  detail: string;
  lastDiscoveryAt: string | undefined;
  failures: number;
};

/** An MCP group, available unless `failure` says why it is disconnected. */
function mcpGroup(key: string, executorDescription: string, failure?: McpFailure): ActionGroup {
  return create(ActionGroupSchema, {
    key,
    title: key,
    description: `Test MCP backend ${key}.`,
    executorKind: ExecutorKind.MCP,
    executorDescription,
    available: failure === undefined,
    health: failure
      ? create(McpHealthSchema, {
          state: McpLifecycle.DISCONNECTED,
          reason: failure.reason,
          detail: failure.detail,
          lastDiscoveryAt:
            failure.lastDiscoveryAt === undefined ? undefined : fromJson(TimestampSchema, failure.lastDiscoveryAt),
          retryAt: fromJson(TimestampSchema, new Date(NOW + 20_000).toISOString()),
          failures: failure.failures,
        })
      : create(McpHealthSchema, {
          state: McpLifecycle.AVAILABLE,
          lastDiscoveryAt: fromJson(TimestampSchema, ago(60_000)),
        }),
    actions: [],
    directTools: [],
  });
}

const LINKED = "Linked operator account.";
const BEARER = "Test MCP backend behind a static bearer.";
const MCP_GROUPS: ActionGroup[] = [
  mcpGroup("example_docs", LINKED),
  mcpGroup("example_cluster", LINKED, {
    reason: McpUnavailableReason.LINKAGE_UNAVAILABLE,
    detail: `the access token expired at ${ago(2 * HOUR)
      .replace("T", " ")
      .slice(0, 19)} UTC and has not been refreshed`,
    lastDiscoveryAt: ago(3 * HOUR),
    failures: 12,
  }),
  mcpGroup("example_calendar", LINKED, {
    reason: McpUnavailableReason.LINKAGE_UNAVAILABLE,
    detail: "refreshing the token failed in a way retrying cannot fix; link the account again",
    lastDiscoveryAt: ago(HOUR),
    failures: 9,
  }),
  mcpGroup("example_pantry", LINKED, {
    reason: McpUnavailableReason.LINKAGE_UNAVAILABLE,
    detail: "no account is linked",
    lastDiscoveryAt: undefined,
    failures: 4,
  }),
  mcpGroup("example_mail", BEARER, {
    reason: McpUnavailableReason.CONNECT_FAILED,
    detail: "RuntimeError: Client failed to connect: All connection attempts failed",
    lastDiscoveryAt: undefined,
    failures: 7,
  }),
  mcpGroup("gmail", "Test Gmail action group for Agentplane rendering."),
  create(ActionGroupSchema, {
    ...mcpGroup("example_notes", BEARER),
    actions: [
      create(ActionSchema, {
        name: "search_notes",
        inputSchemaValidation: {
          status: InputSchemaValidationStatus.NOT_ENFORCED,
          reason: InputSchemaValidationReason.SCHEMA_COMPILE_FAILED,
          detail: "Agentplane could not compile this tool's input schema.",
        },
      }),
    ],
  }),
  mcpGroup("ssh", BEARER),
];
const MCP_UNKNOWN_GROUPS: ActionGroup[] = [
  create(ActionGroupSchema, {
    ...mcpGroup("example_future", LINKED),
    available: false,
    health: create(McpHealthSchema, {
      state: 91 as McpLifecycle,
      detail: "This backend returned an unrecognized lifecycle state.",
    }),
  }),
  create(ActionGroupSchema, {
    ...mcpGroup("example_future_reason", BEARER),
    available: false,
    health: create(McpHealthSchema, {
      state: McpLifecycle.DISCONNECTED,
      reason: 92 as McpUnavailableReason,
      detail: "This backend returned an unrecognized health reason.",
    }),
  }),
];
let receiptActionGroup: ActionGroup | undefined;

/** Switches a test sets on the mock services, before mounting or (`publish`) while a stream is open. */
type Flag =
  | "centralSamplerEnabled"
  | "claudePaused"
  | "watchStale"
  | "threadDatabaseDisconnected"
  | "threadStreamDropped"
  | "inventoryStreamDropped"
  | "entityStreamDisconnected"
  | "entitySegmentsWithheld"
  | "threadScopeUnavailable"
  | "commandAdmissionTimedOut"
  | "commandSubmissionRefused"
  | "dispatchWatchUnavailable"
  | "pendingActions"
  | "pendingActionOverflow"
  | "compactPodAction"
  | "gmailDraftHistory"
  | "pagedActionHistory"
  | "actionGroupsUnavailable"
  | "notificationStatusUnavailable"
  | "notificationStreamDropped"
  | "notificationExtraEntry"
  | "pushBrowserAdded"
  | "connectionRenamed"
  | "unknownMcpStatus"
  | "mcpLinkageChanged"
  | "mcpHealthChanged"
  | "identityWatchUnavailable"
  | "identityBindingsUnavailable";
const flags = new Set<Flag>();

function actionGroups(): ActionGroup[] {
  const groups = flags.has("unknownMcpStatus") ? [...MCP_GROUPS, ...MCP_UNKNOWN_GROUPS] : MCP_GROUPS;
  return groups.map((row) =>
    row.key === "example_docs" && flags.has("mcpHealthChanged")
      ? create(ActionGroupSchema, {
          ...row,
          available: false,
          health: create(McpHealthSchema, {
            state: McpLifecycle.DISCONNECTED,
            reason: McpUnavailableReason.CONNECT_FAILED,
            detail: "Connection refused",
            lastDiscoveryAt: row.health?.lastDiscoveryAt,
            retryAt: fromJson(TimestampSchema, new Date(NOW + 20_000).toISOString()),
            failures: 1,
          }),
        })
      : row
  );
}

function mcpLinkages(): McpServerLinkage[] {
  return MCP_LINKAGES.filter((row) => row.serverId !== "example_future" || flags.has("unknownMcpStatus")).map((row) =>
    row.serverId === "example_docs" && flags.has("mcpLinkageChanged")
      ? create(McpServerLinkageSchema, { ...row, status: McpLinkageStatus.EXPIRED })
      : row
  );
}

function pendingActions(): ActionRequest[] {
  const pending = ACTIONS.filter((request) => request.state === ActionState.DECISION_PENDING);
  return previewAction !== null
    ? [previewAction]
    : flags.has("compactPodAction")
      ? [COMPACT_POD_ACTION]
      : flags.has("pendingActionOverflow")
        ? [COMPACT_POD_ACTION, COMPACT_RESOURCE_ACTION, ...pending]
        : flags.has("pendingActions")
          ? pending
          : [];
}

// Only what a page still asks for: the sandboxes, their bindings and their threads arrive on the
// live streams above.
routes.push(
  [
    "GET",
    /^\/upstream\/app-config\/v1\/frontend-config$/,
    () => ({
      frontendConfig: {
        traceSearch: {
          grafanaBaseUrl: "https://grafana.test.invalid",
          tempoDatasourceUid: "tempo-test",
          deploymentEnvironment: "agentplane-visual-test",
        },
        langfuseSearch: {
          baseUrl: "https://langfuse.test.invalid",
          projectId: "langfuse-visual-test",
          sessionMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.session_id",
          sandboxNamespaceMetadataKey: "attributes.agentplane.namespace",
          sandboxServiceAccountMetadataKey: "attributes.agentplane.service_account",
        },
      },
    }),
  ],
  [
    "GET",
    /^\/upstream\/app-config\/v1\/models$/,
    () => ({
      models: [
        {
          model: "harness-claude-model",
          displayName: "Harness Claude Model",
          reasoningEfforts: TEST_REASONING_EFFORTS,
        },
        { model: "next-model", displayName: "Next Model", reasoningEfforts: TEST_REASONING_EFFORTS },
        {
          model: "harness-codex-model",
          displayName: "Harness Codex Model",
          reasoningEfforts: TEST_REASONING_EFFORTS,
        },
      ],
      harnesses: [
        {
          harness: "HARNESS_CLAUDE",
          models: flags.has("claudePaused") ? [] : ["harness-claude-model", "next-model"],
        },
        { harness: "HARNESS_CODEX", models: ["harness-codex-model"] },
        ...(flags.has("centralSamplerEnabled")
          ? [{ harness: "HARNESS_CENTRAL_SAMPLER", models: ["harness-codex-model"] }]
          : []),
      ],
    }),
  ],
  [
    "GET",
    /^\/upstream\/app\/v1\/system\/journal-stats$/,
    () => ({
      sampler: {
        measuredAt: ago(60000),
        sessions: "10",
        blocks: "25",
        classifiedBlocks: "25",
        storedBytes: "1536",
        apbBlocks: "20",
        apbBytes: "1024",
        apbUncompressedBytes: "4096",
      },
    }),
  ],
  [
    "GET",
    /^\/upstream\/app\/v1\/system\/status$/,
    () => ({
      components: [
        {
          name: "Sampler",
          journalStore: "JOURNAL_STORE_SAMPLER",
          state: "SYSTEM_COMPONENT_STATE_OK",
          detail: null,
          checkedAt: ago(4000),
        },
        {
          name: "History Service",
          journalStore: "JOURNAL_STORE_HISTORY",
          state: "SYSTEM_COMPONENT_STATE_DOWN",
          detail: "UNAVAILABLE: connection refused",
          checkedAt: ago(4000),
        },
      ],
    }),
  ],
  [
    "GET",
    /^\/upstream\/app-config\/v1\/presets$/,
    () => ({
      presets: [
        {
          name: "test-coder",
          title: "Test coder",
          template: "runner",
          policySets: [...TEST_CODER_POLICY_SETS],
          inboxTags: [],
          sessionDefaults: {
            harness: "HARNESS_CODEX",
            model: "harness-codex-model",
            cwd: "/state/workspaces/{session_id}",
            reasoningEffort: "medium",
            instructions: "Work on public repositories only.",
            setupScript: "",
          },
          bootstrap: "mkdir -p /state/workspaces",
        },
      ],
    }),
  ],
  ["GET", /^\/upstream\/environments\/v1\/environment-templates$/, () => ({ names: ["runner"] })],
  [
    "GET",
    /^\/upstream\/app-config\/v1\/sandbox-form$/,
    () => ({
      policySets: [...TEST_CODER_POLICY_SETS, "pypi", "github-public"],
      newSandboxDefaults: { wakeOnSend: false },
    }),
  ],
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-requests:watch$/,
    (_match, _query, signal) => {
      const path = "/upstream/actions/v1/action-requests:watch";
      return liveNdjsonWatch(
        path,
        [actionRequestsSnapshotProtoJson(pendingActions()), actionRequestsSnapshotCompleteProtoJson()],
        () => pendingActions().map(actionRequestUpsertProtoJson),
        signal
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-groups:watch$/,
    (_match, _query, signal) => {
      const path = "/upstream/actions/v1/action-groups:watch";
      return liveNdjsonWatch(
        path,
        [actionGroupsSnapshotProtoJson(actionGroups()), actionGroupsSnapshotCompleteProtoJson()],
        () => actionGroups().map(actionGroupUpsertProtoJson),
        signal
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/actions\/v1\/operator\/mcp-servers:watch$/,
    (_match, _query, signal) => {
      const path = "/upstream/actions/v1/operator/mcp-servers:watch";
      return liveNdjsonWatch(
        path,
        [mcpLinkagesSnapshotProtoJson(mcpLinkages()), mcpLinkagesSnapshotCompleteProtoJson()],
        () =>
          mcpLinkages()
            .filter((linkage) => linkage.serverId === "example_docs")
            .map(mcpLinkageUpsertProtoJson),
        signal
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-requests$/,
    (_match, query) =>
      listActionRequestsProtoJson(
        ACTIONS.filter((request) => !query.has("state") || actionStateProtoJson(request.state) === query.get("state"))
      ),
  ],
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-requests:history$/,
    (_match, query) => {
      const past = flags.has("gmailDraftHistory")
        ? [GMAIL_DRAFT_ACTION]
        : ACTIONS.filter((request) => request.state !== ActionState.DECISION_PENDING);
      const filtered =
        query.get("includeAutoAllowed") === "false"
          ? past.filter(
              (request) => !(request.decision?.verdict === Verdict.ALLOW && request.decision.decider.case === "policy")
            )
          : past;
      const page =
        flags.has("pagedActionHistory") && !query.has("cursor")
          ? create(ListActionRequestHistoryResponseSchema, {
              actionRequests: filtered.slice(0, 2),
              nextCursor: "second-page",
            })
          : create(ListActionRequestHistoryResponseSchema, {
              actionRequests: flags.has("pagedActionHistory") ? filtered.slice(2) : filtered,
            });
      return listActionHistoryProtoJson(page);
    },
  ],
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-requests\/([^/]+)$/,
    (match) => {
      const request = previewAction?.id === match[1] ? previewAction : ACTIONS.find((item) => item.id === match[1]);
      return request
        ? getActionRequestProtoJson(request)
        : Response.json({ code: 5, message: "Action request not found" }, { status: 404 });
    },
  ],
  actionIntegrationSummaryRoute(() => actionIntegrationSummaries),
  [
    "GET",
    /^\/upstream\/connections\/v1\/operator\/connections$/,
    () => ({ connections: [sampleConnection(), ...retiredConnectionRows()].map(connectionJson) }),
  ],
  [
    "GET",
    /^\/upstream\/connections\/v1\/operator\/connection-identities$/,
    () =>
      toJson(
        ListConnectionIdentitiesResponseSchema,
        create(ListConnectionIdentitiesResponseSchema, {
          identities: [
            create(PrincipalIdentitySchema, { name: "personal", uid: "30000000-0000-4000-8000-000000000001" }),
            create(PrincipalIdentitySchema, {
              name: "operator-assistant",
              uid: "30000000-0000-4000-8000-000000000003",
            }),
          ],
        })
      ),
  ],
  // The Settings modal mounts all three tabs at once (Mantine keepMounted), so MCP servers and
  // Notifications fetch on mount even while the OAuth clients tab is the one shown in the shot.
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-groups$/,
    () => {
      if (flags.has("actionGroupsUnavailable")) {
        return Response.json(
          { code: 14, message: "the Action Service did not answer: connection refused" },
          { status: 503 }
        );
      }
      const groups = receiptActionGroup === undefined ? MCP_GROUPS : [...MCP_GROUPS, receiptActionGroup];
      return listActionGroupsProtoJson(groups);
    },
  ],
  ["GET", /^\/upstream\/actions\/v1\/operator\/push\/config$/, () => ({})],
  ["GET", /^\/upstream\/actions\/v1\/operator\/push\/subscriptions$/, () => ({ pushSubscriptions: [] })],
  [
    "GET",
    /^\/upstream\/actions\/v1\/operator\/push\/subscriptions:watch$/,
    (_match, _query, signal) =>
      liveNdjsonWatch(
        "/upstream/actions/v1/operator/push/subscriptions:watch",
        [{ snapshotComplete: {} }],
        () =>
          flags.has("pushBrowserAdded")
            ? [{ upsert: { endpoint: "https://push.example/browser", userAgent: "Second browser", createdAt: ago(0) } }]
            : [],
        signal
      ),
  ],
  [
    "POST",
    /^\/upstream\/connections\/v1\/operator\/connection-enrollments\/[^/]+\/preview$/,
    () => ({
      clientId: "test-client-registration-5d46c4f2",
      clientName: "Test external client",
      redirectUri: "https://test-client.example/oauth/callback",
      expiresAt: new Date(NOW + 10 * 60_000).toISOString(),
      version: "1",
    }),
  ],
  [
    "GET",
    /^\/upstream\/connections\/v1\/operator\/connections:watch$/,
    (_match, _query, signal) =>
      liveNdjsonWatch(
        CONNECTIONS_WATCH,
        [
          { snapshot: { connections: [sampleConnection(), ...retiredConnectionRows()].map(connectionJson) } },
          { snapshotComplete: {} },
        ],
        () => [
          {
            upsert: connectionJson(
              create(ConnectionSchema, { ...sampleConnection(), displayName: "Updated OAuth client" })
            ),
          },
        ],
        signal
      ),
  ],
  [
    "POST",
    /^\/upstream\/connections\/v1\/operator\/connection-enrollments\/[^/]+\/decision$/,
    () => ({ verdict: "VERDICT_ALLOW", redirectUrl: "https://idp.test/held-authorization" }),
  ],
  [
    "POST",
    /^\/upstream\/actions\/v1\/operator\/action-requests\/([^/]+)\/decision$/,
    (match) => {
      const request = ACTIONS.find((item) => item.id === match[1]);
      return request
        ? decideActionRequestProtoJson(
            create(ActionRequestSchema, { ...request, state: ActionState.ALLOWED, version: 2n })
          )
        : Response.json({ code: 5, message: "Action request not found" }, { status: 404 });
    },
  ],
  [
    "GET",
    /^\/upstream\/environments\/v1\/environments\/([^/]+)\/([^/]+):runtime-diagnostics$/,
    (match, query) =>
      runtimeDiagnosticsFixture(
        create(EnvironmentTargetSchema, {
          namespace: decodeURIComponent(match[1]),
          name: decodeURIComponent(match[2]),
          uid: query.get("target.uid") ?? "",
        }),
        {
          environmentRuntimeBootId: "visual-runner-boot-01",
          lifecycle: acknowledgedQuiescingLifecycleFixture({
            generation: 3n,
            sessionId: "ready-session",
            journalSealUid: "visual-incarnation-01",
            journalSealCursor: 19n,
            acknowledgementCursor: 18n,
          }),
          processes: [
            {
              processId: "visual-claude-process-01",
              pid: 18001n,
              harness: Harness.CLAUDE,
              state: ProcessState.RUNNING,
              assignedSessionIds: ["ready-session"],
            },
          ],
        }
      ),
  ],
  [
    "POST",
    /^\/sandboxes\/([^/]+)\/sessions$/,
    (_match, _query, _signal, body) => {
      if (!queueCreateResponses || body === undefined)
        throw new Error("No queued Session Create fixture is configured");
      const request = JSON.parse(body) as { session_id?: string; spec?: JsonValue };
      if (!request.session_id || !request.spec) throw new Error("Create request has no Session ID or spec");
      const spec = fromJson(SessionSpecSchema, request.spec);
      if (spec.placement?.kind.case !== "environmentHosted") {
        throw new Error("Queued fixture requires native placement");
      }
      queuedSessionId = request.session_id;
      return {
        sessionId: request.session_id,
        status: { materialization: "SESSION_MATERIALIZATION_WAITING", reason: "waiting for owner" },
        placement: {
          environmentHosted: toJson(EnvironmentHostedPlacementSchema, spec.placement.kind.value),
        },
      };
    },
  ],
  [
    "GET",
    /^\/threads$/,
    (_match, query) => ({
      threads: THREADS.filter(
        (thread) => !query.has("sandbox") || thread.summary.sandbox?.name === query.get("sandbox")
      ).map((thread) => ({
        metadata: toJson(ThreadMetadataSchema, thread.metadata),
        summary: toJson(SessionSummarySchema, create(SessionSummarySchema, thread.summary)),
      })),
      next_page_token: null,
    }),
  ],
  [
    "GET",
    /^\/threads\/([0-9a-f-]+)$/,
    (match) => {
      const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === match[1]);
      if (!thread) return undefined;
      const mapped = mapThread(thread);
      return {
        metadata: toJson(ThreadMetadataSchema, mapped.metadata),
        summary: toJson(SessionSummarySchema, create(SessionSummarySchema, mapped.summary)),
      };
    },
  ]
);

/** Encode the database-facing Electric row, including PostgreSQL JSONB and bool columns. */
function electricEntity(row: Record<string, unknown>): Record<string, unknown> {
  const value = { ...row };
  value.state = JSON.stringify(value.state);
  value.pending = String(value.pending);
  return value;
}

interface Subset {
  where?: string;
  params?: Record<string, string>;
  order_by?: string;
  limit?: number;
}

function subsetOf(query: URLSearchParams, body: string | undefined): Subset {
  if (query.get("projection_epoch") !== CONVERSATION_EPOCH) {
    throw new Error("thread shapes must name the resolved thread fold projection epoch");
  }
  if (body === undefined) throw new Error("a subset is POSTed with its parameters in the body");
  return JSON.parse(body) as Subset;
}

/** The proxy's entity subset forms, evaluated over the fixture rows. */
function entitySubset(rows: Record<string, unknown>[], subset: Subset): Record<string, unknown>[] {
  const index = (row: Record<string, unknown>) => BigInt(String(row.entity_index));
  const newestFirst = (selected: Record<string, unknown>[]) =>
    selected.sort((left, right) => (index(right) > index(left) ? 1 : index(right) < index(left) ? -1 : 0));
  const selected =
    subset.where === undefined && subset.order_by === "entity_index DESC"
      ? newestFirst(rows)
      : subset.where === "entity_index < $1" && subset.order_by === "entity_index DESC"
        ? newestFirst(rows.filter((row) => index(row) < BigInt(subset.params?.["1"] ?? "0")))
        : subset.where === "entity_kind = 'view_state'"
          ? rows.filter((row) => row.entity_kind === "view_state")
          : subset.where === "entity_kind = 'command' AND pending = true"
            ? rows.filter((row) => row.entity_kind === "command" && row.pending === "true")
            : subset.where === "entity_kind = 'command' AND entity_id = ANY($1)"
              ? rows.filter(
                  (row) =>
                    row.entity_kind === "command" &&
                    (JSON.parse(`[${(subset.params?.["1"] ?? "{}").slice(1, -1)}]`) as string[]).includes(
                      String(row.entity_id)
                    )
                )
              : undefined;
  if (selected === undefined) throw new Error(`the proxy admits no entity subset ${JSON.stringify(subset)}`);
  return selected.slice(0, subset.limit);
}

function shapeRow(relation: string, value: Record<string, unknown>) {
  const identity =
    relation === "thread_entity"
      ? [value.thread_id, value.projection_epoch, value.entity_kind, value.entity_id]
      : [
          value.thread_id,
          value.projection_epoch,
          value.owner_cursor,
          value.owner_id,
          value.field,
          value.generation,
          value.chunk_index,
        ];
  return {
    headers: { relation: ["public", relation] as ["public", string], operation: "insert" as const },
    key: `"public"."${relation}"/${identity.map((part) => JSON.stringify(String(part))).join("/")}`,
    // PostgreSQL JSON columns arrive as their JSON representation; ShapeStream parses this scalar.
    value: relation === "thread_payload_chunk" ? { ...value, text: JSON.stringify(value.text) } : value,
  };
}

/** Positions in the order the fixture lists its rows, which is the order they were first written. */
function threadRows(threadId: string): Record<string, unknown>[] {
  return threadEntityRows(threadId).map((row, index) => electricEntity({ ...row, entity_index: String(index) }));
}

function archivedStderr(cursor: number): Record<string, unknown> {
  return toJson(
    EventEntrySchema,
    create(EventEntrySchema, {
      cursor: BigInt(cursor),
      origin: { sourceId: CONVERSATION_SOURCE, sequence: BigInt(cursor) },
      event: create(EventSchema, {
        observation: { case: "harnessStderr", value: { data: new TextEncoder().encode("warning: fixture stderr") } },
      }),
    })
  ) as Record<string, unknown>;
}

function archivedCompletion(cursor: number): Record<string, unknown> {
  return toJson(
    EventEntrySchema,
    create(EventEntrySchema, {
      cursor: BigInt(cursor),
      origin: { sourceId: CONVERSATION_SOURCE, sequence: BigInt(cursor) },
      event: create(EventSchema, {
        observation: { case: "itemCompleted", value: { itemId: "m-2", outcome: { case: "text", value: "complete" } } },
      }),
    })
  ) as Record<string, unknown>;
}

const OBSERVATION_ENTRIES: Record<string, () => Record<string, unknown>> = {
  "31": () => archivedStderr(31),
  "34": () => archivedCompletion(34),
};

const OBSERVATIONS = [
  { cursor: "31", kind: "EVENT_KIND_HARNESS_STDERR" },
  { cursor: "34", kind: "EVENT_KIND_ITEM_COMPLETED" },
] as const;
const SETTLED_RANGES = [
  { first: 1n, last: 30n },
  { first: 32n, last: 33n },
] as const;

function historyObservationPage(query: URLSearchParams) {
  const after = BigInt(query.get("after_cursor") ?? "0");
  const beforeValue = query.get("before_cursor");
  const before = beforeValue === null ? undefined : BigInt(beforeValue);
  const limit = Number(query.get("limit") ?? "30");
  const observations = OBSERVATIONS.filter((observation) => {
    const cursor = BigInt(observation.cursor);
    return cursor > after && (before === undefined || cursor < before);
  })
    .slice(-limit)
    .map((observation) => ({ cursor: observation.cursor, kind: observation.kind }));
  const end = before === undefined || before > 34n ? 34n : before - 1n;
  const settled = SETTLED_RANGES.filter((range) => range.first <= end && range.last > after).map((range) => ({
    first: range.first.toString(),
    last: range.last.toString(),
  }));
  return { lastCursor: "34", observations, settled };
}

const CONNECTIONS_WATCH = "/upstream/connections/v1/operator/connections:watch";

function connectionJson(row: Connection): Record<string, unknown> {
  return toJson(ConnectionSchema, row) as Record<string, unknown>;
}

function retiredConnectionRows(): Connection[] {
  const sample = sampleConnection();
  return [
    create(ConnectionSchema, {
      ...sample,
      id: "10000000-0000-4000-8000-000000000002",
      displayName: "Retired research client",
      boundIdentity: undefined,
      grants: sample.grants.map((grant) =>
        create(GrantSchema, {
          ...grant,
          id: "20000000-0000-4000-8000-000000000002",
          connectionId: "10000000-0000-4000-8000-000000000002",
          identity: undefined,
          caller: create(ServiceAccountSchema, { namespace: "agentplane-visual", name: "retired" }),
          status: GrantStatus.REVOKED,
          revokedAt: timestampFromDate(new Date("2026-09-09T12:03:00Z")),
        })
      ),
    }),
  ];
}

routes.push(
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/sessions\/([^/]+)\/dispatches:batchGet$/,
    (match, query) => ({
      results: query.getAll("commandIds").map((commandId) => {
        const detail = dispatchDetails.get(commandId);
        if (!detail || detail.sessionId !== match[1]) return { commandId, notFound: {} };
        const receipt = { ...detail, receiptVersion: detail.receiptVersion ?? "1" };
        return commandId === LEGACY_DISPATCH_WITH_LONG_REASON
          ? { commandId, legacyDeletionReceipt: receipt }
          : { commandId, dispatch: { ...COMMAND_TARGET, ...receipt } };
      }),
    }),
  ],
  // These scenes seed browser-local commands with no corresponding stored records.
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/sessions\/([0-9a-f-]+)\/dispatches$/,
    (match) => ({
      coverage: "RETAINED_DISPATCH_ROWS",
      dispatches: [...dispatchDetails.values()]
        .filter((row) => row.sessionId === match[1] && String(row.commandId).startsWith("4d396206-"))
        .reverse()
        .map((row) => {
          const { command: _original, ...summary } = row;
          return { ...COMMAND_TARGET, ...summary };
        }),
    }),
  ],
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/dispatches\/(4d396206-[0-9a-f-]+)$/,
    (match) => ({ dispatch: { ...COMMAND_TARGET, ...dispatchDetails.get(match[1]) } }),
  ],
  [
    "GET",
    /^\/upstream\/app\/v1\/threads\/([^/]+)\/notice-acknowledgements$/,
    (match, query) => ({
      acknowledgements: (noticeAcknowledgements.get(match[1]) ?? []).filter(({ notice }) =>
        query.get("executionFailures") === "true"
          ? notice.outcomeCursor !== undefined
          : notice.receiptVersion !== undefined
      ),
    }),
  ],
  [
    "POST",
    /^\/upstream\/app\/v1\/threads\/([^/]+)\/notice-acknowledgements:batchGet$/,
    (match, _query, _signal, body) => {
      const { notices } = JSON.parse(body ?? "{}") as { notices: NoticeRevision[] };
      const acknowledgements = (noticeAcknowledgements.get(match[1]) ?? []).filter(({ notice }) =>
        notices.some(
          (item) =>
            item.commandId === notice.commandId &&
            item.receiptVersion === notice.receiptVersion &&
            item.outcomeCursor === notice.outcomeCursor
        )
      );
      return { acknowledgements };
    },
  ],
  [
    "POST",
    /^\/upstream\/app\/v1\/threads\/([^/]+)\/notice-acknowledgements$/,
    (match, _query, _signal, body) => {
      const { notice } = JSON.parse(body ?? "{}") as { notice: NoticeRevision };
      noticeAcknowledgements.set(match[1], [
        { notice, acknowledgedAt: ago(0) },
        ...(noticeAcknowledgements.get(match[1]) ?? []),
      ]);
      return {};
    },
  ],
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/dispatches:watch$/,
    (_match, query, signal) => {
      const worksetId = query.get("worksetSessionId");
      if (worksetId) {
        return ndjsonWatch(
          [{ workset: { sessionId: worksetId, ...dispatchWorksets.get(worksetId) }, resumeToken: "visual-workset" }],
          signal
        );
      }
      if (flags.has("dispatchWatchUnavailable")) {
        return Response.json({ error: { code: 14, message: "Dispatcher temporarily unavailable" } }, { status: 503 });
      }
      return ndjsonWatch(
        [
          ...query.getAll("filter.commandIds").map((commandId) => ({
            dispatch: dispatchDetails.get(commandId) ?? {
              commandId,
              sessionId: query.get("filter.sessionId"),
              ...COMMAND_TARGET,
              state: "DELIVERY_STATE_QUEUED_IN_DISPATCHER",
              reason: queuedReasons.get(commandId) ?? "sandbox_resuming",
              updatedAt: ago(1_000),
            },
            resumeToken: `visual-dispatch-${commandId}`,
          })),
          { caughtUp: {}, resumeToken: "visual-dispatch-checkpoint" },
        ],
        signal
      );
    },
  ],
  [
    "POST",
    /^\/upstream\/history\/v1\/sessions\/([0-9a-f-]+)\/entities$/,
    (match, _query, _signal, body) => {
      if (body === undefined) throw new Error("ReadThreadEntities must use a JSON request body");
      const request = fromJson(ReadThreadEntitiesRequestSchema, JSON.parse(body) as JsonValue);
      if (request.window.case === "keys") {
        const ids = new Set(
          request.window.value.keys
            .filter(({ entityKind }) => entityKind === ThreadEntityKind.COMMAND)
            .map(({ entityId }) => entityId)
        );
        const entities = threadEntityRows(match[1])
          .filter((row) => row.entity_kind === "command" && ids.has(String(row.entity_id)))
          .map((row) => ({
            sessionId: match[1],
            projectionEpoch: CONVERSATION_EPOCH,
            entityId: row.entity_id,
            cursor: row.cursor,
            revisionCursor: row.revision_cursor,
            command: row.state,
          }));
        return Response.json({ ...threadScope(match[1]), entities });
      }
      if (
        request.projectionEpoch !== "" ||
        request.window.case !== "range" ||
        request.window.value.startEntityIndex !== 0n ||
        request.window.value.limit !== 1
      ) {
        throw new Error("scope read must request range 0 with limit 1 at the current projection");
      }
      return flags.has("threadScopeUnavailable")
        ? // A persistent service failure is distinct from a retired epoch's 410, which the
          // production store resolves by reading the scope again.
          Response.json({ detail: "thread fold is temporarily unavailable" }, { status: 503 })
        : Response.json(threadScope(match[1]));
    },
  ],
  [
    "GET",
    /^\/threads\/([0-9a-f-]+)\/sync\/entities$/,
    (match, query, signal) =>
      query.get("live") !== "true"
        ? electricShape([], `visual-entities-${match[1]}`)
        : flags.has("entityStreamDisconnected")
          ? Response.json({ detail: "thread shape is temporarily unavailable" }, { status: 503 })
          : electricLive(`visual-entities-${match[1]}`, undefined, signal),
  ],
  [
    "POST",
    /^\/threads\/([0-9a-f-]+)\/sync\/entities$/,
    (match, query, _signal, body) => {
      const rows = threadRows(match[1]).map((row) =>
        flags.has("entitySegmentsWithheld") && row.entity_kind === "view_state"
          ? { ...row, cursor: "8", revision_cursor: "8" }
          : row
      );
      return electricSubset(
        entitySubset(rows, subsetOf(query, body)).map((row) => shapeRow("thread_entity", row)),
        `visual-entities-${match[1]}`,
        "thread_entity"
      );
    },
  ],
  [
    "GET",
    /^\/threads\/([0-9a-f-]+)\/sync\/chunks\/([a-z_]+)$/,
    (match, query, signal) =>
      query.get("live") === "true"
        ? electricLive(`visual-chunks-${match[1]}-${match[2]}`, "thread_payload_chunk", signal)
        : electricShape([], `visual-chunks-${match[1]}-${match[2]}`, "thread_payload_chunk"),
  ],
  [
    "POST",
    /^\/threads\/([0-9a-f-]+)\/sync\/chunks\/([a-z_]+)$/,
    (match, query, _signal, body) => {
      const params = subsetOf(query, body).params ?? {};
      const rows = Array.from({ length: Object.keys(params).length / 2 }, (_, index) => ({
        ownerId: params[String(2 * index + 1)],
        generation: params[String(2 * index + 2)],
      })).flatMap(({ ownerId, generation }) => {
        const text = payloadBodies.get(`${ownerId}:${match[2]}:${generation}`);
        return text === undefined
          ? []
          : [
              shapeRow("thread_payload_chunk", {
                thread_id: match[1],
                projection_epoch: CONVERSATION_EPOCH,
                owner_cursor: "0",
                owner_id: ownerId,
                field: match[2],
                generation,
                chunk_index: "0",
                text,
              }),
            ];
      });
      return electricSubset(rows, `visual-chunks-${match[1]}-${match[2]}`, "thread_payload_chunk");
    },
  ],
  [
    "GET",
    /^\/upstream\/app\/v1\/threads\/([0-9a-f-]+)$/,
    (match) => {
      const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === match[1]);
      return thread === undefined
        ? Response.json({ detail: "thread not found" }, { status: 404 })
        : toJson(ThreadMetadataSchema, mapThread(thread).metadata);
    },
  ],
  [
    "GET",
    /^\/upstream\/app\/v1\/threads$/,
    (_match, query) => {
      const all = THREADS_WITH_SANDBOXES.map(mapThread);
      const archivedCount = all.filter((thread) => thread.metadata.archived).length;
      const includeArchived = query.get("include_archived") === "true";
      const listed = all.filter((thread) => includeArchived || !thread.metadata.archived);
      const offset = Number(query.get("page_token") ?? "0");
      const limit = Number(query.get("limit") ?? "50");
      const threads = listed.slice(offset, offset + limit);
      return {
        threads: threads.map((thread) => toJson(ThreadMetadataSchema, thread.metadata)),
        nextPageToken: offset + threads.length < listed.length ? String(offset + threads.length) : "",
        archivedCount,
      };
    },
  ],
  [
    "GET",
    /^\/upstream\/history\/v1\/sessions\/([0-9a-f-]+)\/summary$/,
    (match) => {
      const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === match[1]);
      if (thread === undefined) return Response.json({ detail: "session not found" }, { status: 404 });
      return toJson(SessionSummarySchema, create(SessionSummarySchema, mapThread(thread).summary));
    },
  ],
  [
    "GET",
    /^\/upstream\/history\/v1\/sessions:find$/,
    (_match, query) => {
      const search = query.get("sandbox_name_contains")?.toLowerCase();
      return {
        sessions: THREADS_WITH_SANDBOXES.map(mapThread)
          .filter((thread) => search === undefined || thread.summary.sandbox?.name.toLowerCase().includes(search))
          .map((thread) => ({
            sessionId: thread.metadata.threadId,
            sandbox: thread.summary.sandbox,
          })),
      };
    },
  ],
  [
    "GET",
    /^\/upstream\/history\/v1\/sessions\/([0-9a-f-]+)\/observations$/,
    (_match, query) => historyObservationPage(query),
  ],
  [
    "GET",
    /^\/upstream\/history\/v1\/sessions\/([0-9a-f-]+)\/events$/,
    (_match, query) => {
      const after = BigInt(query.get("after_cursor") ?? "0");
      const limit = Number(query.get("limit") ?? "128");
      const entries = Object.entries(OBSERVATION_ENTRIES)
        .filter(([cursor]) => BigInt(cursor) > after)
        .slice(0, limit)
        .map(([, entry]) => entry());
      return { lastCursor: "34", entries, settlements: [], removed: [] };
    },
  ],
  [
    "POST",
    /^\/upstream\/history\/v1\/sessions\/([0-9a-f-]+)\/entity-evidence$/,
    (_match, _query, _signal, body) => {
      const request = body === undefined ? {} : (JSON.parse(body) as { afterCursor?: string });
      return {
        observations: BigInt(request.afterCursor ?? "0") < 31n ? [{ observationCursor: "31", hasNative: true }] : [],
      };
    },
  ],
  [
    "POST",
    /^\/upstream\/history\/v1\/sessions\/([0-9a-f-]+)\/native-frames$/,
    (_match, _query, _signal, body) => {
      const request =
        body === undefined ? {} : (JSON.parse(body) as { observationCursor?: string; afterSequence?: string });
      return {
        frames:
          request.observationCursor === "31" && BigInt(request.afterSequence ?? "0") < 31n
            ? [{ sourceSequence: "31", entry: archivedStderr(31) }]
            : [],
      };
    },
  ],
  // No runner here admits a command, so one the page delivers on load stays unadmitted.
  [
    "POST",
    /^\/upstream\/dispatcher\/v1\/sessions\/([0-9a-f-]+):(?:submitInput|changeModel|changeReasoningEffort|interruptTurn)$/,
    () => {
      if (flags.has("commandAdmissionTimedOut")) {
        return Response.json({ code: 4, message: "deadline exceeded" }, { status: 504 });
      }
      if (flags.has("commandSubmissionRefused")) {
        return Response.json({ code: 7, message: "Permission denied by Dispatcher" }, { status: 403 });
      }
      return UNANSWERED;
    },
  ]
);

const unrecordedSessions = new Map<string, Session>();
const sessionActivityOverrides = new Map<string, SessionActivity>();

function observedActivity(
  sessionId: string,
  options: { attached: boolean; activeTurnId?: string; setup?: string; harnessState?: string }
): SessionActivity {
  return fromJson(SessionActivitySchema, {
    recordedAt: toJson(TimestampSchema, timestampFromDate(new Date(ago(1_000)))),
    observed: {
      sessionId,
      activeTurnId: options.activeTurnId ?? "",
      pendingCommands: 0,
      environmentHosted: {
        setup: options.setup ?? "SETUP_STATE_SUCCEEDED",
        harness: { state: options.harnessState ?? (options.attached ? "STATE_ATTACHED" : "STATE_DETACHED") },
      },
    },
  });
}

function defaultSessionActivity(sessionId: string): SessionActivity {
  const override = sessionActivityOverrides.get(sessionId);
  if (override) return override;
  if (sessionId === SUSPENDED_THREAD) {
    return fromJson(SessionActivitySchema, {
      recordedAt: toJson(TimestampSchema, timestampFromDate(new Date(ago(1_000)))),
      environmentDown: { cause: "SUSPENDED" },
    });
  }
  if (sessionId === DELETED_SANDBOX_THREAD) {
    return fromJson(SessionActivitySchema, {
      recordedAt: toJson(TimestampSchema, timestampFromDate(new Date(ago(1_000)))),
      environmentDown: { cause: "DELETED" },
    });
  }
  if (sessionId === RUNNING_THREAD) return observedActivity(sessionId, { attached: true, activeTurnId: "t2" });
  if (sessionId === CODEX_ACTIVITY_HISTORY_IDLE_THREAD)
    return observedActivity(sessionId, { attached: true, activeTurnId: "dispatcher-turn" });
  if (sessionId === CODEX_ACTIVITY_HISTORY_RUNNING_THREAD) return observedActivity(sessionId, { attached: false });
  if (sessionId === CODEX_ACTIVITY_RESTARTING_THREAD) {
    return fromJson(SessionActivitySchema, {
      recordedAt: toJson(TimestampSchema, timestampFromDate(new Date(ago(1_000)))),
      unknown: { reason: "STREAM_LOST" },
    });
  }
  if (sessionId === IDLE_THREAD || sessionId === THREE_UNPROCESSED_THREAD || sessionId === ONE_UNPROCESSED_THREAD)
    return observedActivity(sessionId, { attached: true });
  if (sessionId === UNNAMED_STOPPED_THREAD || sessionId === DELIVERY_FAILED_THREAD || sessionId === ARCHIVED_THREAD)
    return observedActivity(sessionId, { attached: false });
  return fromJson(SessionActivitySchema, {
    recordedAt: toJson(TimestampSchema, timestampFromDate(new Date(ago(1_000)))),
    unknown: { reason: "NOT_YET_OBSERVED" },
  });
}

// Dispatcher creation and App/History recording have separate timestamps. Preserve the
// established fixture order with independent Session creation times.
const fixtureSessionCreatedAt = new Map(
  THREADS_WITH_SANDBOXES.map((thread, index) => [
    thread.metadata.threadId,
    timestampFromDate(new Date(ago((index + 1) * HOUR))),
  ])
);
function sessionInventoryFrames() {
  const sessions = THREADS_WITH_SANDBOXES.map(mapThread).map((thread) =>
    create(SessionSchema, {
      sessionId: thread.metadata.threadId,
      createdAt: fixtureSessionCreatedAt.get(thread.metadata.threadId) ?? thread.metadata.createdAt,
      placement: thread.summary.attached?.spec?.placement ?? {
        kind: {
          case: "environmentHosted",
          value: {
            environment: { name: thread.summary.sandbox?.name, uid: thread.summary.sandbox?.uid },
            harness: Harness.CLAUDE,
          },
        },
      },
      status: {
        materialization: SessionStatus_Materialization.SESSION_MATERIALIZATION_ACCEPTED,
        requiredEnvironment:
          requiredEnvironmentOverrides.get(thread.metadata.threadId) ?? SessionStatus_RequiredEnvironment.AVAILABLE,
        activity: defaultSessionActivity(thread.metadata.threadId),
      },
    })
  );
  return [
    ...[...sessions, ...unrecordedSessions.values()].map((session) =>
      toJson(
        WatchSessionsResponseSchema,
        create(WatchSessionsResponseSchema, {
          frame: { case: "session", value: session },
          resumeToken: "test-inventory-token",
        })
      )
    ),
    toJson(
      WatchSessionsResponseSchema,
      create(WatchSessionsResponseSchema, {
        frame: { case: "caughtUp", value: {} },
        resumeToken: "test-inventory-token",
      })
    ),
  ];
}

routes.unshift(
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/sessions:watch$/,
    (_match, _query, signal) =>
      liveNdjsonWatch(
        "/upstream/dispatcher/v1/sessions:watch",
        sessionInventoryFrames(),
        sessionInventoryFrames,
        signal,
        flags.has("threadStreamDropped")
      ),
  ],
  [
    "GET",
    /^\/upstream\/environments\/v1\/environments\/agentplane-visual\/([^/]+):identity-record$/,
    (match, query) => {
      const sandbox = SANDBOXES.find((item) => item.target?.name === decodeURIComponent(match[1]));
      if (!sandbox || sandbox.target?.uid !== query.get("target.uid"))
        return Response.json({ code: 5, message: "environment not found" }, { status: 404 });
      return sandbox.target.name === "ready-sandbox"
        ? { identity: { name: "referenced-identity", uid: "identity-referenced-identity" } }
        : {};
    },
  ],
  [
    "PATCH",
    /^\/upstream\/environments\/v1\/environments\/agentplane-visual\/([^/]+):identity$/,
    (match, _query, _signal, body) => {
      const sandbox = SANDBOXES.find((item) => item.target?.name === decodeURIComponent(match[1]));
      const request = body ? (JSON.parse(body) as { target?: { uid?: string }; identityName?: string }) : {};
      if (!sandbox?.target || sandbox.target.uid !== request.target?.uid)
        return Response.json({ code: 5, message: "environment not found" }, { status: 404 });
      if (sandbox.observedState?.stopStage !== "Stopped")
        return Response.json({ code: 9, message: "spec.identity changes only while nothing runs" }, { status: 400 });
      if (request.identityName === "git-origin-identity") {
        sandbox.observedState.stopStage = "";
        publishStreams(`/upstream/environments/v1/environments/agentplane-visual/${sandbox.target.name}:watch`);
        return Response.json({ code: 9, message: "spec.identity changes only while nothing runs" }, { status: 400 });
      }
      if (request.identityName === "credential-referenced-identity")
        return Response.json(
          { code: 9, message: "environment identity is still named by Sessions: session-001" },
          { status: 400 }
        );
      sandbox.identityName = request.identityName || undefined;
      publishStreams("/upstream/environments/v1/environments:watch");
      publishStreams(`/upstream/environments/v1/environments/agentplane-visual/${sandbox.target.name}:watch`);
      return {};
    },
  ]
);

// Fail each Notification watch once, then leave its retries unanswered until the outage ends.
const droppedNotificationStreams = new Set<string>();
routes.unshift(
  [
    "GET",
    /^\/upstream\/dispatcher\/v1\/sessions\/([^/]+)\/mailbox\/status:watch$/,
    (match, query, signal) => {
      const session = decodeURIComponent(match[1]!);
      const unavailable = flags.has("notificationStatusUnavailable");
      const drop = unavailable || flags.has("notificationStreamDropped");
      const key = `${match[0]}?${query.toString()}`;
      if (!drop) droppedNotificationStreams.delete(key);
      else if (droppedNotificationStreams.has(key)) return UNANSWERED;
      else droppedNotificationStreams.add(key);
      return liveNdjsonWatch(
        match[0],
        unavailable ? [] : mailboxStatusFrames(session),
        () => mailboxStatusFrames(session),
        signal,
        drop
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/notifications\/v1\/sessions\/([^/]+)\/(inbox:watch|inbox\/entries:watch|subscriptions:watch)$/,
    (match, query, signal) => {
      const session = decodeURIComponent(match[1]!);
      const kind = match[2]!;
      const unavailable = flags.has("notificationStatusUnavailable");
      const drop = unavailable || (kind === "inbox:watch" && flags.has("notificationStreamDropped"));
      const key = `${match[0]}?${query.toString()}`;
      if (!drop) droppedNotificationStreams.delete(key);
      else if (droppedNotificationStreams.has(key)) return UNANSWERED;
      else droppedNotificationStreams.add(key);
      return liveNdjsonWatch(
        match[0],
        unavailable ? [] : notificationFrames(session, kind, false),
        () => notificationFrames(session, kind, true),
        signal,
        drop
      );
    },
  ],
  [
    "GET",
    /^\/sandboxes\/[^/]+\/console\/stream$/,
    (_match, _query, signal) => eventStream("output", btoa("guest console output\r\n"), signal),
  ]
);

routes.unshift([
  "GET",
  /^\/upstream\/environments\/v1\/environments\/([^/]+)\/([^/]+):watch$/,
  (match, query, signal) => {
    const frames = (): unknown[] => {
      const environment = SANDBOXES.find(
        (item) =>
          item.target?.namespace === decodeURIComponent(match[1]) &&
          item.target.name === decodeURIComponent(match[2]) &&
          item.target.uid === query.get("target.uid")
      );
      return environment ? [{ environment: toJson(EnvironmentDescriptorSchema, environment) }] : [];
    };
    return liveNdjsonWatch(match[0], frames(), frames, signal, flags.has("watchStale"));
  },
]);

routes.unshift([
  "GET",
  /^\/upstream\/environments\/v1\/environments:watch$/,
  (_match, _query, signal) => {
    const snapshot = [
      { snapshot: { environments: SANDBOXES.map((sandbox) => toJson(EnvironmentDescriptorSchema, sandbox)) } },
      { snapshotComplete: {} },
    ];
    let previous = new Map(
      SANDBOXES.map((sandbox) => [
        sandbox.target!.name,
        { uid: sandbox.target!.uid, namespace: sandbox.target!.namespace },
      ])
    );
    const updates = (): unknown[] => {
      const current = new Map(
        SANDBOXES.map((sandbox) => [
          sandbox.target!.name,
          { uid: sandbox.target!.uid, namespace: sandbox.target!.namespace },
        ])
      );
      const removals = Array.from(previous, ([name, old]) =>
        current.get(name)?.uid === old.uid ? null : { removed: { namespace: old.namespace, name, uid: old.uid } }
      ).filter((frame) => frame !== null);
      previous = current;
      return [...removals, ...SANDBOXES.map((sandbox) => ({ upsert: toJson(EnvironmentDescriptorSchema, sandbox) }))];
    };
    return liveNdjsonWatch(
      "/upstream/environments/v1/environments:watch",
      snapshot,
      updates,
      signal,
      flags.has("inventoryStreamDropped") || flags.has("watchStale")
    );
  },
]);

routes.unshift(
  [
    "DELETE",
    /^\/upstream\/environments\/v1\/environments\/([^/]+)\/([^/]+)$/,
    (match, query) => {
      const sandbox = SANDBOXES.find(
        (item) =>
          item.target?.namespace === decodeURIComponent(match[1]!) &&
          item.target.name === decodeURIComponent(match[2]!) &&
          item.target.uid === query.get("target.uid")
      );
      if (!sandbox) return Response.json({ message: "Sandbox changed" }, { status: 409 });
      // The controller removes a Sandbox asynchronously; keep it in the watch until the test advances it.
      return {};
    },
  ],
  [
    "GET",
    /^\/upstream\/egress\/v1\/decisions:watch$/,
    (_match, _query, signal) =>
      window.matchMedia("(max-width: 600px)").matches
        ? Response.json({ code: 14, message: "the egress proxy did not answer: connection refused" }, { status: 503 })
        : ndjsonWatch(
            [
              toJson(
                WatchDecisionsResponseSchema,
                create(WatchDecisionsResponseSchema, {
                  frame: { case: "snapshot", value: { decisions: DECISIONS } },
                })
              ),
            ],
            signal
          ),
  ],
  [
    "GET",
    /^\/upstream\/egress\/v1\/credentials:watch$/,
    (_match, _query, signal) =>
      ndjsonWatch(
        [
          toJson(
            WatchCredentialsResponseSchema,
            create(WatchCredentialsResponseSchema, {
              frame: {
                case: "snapshot",
                value: {
                  credentials: [
                    {
                      name: "harness-github-pat",
                      uid: "credential-uid",
                      description: "GitHub API access",
                      targets: [{ method: 2, header: "Authorization", scheme: "Bearer" }],
                    },
                    {
                      name: "harness-kube-token",
                      uid: "credential-kube-uid",
                      description: "Kubernetes API access as kube-reader",
                      targets: [{ method: 2, header: "Authorization", scheme: "Bearer" }],
                      kubernetesServiceAccount: { namespace: "agentplane-visual", name: "kube-reader" },
                    },
                  ],
                },
              },
            })
          ),
          toJson(
            WatchCredentialsResponseSchema,
            create(WatchCredentialsResponseSchema, { frame: { case: "snapshotComplete", value: {} } })
          ),
        ],
        signal
      ),
  ],
  [
    "GET",
    /^\/upstream\/policy\/v1\/policy-bindings:watch$/,
    (_match, query, signal) => {
      const subject = { namespace: query.get("subject.namespace") ?? "", name: query.get("subject.name") ?? "" };
      const identity = query.get("identity");
      if (identity !== null && flags.has("identityBindingsUnavailable")) {
        return Response.json(
          { code: 14, message: "the Policy Service identity bindings watch is unavailable" },
          { status: 503 }
        );
      }
      const bindings =
        query.get("everyIdentity") === "true"
          ? identityBindings
          : identity !== null
            ? identityBindings.filter((item) => item.spec?.subject?.identity?.name === identity)
            : BINDINGS.map((item) => clone(PolicyBindingSchema, item)).map((item) => {
                item.spec!.subject = create(SubjectSchema, subject);
                return item;
              });
      return ndjsonWatch(
        [
          toJson(
            WatchPolicyBindingsResponseSchema,
            create(WatchPolicyBindingsResponseSchema, { frame: { case: "snapshot", value: { bindings } } })
          ),
          toJson(
            WatchPolicyBindingsResponseSchema,
            create(WatchPolicyBindingsResponseSchema, { frame: { case: "snapshotComplete", value: {} } })
          ),
        ],
        signal
      );
    },
  ],
  [
    "GET",
    /^\/upstream\/policy\/v1\/identities:watch$/,
    (_match, _query, signal) => {
      if (flags.has("identityWatchUnavailable")) {
        return Response.json(
          { code: 14, message: "the Policy Service identity watch is unavailable" },
          { status: 503 }
        );
      }
      return ndjsonWatch(
        [
          toJson(
            WatchIdentitiesResponseSchema,
            create(WatchIdentitiesResponseSchema, { frame: { case: "snapshot", value: { identities } } })
          ),
          toJson(
            WatchIdentitiesResponseSchema,
            create(WatchIdentitiesResponseSchema, { frame: { case: "snapshotComplete", value: {} } })
          ),
        ],
        signal
      );
    },
  ],
  [
    "DELETE",
    /^\/upstream\/policy\/v1\/identities\/agentplane-visual\/([^/]+)$/,
    (match, query) =>
      deleteIdentity(decodeURIComponent(match[1]!), query.get("uid"), query.get("validateOnly") === "true"),
  ],
  ["GET", /^\/upstream\/dispatcher\/v1\/sessions$/, () => Response.json({ sessions: [] })],
  [
    "GET",
    /^\/upstream\/policy\/v1\/policy-sets:watch$/,
    (_match, _query, signal) =>
      ndjsonWatch(
        [
          toJson(
            WatchPolicySetsResponseSchema,
            create(WatchPolicySetsResponseSchema, { frame: { case: "snapshot", value: { policySets: POLICY_SETS } } })
          ),
          toJson(
            WatchPolicySetsResponseSchema,
            create(WatchPolicySetsResponseSchema, { frame: { case: "snapshotComplete", value: {} } })
          ),
        ],
        signal
      ),
  ]
);

routes.unshift(
  [
    "GET",
    /^\/upstream\/actions\/v1\/action-policy:watch$/,
    (_match, query, signal) =>
      ndjsonWatch(
        [
          toJson(
            GetActionPolicyResponseSchema,
            actionPolicy(query.get("subject.namespace") ?? "", query.get("subject.name") ?? "")
          ),
        ],
        signal
      ),
  ],
  [
    "GET",
    /^\/upstream\/app\/v1\/threads:watch$/,
    (_match, _query, signal) =>
      liveNdjsonWatch(
        "/upstream/app/v1/threads:watch",
        [{ changed: {}, updatesConnected: !flags.has("threadDatabaseDisconnected") }],
        () => [{ changed: {}, updatesConnected: !flags.has("threadDatabaseDisconnected") }],
        signal,
        flags.has("threadStreamDropped")
      ),
  ],
  [
    "GET",
    /^\/upstream\/history\/v1\/session-summaries:watch$/,
    (_match, query, signal) => {
      const wanted = new Set(query.getAll("selected.session_ids"));
      const fields = query.get("selected.field_mask")?.split(",") ?? [];
      const frames = () =>
        wanted.size
          ? [
              {
                snapshot: {
                  summaries: THREADS_WITH_SANDBOXES.map(mapThread)
                    .filter((thread) => wanted.has(thread.metadata.threadId))
                    .map((thread) =>
                      reduceToFields(
                        toJson(SessionSummarySchema, create(SessionSummarySchema, thread.summary)) as JsonObject,
                        fields
                      )
                    ),
                },
              },
            ]
          : [
              toJson(
                WatchSessionSummariesResponseSchema,
                create(WatchSessionSummariesResponseSchema, { observation: { case: "changed", value: {} } })
              ),
            ];
      return liveNdjsonWatch(
        "/upstream/history/v1/session-summaries:watch",
        frames(),
        frames,
        signal,
        flags.has("threadStreamDropped")
      );
    },
  ]
);

const camelCase = (name: string): string => name.replace(/_([a-z])/g, (_, letter: string) => letter.toUpperCase());

/** What History sends for a field set: the requested fields of the summary, plus its `sessionId`. An empty set sends it whole. */
function reduceToFields(summary: JsonObject, paths: readonly string[]): JsonObject {
  if (paths.length === 0) return summary;
  const reduced: JsonObject = { sessionId: summary.sessionId ?? null };
  for (const path of paths) {
    const keys = path.split(".").map(camelCase);
    let from: JsonValue | undefined = summary;
    let into = reduced;
    for (const [index, key] of keys.entries()) {
      if (typeof from !== "object" || from === null || Array.isArray(from) || !(key in from)) break;
      const value: JsonValue | undefined = from[key];
      if (value === undefined) break;
      if (index === keys.length - 1) {
        into[key] = value;
        break;
      }
      const existing = into[key];
      into =
        typeof existing === "object" && existing !== null && !Array.isArray(existing) ? existing : (into[key] = {});
      from = value;
    }
  }
  return reduced;
}

// Mutable mock service state; Python fixture methods change it before mounting React.
let previewAction: ActionRequest | null = null;
let actionIntegrationSummaries: Record<string, JsonValue> | null = null;
let queueCreateResponses = false;
let queuedSessionId: string | null = null;

function projectQueuedSession(): void {
  if (!queuedSessionId) throw new Error("No queued Session Create to project");
  const sessionId = queuedSessionId;
  const source = THREADS[0];
  if (!source) throw new Error("No Session fixture to copy");
  const sourceAttached = source.summary.attached;
  if (!sourceAttached) throw new Error("Queued Session source has no attachment");
  const projected = threadView(
    {
      ...source.metadata,
      threadId: sessionId,
      name: "Waiting Session thread",
      createdAt: timestampFromDate(new Date(ago(0))),
    },
    {
      ...source.summary,
      sessionId,
      foldedThrough: 0n,
      lastEventAt: timestampFromDate(new Date(ago(0))),
      feedStatus: FeedStatus.ACTIVE,
      attached: {
        ...create(AttachedSchema, sourceAttached),
        sessionId,
        lastCursor: 0n,
        harnessState: HarnessState.STOPPED,
        activeTurnId: "",
      },
    }
  );
  THREADS.push(projected);
  THREADS_WITH_SANDBOXES.push(projected);
  publishStreams("/upstream/app/v1/threads:watch");
  unrecordedSessions.delete(sessionId);
  publishStreams("/upstream/dispatcher/v1/sessions:watch");
  publishStreams("/upstream/history/v1/session-summaries:watch");
}

/** Callable fixture builders, not a name-to-recipe dispatcher. Python owns their composition. */
const visualHarness = {
  dispatcherActivityHost(): void {
    addDispatcherActivityHost();
  },
  addSession(value: JsonValue): void {
    const session = fromJson(SessionSchema, value);
    unrecordedSessions.set(session.sessionId, session);
    publishStreams("/upstream/dispatcher/v1/sessions:watch");
  },
  mountApp(route: string): void {
    window.location.hash = route;
    mount(<App />);
  },
  asVmSandbox(name: string): void {
    const sandbox = SANDBOXES.find((candidate) => candidate.target?.name === name);
    if (!sandbox?.kubernetesDiagnostics?.pod) throw new Error(`Sandbox ${name} has no running Pod fixture`);
    sandbox.kubernetesDiagnostics.pod.ownerReferences = [
      create(OwnerReferenceSchema, {
        apiVersion: "kubevirt.io/v1",
        kind: "VirtualMachineInstance",
        name,
        uid: `${sandbox.target!.uid}-vmi`,
        controller: true,
      }),
    ];
  },
  setRunningSandboxConditions(name: string): void {
    const diagnostics = SANDBOXES.find((sandbox) => sandbox.target?.name === name)?.kubernetesDiagnostics;
    if (!diagnostics?.pod?.status) throw new Error("Expected running Pod");
    const conditions = [
      ["Running", "PodRunning", `Pod ${name} is running`, 240],
      ["WorkloadReady", "PodReady", `Pod ${name} is Ready`, 45],
      ["EnvironmentRuntimeConnected", "Connected", "The controller recently observed this incarnation", 45],
      ["Bootstrapped", "BootstrapSucceeded", "The bootstrap ran to success", 242],
      ["Ready", "Connected", "The controller recently observed this incarnation", 45],
    ] as const;
    diagnostics.sandboxStatus = {
      conditions: conditions.map(([type, reason, message, seconds]) => ({
        type,
        reason,
        message,
        status: "True",
        lastTransitionTime: ago(seconds * 1000),
      })),
    };
    diagnostics.pod.status.conditions = [
      "PodReadyToStartContainers",
      "Initialized",
      "Ready",
      "ContainersReady",
      "PodScheduled",
    ].map((type, index) => ({
      type,
      status: "True",
      lastTransitionTime: ago([245, 245, 46, 46, 255][index]! * 1000),
    }));
  },
  setSandboxPreset(sandboxName: string, preset: string): void {
    const sandbox = SANDBOXES.find((candidate) => candidate.target?.name === sandboxName);
    if (!sandbox?.configuration) throw new Error(`Sandbox ${sandboxName} has no configuration fixture`);
    sandbox.configuration.preset = preset;
  },
  bindSandboxIdentity(sandboxName: string, identityName: string): void {
    const sandbox = SANDBOXES.find((candidate) => candidate.target?.name === sandboxName);
    if (!sandbox) throw new Error(`Missing Sandbox fixture ${sandboxName}`);
    sandbox.identityName = identityName;
  },
  setThreadArchived(threadId: string, archived: boolean): void {
    const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === threadId);
    if (!thread) throw new Error(`Missing thread fixture ${threadId}`);
    thread.metadata.archived = archived;
    publishStreams("/upstream/app/v1/threads:watch");
  },
  setRequiredEnvironment(threadId: string, deleted: boolean): void {
    requiredEnvironmentOverrides.set(
      threadId,
      deleted ? SessionStatus_RequiredEnvironment.DELETED : SessionStatus_RequiredEnvironment.AVAILABLE
    );
    publishStreams("/upstream/dispatcher/v1/sessions:watch");
  },
  setInboxSnapshot(sessionId: string, inbox: JsonValue): void {
    inboxOverrides.set(sessionId, inbox);
    publishStreams(`/upstream/notifications/v1/sessions/${sessionId}/inbox:watch`);
  },
  nameThread(threadId: string, name: string): void {
    const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === threadId);
    if (!thread) throw new Error(`Missing thread fixture ${threadId}`);
    thread.metadata.name = name;
    publishStreams("/upstream/app/v1/threads:watch");
  },
  centralSamplerOnSandbox(threadId: string, sandboxName: string): void {
    const thread = THREADS_WITH_SANDBOXES.find((candidate) => candidate.metadata.threadId === threadId);
    if (!thread) throw new Error(`Missing thread fixture ${threadId}`);
    const target = SANDBOXES.find((candidate) => candidate.target?.name === sandboxName)?.target;
    if (!target) throw new Error(`Missing Sandbox fixture ${sandboxName}`);
    const spec = thread.summary.attached?.spec;
    if (!spec) throw new Error(`Thread fixture ${threadId} has no attached Session spec`);
    thread.summary.sandbox = create(SandboxRefSchema, {
      namespace: target.namespace,
      name: target.name,
      uid: target.uid,
    });
    spec.placement = create(SessionPlacementSchema, {
      kind: {
        case: "centralSamplerV1",
        value: create(CentralSamplerV1PlacementSchema, {
          executorEnvironment: { name: target.name, uid: target.uid },
        }),
      },
    });
    spec.model = "harness-codex-model";
    sessionActivityOverrides.set(
      threadId,
      fromJson(SessionActivitySchema, {
        recordedAt: toJson(TimestampSchema, timestampFromDate(new Date(ago(1_000)))),
        observed: {
          sessionId: threadId,
          activeTurnId: "turn-visual",
          pendingCommands: 0,
          centralSamplerV1: { setup: "SETUP_STATE_NOT_REQUIRED" },
        },
      })
    );
  },
  mountDisclosure(props: Parameters<typeof DisclosureVisual>[0]): void {
    mount(<DisclosureVisual {...props} />);
  },
  autosuspendCountdown,
  autosuspendBusy,
  autosuspendStarting,
  addProvisioningSandbox,
  addSuspendedSandboxes,
  queueCreateResponse(): void {
    queueCreateResponses = true;
  },
  projectQueuedSession,
  set(flag: Flag, on = true): void {
    if (on) flags.add(flag);
    else flags.delete(flag);
  },
  setDispatcherActivity(sessionId: string, activity: JsonValue): void {
    sessionActivityOverrides.set(sessionId, fromJson(SessionActivitySchema, activity));
    publishStreams("/upstream/dispatcher/v1/sessions:watch");
  },
  environmentIdentity(name: string | null): void {
    const sandbox = SANDBOXES.find((candidate) => candidate.target?.name === "ready-sandbox");
    if (!sandbox) throw new Error("Missing ready Sandbox fixture");
    sandbox.identityName = name ?? undefined;
  },
  /** Sets `flag` and serves the open streams whose path ends in `pathSuffix` again. */
  publish(flag: Flag, pathSuffix: string): void {
    flags.add(flag);
    publishStreams(pathSuffix);
  },
  ageOutage(milliseconds: number): void {
    streamRegistry.now = () => Date.now() + milliseconds;
  },
  showActionPreview(
    action: { group: string; name: string },
    args: NonNullable<ActionRequest["arguments"]>,
    summaries: Record<string, JsonValue> | null
  ): void {
    previewAction = actionPreview(action, args);
    actionIntegrationSummaries = summaries;
  },
  showActionResult(
    action: { group: string; name: string },
    args: NonNullable<ActionRequest["arguments"]>,
    result: JsonValue
  ): void {
    ACTIONS[2]!.action = create(ActionIdentitySchema, action);
    ACTIONS[2]!.arguments = args;
    ACTIONS[2]!.title = `Review ${action.name} result`;
    ACTIONS[2]!.execution!.result = fromJson(ValueSchema, result);
  },
  showActionReceipt(
    action: { group: string; name: string },
    args: NonNullable<ActionRequest["arguments"]>,
    result: JsonValue
  ): void {
    receiptActionGroup =
      action.group === "sandbox" || MCP_GROUPS.some((group) => group.key === action.group)
        ? undefined
        : mcpGroup(action.group, "Test MCP backend for the receipt renderer.");
    ACTIONS.splice(0, ACTIONS.length, actionReceipt(ACTIONS[2]!, action, args, result));
  },
  longPendingAction(): void {
    ACTIONS[1]!.arguments = {
      host: "test-archive-host",
      user: "test-user",
      timeout_seconds: 60,
      command: Array.from({ length: 55 }, (_, index) => `echo review-step-${index + 1}`).join("\n"),
    };
  },
  hiddenCodepoints(): void {
    ACTIONS[1]!.arguments = {
      host: "test-archive-host",
      user: "test-user",
      timeout_seconds: 60,
      command: 'printf "review \u202Ereversed\u202C zero\u200Bwidth control\u001B"',
    };
    const result = {
      ...SSH_EXEC_RESULT,
      stdout: "review result: visible start \u202Ereversed\u202C, joined\u200Bword, and control\u001Bmarker",
      stderr: "stderr contains a zero-width\u200B separator and U+202E bidi override\u202C\n",
    };
    ACTIONS[2]!.execution!.result = fromJson(ValueSchema, {
      _meta: { "io.modelcontextprotocol/serverInfo": { name: "ssh-mcp", version: "4.0.3" } },
      content: [{ type: "text", text: JSON.stringify(result) }],
      structuredContent: result,
      isError: false,
    });
  },
  recovery(kind: "messages" | "tools" | "quiet"): void {
    threadEntityRows = (id) => recoveryRows(id, kind);
  },
  failedTurn(afterContent: boolean): void {
    mapThread = withFailedTurn;
    threadEntityRows = (id) => failedRows(id, afterContent);
  },
  dormantSession(): void {
    mapThread = withDormantSession;
    sessionActivityOverrides.set(RUNNING_THREAD, observedActivity(RUNNING_THREAD, { attached: false }));
    threadEntityRows = interleavedRows;
  },
  interleavedEvents(): void {
    threadEntityRows = interleavedRows;
  },
  shortThreadSwitchHistory(): void {
    mapThread = (thread) =>
      thread.metadata.threadId === IDLE_THREAD
        ? { ...thread, metadata: { ...thread.metadata, name: "Short thread arriving" } }
        : thread;
    threadEntityRows = shortThreadSwitchRows;
  },
  rememberHistoryRowHeight: rememberRowHeight,
  lifecycleGroup(): void {
    threadEntityRows = lifecycleGroupRows;
  },
  threadSetup(): void {
    threadEntityRows = (id) => setupRows(id);
  },
  threadSetupRunning(): void {
    sessionActivityOverrides.set(
      IDLE_THREAD,
      observedActivity(IDLE_THREAD, { attached: false, setup: "SETUP_STATE_RUNNING", harnessState: "STATE_STARTING" })
    );
    threadEntityRows = (id) => setupRows(id, true);
  },
  wrappedOutputHistory(): void {
    threadEntityRows = (threadId) => [
      { ...viewState(2, null), thread_id: threadId },
      item(1, "question", ItemKind.ASSISTANT_TEXT, "Inspect the output.", { threadId }),
      item(2, "wrap", ItemKind.TOOL_CALL, null, {
        threadId,
        tool: "Bash",
        arguments: JSON.stringify({ command: "cat report.txt", description: "Read report" }),
        output: "wrapped output ".repeat(650),
      }),
    ];
  },
  collapsibleCommandHistory(): void {
    threadEntityRows = (id) => collapsibleCommandRows(id, 8);
  },
  midThreadCommandHistory(): void {
    threadEntityRows = (id) => collapsibleCommandRows(id, 40);
  },
  shellCalls(): void {
    threadEntityRows = shellCallRows;
  },
  markdownCodeFence(): void {
    threadEntityRows = codeFenceRows;
  },
  streamingInterleaved(): void {
    sessionActivityOverrides.set(
      RUNNING_THREAD,
      observedActivity(RUNNING_THREAD, { attached: true, activeTurnId: "streaming-turn" })
    );
    threadEntityRows = streamingInterleavedRows;
  },
  unfinishedReasoning(): void {
    sessionActivityOverrides.set(
      IDLE_THREAD,
      observedActivity(IDLE_THREAD, { attached: true, activeTurnId: "turn-visual" })
    );
    threadEntityRows = unfinishedReasoningRows;
  },
  standaloneReasoning(longPreview: boolean, codeFence: boolean, longBody: boolean): void {
    threadEntityRows = (id) => standaloneReasoningRows(id, longPreview, codeFence, longBody);
  },
  standardHistory(longPreview: boolean, longBody: boolean): void {
    threadEntityRows = (id) =>
      id === THREADS[2].metadata.threadId ? statesRows(id) : standardRows(id, longPreview, longBody);
  },
  consecutiveReasoningHistory(): void {
    threadEntityRows = consecutiveReasoningRows;
  },
  commandProgress(): void {
    threadEntityRows = commandProgressRows;
  },
  pendingCommands(): void {
    threadEntityRows = (id) => statesRows(id);
  },
  pendingInputEcho(): void {
    threadEntityRows = pendingInputEchoRows;
  },
  commandOutcomes(): void {
    threadEntityRows = (id) => statesRows(id, true);
  },
  rememberPendingInput(): void {
    rememberInput("Continue when ready. This message has no saved confirmation yet.");
  },
  rememberInputEcho(): void {
    rememberInput("This browser already knows the text it sent.");
  },
  rememberSettledCommands,
  enableSuspendedSandboxWakeOnMessage,
  rememberDispatch,
  rememberShortRefusedWake,
  rememberFailedAndUnknownDispatches,
  dispatchWorkset,
  versionedDispatchWorkset(): void {
    dispatchWorkset(true);
  },
  savedDeliveryIssueOutsideWorkset,
  outstandingCommandConversation,
  completedRollout(): void {
    serveRollout("Completed diagnostic run", rollout);
  },
  reportedRollout(): void {
    serveRollout("Reported thread excerpt", reportedRollout);
  },
};
Object.assign(window, { agentplaneVisual: visualHarness });
