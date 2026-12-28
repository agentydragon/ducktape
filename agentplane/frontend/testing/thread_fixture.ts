import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { type SessionListItem } from "../sessions/inventory";
import { SessionMetadataSchema } from "../../app/api/app_service_pb";
import type { Harness, HarnessState, LaunchOutcome, SetupState } from "../../proto/session_pb";
import { FeedStatus, SessionSummarySchema } from "../../history_service/api/history_service_pb";
import { timestampAgo } from "./clock";
import { sandboxNamed, visualNativeSpec } from "../environments/testing/environment_inventory";

export function threadView(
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

type ThreadFixture = {
  id: string;
  name?: string;
  createdAgo: number;
  archived?: boolean;
  foldedThrough: bigint;
  firstEventAgo?: number;
  lastEventAgo?: number;
  feedStatus?: FeedStatus;
  sandbox: { name: string; harness?: Harness; historicalHarness?: Harness };
  harnessState: HarnessState;
  activeTurnId?: string;
  setupState?: SetupState;
  launchOutcome?: LaunchOutcome;
};

export const CONVERSATION_EPOCH = "20260921";

export function threadFixture(fixture: ThreadFixture): SessionListItem {
  const { id, name, createdAgo, archived, foldedThrough, firstEventAgo, lastEventAgo, sandbox, harnessState } = fixture;
  return threadView(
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
      environmentName: sandbox.name,
      environmentUid: sandboxNamed(sandbox.name)?.uid,
      attached: {
        sessionId: id,
        ...(sandbox.harness ? { spec: visualNativeSpec(sandbox.harness, sandbox.name) } : {}),
        ...(sandbox.historicalHarness ? { historicalHarness: sandbox.historicalHarness } : {}),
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
