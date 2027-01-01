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

// Test-only preview of the report's choices on the mounted page with its original data.
function previewTitle(screen: Screen): void {
  const slot = document.querySelector(".agentplane-topbar-title");
  if (!slot) throw new Error("Missing shell title slot");
  const collection = {
    session: ["Sessions", "#/sessions"],
    environment: ["Environments", "#/environments"],
    identity: ["Identities", "#/identities"],
    thread: ["Authored Threads", "#/threads"],
  } as const;
  if (screen === "session" || screen === "environment" || screen === "identity" || screen === "thread") {
    const bar = slot.querySelector(".agentplane-page-title-bar");
    const title = bar?.querySelector(".agentplane-page-title-text");
    if (!bar || !title) throw new Error("Missing existing detail header");
    slot.querySelector(".agentplane-page-title-parent")?.remove();
    const link = document.createElement("a");
    link.href = collection[screen][1];
    link.textContent = collection[screen][0];
    link.className = "agentplane-page-title-parent";
    link.style.color = "var(--mantine-color-dimmed)";
    link.style.whiteSpace = "nowrap";
    bar.prepend(link);
    return;
  }

  // Consent and System already use the approved title bar on devel.
  if ((screen === "system" || screen === "consent") && slot.querySelector(".agentplane-page-title-bar")) return;
  const heading = document.querySelector(
    screen === "system"
      ? ".agentplane-topbar-title h1"
      : screen === "consent"
        ? ".agentplane-shell-main-content h2"
        : ".agentplane-shell-main-content h1"
  );
  if (!heading?.textContent) throw new Error("Missing original page heading");
  const bar = document.createElement("div");
  bar.className = "agentplane-page-title-bar";
  if (screen === "action") {
    const returnControl = heading.parentElement?.querySelector("button");
    if (returnControl) bar.append(returnControl);
  }
  const name = document.createElement("span");
  name.className = "agentplane-page-title-name";
  name.setAttribute("role", "heading");
  name.setAttribute("aria-level", "1");
  name.textContent = heading.textContent;
  bar.append(name);
  heading.remove();
  slot.replaceChildren(bar);
}

declare global {
  interface Window {
    titleAudit: { mountScreen: typeof mountScreen; previewTitle: typeof previewTitle };
  }
}

window.titleAudit = { mountScreen, previewTitle };
