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
  sandboxName: string;
  /** The Environment's live view, or null once it no longer exists. */
  sandbox: EnvironmentDescriptor | null;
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
  sandboxes: Record<string, EnvironmentDescriptor>,
  includeArchived: boolean,
  openSessionId: string | null
): SessionGroup[] {
  const groups = new Map<string, SessionGroup>();
  const identity = (name: string, uid: string | undefined) => JSON.stringify([name, uid || null]);
  const byUid = new Map(Object.values(sandboxes).map((s) => [s.uid, s]));
  for (const sessionItem of sessionItems) {
    const sessionId = sessionItem.metadata.sessionId;
    const historical = sessionItem.historical === true;
    const recordedSandbox = historical ? summaryEnvironment(sessionItem.summary) : undefined;
    const uid = sessionEnvironmentUid(sessionItem.session);
    const sandbox = historical
      ? undefined
      : sessionItem.session
        ? uid
          ? (byUid.get(uid) ?? {
              uid,
              name: sessionItem.summary.environmentUid === uid ? (sessionItem.summary.environmentName ?? uid) : uid,
            })
          : { name: sessionItem.summary.environmentName ?? "", uid: undefined }
        : summaryEnvironment(sessionItem.summary);
    const sandboxName = historical
      ? recordedSandbox?.name
        ? `Historical · ${recordedSandbox.name}`
        : "Historical transcripts"
      : (sandbox?.name ?? "");
    const sandboxUID = historical ? recordedSandbox?.uid : sandbox?.uid;
    const key = historical
      ? JSON.stringify(["historical", recordedSandbox?.name ?? null, recordedSandbox?.uid || null])
      : identity(sandboxName, sandboxUID);
    if (!includeArchived && sessionItem.metadata.archived && sessionId !== openSessionId) continue;
    let group = groups.get(key);
    if (!group) {
      group = {
        identity: key,
        sandboxName,
        sandbox:
          !historical && sandboxUID && sandboxes[sandboxName]?.uid === sandboxUID
            ? (sandboxes[sandboxName] ?? null)
            : null,
        historical,
        sessionItems: [],
      };
      groups.set(key, group);
    }
    group.sessionItems.push(sessionItem);
  }
  for (const sandbox of Object.values(sandboxes)) {
    const { name, uid } = sandbox;
    const key = identity(name, uid);
    if (!groups.has(key)) {
      groups.set(key, { identity: key, sandboxName: name, sandbox, historical: false, sessionItems: [] });
    }
  }
  return [...groups.values()];
}
