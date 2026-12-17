import type { AgentListResponse, AgentView, DeploymentInfo } from "../schema";

// Stable deployment metadata for the screenshot harness settings scene.

export const SAMPLE_DEPLOYMENT: DeploymentInfo = {
  server: {
    image_tag: "devel-20260713014452-83da566",
    source_commit: "83da566",
    source_commit_url: "https://github.com/agentydragon/ducktape/commit/83da566",
  },
  frontend: {
    image_tag: "devel-20260713015518-bfad4bf",
    source_commit: "bfad4bf",
    source_commit_url: "https://github.com/agentydragon/ducktape/commit/bfad4bf",
  },
};

export const DESKTOP_AGENT: AgentView = {
  agent_id: "40000000-0000-4000-8000-000000000004",
  display_name: "Claude Desktop",
  status: "active",
  credential_kind: "oauth",
  credential_status: "active",
  created_at: "2026-07-18T12:00:00Z",
  activated_at: "2026-07-18T12:05:00Z",
  last_seen_at: "2026-07-20T19:30:00Z",
  access_profile_id: "haku_v1",
};

export const SAMPLE_CATALOG: AgentListResponse = {
  access_profiles: ["manual_review", "haku_v1"],
  agents: [
    {
      agent_id: "30000000-0000-4000-8000-000000000003",
      display_name: "Public Coder",
      status: "active",
      credential_kind: "static",
      credential_status: "active",
      created_at: "2026-07-18T12:00:00Z",
      activated_at: "2026-07-18T12:00:00Z",
      last_seen_at: "2026-07-20T19:30:00Z",
      access_profile_id: "manual_review",
    },
    DESKTOP_AGENT,
    {
      agent_id: "50000000-0000-4000-8000-000000000005",
      display_name: "Codex",
      status: "active",
      credential_kind: "static",
      credential_status: "active",
      created_at: "2026-07-19T12:00:00Z",
      activated_at: "2026-07-19T12:00:00Z",
      last_seen_at: "2026-07-20T19:34:00Z",
      access_profile_id: "manual_review",
    },
  ],
};
