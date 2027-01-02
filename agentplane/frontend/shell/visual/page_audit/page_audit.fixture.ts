import { IDLE_SESSION } from "../../../sessions/testing/session_ids";
import { frontendConfigFlags } from "../../../testing/frontend_config_routes";
import { mountApp } from "../../../testing/visual_app";

type Screen = "session" | "thread" | "environment" | "identity";

const routes: Record<Screen, string> = {
  session: "/sessions/" + IDLE_SESSION,
  thread: "/threads/demo",
  environment: "/environments/ready-environment",
  identity: "/identities/referenced-identity",
};

function mountScreen(screen: Screen): void {
  frontendConfigFlags.set("authoredThreads");
  mountApp(routes[screen]);
}

// Show the proposed collection link with the mounted page's original record and header controls.
function previewTitle(screen: Screen): void {
  const bar = document.querySelector(".agentplane-topbar-title .agentplane-page-title-bar");
  if (!bar?.querySelector(".agentplane-page-title-text")) throw new Error("Missing existing detail header");
  const collection = {
    session: ["Sessions", "#/sessions"],
    thread: ["Authored Threads", "#/threads"],
    environment: ["Environments", "#/environments"],
    identity: ["Identities", "#/identities"],
  } as const;
  bar.querySelector(".agentplane-page-title-parent")?.remove();
  const link = document.createElement("a");
  link.href = collection[screen][1];
  link.textContent = collection[screen][0];
  link.className = "agentplane-page-title-parent";
  link.style.color = "var(--mantine-color-dimmed)";
  link.style.whiteSpace = "nowrap";
  // Place the collection before both the entity icon and name.
  bar.prepend(link);
}

declare global {
  interface Window {
    titleAudit: { mountScreen: typeof mountScreen; previewTitle: typeof previewTitle };
  }
}

window.titleAudit = { mountScreen, previewTitle };
