import { sessionEnvironmentUid } from "./placement";
import { summaryEnvironment, type SessionListItem } from "./inventory";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";

/**
 * A flat newest-first Session list folded into Environment groups, including Environments without
 * Sessions. A missing Environment still has a group for its retained Session history.
 */

export interface SessionGroup {
  /** Name plus nonempty Environment UID, so recreated incarnations remain separate in the list. */
  identity: string;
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
  const identity = (name: string, uid: string | undefined) => JSON.stringify([name, uid || null]);
  const byUid = new Map(Object.values(environments).map((s) => [s.uid, s]));
  for (const sessionItem of sessionItems) {
    const sessionId = sessionItem.metadata.sessionId;
    const historical = sessionItem.historical === true;
    const recordedEnvironment = historical ? summaryEnvironment(sessionItem.summary) : undefined;
    const uid = sessionEnvironmentUid(sessionItem.session);
    const environment = historical
      ? undefined
      : sessionItem.session
        ? uid
          ? (byUid.get(uid) ?? {
              uid,
              name: sessionItem.summary.environmentUid === uid ? (sessionItem.summary.environmentName ?? uid) : uid,
            })
          : { name: sessionItem.summary.environmentName ?? "", uid: undefined }
        : summaryEnvironment(sessionItem.summary);
    const environmentName = historical
      ? recordedEnvironment?.name
        ? `Historical · ${recordedEnvironment.name}`
        : "Historical transcripts"
      : (environment?.name ?? "");
    const environmentUID = historical ? recordedEnvironment?.uid : environment?.uid;
    const key = historical
      ? JSON.stringify(["historical", recordedEnvironment?.name ?? null, recordedEnvironment?.uid || null])
      : identity(environmentName, environmentUID);
    if (!includeArchived && sessionItem.metadata.archived && sessionId !== openSessionId) continue;
    let group = groups.get(key);
    if (!group) {
      group = {
        identity: key,
        environmentName,
        environment:
          !historical && environmentUID && environments[environmentName]?.uid === environmentUID
            ? (environments[environmentName] ?? null)
            : null,
        historical,
        sessionItems: [],
      };
      groups.set(key, group);
    }
    group.sessionItems.push(sessionItem);
  }
  for (const environment of Object.values(environments)) {
    const { name, uid } = environment;
    const key = identity(name, uid);
    if (!groups.has(key)) {
      groups.set(key, { identity: key, environmentName: name, environment, historical: false, sessionItems: [] });
    }
  }
  return [...groups.values()];
}
