import { create } from "@bufbuild/protobuf";
import { ListValueSchema, ValueSchema, type ListValue } from "@bufbuild/protobuf/wkt";
import { Box, Stack, Text, Title } from "@mantine/core";
import type { JSX } from "react";

import { CredentialSchema, Target_Method, type Credential } from "../../../egress/api/rules/egress_rules_pb";
import { RuleSchema, type Rule } from "../../../policy/api/v1alpha1/policy_types_pb";
import { mount } from "../testing/mount";
import { PolicyRulePreview, PolicyRuleRenderer } from "./rule_renderer";
import "@mantine/core/styles.css";

function actionNameLists(values: Record<string, string[]>): Record<string, ListValue> {
  return Object.fromEntries(
    Object.entries(values).map(([key, names]) => [
      key,
      create(ListValueSchema, {
        values: names.map((value) => create(ValueSchema, { kind: { case: "stringValue", value } })),
      }),
    ])
  );
}

const credentials: ReadonlyMap<string, Credential> = new Map([
  [
    "test-api-credential",
    create(CredentialSchema, {
      name: "test-api-credential",
      description: "Test-only API credential metadata; no secret value.",
      targets: [{ method: Target_Method.SCHEME_TOKEN, header: "Authorization", scheme: "Bearer" }],
    }),
  ],
  [
    "test-git-credential",
    create(CredentialSchema, {
      name: "test-git-credential",
      description: "Test-only Git credential metadata; no secret value.",
      targets: [{ method: Target_Method.BASIC_PASSWORD, header: "Authorization" }],
    }),
  ],
  [
    "test-postgres-credential",
    create(CredentialSchema, {
      name: "test-postgres-credential",
      description: "Read-only login for the Agentplane test database; no secret value.",
      targets: [{ method: Target_Method.POSTGRES_PASSWORD }],
    }),
  ],
]);

type RuleExample = { title: string; rule: Rule; egressResolution?: string };

const groups: { name: string; rules: RuleExample[] }[] = [
  {
    name: "Egress and Action rules",
    rules: [
      {
        title: "Egress with scoped credential",
        egressResolution: "resolves for egress",
        rule: create(RuleSchema, {
          type: "egress",
          hosts: ["api.test.example"],
          methods: ["GET", "POST"],
          paths: ["/v1/**"],
          credentialRef: { name: "test-api-credential" },
          clusterInternal: true,
        }),
      },
      {
        title: "Egress with wildcard host and no credential",
        egressResolution: "does not grant egress",
        rule: create(RuleSchema, { type: "egress", hosts: ["*"] }),
      },
      {
        title: "Exact Actions",
        rule: create(RuleSchema, {
          type: "action_auto_approve",
          policy: { type: "exact_actions", actions: actionNameLists({ test_calendar: ["list_events", "get_event"] }) },
        }),
      },
      {
        title: "Execution profile scoped Actions",
        rule: create(RuleSchema, {
          type: "action_auto_approve",
          policy: {
            type: "exact_actions",
            executionProfileId: "action_service",
            actions: actionNameLists({ test_calendar: ["create_event"] }),
          },
        }),
      },
      {
        title: "Action argument schema",
        rule: create(RuleSchema, {
          type: "action_auto_approve",
          policy: {
            type: "argument_schema",
            actions: actionNameLists({ test_storage: ["write_value"] }),
            schema: {
              type: "object",
              required: ["key", "value"],
              properties: { key: { pattern: "^test-[a-z]+$" }, value: { type: "string", maxLength: 40 } },
            },
          },
        }),
      },
      {
        title: "GitHub repository scope",
        rule: create(RuleSchema, {
          type: "action_auto_approve",
          policy: {
            type: "github_repository",
            actions: actionNameLists({ test_github: ["search_code"] }),
            owner: "test-owner",
            repository: "test-repo",
          },
        }),
      },
      {
        title: "GitHub public repository scope",
        rule: create(RuleSchema, {
          type: "action_auto_approve",
          policy: {
            type: "github_public_repository",
            actions: actionNameLists({ test_github: ["search_repositories"] }),
          },
        }),
      },
      {
        title: "Home Assistant entity scope",
        rule: create(RuleSchema, {
          type: "action_auto_approve",
          policy: {
            type: "home_assistant_entity_control",
            actions: actionNameLists({ test_home_assistant: ["call_service"] }),
            entities: actionNameLists({ "light.test_room": ["turn_on", "turn_off"], "switch.test_lamp": ["toggle"] }),
          },
        }),
      },
    ],
  },
  {
    name: "Session inbox and environment rules",
    rules: [
      {
        title: "Inbox access to named Sandbox and inbox tag",
        rule: create(RuleSchema, {
          type: "session_inbox_access",
          operations: ["send_message"],
          targets: {
            sandboxes: [{ name: "test-sandbox", uid: "00000000-0000-4000-8000-000000000001" }],
            inboxTags: ["test-team"],
          },
        }),
      },
      {
        title: "Inbox access to all current and future Sandboxes",
        rule: create(RuleSchema, {
          type: "session_inbox_access",
          operations: ["send_message"],
          targets: { allSandboxes: true },
        }),
      },
      {
        title: "Environment access with alternate selectors",
        rule: create(RuleSchema, {
          type: "environment",
          operations: ["resume", "bind_session"],
          environments: [
            { sandbox: { name: "test-sandbox", uid: "00000000-0000-4000-8000-000000000002" } },
            { boundIdentity: { self: true } },
          ],
        }),
      },
      {
        title: "Environment access for a named bound Identity",
        rule: create(RuleSchema, {
          type: "environment",
          operations: ["resume"],
          environments: [{ boundIdentity: { name: "test-identity" } }],
        }),
      },
    ],
  },
  {
    name: "Kubernetes rules",
    rules: [
      {
        title: "Role binding in explicit namespaces",
        rule: create(RuleSchema, {
          type: "kubernetes_role_binding",
          role: { kind: "Role", name: "test-reader" },
          namespaces: ["test-apps", "test-tools"],
        }),
      },
      {
        title: "ClusterRole binding",
        rule: create(RuleSchema, { type: "kubernetes_cluster_role_binding", clusterRole: "test-cluster-reader" }),
      },
    ],
  },
  {
    name: "Git rules",
    rules: [
      {
        title: "Git Smart HTTP fetch and branch creation",
        rule: create(RuleSchema, {
          type: "gitSmartHttp",
          credentialRef: { name: "test-git-credential" },
          gitSmartHttp: {
            repositoryUrl: "https://git.test.example/test-owner/test-repo.git",
            fetch: true,
            push: [{ refs: "refs/heads/test-*", operations: ["create"] }],
          },
        }),
      },
      {
        title: "GitHub pull request operations",
        rule: create(RuleSchema, {
          type: "githubApi",
          credentialRef: { name: "test-git-credential" },
          githubApi: {
            apiBaseUrl: "https://api.github.test",
            repository: "test-owner/test-repo",
            pullRequests: {
              read: true,
              create: { headRefs: ["test-feature-*"] },
              edit: { author: "credentialPrincipal" },
              close: { author: "credentialPrincipal" },
            },
            credentialPrincipalId: "123456789",
          },
        }),
      },
      {
        title: "GitHub read-only rule",
        rule: create(RuleSchema, {
          type: "githubApi",
          credentialRef: { name: "test-git-credential" },
          githubApi: { repository: "test-owner/test-read-only", pullRequests: { read: true } },
        }),
      },
    ],
  },
  {
    name: "PostgreSQL rules",
    rules: [
      {
        title: "Database login with an internal endpoint",
        egressResolution: "resolves for egress",
        rule: create(RuleSchema, {
          type: "postgres",
          credentialRef: { name: "test-postgres-credential" },
          postgres: {
            host: "postgres.test.example",
            port: 5432,
            username: "app_reader",
            databases: ["agentplane", "analytics"],
            clusterInternal: true,
          },
        }),
      },
    ],
  },
];

