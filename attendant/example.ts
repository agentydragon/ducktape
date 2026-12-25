import type { CreateProvider, SessionCheck } from "./provider";

// Example of a site exposing its own authenticated API client.
declare const applicationClient: { fetch(request: Request): Promise<Response> };

export default ((signal) => ({
  async checkSession(): Promise<SessionCheck> {
    const response = await applicationClient.fetch(new Request(new URL("/api/me", location.href), { signal }));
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
})) satisfies CreateProvider;
