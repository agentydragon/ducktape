import { fromJson } from "@bufbuild/protobuf";

import {
  WatchSubscriptionsResponseSchema,
  type Subscription,
} from "../../../notification_service/api/notifications/notifications_pb";
import type { CollectionWatchHandlers, DeltaCollectionFrame } from "../transport/watch_collection";
import { followWatch } from "../transport/watch_stream";

type SubscriptionWatchHandlers = CollectionWatchHandlers<DeltaCollectionFrame<Subscription>>;

/** Follows a Notification Service `WatchSubscriptionsResponse` stream: a snapshot, then changes. */
function followSubscriptions(url: string, handlers: SubscriptionWatchHandlers): () => void {
  return followWatch(url, {
    onOpen: handlers.onOpen,
    onConnection: handlers.onConnection,
    onFrame: (json) => {
      const { frame } = fromJson(WatchSubscriptionsResponseSchema, json);
      switch (frame.case) {
        case "snapshot":
          handlers.onFrame({ case: "snapshot", value: frame.value.subscriptions });
          break;
        case "delta":
          handlers.onFrame({
            case: "delta",
            value: { upserted: frame.value.upserted, removed: frame.value.removedIds },
          });
          break;
        default:
          throw new Error("Invalid subscriptions frame");
      }
    },
    initialFrameTimeoutMs: 5000,
  });
}

/** A Session's subscriptions as the Notification Service watches them. */
export function followNotificationWatch(sessionId: string, handlers: SubscriptionWatchHandlers): () => void {
  return followSubscriptions(
    `/upstream/notifications/v1/sessions/${encodeURIComponent(sessionId)}/subscriptions:watch`,
    handlers
  );
}

/**
 * The provider's source status for Dispatcher subscription IDs, keyed by `Subscription.id`. An ID the provider has not
 * picked up is absent. Its `cancelled`/`expired` describe a scheduling lease, not the watch's lifecycle.
 */
export function followProviderSubscriptionStatus(
  subscriptionIds: readonly string[],
  handlers: SubscriptionWatchHandlers
): () => void {
  const query = new URLSearchParams(subscriptionIds.map((id) => ["subscription_ids", id]));
  return followSubscriptions(`/upstream/notifications/v1/providerSubscriptions:watch?${query}`, handlers);
}
