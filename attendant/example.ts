import type { Install, SessionCheck } from "./provider";

// This fictional site emits "sessionchange" on account and verification dialog changes.
interface Client extends EventTarget {
  apiBase: string;
  verificationRequired: boolean;
  fetch(request: Request): Promise<Response>;
}

declare const application: { getClient(signal: AbortSignal): Promise<Client> };

async function readSession(client: Client, signal: AbortSignal): Promise<SessionCheck> {
  if (client.verificationRequired) return { state: "challenge_required" };
  const response = await client.fetch(new Request(new URL("/me", client.apiBase), { signal, credentials: "include" }));
  if (response.status === 401) return { state: "sign_in_needed" };
  if (response.status >= 500) return { state: "upstream_unavailable" };
  if (!response.ok) throw new Error("Unexpected profile response");
  const profile: unknown = await response.json();
  if (!profile || typeof profile !== "object" || !("id" in profile) || typeof profile.id !== "string" || !profile.id)
    throw new Error("Missing account ID");
  return { state: "ready", accountId: profile.id };
}

const install: Install = async ({ signal }) => {
  const client = await application.getClient(signal);

  return {
    async *observeSession() {
      while (!signal.aborted) {
        // Subscribe before reading. A change during a read invalidates its result.
        const changed = new AbortController();
        const current = AbortSignal.any([signal, changed.signal]);
        client.addEventListener("sessionchange", () => changed.abort(), { signal: current });
        try {
          const state = await readSession(client, current);
          if (!current.aborted) yield state;
          if (!current.aborted) {
            await new Promise<void>((resolve) => current.addEventListener("abort", () => resolve(), { once: true }));
          }
        } catch (error) {
          if (!current.aborted) throw error;
        } finally {
          changed.abort();
        }
      }
    },
    async read(request) {
      if (new URL(request.url).pathname !== "/items") return new Response(null, { status: 403 });
      return client.fetch(request);
    },
    fetch(request) {
      return client.fetch(request);
    },
  };
};

export default install;
