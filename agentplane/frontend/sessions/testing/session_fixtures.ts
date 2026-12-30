import { type SessionListItem } from "../inventory";
import { Harness, HarnessState, LaunchOutcome, SetupState } from "../../../proto/session_pb";
import { FeedStatus } from "../../../history_service/api/history_service_pb";
import { HOUR } from "../../testing/clock";
import {
  ARCHIVED_SESSION,
  DELETED_ENVIRONMENT_SESSION,
  DELIVERY_FAILED_SESSION,
  IDLE_SESSION,
  ONE_UNPROCESSED_SESSION,
  RUNNING_SESSION,
  SUSPENDED_SESSION,
  THREE_UNPROCESSED_SESSION,
  UNNAMED_STOPPED_SESSION,
} from "./session_ids";
import { sessionFixture } from "./session_fixture";

/** The store's copy of the sessions: the idle one named, the stopped one not, so both renderings are on the page. */
export const SESSIONS: SessionListItem[] = [
  sessionFixture({
    id: IDLE_SESSION,
    name: "Idle session",
    createdAgo: HOUR,
    foldedThrough: 14n,
    firstEventAgo: HOUR,
    lastEventAgo: 60_000,
    environment: { name: "ready-environment", harness: Harness.CLAUDE },
    harnessState: HarnessState.RUNNING,
  }),
  sessionFixture({
    id: UNNAMED_STOPPED_SESSION,
    createdAgo: 2 * HOUR,
    foldedThrough: 31n,
    firstEventAgo: 2 * HOUR,
    lastEventAgo: 90 * 60_000,
    environment: { name: "ready-environment", harness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
  }),
  sessionFixture({
    id: RUNNING_SESSION,
    name: "Running session",
    createdAgo: 30 * 60_000,
    foldedThrough: 23n,
    firstEventAgo: 30 * 60_000,
    lastEventAgo: 10_000,
    environment: { name: "ready-environment", harness: Harness.CLAUDE },
    harnessState: HarnessState.RUNNING,
    activeTurnId: "t2",
  }),
];

/**
 * The sidebar's cross-environment fixture: the three SESSIONS above and one per notice badge state
 * (all `ready-environment`), one each for the pending and suspended environments, one archived, and one whose
 * `environment` names no live EnvironmentDescriptor at all -- the struck-through, read-only group.
 */
export const SESSIONS_WITH_ENVIRONMENTS: SessionListItem[] = [
  ...SESSIONS,
  sessionFixture({
    id: THREE_UNPROCESSED_SESSION,
    name: "Three unprocessed session",
    createdAgo: 3 * HOUR,
    foldedThrough: 7n,
    firstEventAgo: 3 * HOUR,
    lastEventAgo: 2 * 60_000,
    environment: { name: "ready-environment", harness: Harness.CLAUDE },
    harnessState: HarnessState.RUNNING,
  }),
  sessionFixture({
    id: ONE_UNPROCESSED_SESSION,
    name: "One unprocessed session",
    createdAgo: 3 * HOUR,
    foldedThrough: 7n,
    firstEventAgo: 3 * HOUR,
    lastEventAgo: 3 * 60_000,
    environment: { name: "ready-environment", harness: Harness.CLAUDE },
    harnessState: HarnessState.RUNNING,
  }),
  sessionFixture({
    id: DELIVERY_FAILED_SESSION,
    name: "Delivery-failed session",
    createdAgo: 3 * HOUR,
    foldedThrough: 7n,
    firstEventAgo: 3 * HOUR,
    lastEventAgo: 4 * 60_000,
    environment: { name: "ready-environment", harness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
  }),
  sessionFixture({
    id: "5f1c4a2e-0000-4000-8000-000000000003",
    name: "Pending session",
    createdAgo: 5 * 60_000,
    foldedThrough: 2n,
    feedStatus: FeedStatus.UNSPECIFIED,
    environment: { name: "pending-environment", harness: Harness.CODEX },
    harnessState: HarnessState.STOPPED,
  }),
  sessionFixture({
    id: SUSPENDED_SESSION,
    name: "Suspended session",
    createdAgo: 47 * HOUR,
    foldedThrough: 9n,
    firstEventAgo: 47 * HOUR,
    lastEventAgo: 46 * HOUR,
    environment: { name: "suspended-environment", harness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
    setupState: SetupState.SUCCEEDED,
    launchOutcome: LaunchOutcome.STARTED,
  }),
  sessionFixture({
    id: DELETED_ENVIRONMENT_SESSION,
    name: "Retained session",
    createdAgo: 72 * HOUR,
    foldedThrough: 18n,
    firstEventAgo: 72 * HOUR,
    lastEventAgo: 70 * HOUR,
    environment: {
      name: "deleted-environment",
      uid: "de1e7ed0-0000-4000-8000-000000000001",
      historicalHarness: Harness.CLAUDE,
    },
    harnessState: HarnessState.STOPPED,
  }),
  sessionFixture({
    id: ARCHIVED_SESSION,
    name: "Archived session",
    createdAgo: 96 * HOUR,
    archived: true,
    foldedThrough: 3n,
    firstEventAgo: 96 * HOUR,
    lastEventAgo: 95 * HOUR,
    environment: { name: "ready-environment", harness: Harness.CLAUDE },
    harnessState: HarnessState.STOPPED,
  }),
];

export const sessionById = (sessionId: string): SessionListItem | undefined =>
  SESSIONS_WITH_ENVIRONMENTS.find((session) => session.metadata.sessionId === sessionId);

export function requiredSession(sessionId: string): SessionListItem {
  const session = sessionById(sessionId);
  if (!session) throw new Error(`Missing session fixture ${sessionId}`);
  return session;
}
