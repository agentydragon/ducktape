import type { components } from "./schema";

type Schema = components["schemas"];

export function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function responseError(body: unknown, statusText: string): string {
  const detail = body && typeof body === "object" && "detail" in body ? body.detail : body;
  if (detail && typeof detail === "object" && !Array.isArray(detail)) {
    const fields = detail as Record<string, unknown>;
    const message = [fields.error_code, fields.display_message || fields.error_message, fields.request_id]
      .filter((value): value is string => typeof value === "string" && Boolean(value))
      .join(" · ");
    if (message) return message;
  }
  if (typeof detail === "string" && detail) return detail;
  return detail ? JSON.stringify(detail) : statusText;
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch(path, init);
  if (response.status === 401) {
    window.location.assign("/auth/login");
    throw new Error("Your Plaid Link session expired. Redirecting to sign in.");
  }
  const body: unknown = response.headers.get("content-type")?.includes("application/json")
    ? await response.json()
    : await response.text();
  if (!response.ok) throw new Error(responseError(body, response.statusText));
  return body as T;
}

export function get<T>(path: string, signal?: AbortSignal): Promise<T> {
  return request<T>(path, { signal });
}

export function post<T>(path: string, body?: object): Promise<T> {
  return request<T>(path, {
    method: "POST",
    headers: body ? { "Content-Type": "application/json" } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
}

export function linkPath(itemId: string): string {
  return `/api/links/${encodeURIComponent(itemId)}`;
}

export function accountPath(itemId: string, accountId: string): string {
  return `${linkPath(itemId)}/accounts/${encodeURIComponent(accountId)}`;
}

export type PendingLink =
  | (Omit<Schema["ExchangePublicTokenRequest"], "public_token"> & { mode: "new"; link_token: string })
  | { mode: "update"; item_id: string; products: string[]; link_token: string };

interface PlaidMetadata {
  institution?: { institution_id?: string; name?: string } | null;
}

interface PlaidError {
  display_message?: string | null;
  error_message?: string;
}

interface PlaidHandler {
  open: () => void;
}

declare global {
  interface Window {
    Plaid?: {
      create: (options: {
        token: string;
        receivedRedirectUri?: string;
        onSuccess: (token: string, metadata: PlaidMetadata) => void;
        onExit: (error: PlaidError | null) => void;
      }) => PlaidHandler;
    };
  }
}

const pendingKey = "plaid-link-pending";

export function pendingRedirect(): PendingLink | null {
  if (!new URLSearchParams(window.location.search).has("oauth_state_id")) return null;
  const pending = sessionStorage.getItem(pendingKey);
  return pending ? (JSON.parse(pending) as PendingLink) : null;
}

export function clearPendingLink(): void {
  sessionStorage.removeItem(pendingKey);
}

export function openPlaid(
  pending: PendingLink,
  onSuccess: (token: string, metadata: PlaidMetadata) => void,
  onExit: (error: PlaidError | null) => void,
  receivedRedirectUri?: string
): void {
  if (!window.Plaid) throw new Error("Plaid Link could not load. Reload this page and try again.");
  sessionStorage.setItem(pendingKey, JSON.stringify(pending));
  window.Plaid.create({ token: pending.link_token, receivedRedirectUri, onSuccess, onExit }).open();
}

export async function finishPlaid(pending: PendingLink, token: string, metadata: PlaidMetadata): Promise<string> {
  if (pending.mode === "update") {
    const request = { products: pending.products, sync: true } satisfies Schema["CompleteLinkUpdateRequest"];
    await post<Schema["LinkSummary"]>(`${linkPath(pending.item_id)}/complete-update`, request);
    return metadata.institution?.name ? `Updated ${metadata.institution.name}.` : "Link updated and synced.";
  }
  const request: Schema["ExchangePublicTokenRequest"] = {
    public_token: token,
    products: pending.products,
    transaction_days_requested: pending.transaction_days_requested,
    label: pending.label,
    institution_id: metadata.institution?.institution_id ?? pending.institution_id,
    institution_name: metadata.institution?.name ?? pending.institution_name,
  };
  await post<Schema["LinkSummary"]>("/api/exchange-public-token", request);
  return "Link connected and synced.";
}
