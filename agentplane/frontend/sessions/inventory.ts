import { create } from "@bufbuild/protobuf";
import { readIfFound } from "../transport/client";
import { TurnStatusSchema } from "../../proto/event_pb";
import { Harness, HarnessSchema } from "../../proto/session_pb";
import { SessionMetadataSchema, type SessionMetadata } from "../../app/api/app_service_pb";
import { SessionSummarySchema } from "../../history_service/api/history_service_pb";
import { type Session, type HistoricalSession } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { type SessionListSummary } from "./summary_fields";
import { sessionEnvironmentUid } from "./placement";
import { getSessionMetadata } from "./app_client";
import { getSessionSummary } from "./history_client";

/** App metadata and its History projection stay in their generated wire shapes. */
export interface SessionListItem {
  metadata: SessionMetadata & { archived: boolean };
  summary: SessionListSummary;
  session?: Session;
  /** This row is retained history without a Dispatcher Session and has no runtime controls. */
  historical?: boolean;
}
export interface SessionListing {
  limit: number;
  search: string | null;
  includeArchived: boolean;
  environmentUID?: string;
}
export type SessionListPage = { sessionItems: SessionListItem[]; more: boolean; archived_count: number };

export async function getSessionListItem(sessionId: string): Promise<SessionListItem> {
  const sessionItem = await findSessionListItem(sessionId);
  if (!sessionItem) throw new Error(`Session ${sessionId} not found`);
  return sessionItem;
}

/** Join app-owned metadata with History's generated Session summary at the browser boundary. */
export async function findSessionListItem(sessionId: string, signal?: AbortSignal): Promise<SessionListItem | null> {
  const [metadata, summary] = await Promise.all([
    readIfFound(() => getSessionMetadata(sessionId, signal)),
    readIfFound(() => getSessionSummary(sessionId, signal)),
  ]);
  if (!metadata || !summary || (!summary.environmentUid && !summary.environmentName)) return null;
  validateSessionListItem(metadata, summary);
  return { metadata: { ...metadata, archived: false }, summary };
}

function assertKnownEnum(
  value: number,
  schema: { values: readonly { number: number; name: string }[] },
  label: string
): void {
  if (!schema.values.some((member) => member.number === value)) {
    throw new Error(`History Service returned an unknown ${label}: ${value}`);
  }
}

function validateSessionListItem(metadata: SessionMetadata, summary: SessionListSummary): void {
  if (!metadata.createdAt) throw new Error("App returned Session metadata without created_at");
  validateSummary(summary);
}

export function selectSessionListPage(
  listing: SessionListing,
  openSessionId: string | null,
  sessions: readonly Session[],
  metadata: ReadonlyMap<string, SessionMetadata>,
  summaries: ReadonlyMap<string, SessionListSummary>,
  historical: ReadonlyMap<string, HistoricalSession> = new Map(),
  historicalOverrides: ReadonlyMap<string, boolean> = new Map()
): SessionListPage {
  const search = listing.search?.toLowerCase() ?? null;
  const sessionIds = new Set(sessions.map((session) => session.sessionId));
  const liveCandidates = sessions.map((session) =>
    sessionListItem(session, metadata.get(session.sessionId), summaries.get(session.sessionId))
  );
  const historicalCandidates: SessionListItem[] = [...historical.values()]
    .filter((record) => !sessionIds.has(record.sessionId))
    .map((record) => {
      const row = {
        ...(metadata.get(record.sessionId) ?? create(SessionMetadataSchema, { sessionId: record.sessionId })),
        archived: historicalOverrides.get(record.sessionId) ?? record.archived,
      };
      const summary = summaries.get(record.sessionId) ?? create(SessionSummarySchema, { sessionId: record.sessionId });
      if (row.createdAt) validateSessionListItem(row, summary);
      else validateSummary(summary);
      return { metadata: row, summary, historical: true } satisfies SessionListItem;
    });
  const candidates = [...liveCandidates, ...historicalCandidates].filter((sessionItem) => {
    const id = sessionItem.metadata.sessionId;
    const environment = sessionEnvironmentUid(sessionItem.session);
    if (listing.environmentUID && environment !== listing.environmentUID) return false;
    return (
      search === null ||
      id.toLowerCase().startsWith(search) ||
      sessionItem.metadata.name?.toLowerCase().includes(search) ||
      (environment &&
        sessionItem.summary.environmentUid === environment &&
        sessionItem.summary.environmentName?.toLowerCase().includes(search))
    );
  });
  candidates.sort((left, right) => {
    const l = left.session?.createdAt ?? left.metadata.createdAt,
      r = right.session?.createdAt ?? right.metadata.createdAt;
    if (l?.seconds !== r?.seconds) return (l?.seconds ?? 0n) > (r?.seconds ?? 0n) ? -1 : 1;
    return (r?.nanos ?? 0) - (l?.nanos ?? 0) || right.metadata.sessionId.localeCompare(left.metadata.sessionId);
  });
  const archivedCount = candidates.filter((sessionItem) => sessionItem.metadata.archived).length;
  const filtered = candidates.filter((sessionItem) => listing.includeArchived || !sessionItem.metadata.archived);
  const visible = filtered.slice(0, listing.limit);
  const opened = [...liveCandidates, ...historicalCandidates].find(
    (sessionItem) => sessionItem.metadata.sessionId === openSessionId
  );
  if (opened && !visible.some((sessionItem) => sessionItem.metadata.sessionId === opened.metadata.sessionId))
    visible.push(opened);
  const sessionItems = visible.map((sessionItem) => {
    if (sessionItem.historical) return sessionItem;
    const session = sessionItem.session!;
    const row = {
      ...sessionItem.metadata,
    };
    validateSessionListItem(row, sessionItem.summary);
    return { metadata: row, summary: sessionItem.summary, session };
  });
  return { sessionItems, more: filtered.length > listing.limit, archived_count: archivedCount };
}

function validateSummary(summary: SessionListSummary): void {
  const attachment = summary.attached;
  const spec = attachment?.spec;
  if (spec?.placement?.kind.case === "environmentHosted") {
    const harness = spec.placement.kind.value.harness;
    assertKnownEnum(harness, HarnessSchema, "Harness");
    if (harness === Harness.UNSPECIFIED) throw new Error("History Service returned an unspecified Harness");
  } else if (attachment && attachment.historicalHarness !== Harness.UNSPECIFIED) {
    assertKnownEnum(attachment.historicalHarness, HarnessSchema, "historical Harness");
  }
  if (summary.lastTurnStatus !== undefined) assertKnownEnum(summary.lastTurnStatus, TurnStatusSchema, "TurnStatus");
}

/** The environment History recorded for a Session, absent until History records its name. */
export function summaryEnvironment(
  summary: Pick<SessionListSummary, "environmentName" | "environmentUid">
): { name: string; uid?: string } | undefined {
  return summary.environmentName === undefined
    ? undefined
    : { name: summary.environmentName, uid: summary.environmentUid };
}

export function sessionListItem(
  session: Session,
  metadata?: SessionMetadata,
  summary?: SessionListSummary
): SessionListItem {
  const row = {
    ...(metadata ?? create(SessionMetadataSchema, { sessionId: session.sessionId, createdAt: session.createdAt })),
    archived: session.status?.archived ?? false,
  };
  const resolved = summary ?? create(SessionSummarySchema, { sessionId: session.sessionId });
  validateSessionListItem(row, resolved);
  return { metadata: row, summary: resolved, session };
}