function RuleCard({ title, rule }: { title: string; rule: Rule }): JSX.Element {
  return (
    <Box
      data-rule-card={title}
      style={{
        border: "1px solid var(--mantine-color-default-border)",
        borderRadius: "var(--mantine-radius-sm)",
        padding: "var(--mantine-spacing-sm)",
      }}
    >
      <Stack gap="xs">
        <Text fw={600} size="sm">
          {title}
        </Text>
        <PolicyRuleRenderer rule={rule} credentials={credentials} />
      </Stack>
    </Box>
  );
}

function RulePreviewCard({ title, rule, egressResolution }: RuleExample): JSX.Element {
  return (
    <Box
      data-rule-card={title}
      style={{
        border: "1px solid var(--mantine-color-default-border)",
        borderRadius: "var(--mantine-radius-sm)",
        padding: "var(--mantine-spacing-sm)",
      }}
    >
      <Stack gap="xs">
        <Text fw={600} size="sm">
          {title}
        </Text>
        <PolicyRulePreview rule={rule} egressResolution={egressResolution} />
      </Stack>
    </Box>
  );
}

function RuleGallery(): JSX.Element {
  return (
    <main style={{ padding: "var(--mantine-spacing-md)", maxWidth: 900, margin: "0 auto" }}>
      <Stack gap="md">
        <Title order={1}>PolicySet rule renderer gallery</Title>
        <Text size="sm" c="dimmed">
          Configured rules only. Binding references and runtime policy determine which rules apply.
        </Text>
        <Box data-policy-rule-group="Compact rule previews">
          <Stack gap="sm">
            <Title order={2} size="lg">
              Compact rule previews
            </Title>
            <Text size="sm" c="dimmed">
              Scope summaries identify omitted values; expanded PolicySet details show every configured field.
            </Text>
            {groups
              .flatMap((group) => group.rules)
              .map(({ title, rule, egressResolution }) => (
                <RulePreviewCard key={title} title={title} rule={rule} egressResolution={egressResolution} />
              ))}
          </Stack>
        </Box>
        {groups.map((group) => (
          <Box key={group.name} data-policy-rule-group={group.name}>
            <Stack gap="sm">
              <Title order={2} size="lg">
                {group.name}
              </Title>
              {group.rules.map(({ title, rule }) => (
                <RuleCard key={title} title={title} rule={rule} />
              ))}
            </Stack>
          </Box>
        ))}
      </Stack>
    </main>
  );
}

Object.assign(window, {
  agentplaneVisual: {
    mountPolicyRuleGallery: () => mount(<RuleGallery />),
  },
});
