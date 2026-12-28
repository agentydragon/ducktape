import {
  WatchActionPolicyResponseSchema,
  type WatchActionPolicyResponse,
} from "../../action_service/api/action_service_pb";
import { Decision_Outcome, Decision_Reason, type Decision } from "../../egress/api/egress_admin_pb";
import { decisionFixture, type DecisionFixture } from "../egress/decision_fixture";
import { create } from "@bufbuild/protobuf";
import { ago } from "./clock";

/** What the Action Service auto-decides for ready-environment, from the sets those bindings name. */
export function actionPolicy(
  subject: { namespace: string; name: string } | { name: string; uid: string }
): WatchActionPolicyResponse {
  const policy = (binding: string, policySet: string, index: number, actionNames: string[]) => ({
    binding,
    policySet,
    index,
    policy: { kind: { case: "exactActions" as const, value: { actions: [{ group: "github", names: actionNames }] } } },
  });
  return create(WatchActionPolicyResponseSchema, {
    actionPolicy: {
      ...("uid" in subject ? { identity: subject } : { subject }),
      synced: true,
      autoApproveIf: [
        {
          binding: "all-identities",
          policySet: "delegated",
          index: 0,
          policy: { kind: { case: "callerIdentity", value: {} } },
        },
        policy("ready-environment-k2m9x", "test-coder", 0, ["get_file_contents", "list_commits", "search_code"]),
        {
          binding: "ready-environment-k2m9x",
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
        policy("ready-environment-k2m9x", "harness-reviews", 0, ["pull_request_read", "list_pull_requests"]),
        {
          binding: "ready-environment-push-afternoon",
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
  binding: "ready-environment-github-public",
  policy: "github-public",
  rule: 0,
} satisfies Omit<DecisionFixture, "at">;

const PYPI_REFUSED = {
  host: "pypi.org",
  outcome: Decision_Outcome.DENY,
  reason: Decision_Reason.NO_RULE,
} satisfies Omit<DecisionFixture, "at">;

// Oldest first, as the proxy sends the whole retained log.
export const DECISIONS: Decision[] = [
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
