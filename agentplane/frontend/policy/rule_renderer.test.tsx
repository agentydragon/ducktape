// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { MantineProvider, Stack } from "@mantine/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";

import { StoragePoolSchema } from "../../controlplane/environments/api/environment_service_pb";
import { CredentialSchema, Target_Method, type Credential } from "../../egress/api/egress_rules_pb";
import {
  GrantSchema,
  GitPushRule_Operation,
  EnvironmentAccess_Operation,
  SessionAccess_Operation,
  VolumeAccess_Operation,
  type Grant,
} from "../../policy/api/policy_types_pb";
import * as EnvironmentsClientModule from "../environments/client";
import { PolicyRulePreview, PolicyRuleRenderer } from "./rule_renderer";

vi.mock("../environments/client", async (importOriginal) => ({
  ...(await importOriginal<typeof EnvironmentsClientModule>()),
  listStoragePools: vi.fn(),
}));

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

it("names the pools in the Volume rule preview and Grant card", async () => {
  const uid = "18a3ce80-7aa0-4538-9f78-7c1f4de972e8";
  const missing = "18a3ce80-7aa0-4538-9f78-7c1f4de972e9";
  vi.mocked(EnvironmentsClientModule.listStoragePools).mockResolvedValueOnce([
    create(StoragePoolSchema, { uid, name: "test-ssd" }),
  ]);
  const rule = create(GrantSchema, {
    permission: { case: "volume", value: { operations: [VolumeAccess_Operation.CREATE], poolUids: [uid, missing] } },
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  try {
    await act(async () => {
      root.render(
        <MantineProvider>
          <QueryClientProvider client={queryClient}>
            <PolicyRulePreview rule={rule} />
            <PolicyRuleRenderer rule={rule} credentials={null} />
          </QueryClientProvider>
        </MantineProvider>
      );
    });
    await vi.waitFor(() => {
      for (const selector of ['[data-policy-rule-preview="volume"]', '[data-policy-rule="volume"]']) {
        const text = container.querySelector(selector)?.textContent;
        expect(text).toContain("test-ssd");
        expect(text).not.toContain(uid);
        expect(text).toContain("Unknown pool · " + missing);
      }
    });
    expect(EnvironmentsClientModule.listStoragePools).toHaveBeenCalledTimes(1);
  } finally {
    await unmount(container, root);
    queryClient.clear();
    vi.mocked(EnvironmentsClientModule.listStoragePools).mockReset();
  }
});

it("shows an egress rule's hosts, methods and paths and leaves its defaults unsaid", async () => {
  const { container, root } = await mountRules([
    create(GrantSchema, {
      permission: { case: "http", value: { hosts: ["api.test.example"], methods: ["GET"], paths: ["/v1/**"] } },
    }),
    create(GrantSchema, { permission: { case: "http", value: { hosts: ["any.test.example"] } } }),
  ]);
  try {
    const [scoped, open] = container.querySelectorAll('[data-policy-rule="http"]');
    expect(scoped?.textContent).toBe("api.test.exampleGET/v1/**");
    expect(open?.textContent).toBe("any.test.exampleANY");
    expect(container.querySelector(".ui-code-block")).toBeNull();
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
          actions: { test_group: { names: ["read", "write"] } },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "autoApprove",
        value: {
          evaluator: { case: "exactActions", value: {} },
          executionProfileId: "action_service",
          actions: { test_group: { names: ["profiled_write"] } },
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
          actions: { test_group: { names: ["write_value"] } },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "autoApprove",
        value: {
          evaluator: { case: "githubRepository", value: { owner: "test-owner", repository: "test-repo" } },
          actions: { test_github: { names: ["search"] } },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "autoApprove",
        value: {
          evaluator: { case: "githubPublicRepository", value: {} },
          actions: { test_github: { names: ["search"] } },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "autoApprove",
        value: {
          evaluator: {
            case: "homeAssistantEntityControl",
            value: { entities: { "light.test_room": { services: ["turn_on", "turn_off"] } } },
          },
          actions: { test_home: { names: ["call_service"] } },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "session",
        value: {
          operations: [SessionAccess_Operation.SEND_INBOX_MESSAGE],
          targetIdentity: { uid: "22222222-0000-4000-8000-000000000002" },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "environment",
        value: {
          operations: [EnvironmentAccess_Operation.RESUME, EnvironmentAccess_Operation.BIND_SESSION],
          environments: [
            { environment: { uid: "44444444-0000-4000-8000-000000000002" } },
            { environment: {} },
            { boundIdentity: { self: true } },
            { boundIdentity: { uid: "10000000-0000-4000-8000-000000000001" } },
          ],
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "session",
        value: {
          operations: [SessionAccess_Operation.READ],
          targetIdentity: { uid: "11111111-0000-4000-8000-000000000001" },
        },
      },
    }),
    create(GrantSchema, {
      permission: {
        case: "session",
        value: { operations: [SessionAccess_Operation.CREATE], targetIdentity: { self: true } },
      },
    }),
    create(GrantSchema, { permission: { case: "readStoragePoolInventory", value: {} } }),
    create(GrantSchema, {
      permission: { case: "llmRoute", value: { names: ["test-provider/test-shape/test-route"] } },
    }),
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
    for (const text of [
      "test_group read, write",
      "execution profile action_service",
      'required: ["value"]',
      'value const: "test-value"',
      "in test-owner/test-repo",
      "in public repositories",
      "light.test_room: turn_on, turn_off",
      "test_home call_service",
      "Message Sessions of 22222222",
      "Resume 44444444 or an Environment with no UID pin or Environments bound to its own Identity or Environments bound to 10000000 and bind its Sessions to 44444444",
      "Read Sessions of 11111111",
      "Create Sessions for its own Identity",
      "Read the storage pool inventory",
      "test-provider/test-shape/test-route",
      "https://git.test.example/test-owner/test-repo.git",
      "push refs/heads/test-* CREATE, DELETE",
      "pull requests read, create on test-*, edit own and close own",
      "stacks append on refs/heads/member-*",
      "own means authored by 123456789",
    ]) {
      expect(container.textContent).toContain(text);
    }
    expect(container.textContent).not.toContain("https://api.github.com");
    expect(container.querySelectorAll('[data-policy-rule="autoApprove"]')).toHaveLength(6);
    expect(container.querySelectorAll("button")).toHaveLength(0);
  } finally {
    await unmount(container, root);
  }
});

it("shows the first names of a long Action list and opens the rest on request", async () => {
  const names = Array.from({ length: 12 }, (_, index) => `test_action_${String(index).padStart(2, "0")}`);
  const { container, root } = await mountRules([
    create(GrantSchema, {
      permission: {
        case: "autoApprove",
        value: { evaluator: { case: "exactActions", value: {} }, actions: { test_group: { names } } },
      },
    }),
  ]);
  try {
    expect(container.textContent).toContain("test_action_05");
    expect(container.textContent).not.toContain("test_action_06");
    const more = container.querySelector("button");
    expect(more?.textContent).toBe("+6 more");
    await act(async () => more?.click());
    expect(container.textContent).toContain("test_action_11");
  } finally {
    await unmount(container, root);
  }
});

it("shows unsupported rule schemas as an explicit JSON fallback", async () => {
  const { container, root } = await mountRules([create(GrantSchema)]);
  try {
    expect(container.textContent).toContain("Unsupported rule type or schema:");
    expect(container.querySelector(".ui-code-block")).not.toBeNull();
  } finally {
    await unmount(container, root);
  }
});

it("uses JSON fallback for missing and unsupported Action policy schemas", async () => {
  const { container, root } = await mountRules([
    create(GrantSchema, { permission: { case: "autoApprove", value: {} } }),
    create(GrantSchema, {
      permission: { case: "autoApprove", value: { actions: { test_group: { names: ["inspect"] } } } },
    }),
  ]);
  try {
    expect(container.querySelectorAll(".ui-code-block")).toHaveLength(2);
    expect(container.querySelectorAll("button")).toHaveLength(0);
    expect(container.textContent).toContain("Unsupported rule type or schema:");
  } finally {
    await unmount(container, root);
  }
});

it("summarizes common argument schema constraints and names the keywords it leaves to Raw", async () => {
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
          actions: { test_jobs: { names: ["rerun_failed_jobs"] } },
        },
      },
    }),
  ]);
  try {
    const lines = Array.from(container.querySelectorAll(".policy-rule-schema > *"), (line) => line.textContent);
    expect(lines).toEqual([
      'type: "object" · required: ["job_id"] · also additionalProperties',
      'job_id type: "string" · const: "test-job-123" · also description',
      'retry_count type: "integer" · minimum: 1',
    ]);
    expect(container.querySelector(".ui-code-block")).toBeNull();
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
    expect(summary?.children[1]?.textContent).toBe(
      "Hosts one.test.example, two.test.example, +1 more; methods GET; paths /v1/**"
    );
    expect(container.querySelector("button")).toBeNull();
  } finally {
    await unmount(container, root);
  }
});

