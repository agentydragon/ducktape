import { create } from "@bufbuild/protobuf";
import { readIfFound } from "../transport/client";
import { TurnStatusSchema } from "../../proto/event_pb";
import { Harness, HarnessSchema } from "../../proto/session_pb";
import { SessionMetadataSchema, type SessionMetadata } from "../../app/api/app_service_pb";
import { SessionSummarySchema } from "../../history_service/api/history_service_pb";
import { type Session, type HistoricalThread } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { type ThreadSummary } from "./summary_fields";
import { sessionEnvironmentUid } from "./placement";
import { getSessionMetadata } from "./app_client";
import { getSessionSummary } from "./history_client";

/** App metadata and its History projection stay in their generated wire shapes. */
export interface SessionListItem {
  metadata: SessionMetadata & { archived: boolean };
  summary: ThreadSummary;
  session?: Session;
  /** This row is retained history without a Dispatcher Session and has no runtime controls. */
  historical?: boolean;
}
export interface SessionListing {
  limit: number;
  search: string | null;
  includeArchived: boolean;
  sandboxUID?: string;
}
export type SessionListPage = { threads: SessionListItem[]; more: boolean; archived_count: number };

export async function getThread(sessionId: string): Promise<SessionListItem> {
  const thread = await findThread(sessionId);
  if (!thread) throw new Error(`Thread ${sessionId} not found`);
  return thread;
}

/** Join app-owned metadata with History's generated Session summary at the browser boundary. */
export async function findThread(sessionId: string, signal?: AbortSignal): Promise<SessionListItem | null> {
  const [metadata, summary] = await Promise.all([
    readIfFound(() => getSessionMetadata(sessionId, signal)),
    readIfFound(() => getSessionSummary(sessionId, signal)),
  ]);
  if (!metadata || !summary || (!summary.environmentUid && !summary.environmentName)) return null;
  validateThread(metadata, summary);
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

function validateThread(metadata: SessionMetadata, summary: ThreadSummary): void {
  if (!metadata.createdAt) throw new Error("App returned Session metadata without created_at");
  validateSummary(summary);
}

export function selectSessionListPage(
  listing: SessionListing,
  openThreadId: string | null,
  sessions: readonly Session[],
  metadata: ReadonlyMap<string, SessionMetadata>,
  summaries: ReadonlyMap<string, ThreadSummary>,
  historical: ReadonlyMap<string, HistoricalThread> = new Map(),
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
      if (row.createdAt) validateThread(row, summary);
      else validateSummary(summary);
      return { metadata: row, summary, historical: true } satisfies SessionListItem;
    });
  const candidates = [...liveCandidates, ...historicalCandidates].filter((thread) => {
    const id = thread.metadata.sessionId;
    const environment = sessionEnvironmentUid(thread.session);
    if (listing.sandboxUID && environment !== listing.sandboxUID) return false;
    return (
      search === null ||
      id.toLowerCase().startsWith(search) ||
      thread.metadata.name?.toLowerCase().includes(search) ||
      (environment &&
        thread.summary.environmentUid === environment &&
        thread.summary.environmentName?.toLowerCase().includes(search))
    );
  });
  candidates.sort((left, right) => {
    const l = left.session?.createdAt ?? left.metadata.createdAt,
      r = right.session?.createdAt ?? right.metadata.createdAt;
    if (l?.seconds !== r?.seconds) return (l?.seconds ?? 0n) > (r?.seconds ?? 0n) ? -1 : 1;
    return (r?.nanos ?? 0) - (l?.nanos ?? 0) || right.metadata.sessionId.localeCompare(left.metadata.sessionId);
  });
  const archivedCount = candidates.filter((thread) => thread.metadata.archived).length;
  const filtered = candidates.filter((thread) => listing.includeArchived || !thread.metadata.archived);
  const visible = filtered.slice(0, listing.limit);
  const opened = [...liveCandidates, ...historicalCandidates].find(
    (thread) => thread.metadata.sessionId === openThreadId
  );
  if (opened && !visible.some((thread) => thread.metadata.sessionId === opened.metadata.sessionId))
    visible.push(opened);
  const threads = visible.map((thread) => {
    if (thread.historical) return thread;
    const session = thread.session!;
    const row = {
      ...thread.metadata,
    };
    validateThread(row, thread.summary);
    return { metadata: row, summary: thread.summary, session };
  });
  return { threads, more: filtered.length > listing.limit, archived_count: archivedCount };
}

function validateSummary(summary: ThreadSummary): void {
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

/** The environment History recorded for a Thread, absent until History records its name. */
export function summaryEnvironment(
  summary: Pick<ThreadSummary, "environmentName" | "environmentUid">
): { name: string; uid?: string } | undefined {
  return summary.environmentName === undefined
    ? undefined
    : { name: summary.environmentName, uid: summary.environmentUid };
}

export function sessionListItem(
  session: Session,
  metadata?: SessionMetadata,
  summary?: ThreadSummary
): SessionListItem {
  const row = {
    ...(metadata ?? create(SessionMetadataSchema, { sessionId: session.sessionId, createdAt: session.createdAt })),
    archived: session.status?.archived ?? false,
  };
  const resolved = summary ?? create(SessionSummarySchema, { sessionId: session.sessionId });
  validateThread(row, resolved);
  return { metadata: row, summary: resolved, session };
}
