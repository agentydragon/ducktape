import { clone, create, fromJson } from "@bufbuild/protobuf";
import { timestampFromMs, type Timestamp, ValueSchema } from "@bufbuild/protobuf/wkt";
import { ago, HOUR, NOW, timestampAgo } from "../../testing/clock";
import {
  ActionGroupSchema,
  ActionRequestSchema,
  ActionSchema,
  ActionIdentitySchema,
  ActionState,
  ExecutionProfileSchema,
  ExecutionState,
  InputSchemaValidationReason,
  InputSchemaValidationStatus,
  McpHealthSchema,
  McpLifecycle,
  McpUnavailableReason,
  PolicyDecision_ReasonCode,
  PolicyKind,
  PolicySource,
  Verdict,
  type ActionGroup,
  type ActionRequest,
} from "../../../action_service/api/action_service_pb";
import {
  McpLinkageStatus,
  McpRefreshAction,
  McpServerLinkageSchema,
  type McpServerLinkage,
} from "../../../action_service/api/operator_action_service_pb";
import { ExecutorKind } from "../../../action_service/api/executor_kind_pb";
import { ExecutionProfileMode } from "../../../action_service/api/execution_profile_mode_pb";
import { COMPACT_POD_ACTION, SSH_COMPLETED_ACTION, SSH_EXEC_RESULT, SSH_PENDING_ACTION } from "./visual_fixtures";

// A 32x32 checkerboard, 95 bytes: a real image, small enough to inline.
const DIAGRAM_PNG =
  "iVBORw0KGgoAAAANSUhEUgAAACAAAAAgAQMAAABJtOi3AAAABlBMVEX///8ii+b/FUc9AAAAFElEQVR42mNg+A+ERBBEKmOgsnkA7b0/wU6R7xwAAAAASUVORK5CYII=";

