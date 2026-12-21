// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from "vitest";

import { getFrontendConfig, getSandboxForm, listModels, listSandboxPresets } from "./client";
import { Harness } from "../../../proto/session_pb";
import { connectFetch } from "../testing/connect_fetch";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("decodes the generated AppService ProtoJSON responses", async () => {
  const paths: string[] = [];
  const fetch = vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(input instanceof Request ? input.url : String(input), "http://agentplane.test");
    const path = url.pathname;
    paths.push(path + url.search);
    if (path.endsWith("/ListModels")) {
      return Response.json({
        futureCatalogField: true,
        grouping: { groups: [{ id: "local", displayName: "Local", models: ["model-a"] }] },
        models: [{ futureModelField: 42, model: "model-a", displayName: "Model A", reasoningEfforts: ["low", "high"] }],
        harnesses: [
          { harness: "HARNESS_CODEX", models: ["model-a"] },
          { harness: "HARNESS_CLAUDE", models: [] },
        ],
      });
    }
    if (path.endsWith("/GetFrontendConfig")) {
      return Response.json({
        frontendConfig: {
          traceSearch: {
            grafanaBaseUrl: "https://grafana.example.test/",
            tempoDatasourceUid: "fixture-tempo",
            deploymentEnvironment: "fixture",
          },
          langfuseSearch: {
            baseUrl: "https://langfuse.example.test/",
            projectId: "fixture-project",
            sandboxIdentityMetadataKey: "identity",
            sandboxIdentityUidMetadataKey: "identity_uid",
          },
        },
      });
    }
    if (path.endsWith("/GetSandboxForm")) {
      return Response.json({
        policySets: ["alpha", "zeta"],
        newSandboxDefaults: { wakeOnSend: true, idleSuspendAfter: "900s" },
      });
    }
    return Response.json({
      presets: [
        {
          name: "work",
          title: "Work",
          template: "linux",
          policySets: ["baseline"],
          inboxTags: [],
          threadPreset: "default",
          bootstrap: "mkdir -p /workspace",
        },
      ],
      threadPresets: {
        default: {
          title: "Default",
          harness: "HARNESS_CODEX",
          model: "model-a",
          cwd: "/workspace",
          reasoningEffort: "medium",
          instructions: "",
          setupScript: "echo ready",
        },
      },
    });
  });
  vi.stubGlobal("fetch", connectFetch(fetch));

  const catalog = await listModels();
  expect(catalog.grouping?.groups[0]).toMatchObject({ id: "local", displayName: "Local", models: ["model-a"] });
  expect(
    catalog.models.map(({ model, displayName, reasoningEfforts }) => ({ model, displayName, reasoningEfforts }))
  ).toEqual([{ model: "model-a", displayName: "Model A", reasoningEfforts: ["low", "high"] }]);
  expect(catalog.harnesses.map(({ harness, models }) => [harness, models])).toEqual([
    [Harness.CODEX, ["model-a"]],
    [Harness.CLAUDE, []],
  ]);
  const config = await getFrontendConfig();
  expect(config.traceSearch?.grafanaBaseUrl).toBe("https://grafana.example.test/");
  // An unset explicit-presence field reads as its config.proto default.
  expect(config.langfuseSearch?.sessionMetadataKey).toBe(
    "attributes.litellm.metadata.spend_logs_metadata.agentplane.session_id"
  );
  expect(config.langfuseSearch?.sandboxIdentityMetadataKey).toBe("identity");
  expect(config.langfuseSearch?.sandboxIdentityUidMetadataKey).toBe("identity_uid");
  const { presets, threadPresets } = await listSandboxPresets();
  const thread = threadPresets[presets[0]?.threadPreset ?? ""];
  expect(thread?.harness).toBe(Harness.CODEX);
  expect(thread?.reasoningEffort).toBe("medium");
  const form = await getSandboxForm();
  expect(form.policySets).toEqual(["alpha", "zeta"]);
  expect(form.newSandboxDefaults.idleSuspendAfter?.seconds).toBe(900n);
  expect(paths).toEqual([
    "/upstream/app/agentplane.app.AppService/ListModels",
    "/upstream/app/agentplane.app.AppService/GetFrontendConfig",
    "/upstream/app/agentplane.app.AppService/ListSandboxPresets",
    "/upstream/app/agentplane.app.AppService/GetSandboxForm",
  ]);
});

it("maps unset ProtoJSON message fields to absent optional links", async () => {
  vi.stubGlobal("fetch", connectFetch(vi.fn(async () => Response.json({ frontendConfig: {} }))));
  const config = await getFrontendConfig();
  expect(config.traceSearch).toBeUndefined();
  expect(config.langfuseSearch).toBeUndefined();
});

it.each([
  { label: "models", read: listModels, wire: '{"harnesses":[{"harness":"HARNESS_UNSPECIFIED"}]}' },
  {
    label: "preset ThreadPresets",
    read: listSandboxPresets,
    wire: '{"presets":[{"name":"no-harness","threadPreset":"empty"}],"threadPresets":{"empty":{}}}',
  },
])("rejects $label that name no known harness", async ({ read, wire }) => {
  vi.stubGlobal("fetch", connectFetch(vi.fn(async () => new Response(wire))));
  await expect(read()).rejects.toThrow("unknown harness");
});

it("rejects a preset naming a ThreadPreset the response lacks", async () => {
  vi.stubGlobal(
    "fetch",
    connectFetch(vi.fn(async () => Response.json({ presets: [{ name: "orphan", threadPreset: "missing" }] })))
  );
  await expect(listSandboxPresets()).rejects.toThrow("unknown ThreadPreset");
});
