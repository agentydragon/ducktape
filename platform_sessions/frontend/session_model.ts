type JsonObject = Record<string, unknown>;

type Instruction = { text: string; command?: string };

export type Integration = {
  id: string;
  type: string;
  instructions: Instruction[];
  loginUrl: string | null;
  interactiveSignIn: boolean;
};

type SessionExport = { provider: string; session: JsonObject };

type Detail = { key: string; value: unknown; format?: "time" | "duration" };

export type SessionStatus = { state: string; message: string; help?: string; details: Detail[] };

export type ImportResult = { kind: "success" | "error" | "pending"; message: string };

export type ManualProbe = { message: string; outcome: string; completedAt?: string };

export const integrationRefreshIntervalMs: number = 30_000;

export function object(value: unknown): JsonObject {
  return value !== null && typeof value === "object" && !Array.isArray(value) ? (value as JsonObject) : {};
}

export function identifyExport(value: string): SessionExport | null {
  if (new TextEncoder().encode(value).length > 65536) return null;
  try {
    const payload: unknown = JSON.parse(value);
    if (!payload || typeof payload !== "object" || Array.isArray(payload)) return null;
    const candidate = payload as JsonObject;
    const session = candidate.session;
    if (
      Object.keys(candidate).length !== 2 ||
      typeof candidate.provider !== "string" ||
      !session ||
      typeof session !== "object" ||
      Array.isArray(session)
    )
      return null;
    return { provider: candidate.provider, session: session as JsonObject };
  } catch {
    return null;
  }
}

export function endpoint(id: string): string {
  return `/api/instances/${encodeURIComponent(id)}`;
}

export function formatDetail(item: Detail): string {
  if (item.value === null || item.value === undefined || item.value === "") return "Not available";
  if (item.format === "time") {
    const date = new Date(String(item.value));
    return Number.isNaN(date.getTime()) ? "Not available" : date.toLocaleString();
  }
  if (item.format === "duration") {
    if (typeof item.value !== "number" || !Number.isFinite(item.value) || item.value < 0) return "Not available";
    const days = Math.floor(item.value / 86400);
    const hours = Math.floor((item.value % 86400) / 3600);
    const minutes = Math.floor((item.value % 3600) / 60);
    return `${days}d ${hours}h ${minutes}m`;
  }
  return String(item.value);
}

export const detailLabels: Record<string, string> = {
  imported_at: "Imported",
  age_seconds: "Age at check",
  checked_at: "Last checked",
  outcome: "Last check result",
};

const importErrorMessages: Record<string, string> = {
  invalid_session: "The session string is invalid. Extract a new one.",
  reauth_required: "The provider requires a fresh sign-in. Sign in and copy a fresh export.",
  security_challenge: "The provider blocked verification with a security challenge. The new session was not installed.",
  outcome_unknown: "The import outcome is unknown.",
  outcome_unknown_invalid_response: "The provider returned an unexpected response. The import outcome is unknown.",
  outcome_unknown_http: "The provider returned an HTTP error. The import outcome is unknown.",
  verification_timeout: "Verification timed out. The import may have completed.",
  upstream_unavailable: "Could not connect to the provider. The import may have completed.",
  invalid_response: "The provider returned an unexpected response. Check the session status before retrying.",
  storage_error: "Could not access session storage. Check the session status and service logs before retrying.",
};

// The management API returns provider protobuf messages directly. Render them here rather than
// maintaining a second server-side status schema.

export function protobufStatus(data: JsonObject): SessionStatus {
  const snapshot = object(data.snapshot);
  const states: Record<string, [string, string]> = {
    SESSION_STATE_NO_SESSION: ["uninitialized", "No session configured"],
    SESSION_STATE_UNVERIFIED: ["not_checked", "Session not yet verified"],
    SESSION_STATE_VERIFIED: ["ready", "Session last known to be verified"],
    SESSION_STATE_REAUTHENTICATION_REQUIRED: ["reauth_required", "Session needs reauthentication"],
    SESSION_STATE_CHALLENGE_REQUIRED: ["challenge", "Provider security challenge"],
    SESSION_STATE_OUTCOME_UNKNOWN: ["outcome_unknown", "Session outcome unknown"],
  };
  const [state, fallback] = snapshot.storageError
    ? ["storage_error", "Could not read session state"]
    : (states[String(object(snapshot.known).state)] ?? ["unavailable", "Status unavailable"]);
  const probe = object(snapshot.lastProbe);
  const failure = object(probe.failure);
  const probeOutcome = [
    "verified",
    "reauthenticationRequired",
    "challengeRequired",
    "upstreamUnavailable",
    "outcomeUnknown",
    "noSession",
    "failure",
  ].find((name) => Object.prototype.hasOwnProperty.call(probe, name));
  const probeMessageText =
    probeOutcome === "failure" ? String(failure.reason ?? "PROBE_FAILURE_REASON_UNSPECIFIED") : probeOutcome;
  const probeMessage =
    typeof probeMessageText === "string"
      ? probeMessageText
          .replace(/^PROBE_FAILURE_REASON_/, "")
          .replace(/([a-z])([A-Z])/g, "$1 $2")
          .replaceAll("_", " ")
          .toLowerCase()
      : snapshot.lastProbe == null
        ? "Not checked yet"
        : "Check outcome unknown";
  const imported = snapshot.importedAt;
  const checked = probe.completedAt;
  const age =
    typeof imported === "string" && typeof checked === "string"
      ? Math.max(0, Math.floor((Date.parse(checked) - Date.parse(imported)) / 1000))
      : null;
  const ownerPresentation = object(snapshot.ownerPresentation);
  return {
    state,
    message: typeof ownerPresentation.message === "string" ? ownerPresentation.message : fallback,
    help: typeof ownerPresentation.help === "string" ? ownerPresentation.help : undefined,
    details: [
      { key: "imported_at", value: imported, format: "time" },
      { key: "age_seconds", value: age, format: "duration" },
      { key: "checked_at", value: checked, format: "time" },
      { key: "outcome", value: probeMessage },
    ],
  };
}

