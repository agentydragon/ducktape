import type { Provider, SessionCheck } from "./provider";

// This fictional site exposes an authenticated client and emits "sessionchange"
// when its account changes or a verification dialog opens or closes.
declare const applicationClient: { fetch(request: Request): Promise<Response> };

export default {
  async checkSession({ fetch }): Promise<SessionCheck> {
    if (document.querySelector("dialog[open][data-verification]")) return { state: "challenge_required" };

    const response = await fetch("/api/me");
    if (response.status === 401) return { state: "sign_in_needed" };
    if (response.status >= 500) return { state: "upstream_unavailable" };
    if (!response.ok) throw new Error("Unexpected profile response");
    const profile: unknown = await response.json();
    if (!profile || typeof profile !== "object" || !("id" in profile) || typeof profile.id !== "string" || !profile.id)
      throw new Error("Missing account ID");
    return { state: "ready", accountId: profile.id };
  },

  fetch(request) {
    return applicationClient.fetch(request);
  },

  watch(requestCheck) {
    window.addEventListener("sessionchange", requestCheck);
    return () => window.removeEventListener("sessionchange", requestCheck);
  },
} satisfies Provider;
