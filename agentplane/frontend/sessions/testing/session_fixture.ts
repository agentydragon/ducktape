import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { type SessionListItem } from "../inventory";
import { SessionMetadataSchema } from "../../../app/api/app_service_pb";
import type { Harness, HarnessState, LaunchOutcome, SetupState } from "../../../proto/session_pb";
import { FeedStatus, SessionSummarySchema } from "../../../history_service/api/history_service_pb";
import { timestampAgo } from "../../testing/clock";
import { environmentNamed, visualNativeSpec } from "../../environments/testing/environment_inventory";

export function sessionView(
  metadata: MessageInitShape<typeof SessionMetadataSchema>,
  summary: MessageInitShape<typeof SessionSummarySchema>,
  archived = false
): SessionListItem {
  return {
    metadata: { ...create(SessionMetadataSchema, metadata), archived },
    summary: create(SessionSummarySchema, {
      sessionId: metadata.sessionId,
      foldedThrough: 0n,
      feedStatus: FeedStatus.UNSPECIFIED,
      ...summary,
    }),
  };
}

type SessionFixture = {
  id: string;
  name?: string;
  createdAgo: number;
  archived?: boolean;
  foldedThrough: bigint;
  firstEventAgo?: number;
  lastEventAgo?: number;
  feedStatus?: FeedStatus;
  /** `uid` places the Session on an Environment the inventory no longer has. */
  environment: { name: string; uid?: string; harness?: Harness; historicalHarness?: Harness };
  harnessState: HarnessState;
  activeTurnId?: string;
  setupState?: SetupState;
  launchOutcome?: LaunchOutcome;
};

export const CONVERSATION_EPOCH = "20260921";

export function sessionFixture(fixture: SessionFixture): SessionListItem {
  const { id, name, createdAgo, archived, foldedThrough, firstEventAgo, lastEventAgo, environment, harnessState } =
    fixture;
  return sessionView(
    {
      sessionId: id,
      createdAt: timestampAgo(createdAgo),
      ...(name === undefined ? {} : { name }),
    },
    {
      projectionEpoch: CONVERSATION_EPOCH,
      foldedThrough,
      ...(firstEventAgo === undefined ? {} : { firstEventAt: timestampAgo(firstEventAgo) }),
      ...(lastEventAgo === undefined ? {} : { lastEventAt: timestampAgo(lastEventAgo) }),
      feedStatus: fixture.feedStatus ?? FeedStatus.ACTIVE,
      environmentUid: environment.uid ?? environmentNamed(environment.name)?.uid,
      attached: {
        sessionId: id,
        ...(environment.harness ? { spec: visualNativeSpec(environment.harness, environment.name) } : {}),
        ...(environment.historicalHarness ? { historicalHarness: environment.historicalHarness } : {}),
        lastCursor: foldedThrough,
        harnessState,
        ...(fixture.activeTurnId ? { activeTurnId: fixture.activeTurnId } : {}),
        ...(fixture.setupState ? { setupState: fixture.setupState } : {}),
        ...(fixture.launchOutcome ? { launchOutcome: fixture.launchOutcome } : {}),
      },
    },
    archived ?? false
  );
}