export function protobufImportMessage(data: JsonObject): string {
  if (Object.prototype.hasOwnProperty.call(data, "rejected")) return importErrorMessages.invalid_session;
  if (Object.prototype.hasOwnProperty.call(data, "reauthenticationRequired"))
    return importErrorMessages.reauth_required;
  if (Object.prototype.hasOwnProperty.call(data, "challengeRequired")) return importErrorMessages.security_challenge;
  if (Object.prototype.hasOwnProperty.call(data, "upstreamUnavailable"))
    return importErrorMessages.upstream_unavailable;
  const failure = object(data.failure);
  if (failure.reason === "IMPORT_FAILURE_REASON_INVALID_RESPONSE") return importErrorMessages.invalid_response;
  if (failure.reason === "IMPORT_FAILURE_REASON_STORAGE_ERROR") return importErrorMessages.storage_error;
  if (failure.reason === "IMPORT_FAILURE_REASON_UPSTREAM_HTTP_ERROR") {
    const status = failure.upstreamHttpStatus;
    return Number.isInteger(status) && Number(status) >= 100 && Number(status) <= 599
      ? `The provider returned HTTP ${status}. Check the session status before retrying.`
      : importErrorMessages.upstream_unavailable;
  }
  const unknown = object(data.outcomeUnknown);
  if (unknown.reason === "UNKNOWN_OUTCOME_REASON_TIMEOUT") return importErrorMessages.verification_timeout;
  if (unknown.reason === "UNKNOWN_OUTCOME_REASON_UPSTREAM_UNREACHABLE") return importErrorMessages.upstream_unavailable;
  if (unknown.reason === "UNKNOWN_OUTCOME_REASON_INVALID_RESPONSE")
    return importErrorMessages.outcome_unknown_invalid_response;
  if (unknown.reason === "UNKNOWN_OUTCOME_REASON_UPSTREAM_HTTP_ERROR") {
    const status = unknown.upstreamHttpStatus;
    return Number.isInteger(status) && Number(status) >= 100 && Number(status) <= 599
      ? `The provider returned HTTP ${status}. The import outcome is unknown.`
      : importErrorMessages.outcome_unknown_http;
  }
  return importErrorMessages.outcome_unknown;
}

export function protobufCandidate(payload: SessionExport): { mediaType: string; candidate: string } {
  let binary = "";
  for (const byte of new TextEncoder().encode(JSON.stringify(payload))) binary += String.fromCharCode(byte);
  return { mediaType: "application/json", candidate: btoa(binary) };
}

function instructionsFrom(value: unknown): Instruction[] {
  if (!Array.isArray(value)) return [];
  return value.flatMap((entry): Instruction[] => {
    const instruction = object(entry);
    if (typeof instruction.text !== "string") return [];
    return [
      {
        text: instruction.text,
        ...(typeof instruction.command === "string" ? { command: instruction.command } : {}),
      },
    ];
  });
}

function loginUrlFrom(value: unknown): string | null {
  if (typeof value !== "string" || !value.startsWith("https://") || /[\s\p{Cc}\\]/u.test(value)) return null;
  const authority = value.slice("https://".length).split(/[/?#]/u, 1)[0];
  if (!authority || authority.includes("@")) return null;
  try {
    const url = new URL(value);
    // Do not let browser URL repairs silently select a different host or port.
    if (url.protocol !== "https:" || !url.hostname || url.host.toLowerCase() !== authority.toLowerCase()) return null;
    return url.href;
  } catch {
    return null;
  }
}

export function integrationsFrom(value: unknown): Integration[] {
  const data = object(value);
  if (!Array.isArray(data.instances)) throw new Error("Invalid integrations");
  return data.instances.map((entry) => {
    const item = object(entry);
    const ref = object(item.ref);
    if (typeof ref.instanceId !== "string" || typeof ref.providerId !== "string")
      throw new Error("Invalid integration");
    const info = object(item.info);
    const interactiveSignIn = info.interactiveSignIn;
    return {
      id: ref.instanceId,
      type: ref.providerId,
      instructions: instructionsFrom(info.instructions),
      loginUrl: loginUrlFrom(info.loginUrl),
      interactiveSignIn:
        interactiveSignIn !== null && typeof interactiveSignIn === "object" && !Array.isArray(interactiveSignIn),
    };
  });
}

export function signedOut(response: Response): boolean {
  if (response.status !== 401) return false;
  window.location.assign("/auth/login");
  return true;
}

export function stateColor(state: string): string {
  if (state === "ready") return "green";
  if (state === "reauth_required" || state === "storage_error") return "red";
  if (state === "challenge" || state === "outcome_unknown") return "orange";
  if (state === "not_checked") return "yellow";
  return "gray";
}
