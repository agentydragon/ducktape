import { sessionEnvironmentUid } from "./placement";
import { summaryEnvironment, type SessionListItem } from "./inventory";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";

/**
 * A flat newest-first Thread list folded into Environment groups, including Environments without
 * Threads. A missing Environment still has a group for its retained Session history.
 */

export interface ThreadGroup {
  /** Name plus nonempty Environment UID, so recreated incarnations remain separate in the list. */
  identity: string;
  sandboxName: string;
  /** The Environment's live view, or null once it no longer exists. */
  sandbox: EnvironmentDescriptor | null;
  /** Historical rows are grouped only by retained History data and never attach to a live Environment. */
  historical: boolean;
  /** Newest first, matching the API's own order. */
  threads: SessionListItem[];
}

/**
 * Groups with visible Threads come first in newest-Thread order. Existing Environments without a
 * visible Thread follow in inventory order. Archived filtering never hides an existing Environment,
 * nor the Thread that is open (`openThreadId`), so the reader can always find where they are.
 */
export function groupThreads(
  threads: SessionListItem[],
  sandboxes: Record<string, EnvironmentDescriptor>,
  includeArchived: boolean,
  openThreadId: string | null
): ThreadGroup[] {
  const groups = new Map<string, ThreadGroup>();
  const identity = (name: string, uid: string | undefined) => JSON.stringify([name, uid || null]);
  const byUid = new Map(Object.values(sandboxes).map((s) => [s.uid, s]));
  for (const thread of threads) {
    const threadId = thread.metadata.sessionId;
    const historical = thread.historical === true;
    const recordedSandbox = historical ? summaryEnvironment(thread.summary) : undefined;
    const uid = sessionEnvironmentUid(thread.session);
    const sandbox = historical
      ? undefined
      : thread.session
        ? uid
          ? (byUid.get(uid) ?? {
              uid,
              name: thread.summary.environmentUid === uid ? (thread.summary.environmentName ?? uid) : uid,
            })
          : { name: thread.summary.environmentName ?? "", uid: undefined }
        : summaryEnvironment(thread.summary);
    const sandboxName = historical
      ? recordedSandbox?.name
        ? `Historical · ${recordedSandbox.name}`
        : "Historical transcripts"
      : (sandbox?.name ?? "");
    const sandboxUID = historical ? recordedSandbox?.uid : sandbox?.uid;
    const key = historical
      ? JSON.stringify(["historical", recordedSandbox?.name ?? null, recordedSandbox?.uid || null])
      : identity(sandboxName, sandboxUID);
    if (!includeArchived && thread.metadata.archived && threadId !== openThreadId) continue;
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
        threads: [],
      };
      groups.set(key, group);
    }
    group.threads.push(thread);
  }
  for (const sandbox of Object.values(sandboxes)) {
    const { name, uid } = sandbox;
    const key = identity(name, uid);
    if (!groups.has(key)) {
      groups.set(key, { identity: key, sandboxName: name, sandbox, historical: false, threads: [] });
    }
  }
  return [...groups.values()];
}
