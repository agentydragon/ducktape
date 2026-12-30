import { sessionEnvironmentUid } from "./placement";
import { type SessionListItem } from "./inventory";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";

/**
 * A flat newest-first Session list folded into Environment groups, including Environments without
 * Sessions. A missing Environment still has a group for its retained Session history.
 */

export interface SessionGroup {
  /** The Environment UID, so recreated incarnations remain separate in the list. */
  identity: string;
  /** The live Environment's name, else its short UID. History records only the UID. */
  environmentName: string;
  /** The Environment's live view, or null once it no longer exists. */
  environment: EnvironmentDescriptor | null;
  /** Historical rows are grouped only by retained History data and never attach to a live Environment. */
  historical: boolean;
  /** Newest first, matching the API's own order. */
  sessionItems: SessionListItem[];
}

/**
 * Groups with visible Sessions come first in newest-Session order. Existing Environments without a
 * visible Session follow in inventory order. Archived filtering never hides an existing Environment,
 * nor the Session that is open (`openSessionId`), so the reader can always find where they are.
 */
export function groupSessions(
  sessionItems: SessionListItem[],
  environments: Record<string, EnvironmentDescriptor>,
  includeArchived: boolean,
  openSessionId: string | null
): SessionGroup[] {
  const groups = new Map<string, SessionGroup>();
  const identity = (historical: boolean, uid: string | undefined) =>
    JSON.stringify([historical ? "historical" : "live", uid ?? null]);
  const byUid = new Map(Object.values(environments).map((s) => [s.uid, s]));
  for (const sessionItem of sessionItems) {
    const sessionId = sessionItem.metadata.sessionId;
    if (!includeArchived && sessionItem.metadata.archived && sessionId !== openSessionId) continue;
    const historical = sessionItem.historical === true;
    // A historical row keeps the Environment History recorded; a live Session follows its placement.
    const uid =
      (historical || !sessionItem.session
        ? sessionItem.summary.environmentUid
        : sessionEnvironmentUid(sessionItem.session)) || undefined;
    const live = uid === undefined ? undefined : byUid.get(uid);
    const name = live?.name ?? uid?.slice(0, 8) ?? "";
    const key = identity(historical, uid);
    let group = groups.get(key);
    if (!group) {
      group = {
        identity: key,
        environmentName: !historical ? name : uid ? `Historical · ${name}` : "Historical transcripts",
        environment: historical ? null : (live ?? null),
        historical,
        sessionItems: [],
      };
      groups.set(key, group);
    }
    group.sessionItems.push(sessionItem);
  }
  for (const environment of Object.values(environments)) {
    const key = identity(false, environment.uid);
    if (!groups.has(key)) {
      groups.set(key, {
        identity: key,
        environmentName: environment.name,
        environment,
        historical: false,
        sessionItems: [],
      });
    }
  }
  return [...groups.values()];
}
