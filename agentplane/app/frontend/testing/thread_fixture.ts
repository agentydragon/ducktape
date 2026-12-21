import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { type ThreadView } from "../sessions/client";
import { ThreadMetadataSchema } from "../../app_service_pb";
import type { Harness, HarnessState, LaunchOutcome, SetupState } from "../../../proto/session_pb";
import { FeedStatus, SessionSummarySchema } from "../../../history_service/api/history/history_service_pb";
import { ago } from "./clock";
import { sandboxNamed, visualNativeSpec } from "./sandbox_inventory";

export function threadView(
  metadata: MessageInitShape<typeof ThreadMetadataSchema>,
  summary: MessageInitShape<typeof SessionSummarySchema>,
  archived = false
): ThreadView {
  return {
    metadata: { ...create(ThreadMetadataSchema, metadata), archived },
    summary: create(SessionSummarySchema, {
      sessionId: metadata.threadId,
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

export function threadFixture(fixture: ThreadFixture): ThreadView {
  const { id, name, createdAgo, archived, foldedThrough, firstEventAgo, lastEventAgo, sandbox, harnessState } = fixture;
  const at = (msAgo: number) => timestampFromDate(new Date(ago(msAgo)));
  return threadView(
    {
      threadId: id,
      createdAt: at(createdAgo),
      ...(name === undefined ? {} : { name }),
    },
    {
      projectionEpoch: CONVERSATION_EPOCH,
      foldedThrough,
      ...(firstEventAgo === undefined ? {} : { firstEventAt: at(firstEventAgo) }),
      ...(lastEventAgo === undefined ? {} : { lastEventAt: at(lastEventAgo) }),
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
