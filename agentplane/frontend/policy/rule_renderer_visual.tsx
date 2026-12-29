import { create } from "@bufbuild/protobuf";
import { Box, Stack, Text, Title } from "@mantine/core";
import type { JSX, ReactNode } from "react";

import { CredentialSchema, Target_Method, type Credential } from "../../egress/api/egress_rules_pb";
import {
  GrantSchema,
  GitPushRule_Operation,
  EnvironmentAccess_Operation,
  SessionAccess_Operation,
  type Grant,
} from "../../policy/api/policy_types_pb";
import { mount } from "../testing/mount";
import { PolicyRulePreview, PolicyRuleRenderer } from "./rule_renderer";
import "@mantine/core/styles.css";

const credentials: ReadonlyMap<string, Credential> = new Map([
  [
    "uid-test-api-credential",
    create(CredentialSchema, {
      uid: "uid-test-api-credential",
      name: "test-api-credential",
      description: "Test-only API credential metadata; no secret value.",
      targets: [{ method: Target_Method.SCHEME_TOKEN, header: "Authorization", scheme: "Bearer" }],
    }),
  ],
  [
    "uid-test-git-credential",
    create(CredentialSchema, {
      uid: "uid-test-git-credential",
      name: "test-git-credential",
      description: "Test-only Git credential metadata; no secret value.",
      targets: [{ method: Target_Method.BASIC_PASSWORD, header: "Authorization" }],
    }),
  ],
  [
    "uid-test-postgres-credential",
    create(CredentialSchema, {
      uid: "uid-test-postgres-credential",
      name: "test-postgres-credential",
      description: "Read-only login for the Agentplane test database; no secret value.",
      targets: [{ method: Target_Method.POSTGRES_PASSWORD }],
    }),
  ],
]);

type RuleExample = { title: string; rule: Grant; egressResolution?: string };

