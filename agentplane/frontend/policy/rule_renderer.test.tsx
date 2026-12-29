// @vitest-environment happy-dom
import { create, fromJson } from "@bufbuild/protobuf";
import { MantineProvider, Stack } from "@mantine/core";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it } from "vitest";

import { CredentialSchema, Target_Method, type Credential } from "../../egress/api/egress_rules_pb";
import {
  GrantSchema,
  GitPushRule_Operation,
  EnvironmentAccess_Operation,
  SessionAccess_Operation,
  type Grant,
} from "../../policy/api/policy_types_pb";
import { PolicyRulePreview, PolicyRuleRenderer, policyRuleTitle } from "./rule_renderer";

async function mountRules(
  rules: Grant[],
  credentials: ReadonlyMap<string, Credential> | null = null
): Promise<{
  container: HTMLDivElement;
  root: ReturnType<typeof createRoot>;
}> {
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  await act(async () => {
    root.render(
      <MantineProvider>
        <Stack>
          {rules.map((rule, index) => (
            <PolicyRuleRenderer key={index} rule={rule} credentials={credentials} />
          ))}
        </Stack>
      </MantineProvider>
    );
  });
  return { container, root };
}

async function unmount(container: HTMLDivElement, root: ReturnType<typeof createRoot>): Promise<void> {
  await act(async () => root.unmount());
  container.remove();
}

it("shows structured fields first and the full known rule JSON on request", async () => {
  const { container, root } = await mountRules([
    create(GrantSchema, {
      permission: { case: "http", value: { hosts: ["api.test.example"], methods: ["GET"], paths: ["/v1/**"] } },
    }),
  ]);
  try {
    expect(container.textContent).toContain("api.test.example");
    expect(container.textContent).toContain("Private-address refusal remains in force.");
    expect(container.querySelector(".ui-code-block")).toBeNull();
    const showJson = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "Show JSON"
    );
    expect(showJson).not.toBeUndefined();
    await act(async () => showJson?.click());
    expect(container.querySelector(".ui-code-block")).not.toBeNull();
    expect(container.textContent).toContain('"hosts"');
  } finally {
    await unmount(container, root);
  }
});

it("reads earlier array grants without combining them with typed grants", async () => {
  const { container, root } = await mountRules([
    fromJson(GrantSchema, { autoApprove: { exactActions: {}, actions: { github: ["legacy_read"] } } }),
    fromJson(GrantSchema, {
      autoApprove: {
        exactActions: {},
        actions: { github: ["ignored_write"] },
        actionsV2: { github: { names: ["typed_read"] } },
      },
    }),
  ]);
  try {
    expect(container.textContent).toContain("legacy_read");
    expect(container.textContent).toContain("typed_read");
    expect(container.textContent).not.toContain("ignored_write");
  } finally {
    await unmount(container, root);
  }
});

