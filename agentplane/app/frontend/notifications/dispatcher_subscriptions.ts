import { fromJson } from "@bufbuild/protobuf";
import { timestampMs } from "@bufbuild/protobuf/wkt";

import {
  WatchSubscriptionsResponseSchema,
  type MailboxSubscription,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import type { Subscription } from "../../../notification_service/api/notifications/notifications_pb";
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

/** The provider status watch accepts at most this many IDs. */
export const PROVIDER_STATUS_IDS = 64;

/** Whether the provider schedules the watch, so its source status is worth showing. A rejected one has its decision. */
export function hasProviderStatus(state: DispatcherSubscriptionState): boolean {
  return state === "pending decision" || state === "accepted";
}

/**
 * The IDs whose provider status to follow, sorted so that a version bump on a held row leaves the set unchanged: the
 * newest {@link PROVIDER_STATUS_IDS} pending or accepted subscriptions.
 */
export function providerStatusIds(subscriptions: Iterable<MailboxSubscription>, now: number): string[] {
  const newest = [...subscriptions]
    .filter((subscription) => hasProviderStatus(dispatcherSubscriptionState(subscription, now)))
    .sort((a, b) => (a.version > b.version ? -1 : a.version < b.version ? 1 : 0))
    .map((subscription) => subscription.subscriptionId);
  return [...new Set(newest)].slice(0, PROVIDER_STATUS_IDS).sort();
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
  onConnection: WatchHandlers["onConnection"],
  onStatus?: (rows: Subscription[]) => void
): () => void {
  let last = BigInt(0);
  return followWatch(
    () =>
      `${dispatcherSessionPath(sessionId)}/subscriptions:watch?after_version=${last}${onStatus ? "&include_provider_status=true" : ""}`,
    {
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
          case "providerStatus":
            onStatus?.(frame.value.subscriptions);
            break;
          case "caughtUp":
            break;
          default:
            throw new Error("Invalid Dispatcher subscription frame");
        }
      },
      initialFrameTimeoutMs: 5000,
    }
  );
}