const groups: { name: string; rules: RuleExample[] }[] = [
  {
    name: "Egress and Action rules",
    rules: [
      {
        title: "Egress with scoped credential",
        egressResolution: "resolves for egress",
        rule: create(GrantSchema, {
          permission: {
            case: "http",
            value: {
              hosts: ["api.test.example"],
              methods: ["GET", "POST"],
              paths: ["/v1/**"],
              credentialRef: { uid: "uid-test-api-credential" },
              clusterInternal: true,
            },
          },
        }),
      },
      {
        title: "Egress with wildcard host and no credential",
        egressResolution: "does not grant egress",
        rule: create(GrantSchema, { permission: { case: "http", value: { hosts: ["*"] } } }),
      },
      {
        title: "Caller identity",
        rule: create(GrantSchema, {
          permission: { case: "autoApprove", value: { evaluator: { case: "callerIdentity", value: {} } } },
        }),
      },
      {
        title: "Exact Actions",
        rule: create(GrantSchema, {
          permission: {
            case: "autoApprove",
            value: {
              evaluator: { case: "exactActions", value: {} },
              actions: { test_calendar: { names: ["list_events", "get_event"] } },
            },
          },
        }),
      },
      {
        title: "Execution profile scoped Actions",
        rule: create(GrantSchema, {
          permission: {
            case: "autoApprove",
            value: {
              evaluator: { case: "exactActions", value: {} },
              executionProfileId: "action_service",
              actions: { test_calendar: { names: ["create_event"] } },
            },
          },
        }),
      },
      {
        title: "Action argument schema",
        rule: create(GrantSchema, {
          permission: {
            case: "autoApprove",
            value: {
              evaluator: {
                case: "argumentSchema",
                value: {
                  type: "object",
                  required: ["key", "value"],
                  properties: { key: { pattern: "^test-[a-z]+$" }, value: { type: "string", maxLength: 40 } },
                },
              },
              actions: { test_storage: { names: ["write_value"] } },
            },
          },
        }),
      },
      {
        title: "GitHub repository scope",
        rule: create(GrantSchema, {
          permission: {
            case: "autoApprove",
            value: {
              evaluator: { case: "githubRepository", value: { owner: "test-owner", repository: "test-repo" } },
              actions: { test_github: { names: ["search_code"] } },
            },
          },
        }),
      },
      {
        title: "GitHub public repository scope",
        rule: create(GrantSchema, {
          permission: {
            case: "autoApprove",
            value: {
              evaluator: { case: "githubPublicRepository", value: {} },
              actions: { test_github: { names: ["search_repositories"] } },
            },
          },
        }),
      },
      {
        title: "Home Assistant entity scope",
        rule: create(GrantSchema, {
          permission: {
            case: "autoApprove",
            value: {
              evaluator: {
                case: "homeAssistantEntityControl",
                value: {
                  entities: {
                    "light.test_room": { services: ["turn_on", "turn_off"] },
                    "switch.test_lamp": { services: ["toggle"] },
                  },
                },
              },
              actions: { test_home_assistant: { names: ["call_service"] } },
            },
          },
        }),
      },
    ],
  },
  {
    name: "Session inbox and environment rules",
    rules: [
      {
        title: "Inbox access to named Environment and inbox tag",
        rule: create(GrantSchema, {
          permission: {
            case: "sendMessage",
            value: {
              environments: [{ name: "test-environment", uid: "00000000-0000-4000-8000-000000000001" }],
              inboxTags: ["test-team"],
            },
          },
        }),
      },
      {
        title: "Inbox access to all current and future Environments",
        rule: create(GrantSchema, { permission: { case: "sendMessage", value: { allEnvironments: true } } }),
      },
      {
        title: "Environment access with alternate selectors",
        rule: create(GrantSchema, {
          permission: {
            case: "environment",
            value: {
              operations: [EnvironmentAccess_Operation.RESUME, EnvironmentAccess_Operation.BIND_SESSION],
              environments: [
                { environment: { name: "test-environment", uid: "00000000-0000-4000-8000-000000000002" } },
                { boundIdentity: { self: true } },
              ],
            },
          },
        }),
      },
      {
        title: "Environment access for a named bound Identity",
        rule: create(GrantSchema, {
          permission: {
            case: "environment",
            value: {
              operations: [EnvironmentAccess_Operation.RESUME],
              environments: [{ boundIdentity: { name: "test-identity" } }],
            },
          },
        }),
      },
    ],
  },
  {
    name: "Session, storage and LLM route access",
    rules: [
      {
        title: "Session read",
        rule: create(GrantSchema, {
          permission: {
            case: "session",
            value: {
              operations: [SessionAccess_Operation.READ],
              targetIdentity: { name: "test-session-owner", uid: "00000000-0000-4000-8000-000000000001" },
            },
          },
        }),
      },
      {
        title: "Session create as the binding subject",
        rule: create(GrantSchema, {
          permission: {
            case: "session",
            value: { operations: [SessionAccess_Operation.CREATE], targetIdentity: { self: true } },
          },
        }),
      },
      {
        title: "Read inventory",
        rule: create(GrantSchema, { permission: { case: "readStoragePoolInventory", value: {} } }),
      },
      {
        title: "LLM routes",
        rule: create(GrantSchema, {
          permission: {
            case: "llmRoute",
            value: { names: ["test-provider/test-shape/test-route-a", "test-provider/test-shape/test-route-b"] },
          },
        }),
      },
    ],
  },
  {
    name: "Git rules",
    rules: [
      {
        title: "Git Smart HTTP fetch and branch creation",
        rule: create(GrantSchema, {
          permission: {
            case: "git",
            value: {
              credentialRef: { uid: "uid-test-git-credential" },
              repository: {
                repositoryUrl: "https://git.test.example/test-owner/test-repo.git",
                fetch: true,
                push: [{ refs: "refs/heads/test-*", operations: [GitPushRule_Operation.CREATE] }],
              },
            },
          },
        }),
      },
      {
        title: "GitHub pull request operations",
        rule: create(GrantSchema, {
          permission: {
            case: "github",
            value: {
              credentialRef: { uid: "uid-test-git-credential" },
              repository: {
                apiBaseUrl: "https://api.github.test",
                repository: "test-owner/test-repo",
                pullRequests: {
                  read: true,
                  create: { headRefs: ["test-feature-*"] },
                  editOwn: true,
                  closeOwn: true,
                },
                credentialPrincipalId: "123456789",
                stacks: { append: true, memberHeadRefs: ["refs/heads/member-*"] },
              },
            },
          },
        }),
      },
      {
        title: "GitHub read-only rule",
        rule: create(GrantSchema, {
          permission: {
            case: "github",
            value: {
              credentialRef: { uid: "uid-test-git-credential" },
              repository: { repository: "test-owner/test-read-only", pullRequests: { read: true } },
            },
          },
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
        rule: create(GrantSchema, {
          permission: {
            case: "postgres",
            value: {
              credentialRef: { uid: "uid-test-postgres-credential" },
              endpoint: {
                host: "postgres.test.example",
                port: 5432,
                username: "app_reader",
                databases: ["agentplane", "analytics"],
                clusterInternal: true,
              },
            },
          },
        }),
      },
    ],
  },
];

function RuleCard({ title, children }: { title: string; children: ReactNode }): JSX.Element {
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
        {children}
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
                <RuleCard key={title} title={title}>
                  <PolicyRulePreview rule={rule} egressResolution={egressResolution} />
                </RuleCard>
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
                <RuleCard key={title} title={title}>
                  <PolicyRuleRenderer rule={rule} credentials={credentials} />
                </RuleCard>
              ))}
            </Stack>
          </Box>
        ))}
      </Stack>
    </main>
  );
}

declare global {
  interface Window {
    mountPolicyRuleGallery(): void;
  }
}
window.mountPolicyRuleGallery = () => mount(<RuleGallery />);
