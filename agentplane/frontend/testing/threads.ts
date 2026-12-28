import { type SessionListItem } from "../sessions/inventory";
import { Harness, HarnessState, LaunchOutcome, SetupState } from "../../proto/session_pb";
import { FeedStatus } from "../../history_service/api/history_service_pb";
import { HOUR } from "./clock";
import {
  ARCHIVED_THREAD,
  DELETED_SANDBOX_THREAD,
  DELIVERY_FAILED_THREAD,
  IDLE_THREAD,
  ONE_UNPROCESSED_THREAD,
  RUNNING_THREAD,
  SUSPENDED_THREAD,
  THREE_UNPROCESSED_THREAD,
  UNNAMED_STOPPED_THREAD,
} from "./thread_ids";
import { threadFixture } from "./thread_fixture";

/** The store's copy of the sessions: the idle one named, the stopped one not, so both renderings are on the page. */
export const THREADS: SessionListItem[] = [
  threadFixture({
    id: IDLE_THREAD,
    name: "Idle thread",
    createdAgo: HOUR,
    foldedThrough: 14n,
    firstEventAgo: HOUR,
    lastEventAgo: 60_000,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.RUNNING,
  }),
  threadFixture({
    id: UNNAMED_STOPPED_THREAD,
    createdAgo: 2 * HOUR,
    foldedThrough: 31n,
    firstEventAgo: 2 * HOUR,
    lastEventAgo: 90 * 60_000,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
  }),
  threadFixture({
    id: RUNNING_THREAD,
    name: "Running thread",
    createdAgo: 30 * 60_000,
    foldedThrough: 23n,
    firstEventAgo: 30 * 60_000,
    lastEventAgo: 10_000,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.RUNNING,
    activeTurnId: "t2",
  }),
];

/**
 * The sidebar's cross-sandbox fixture: the three THREADS above and one per notice badge state
 * (all `ready-sandbox`), one each for the pending and suspended sandboxes, one archived, and one whose
 * `sandbox` names no live EnvironmentDescriptor at all -- the struck-through, read-only group.
 */
export const THREADS_WITH_SANDBOXES: SessionListItem[] = [
  ...THREADS,
  threadFixture({
    id: THREE_UNPROCESSED_THREAD,
    name: "Three unprocessed thread",
    createdAgo: 3 * HOUR,
    foldedThrough: 7n,
    firstEventAgo: 3 * HOUR,
    lastEventAgo: 2 * 60_000,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.RUNNING,
  }),
  threadFixture({
    id: ONE_UNPROCESSED_THREAD,
    name: "One unprocessed thread",
    createdAgo: 3 * HOUR,
    foldedThrough: 7n,
    firstEventAgo: 3 * HOUR,
    lastEventAgo: 3 * 60_000,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.RUNNING,
  }),
  threadFixture({
    id: DELIVERY_FAILED_THREAD,
    name: "Delivery-failed thread",
    createdAgo: 3 * HOUR,
    foldedThrough: 7n,
    firstEventAgo: 3 * HOUR,
    lastEventAgo: 4 * 60_000,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
  }),
  threadFixture({
    id: "5f1c4a2e-0000-4000-8000-000000000003",
    name: "Pending thread",
    createdAgo: 5 * 60_000,
    foldedThrough: 2n,
    feedStatus: FeedStatus.UNSPECIFIED,
    sandbox: { name: "pending-sandbox", harness: Harness.CODEX },
    harnessState: HarnessState.STOPPED,
  }),
  threadFixture({
    id: SUSPENDED_THREAD,
    name: "Suspended thread",
    createdAgo: 47 * HOUR,
    foldedThrough: 9n,
    firstEventAgo: 47 * HOUR,
    lastEventAgo: 46 * HOUR,
    sandbox: { name: "suspended-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
    setupState: SetupState.SUCCEEDED,
    launchOutcome: LaunchOutcome.STARTED,
  }),
  threadFixture({
    id: DELETED_SANDBOX_THREAD,
    name: "Retained thread",
    createdAgo: 72 * HOUR,
    foldedThrough: 18n,
    firstEventAgo: 72 * HOUR,
    lastEventAgo: 70 * HOUR,
    sandbox: { name: "deleted-sandbox", historicalHarness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
  }),
  threadFixture({
    id: ARCHIVED_THREAD,
    name: "Archived thread",
    createdAgo: 96 * HOUR,
    archived: true,
    foldedThrough: 3n,
    firstEventAgo: 96 * HOUR,
    lastEventAgo: 95 * HOUR,
    sandbox: { name: "ready-sandbox", harness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
  }),
];

export const threadById = (threadId: string): SessionListItem | undefined =>
  THREADS_WITH_SANDBOXES.find((thread) => thread.metadata.sessionId === threadId);

export function requiredThread(threadId: string): SessionListItem {
  const thread = threadById(threadId);
  if (!thread) throw new Error(`Missing thread fixture ${threadId}`);
  return thread;
}
