// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from "vitest";

import { getFrontendConfig, getSandboxForm, listModels, listSandboxPresets } from "./client";
import { Harness } from "../../../proto/session_pb";
import { create } from "@bufbuild/protobuf";
import { WireType } from "@bufbuild/protobuf/wire";
import { AppService } from "../../app_service_pb";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("reads AppService replies with unknown binary fields", async () => {
  const methods = AppService.method;
  const fetch = vi.fn(
    rpcFetch([
      rpcRoute("app", methods.listModels, () => {
        const catalog = create(methods.listModels.output, {
          grouping: { groups: [{ id: "local", displayName: "Local", models: ["model-a"] }] },
          models: [{ model: "model-a", displayName: "Model A", reasoningEfforts: ["low", "high"] }],
          harnesses: [
            { harness: Harness.CODEX, models: ["model-a"] },
            { harness: Harness.CLAUDE, models: [] },
          ],
        });
        const extra = { no: 100, wireType: WireType.Varint, data: new Uint8Array([42]) };
        catalog.$unknown = [extra];
        catalog.models[0]!.$unknown = [extra];
        return catalog;
      }),
      rpcRoute("app", methods.getFrontendConfig, () =>
        create(methods.getFrontendConfig.output, {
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
        })
      ),
      rpcRoute("app", methods.getSandboxForm, () =>
        create(methods.getSandboxForm.output, {
          policySets: ["alpha", "zeta"],
          newSandboxDefaults: { wakeOnSend: true, idleSuspendAfter: { seconds: 900n } },
        })
      ),
      rpcRoute("app", methods.listSandboxPresets, () =>
        create(methods.listSandboxPresets.output, {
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
              harness: Harness.CODEX,
              model: "model-a",
              cwd: "/workspace",
              reasoningEffort: "medium",
              instructions: "",
              setupScript: "echo ready",
            },
          },
        })
      ),
    ])
  );
  vi.stubGlobal("fetch", fetch);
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
  expect(
    fetch.mock.calls.map(([input]) => {
      const url = new URL(input instanceof Request ? input.url : String(input), "http://test");
      return url.pathname + url.search;
    })
  ).toEqual([
    "/upstream/app/agentplane.app.AppService/ListModels",
    "/upstream/app/agentplane.app.AppService/GetFrontendConfig",
    "/upstream/app/agentplane.app.AppService/ListSandboxPresets",
    "/upstream/app/agentplane.app.AppService/GetSandboxForm",
  ]);
});

it("maps unset message fields to absent optional links", async () => {
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("app", AppService.method.getFrontendConfig, () =>
        create(AppService.method.getFrontendConfig.output, { frontendConfig: {} })
      ),
    ])
  );
  const config = await getFrontendConfig();
  expect(config.traceSearch).toBeUndefined();
  expect(config.langfuseSearch).toBeUndefined();
});

it.each([
  {
    label: "models",
    read: listModels,
    route: rpcRoute("app", AppService.method.listModels, () =>
      create(AppService.method.listModels.output, { harnesses: [{ harness: Harness.UNSPECIFIED }] })
    ),
  },
  {
    label: "preset ThreadPresets",
    read: listSandboxPresets,
    route: rpcRoute("app", AppService.method.listSandboxPresets, () =>
      create(AppService.method.listSandboxPresets.output, {
        presets: [{ name: "no-harness", threadPreset: "empty" }],
        threadPresets: { empty: {} },
      })
    ),
  },
])("rejects $label that name no known harness", async ({ read, route }) => {
  vi.stubGlobal("fetch", rpcFetch([route]));
  await expect(read()).rejects.toThrow("unknown harness");
});

it("rejects a preset naming a ThreadPreset the response lacks", async () => {
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute("app", AppService.method.listSandboxPresets, () =>
        create(AppService.method.listSandboxPresets.output, { presets: [{ name: "orphan", threadPreset: "missing" }] })
      ),
    ])
  );
  await expect(listSandboxPresets()).rejects.toThrow("unknown ThreadPreset");
});