it("renders every supported rule family with its configured scope and restrictions", async () => {
  const { container, root } = await mountRules([
    create(GrantSchema, {
      permission: {
        case: "autoApprove",
        value: {
          evaluator: { case: "exactActions", value: {} },
          actionsV2: { test_group: { names: ["read", "write"] } },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "autoApprove",
        value: {
          evaluator: { case: "exactActions", value: {} },
          executionProfileId: "action_service",
          actionsV2: { test_group: { names: ["profiled_write"] } },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "autoApprove",
        value: {
          evaluator: {
            case: "argumentSchema",
            value: { type: "object", required: ["value"], properties: { value: { const: "test-value" } } },
          },
          actionsV2: { test_group: { names: ["write_value"] } },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "autoApprove",
        value: {
          evaluator: { case: "githubRepository", value: { owner: "test-owner", repository: "test-repo" } },
          actionsV2: { test_github: { names: ["search"] } },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "autoApprove",
        value: {
          evaluator: { case: "githubPublicRepository", value: {} },
          actionsV2: { test_github: { names: ["search"] } },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "autoApprove",
        value: {
          evaluator: {
            case: "homeAssistantEntityControl",
            value: { entitiesV2: { "light.test_room": { services: ["turn_on", "turn_off"] } } },
          },
          actionsV2: { test_home: { names: ["call_service"] } },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "sendMessage",
        value: {
          sandboxes: [{ name: "test-environment", uid: "00000000-0000-4000-8000-000000000001" }],
          inboxTags: ["test-group"],
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "environment",
        value: {
          operations: [EnvironmentAccess_Operation.RESUME, EnvironmentAccess_Operation.BIND_SESSION],
          environments: [
            { sandbox: { name: "test-environment" } },
            { boundIdentity: { self: true } },
            { boundIdentity: { name: "worker", uid: "10000000-0000-4000-8000-000000000001" } },
          ],
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "session",
        value: {
          operations: [SessionAccess_Operation.READ],
          targetIdentity: { name: "test-session-owner", uid: "00000000-0000-4000-8000-000000000001" },
        },
      },
    }),
    create(GrantSchema, { permission: { case: "readStoragePoolInventory", value: {} } }),
    create(GrantSchema, {
      permission: {
        case: "git",
        value: {
          credentialRef: { uid: "uid-test-git-credential" },
          repository: {
            repositoryUrl: "https://git.test.example/test-owner/test-repo.git",
            fetch: true,
            push: [
              { refs: "refs/heads/test-*", operations: [GitPushRule_Operation.CREATE, GitPushRule_Operation.DELETE] },
            ],
          },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "github",
        value: {
          credentialRef: { uid: "uid-test-github-credential" },
          repository: {
            repository: "test-owner/test-repo",
            pullRequests: {
              read: true,
              create: { headRefs: ["test-*"] },
              editOwn: true,
              closeOwn: true,
            },
            credentialPrincipalId: "123456789",
            stacks: { append: true, memberHeadRefs: ["refs/heads/member-*"] },
          },
        },
      },
    }),
  ]);
  try {
    for (const label of [
      "Exact group and Action names; arguments do not narrow this rule.",
      "Execution profile · action_service",
      "Argument JSON Schema",
      "test-owner/test-repo",
      "unauthenticated GitHub lookup",
      "light.test_room: turn_on, turn_off",
      "test_home: call_service",
      "inbox tag test-group",
      "bound Identity of the binding subject",
      "bound Identity worker (UID 10000000-0000-4000-8000-000000000001)",
      "test-session-owner",
      "Storage pool inventory",
      "refs/heads/test-*",
      "https://api.github.com",
      "credential principal",
      "refs/heads/member-*",
      "123456789",
    ]) {
      expect(container.textContent).toContain(label);
    }
    expect(container.querySelectorAll('[data-policy-rule="autoApprove"]')).toHaveLength(6);
    expect(container.querySelectorAll("button")).toHaveLength(12);
  } finally {
    await unmount(container, root);
  }
});

it("includes the selected execution profile in the policy rule list title", () => {
  const rule = create(GrantSchema, {
    permission: {
      case: "autoApprove",
      value: {
        evaluator: { case: "exactActions", value: {} },
        executionProfileId: "action_service",
        actionsV2: { test_group: { names: ["profiled_write"] } },
      },
    },
  });
  expect(policyRuleTitle(rule)).toContain("action_service");
});

it("shows unsupported rule schemas as an explicit JSON fallback", async () => {
  const { container, root } = await mountRules([create(GrantSchema)]);
  try {
    expect(container.textContent).toContain("Unsupported rule type or schema. JSON configuration fallback:");
    expect(container.querySelector(".ui-code-block")).not.toBeNull();
  } finally {
    await unmount(container, root);
  }
});

it("uses JSON fallback for missing and unsupported Action policy schemas", async () => {
  const { container, root } = await mountRules([
    create(GrantSchema, { permission: { case: "autoApprove", value: {} } }),
    create(GrantSchema, {
      permission: { case: "autoApprove", value: { actionsV2: { test_group: { names: ["inspect"] } } } },
    }),
  ]);
  try {
    expect(container.querySelectorAll(".ui-code-block")).toHaveLength(2);
    expect(container.querySelectorAll("button")).toHaveLength(0);
    expect(container.textContent).toContain("Unsupported rule type or schema. JSON configuration fallback:");
  } finally {
    await unmount(container, root);
  }
});

it("labels common argument schema constraints and keeps other serialized keywords available in full JSON", async () => {
  const { container, root } = await mountRules([
    create(GrantSchema, {
      permission: {
        case: "autoApprove",
        value: {
          evaluator: {
            case: "argumentSchema",
            value: {
              type: "object",
              required: ["job_id"],
              properties: {
                job_id: { type: "string", const: "test-job-123", description: "must be exact" },
                retry_count: { type: "integer", minimum: 1 },
              },
              additionalProperties: false,
            },
          },
          actionsV2: { test_jobs: { names: ["rerun_failed_jobs"] } },
        },
      },
    }),
  ]);
  try {
    expect(container.textContent).toContain('type: "object"');
    expect(container.textContent).toContain('required: ["job_id"]');
    expect(container.textContent).toContain('const: "test-job-123"');
    expect(container.textContent).toContain("minimum: 1");
    expect(container.textContent).toContain("Configured keywords not summarized here: description.");
    expect(container.textContent).toContain(
      "Configured schema keywords not summarized here: additionalProperties. Full rule JSON retains their values; this summary does not interpret them."
    );
    expect(container.querySelector(".ui-code-block")).toBeNull();
    const showJson = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "Show JSON"
    );
    expect(showJson).not.toBeUndefined();
    await act(async () => showJson?.click());
    expect(container.textContent).toContain("additionalProperties");
    expect(container.textContent).toContain("test-job-123");
  } finally {
    await unmount(container, root);
  }
});

it("keeps compact previews presentational and preserves the caller's egress diagnostic", async () => {
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  await act(async () => {
    root.render(
      <MantineProvider>
        <PolicyRulePreview
          rule={create(GrantSchema, {
            permission: {
              case: "http",
              value: {
                hosts: ["one.test.example", "two.test.example", "three.test.example"],
                methods: ["GET"],
                paths: ["/v1/**"],
              },
            },
          })}
          egressResolution="resolution unavailable for this version"
        />
        <PolicyRulePreview
          rule={create(GrantSchema, {
            permission: {
              case: "github",
              value: {
                repository: {
                  repository: "test-owner/test-repo",
                  pullRequests: { read: true },
                },
              },
            },
          })}
        />
        <PolicyRulePreview
          rule={create(GrantSchema, {
            permission: {
              case: "postgres",
              value: {
                credentialRef: { uid: "uid-db-reader" },
                endpoint: { host: "db.test.example", port: 5432, username: "reader", databases: ["app"] },
              },
            },
          })}
          egressResolution="resolves for egress"
        />
      </MantineProvider>
    );
  });
  try {
    expect(container.textContent).toContain("Egress");
    expect(container.textContent).toContain("one.test.example, two.test.example, +1 more");
    expect(container.textContent).toContain("Scope shortened; expand the PolicySet for all configured fields.");
    expect(container.textContent).toContain("resolution unavailable for this version");
    expect(container.textContent).toContain("API https://api.github.com");
    expect(container.textContent).toContain("resolves for egress");
    const preview = container.querySelector('[data-policy-rule-preview="http"]');
    const summary = preview?.children[0];
    expect(summary?.children[0]?.textContent).toBe("Egress");
    expect(summary?.children[1]?.textContent).toContain("Hosts one.test.example");
    expect(container.querySelector("button")).toBeNull();
  } finally {
    await unmount(container, root);
  }
});

it("preserves credential metadata and safe target labels for egress rules", async () => {
  const { container, root } = await mountRules(
    [
      create(GrantSchema, {
        permission: {
          case: "http",
          value: { hosts: ["api.test.example"], credentialRef: { uid: "uid-test-api-token" } },
        },
      }),
    ],
    new Map([
      [
        "uid-test-api-token",
        create(CredentialSchema, {
          uid: "uid-test-api-token",
          name: "test-api-token",
          description: "Test-only API credential metadata.",
          targets: [{ method: Target_Method.SCHEME_TOKEN, header: "Authorization", scheme: "Bearer" }],
        }),
      ],
    ])
  );
  try {
    expect(container.textContent).toContain("test-api-token: Test-only API credential metadata.");
    expect(container.textContent).toContain("scheme token · Authorization · Bearer");
  } finally {
    await unmount(container, root);
  }
});

it("renders PostgreSQL fields without duplicating backend validation", async () => {
  const privatePlaceholder = "do-not-render-postgres-placeholder";
  const credential = create(CredentialSchema, {
    uid: "uid-test-postgres-login",
    name: "test-postgres-login",
    description: "Login for the test application database.",
    placeholder: privatePlaceholder,
    targets: [{ method: Target_Method.POSTGRES_PASSWORD }],
  });
  const { container, root } = await mountRules(
    [
      create(GrantSchema, {
        permission: {
          case: "postgres",
          value: {
            credentialRef: { uid: "uid-test-postgres-login" },
            endpoint: {
              host: "db.internal.test.example",
              port: 5432,
              username: "app_reader",
              databases: ["app", "metrics"],
              clusterInternal: true,
            },
          },
        },
      }),
      create(GrantSchema, {
        permission: {
          case: "postgres",
          value: {
            credentialRef: { uid: "uid-test-postgres-login" },
            endpoint: {
              host: "db.internal.test.example",
              port: 5432,
              username: " ",
              databases: ["\t"],
            },
          },
        },
      }),
      create(GrantSchema, {
        permission: { case: "postgres", value: { credentialRef: { uid: "uid-test-postgres-login" } } },
      }),
      create(GrantSchema, {
        permission: {
          case: "postgres",
          value: {
            credentialRef: { uid: "uid-test-postgres-login" },
            endpoint: { host: "db.internal.test.example", port: 5432, databases: ["app"] },
          },
        },
      }),
      create(GrantSchema, {
        permission: {
          case: "postgres",
          value: {
            endpoint: {
              host: "db.internal.test.example",
              port: 5432,
              username: "app_reader",
              databases: ["app"],
            },
          },
        },
      }),
      create(GrantSchema, {
        permission: {
          case: "postgres",
          value: {
            credentialRef: { uid: "uid-test-postgres-login" },
            endpoint: { host: "db.internal.test.example", port: 0, username: "x".repeat(64), databases: [] },
          },
        },
      }),
    ],
    new Map([["uid-test-postgres-login", credential]])
  );
  try {
    const postgresRules = container.querySelectorAll('[data-policy-rule="postgres"]');
    const postgresRule = postgresRules[0];
    expect(postgresRule?.textContent).toContain("PostgreSQL host");
    expect(postgresRule?.textContent).toContain("db.internal.test.example");
    expect(postgresRule?.textContent).toContain("5432");
    expect(postgresRule?.textContent).toContain("Login role");
    expect(postgresRule?.textContent).toContain("app_reader");
    expect(postgresRule?.textContent).toContain("app, metrics");
    expect(postgresRule?.textContent).toContain("Private-address refusal is lifted for this host");
    expect(postgresRule?.textContent).toContain("test-postgres-login: Login for the test application database.");
    expect(postgresRule?.textContent).toContain("postgres password");
    expect(container.textContent).not.toContain(privatePlaceholder);

    expect(postgresRules[1]?.querySelector(".ui-code-block")).toBeNull();
    expect(postgresRules[1]?.textContent).toContain('" "');
    expect(postgresRules[1]?.textContent).toContain('"\\t"');
    expect(postgresRules[1]?.textContent).toContain("Private-address refusal remains in force.");

    expect(postgresRules[3]?.textContent).toContain('""');
    expect(postgresRules[4]?.textContent).toContain("Credential reference");
    expect(postgresRules[4]?.textContent).toContain("none");
    expect(postgresRules[5]?.textContent).toContain("x".repeat(64));
    expect(postgresRules[5]?.textContent).toContain("Port");
    expect(postgresRules[5]?.textContent).toContain("0");
    const fallbacks = container.querySelectorAll('[data-policy-rule="postgres"] .ui-code-block');
    expect(fallbacks).toHaveLength(1);
    expect(container.textContent).toContain("Unsupported rule type or schema. JSON configuration fallback:");
  } finally {
    await unmount(container, root);
  }
});
