import type { Timestamp } from "@bufbuild/protobuf/wkt";

import {
  SystemComponentState,
  type SystemComponentStatus,
  type WatchJournalStatsResponse,
  type WatchSystemStatusResponse,
} from "../../app/api/app_service_pb";
import { appServiceClient } from "../transport/app_service_client";
import { followConnect } from "../transport/connect";
import type { ValueWatchHandlers } from "../transport/watch_value";

/** A component status whose state is known and whose check time is present. */
export type CheckedComponentStatus = SystemComponentStatus & { checkedAt: Timestamp };

export function checked(response: WatchSystemStatusResponse): CheckedComponentStatus[] {
  return response.components.map((component) => {
    if (component.state !== SystemComponentState.OK && component.state !== SystemComponentState.DOWN)
      throw new Error(`App status returned an unknown system component state (${component.state}).`);
    const checkedAt = component.checkedAt;
    if (checkedAt === undefined) throw new Error("System status omitted a component check time.");
    return { ...component, checkedAt };
  });
}

export function followHealth(handlers: ValueWatchHandlers<CheckedComponentStatus[]>): () => void {
  return followConnect((options) => appServiceClient.watchSystemStatus({}, options), {
    ...handlers,
    onFrame: (frame) => handlers.onValue(checked(frame)),
    initialFrameTimeoutMs: 30000,
    idleTimeoutMs: 45000,
  });
}
export function followJournal(handlers: ValueWatchHandlers<WatchJournalStatsResponse>): () => void {
  return followConnect((options) => appServiceClient.watchJournalStats({}, options), {
    ...handlers,
    onFrame: handlers.onValue,
    initialFrameTimeoutMs: 15000,
  });
}
