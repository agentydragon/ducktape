import type { Middleware } from "openapi-fetch";

import type { UpdateAgentAccessProfileRequest } from "../schema";
import { SAMPLE_CATALOG, SAMPLE_DEPLOYMENT } from "./sample_data";

// One catalog per scene so a refresh sees edits made through the same client.
export function createHarnessApi(): Middleware {
  const catalog = structuredClone(SAMPLE_CATALOG);
  return {
    async onRequest({ request, schemaPath, params }) {
      switch (`${request.method} ${schemaPath}`) {
        case "GET /api/agent-enrollment/agents":
          return Response.json(catalog);
        case "PUT /api/agent-enrollment/agents/{agent_id}/access-profile": {
          const agent = catalog.agents.find((item) => item.agent_id === params.path?.agent_id);
          if (!agent) return Response.json({ detail: "Agent not found" }, { status: 404 });
          if (agent.credential_kind === "static") {
            return Response.json({ detail: "Retired static Agent access profiles are immutable" }, { status: 409 });
          }
          const body = (await request.json()) as UpdateAgentAccessProfileRequest;
          agent.access_profile_id = body.access_profile_id;
          return Response.json(agent);
        }
        case "GET /api/config":
          return Response.json({ launch_routine_url: null, haku_ui_url: "https://haku-ui.test" });
        case "GET /api/deployment":
          return Response.json(SAMPLE_DEPLOYMENT);
        case "GET /auth/me":
          return Response.json({ username: "agentydragon", expires_at: "2126-07-20T21:00:00Z" });
        default:
          throw new Error(`Unmatched screenshot API request: ${request.method} ${request.url}`);
      }
    },
  };
}