export const ACTIONS: ActionRequest[] = [
  create(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000001",
    action: { group: "everything", name: "echo" },
    arguments: { repository: "test-owner/test-repository", token: "test-token" },
    title: "echo the test repository handle back",
    description: "Confirms the fixture connection still reaches the echo Action before the demo run.",
    idempotencyKey: "visual-pending",
    callerIdentity: { name: "visual-test-identity", uid: "visual-test-identity-uid" },
    state: ActionState.DECISION_PENDING,
    version: 1n,
    createdAt: timestampAgo(3 * 60_000),
    updatedAt: timestampAgo(3 * 60_000),
  }),
  SSH_PENDING_ACTION,
  SSH_COMPLETED_ACTION,
  create(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000002",
    // An MCP group in MCP_GROUPS below, so its stored result is the tool's whole CallToolResult.
    action: { group: "example_docs", name: "render_diagram" },
    arguments: { path: "docs/test-diagram.mmd" },
    title: "render the test diagram",
    idempotencyKey: "visual-completed",
    caller: { namespace: "test-agentplane", name: "test-workload" },
    state: ActionState.SUCCEEDED,
    version: 4n,
    createdAt: timestampAgo(40 * 60_000),
    updatedAt: timestampAgo(39 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000002",
      verdict: Verdict.ALLOW,
      decider: {
        case: "operator",
        value: {
          operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
        },
      },
      idempotencyKey: "visual-allow",
      decidedAt: timestampAgo(39 * 60_000),
    },
    execution: {
      id: "72000000-0000-4000-8000-000000000002",
      state: ExecutionState.SUCCEEDED,
      result: fromJson(ValueSchema, {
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
      }),
      createdAt: timestampAgo(39 * 60_000),
      startedAt: timestampAgo(39 * 60_000 - 500),
      completedAt: timestampAgo(39 * 60_000 - 900),
    },
  }),
  create(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000003",
    action: { group: "everything", name: "echo" },
    arguments: { repository: "test-owner/other-repository" },
    title: "echo a repository outside the binding",
    description: "Reads test-owner/other-repository, which this workload has no binding for.",
    idempotencyKey: "visual-denied",
    caller: { namespace: "agentplane-visual", name: "test-coder" },
    state: ActionState.DENIED,
    version: 2n,
    createdAt: timestampAgo(80 * 60_000),
    updatedAt: timestampAgo(79 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000003",
      verdict: Verdict.DENY,
      decider: {
        case: "operator",
        value: {
          operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
          decisionNote: "Out of scope for this workload's binding.",
        },
      },
      idempotencyKey: "visual-deny",
      decidedAt: timestampAgo(79 * 60_000),
    },
  }),
  create(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000004",
    action: { group: "github", name: "search_code" },
    presentationContract: "github.search_code",
    arguments: { repository: "test-owner/test-repository", query: "auto_allow" },
    title: "search test-repository for auto_allow",
    idempotencyKey: "visual-auto-approved",
    caller: { namespace: "agentplane-visual", name: "ready-environment" },
    state: ActionState.SUCCEEDED,
    version: 3n,
    createdAt: timestampAgo(15 * 60_000),
    updatedAt: timestampAgo(14 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000004",
      verdict: Verdict.ALLOW,
      decider: {
        case: "policy",
        value: {
          reasonCode: PolicyDecision_ReasonCode.AUTO_APPROVE,
          evidence: {
            bindings: [
              { namespace: "agentplane-visual", name: "ready-environment-github-public", resourceVersion: "12345" },
            ],
            policySets: [{ namespace: "agentplane-visual", name: "fixture_auto_allow", generation: 1n }],
            matched: {
              namespace: "agentplane-visual",
              policySet: "fixture_auto_allow",
              source: PolicySource.RULES,
              index: 0,
              type: PolicyKind.EXACT_ACTIONS,
            },
          },
        },
      },
      idempotencyKey: "visual-policy-allow",
      decidedAt: timestampAgo(14 * 60_000),
    },
    execution: {
      id: "72000000-0000-4000-8000-000000000004",
      state: ExecutionState.SUCCEEDED,
      result: fromJson(ValueSchema, { matches: 3 }),
      createdAt: timestampAgo(14 * 60_000),
      startedAt: timestampAgo(14 * 60_000 - 500),
      completedAt: timestampAgo(14 * 60_000 - 900),
    },
  }),
  create(ActionRequestSchema, {
    id: "70000000-0000-4000-8000-000000000005",
    // A tool's error answer: the Action succeeded, and the CallToolResult says the tool failed.
    action: { group: "example_notes", name: "get_note" },
    arguments: { note_id: "test-missing-note" },
    title: "read the missing test note",
    idempotencyKey: "visual-tool-error",
    caller: { namespace: "agentplane-visual", name: "ready-environment" },
    state: ActionState.SUCCEEDED,
    version: 4n,
    createdAt: timestampAgo(10 * 60_000),
    updatedAt: timestampAgo(9 * 60_000),
    decision: {
      id: "71000000-0000-4000-8000-000000000005",
      verdict: Verdict.ALLOW,
      decider: {
        case: "operator",
        value: {
          operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
        },
      },
      idempotencyKey: "visual-allow-tool-error",
      decidedAt: timestampAgo(9 * 60_000),
    },
    execution: {
      id: "72000000-0000-4000-8000-000000000005",
      state: ExecutionState.SUCCEEDED,
      result: fromJson(ValueSchema, {
        content: [{ type: "text", text: "No note has the id test-missing-note." }],
        isError: true,
      }),
      createdAt: timestampAgo(9 * 60_000),
      startedAt: timestampAgo(9 * 60_000 - 500),
      completedAt: timestampAgo(9 * 60_000 - 900),
    },
  }),
];

const COMPACT_RESOURCE_ACTION: ActionRequest = clone(ActionRequestSchema, COMPACT_POD_ACTION);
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

export const GMAIL_DRAFT_ACTION: ActionRequest = create(ActionRequestSchema, {
  id: "70000000-0000-4000-8000-000000000010",
  action: { group: "gmail", name: "drafts_create" },
  presentationContract: "gmail.drafts_create",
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
  caller: { namespace: "agentplane-visual", name: "ready-environment" },
  state: ActionState.SUCCEEDED,
  version: 4n,
  createdAt: timestampAgo(7 * 60_000),
  updatedAt: timestampAgo(6 * 60_000),
  decision: {
    id: "71000000-0000-4000-8000-000000000010",
    verdict: Verdict.ALLOW,
    decider: {
      case: "operator",
      value: {
        operator: { issuer: "https://test-operator.example/oidc", subject: "test-operator" },
      },
    },
    idempotencyKey: "visual-allow-gmail-draft",
    decidedAt: timestampAgo(6 * 60_000),
  },
  execution: {
    id: "72000000-0000-4000-8000-000000000010",
    state: ExecutionState.SUCCEEDED,
    result: fromJson(ValueSchema, {
      content: [],
      structuredContent: {
        id: "draft-release-123",
        message: { payload: { headers: [{ name: "Subject", value: "Release notes" }] } },
      },
      isError: false,
    }),
    createdAt: timestampAgo(6 * 60_000),
    startedAt: timestampAgo(6 * 60_000 - 500),
    completedAt: timestampAgo(6 * 60_000 - 1_500),
  },
});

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
      retryAt: timestampFromMs(NOW + 4 * 60_000),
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
  lastDiscoveryAt: Timestamp | undefined;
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
          lastDiscoveryAt: failure.lastDiscoveryAt,
          retryAt: timestampFromMs(NOW + 20_000),
          failures: failure.failures,
        })
      : create(McpHealthSchema, {
          state: McpLifecycle.AVAILABLE,
          lastDiscoveryAt: timestampAgo(60_000),
        }),
    actions: [],
    directTools: [],
  });
}