it("names an egress rule's credential and keeps its description and targets for hover", async () => {
  const { container, root } = await mountRules(
    [
      create(GrantSchema, {
        permission: {
          case: "http",
          value: { hosts: ["api.test.example"], credentialRef: { uid: "uid-test-api-token" } },
        },
      }),
      create(GrantSchema, {
        permission: {
          case: "http",
          value: {
            hosts: ["kube.test.example"],
            credentialRef: { uid: "uid-test-kube-account" },
            clusterInternal: true,
          },
        },
      }),
      create(GrantSchema, {
        permission: {
          case: "http",
          value: { hosts: ["gone.test.example"], credentialRef: { uid: "99999999-0000-4000-8000-000000000009" } },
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
      [
        "uid-test-kube-account",
        create(CredentialSchema, {
          uid: "uid-test-kube-account",
          name: "test-kube-account",
          description: "Test-only Kubernetes account.",
          kubernetesServiceAccount: { namespace: "test-namespace", name: "test-account" },
        }),
      ],
    ])
  );
  try {
    const [token, account, missing] = container.querySelectorAll<HTMLElement>(".policy-rule-credential");
    expect(token?.textContent).toBe("test-api-token");
    expect(account?.textContent).toBe("test-kube-accountas test-namespace/test-account");
    expect(missing?.textContent).toBe("99999999");
    expect(container.textContent).not.toContain("Test-only API credential metadata.");
    expect(container.textContent).toContain("Private addresses allowed; loopback and link-local stay refused");
    await act(async () => token?.focus());
    expect(document.body.textContent).toContain("Test-only API credential metadata.");
    expect(document.body.textContent).toContain("Authorization: Bearer ‹credential›");
    await act(async () => missing?.focus());
    expect(document.body.textContent).toContain("No egress credential has UID 99999999-0000-4000-8000-000000000009.");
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
    expect(postgresRules[0]?.textContent).toBe(
      "db.internal.test.example:5432PostgreSQLrole app_readerdatabases app, metricstest-postgres-loginPrivate addresses allowed; loopback and link-local stay refused"
    );
    expect(container.textContent).not.toContain(privatePlaceholder);
    expect(postgresRules[1]?.textContent).toContain('role " "');
    expect(postgresRules[1]?.textContent).toContain('databases "\\t"');
    expect(postgresRules[1]?.textContent).not.toContain("Private addresses");
    expect(postgresRules[2]?.querySelector(".ui-code-block")).not.toBeNull();
    expect(postgresRules[3]?.textContent).toContain('role ""');
    expect(postgresRules[4]?.querySelector(".policy-rule-credential")).toBeNull();
    expect(postgresRules[5]?.textContent).toContain("db.internal.test.example:0");
    expect(postgresRules[5]?.textContent).toContain("x".repeat(64));
    expect(container.querySelectorAll('[data-policy-rule="postgres"] .ui-code-block')).toHaveLength(1);
  } finally {
    await unmount(container, root);
  }
});
