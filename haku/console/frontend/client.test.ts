// @vitest-environment happy-dom
import { beforeEach, expect, it } from "vitest";

import { api, listAgents, updateAgentAccessProfile } from "./client";
import { createHarnessApi } from "./harness/mock_api";
import { DESKTOP_AGENT, SAMPLE_CATALOG } from "./harness/sample_data";

beforeEach(() => {
  const harness = createHarnessApi();
  api.use(harness);
  return () => api.eject(harness);
});

it("updates the OAuth agent and keeps the edit on the next catalog refresh", async () => {
  expect(await listAgents()).toEqual(SAMPLE_CATALOG);
  const updated = await updateAgentAccessProfile(DESKTOP_AGENT.agent_id, "manual_review");
  expect(updated).toEqual({ ...DESKTOP_AGENT, access_profile_id: "manual_review" });
  expect((await listAgents()).agents).toEqual(
    SAMPLE_CATALOG.agents.map((item) => (item.agent_id === updated.agent_id ? updated : item))
  );
});

it("rejects a profile edit for a deployment-managed agent without changing the catalog", async () => {
  const agent = SAMPLE_CATALOG.agents.find((item) => item.credential_kind === "static")!;
  await expect(updateAgentAccessProfile(agent.agent_id, "haku_v1")).rejects.toThrow("immutable");
  expect(await listAgents()).toEqual(SAMPLE_CATALOG);
});
