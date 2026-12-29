import { expect, it } from "vitest";

import type { LangfuseSearch } from "../../app/public_config_pb";
import { langfuseEnvironmentTraceUrl, langfuseSessionTraceUrl } from "./langfuse_search";
import { LANGFUSE_SEARCH_SETTINGS } from "./langfuse_search_fixture";

const settings: LangfuseSearch = {
  ...LANGFUSE_SEARCH_SETTINGS,
  baseUrl: "https://langfuse.example.test/observability/",
  projectId: "langfuse-litellm-project",
};

it("builds Langfuse's metadata-filter URL for the Environment's bound Identity incarnation", () => {
  const url = new URL(
    langfuseEnvironmentTraceUrl(settings, {
      name: "ready-environment-identity",
      uid: "00000000-0000-4000-8000-000000000001",
    })!
  );
  expect(url.origin).toBe("https://langfuse.example.test");
  expect(url.pathname).toBe("/observability/project/langfuse-litellm-project/traces");
  expect(url.searchParams.get("dateRange")).toBe("1d");
  expect(url.searchParams.get("filter")).toBe(
    "metadata;stringObject;attributes.litellm.metadata.spend_logs_metadata.agentplane.identity;=;ready-environment-identity," +
      "metadata;stringObject;attributes.litellm.metadata.spend_logs_metadata.agentplane.identity_uid;=;00000000-0000-4000-8000-000000000001"
  );
});

it("escapes configured filter keys and metadata values before the outer URL encoding", () => {
  const adversarial: LangfuseSearch = {
    ...settings,
    projectId: "project;one,west",
    environmentIdentityMetadataKey: "metadata.agentplane;untrusted,identity",
  };
  const url = new URL(
    langfuseEnvironmentTraceUrl(adversarial, {
      name: "identity west;qa,blue%",
      uid: 'identity "quoted"',
    })!
  );
  expect(url.pathname).toBe("/observability/project/project%3Bone%2Cwest/traces");
  expect(url.searchParams.get("dateRange")).toBe("1d");
  expect(url.searchParams.get("filter")).toBe(
    "metadata;stringObject;metadata.agentplane%3Buntrusted%2Cidentity;=;identity%20west%3Bqa%2Cblue%25," +
      "metadata;stringObject;attributes.litellm.metadata.spend_logs_metadata.agentplane.identity_uid;=;identity%20%22quoted%22"
  );
});

it("uses the Langfuse origin when the configured base URL has no path", () => {
  const url = new URL(
    langfuseEnvironmentTraceUrl(
      { ...settings, baseUrl: "https://langfuse.example.test" },
      {
        name: "ready-environment-identity",
        uid: "00000000-0000-4000-8000-000000000001",
      }
    )!
  );
  expect(url.pathname).toBe("/project/langfuse-litellm-project/traces");
});

it("does not build an Environment filter when Identity metadata keys are absent", () => {
  expect(
    langfuseEnvironmentTraceUrl(
      { ...settings, environmentIdentityMetadataKey: "", environmentIdentityUidMetadataKey: "" },
      { name: "ready-environment-identity", uid: "00000000-0000-4000-8000-000000000001" }
    )
  ).toBeNull();
});

it("does not build an Environment filter with only one Identity metadata key", () => {
  expect(
    langfuseEnvironmentTraceUrl(
      { ...settings, environmentIdentityUidMetadataKey: "" },
      { name: "ready-environment-identity", uid: "00000000-0000-4000-8000-000000000001" }
    )
  ).toBeNull();
});

it("scopes central sampling traces to the public Session independently of its execution Environment", () => {
  const url = new URL(
    langfuseSessionTraceUrl({ ...settings, sessionMetadataKey: "attributes.agentplane.session_id" }, "central-session")
  );
  expect(url.searchParams.get("filter")).toBe(
    "metadata;stringObject;attributes.agentplane.session_id;=;central-session"
  );
});

it("uses the metadata attribute promoted from trusted ingress attribution by default", () => {
  const url = new URL(langfuseSessionTraceUrl(settings, "central-session"));
  expect(url.searchParams.get("filter")).toBe(
    "metadata;stringObject;attributes.litellm.metadata.spend_logs_metadata.agentplane.session_id;=;central-session"
  );
});
