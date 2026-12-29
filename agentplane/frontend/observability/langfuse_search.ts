import type { LangfuseSearch } from "../../app/public_config_pb";

export type LangfuseEnvironmentIdentity = { name: string; uid: string };

function metadataFilter(key: string, value: string): string {
  // Langfuse's filter grammar separates fields with semicolons and filters with commas. Encode both
  // configurable keys and values before URLSearchParams applies the outer query-string encoding.
  return `metadata;stringObject;${encodeURIComponent(key)};=;${encodeURIComponent(value)}`;
}

/** Build a Langfuse v4 trace-list URL filtered to the Environment's bound Identity incarnation. */
export function langfuseEnvironmentTraceUrl(
  settings: LangfuseSearch,
  identity: LangfuseEnvironmentIdentity
): string | null {
  if (
    !settings.environmentIdentityMetadataKey ||
    !settings.environmentIdentityUidMetadataKey ||
    !identity.name ||
    !identity.uid
  ) {
    return null;
  }
  const base = settings.baseUrl.endsWith("/") ? settings.baseUrl : `${settings.baseUrl}/`;
  const url = new URL(`project/${encodeURIComponent(settings.projectId)}/traces`, base);
  // Langfuse v4.67.0's TIME_RANGES.last1Day abbreviation is `1d`.
  url.searchParams.set("dateRange", "1d");
  url.searchParams.set(
    "filter",
    [
      metadataFilter(settings.environmentIdentityMetadataKey, identity.name),
      metadataFilter(settings.environmentIdentityUidMetadataKey, identity.uid),
    ].join(",")
  );
  return url.toString();
}

/** Central sampling belongs to the conversation even when its executor changes or disappears. */
export function langfuseSessionTraceUrl(settings: LangfuseSearch, sessionId: string): string {
  const base = settings.baseUrl.endsWith("/") ? settings.baseUrl : `${settings.baseUrl}/`;
  const url = new URL(`project/${encodeURIComponent(settings.projectId)}/traces`, base);
  url.searchParams.set("dateRange", "1d");
  url.searchParams.set("filter", metadataFilter(settings.sessionMetadataKey, sessionId));
  return url.toString();
}