const LINKED = "Linked operator account.";
const BEARER = "Test MCP backend behind a static bearer.";
export const MCP_GROUPS: ActionGroup[] = [
  mcpGroup("example_docs", LINKED),
  mcpGroup("example_cluster", LINKED, {
    reason: McpUnavailableReason.LINKAGE_UNAVAILABLE,
    detail: `the access token expired at ${ago(2 * HOUR)
      .replace("T", " ")
      .slice(0, 19)} UTC and has not been refreshed`,
    lastDiscoveryAt: timestampAgo(3 * HOUR),
    failures: 12,
  }),
  mcpGroup("example_calendar", LINKED, {
    reason: McpUnavailableReason.LINKAGE_UNAVAILABLE,
    detail: "refreshing the token failed in a way retrying cannot fix; link the account again",
    lastDiscoveryAt: timestampAgo(HOUR),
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

export function actionGroups(flags: ReadonlySet<string>): ActionGroup[] {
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
            retryAt: timestampFromMs(NOW + 20_000),
            failures: 1,
          }),
        })
      : row
  );
}

export function mcpLinkages(flags: ReadonlySet<string>): McpServerLinkage[] {
  return MCP_LINKAGES.filter((row) => row.serverId !== "example_future" || flags.has("unknownMcpStatus")).map((row) =>
    row.serverId === "example_docs" && flags.has("mcpLinkageChanged")
      ? create(McpServerLinkageSchema, { ...row, status: McpLinkageStatus.EXPIRED })
      : row
  );
}

export const NAMED_OPERATOR_IDENTITY = "test-backup-operator";

export function pendingActions(flags: ReadonlySet<string>, previewAction: ActionRequest | null): ActionRequest[] {
  if (flags.has("namedOperatorAction") || flags.has("namedOperatorRead") || flags.has("unprofiledNativeRead")) {
    const unprofiled = flags.has("unprofiledNativeRead");
    const read = unprofiled || flags.has("namedOperatorRead");
    return [
      create(ActionRequestSchema, {
        id: "70000000-0000-4000-8000-000000000009",
        action: { group: "environments", name: read ? "GetEnvironment" : "SuspendEnvironment" },
        rpcMethod: read
          ? "/agentplane.environments.v1.EnvironmentService/GetEnvironment"
          : "/agentplane.environments.v1.EnvironmentService/SuspendEnvironment",
        arguments: { environmentUid: "ea099318-12c2-4f97-b66f-3c052db9877e" },
        title: read ? "Read the test backup Environment" : "Suspend the test backup Environment",
        idempotencyKey: "visual-operator-pending",
        callerIdentity: { name: "test-maintenance-agent", uid: "identity-test-maintenance-agent" },
        state: ActionState.DECISION_PENDING,
        version: 1n,
        createdAt: timestampAgo(3 * 60_000),
        updatedAt: timestampAgo(3 * 60_000),
        ...(!unprofiled && {
          executionProfile: {
            id: "operator",
            description: "Use the named operator Identity.",
            mode: ExecutionProfileMode.CALLER_IDENTITY,
          },
          runAsIdentityUid: `identity-${NAMED_OPERATOR_IDENTITY}`,
        }),
      }),
    ];
  }
  const pending = ACTIONS.filter((request) => request.state === ActionState.DECISION_PENDING);
  if (flags.has("profiledAction")) {
    const profiled = clone(ActionRequestSchema, SSH_PENDING_ACTION);
    profiled.executionProfile = create(ExecutionProfileSchema, {
      id: "action_service",
      description: "Use the Agentplane Action Service workload authority.",
      mode: ExecutionProfileMode.ACTION_SERVICE,
    });
    return [profiled];
  }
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

export function longPendingAction(): void {
  ACTIONS[1]!.arguments = {
    host: "test-archive-host",
    user: "test-user",
    timeout_seconds: 60,
    command: Array.from({ length: 55 }, (_, index) => `echo review-step-${index + 1}`).join("\n"),
  };
}

export function hiddenCodepoints(): void {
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
}
