import { fromJson } from "@bufbuild/protobuf";
import { timestampMs } from "@bufbuild/protobuf/wkt";

import {
  WatchSubscriptionsResponseSchema,
  type MailboxSubscription,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { HttpError } from "../transport/client";
import { dispatcherSessionPath } from "../transport/session_dispatcher_client";
import { followWatch, WatchStreamError, type WatchHandlers } from "../transport/watch_stream";

/** gRPC codes meaning the Dispatcher has no subscriptions to show: an unknown Session, one without a mailbox, or
 * subscription management disabled (`UNAVAILABLE` while the Notification Service still owns watches). */
const NO_SUBSCRIPTION_CODES: ReadonlySet<number> = new Set([5, 9, 14]);

export type DispatcherSubscriptionState = "pending decision" | "accepted" | "rejected" | "cancelled" | "expired";

/** The Dispatcher pushes no update at expiry; a watch past `expires_at` is expired as of `now`. */
export function dispatcherSubscriptionState(
  subscription: MailboxSubscription,
  now: number
): DispatcherSubscriptionState {
  if (subscription.cancelled) return "cancelled";
  if (subscription.accepted === false) return "rejected";
  if (subscription.expiresAt && timestampMs(subscription.expiresAt) <= now) return "expired";
  return subscription.accepted ? "accepted" : "pending decision";
}

/**
 * A Session's Dispatcher subscriptions from `WatchSubscriptions`: current rows in version order, then changes, each an
 * upsert by `subscription_id`. A reconnect resumes after the last version received. `onNone` reports a Dispatcher with
 * nothing to show; the watch keeps retrying, so enabling subscription management later fills the list.
 */
export function followDispatcherSubscriptions(
  sessionId: string,
  onUpsert: (subscription: MailboxSubscription) => void,
  onNone: () => void,
  onConnection: WatchHandlers["onConnection"]
): () => void {
  let last = BigInt(0);
  return followWatch(() => `${dispatcherSessionPath(sessionId)}/subscriptions:watch?after_version=${last}`, {
    onOpen: () => undefined,
    onConnection,
    onError: (reason) => {
      if (
        (reason instanceof WatchStreamError || reason instanceof HttpError) &&
        reason.code !== undefined &&
        NO_SUBSCRIPTION_CODES.has(reason.code)
      ) {
        last = BigInt(0);
        onNone();
      }
    },
    onFrame: (json) => {
      const { frame } = fromJson(WatchSubscriptionsResponseSchema, json);
      switch (frame.case) {
        case "upsert":
          onUpsert(frame.value);
          last = frame.value.version;
          break;
        case "caughtUp":
          break;
        default:
          throw new Error("Invalid Dispatcher subscription frame");
      }
    },
    initialFrameTimeoutMs: 5000,
  });
}
