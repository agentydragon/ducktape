import { IDLE_SESSION } from "../../../sessions/testing/session_ids";
import { frontendConfigFlags } from "../../../testing/frontend_config_routes";
import { mountApp } from "../../../testing/visual_app";

type Screen =
  | "home"
  | "sessions"
  | "session"
  | "environments"
  | "environment"
  | "identities"
  | "identity"
  | "volumes"
  | "actions"
  | "action"
  | "threads"
  | "thread"
  | "system"
  | "mcp"
  | "consent";

const routes: Record<Screen, string> = {
  home: "/",
  sessions: "/sessions",
  session: "/sessions/" + IDLE_SESSION,
  environments: "/environments",
  environment: "/environments/ready-environment",
  identities: "/identities",
  identity: "/identities/referenced-identity",
  volumes: "/volumes",
  actions: "/actions",
  action: "/actions/70000000-0000-4000-8000-000000000002",
  threads: "/threads",
  thread: "/threads/demo",
  system: "/system",
  mcp: "/mcp-servers",
  consent: "/connection-enrollments/test-only-opaque-handle",
};

function mountScreen(screen: Screen): void {
  frontendConfigFlags.set("authoredThreads");
  mountApp(routes[screen]);
}

declare global {
  interface Window {
    titleAudit: { mountScreen: typeof mountScreen };
  }
}

window.titleAudit = { mountScreen };
