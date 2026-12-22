import { timestampMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";

import type { MailboxSubscription } from "../../../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import type { Subscription } from "../../../subscriptions/api/notifications_pb";
import { followConnect } from "../transport/connect";
import { sessionDispatcherClient } from "../transport/session_dispatcher_client";
import type { StreamConnection } from "../transport/stream_reader";

const NO_SUBSCRIPTION_CODES = new Set([Code.NotFound, Code.FailedPrecondition]);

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
 * nothing to show; the watch keeps retrying, so a mailbox created later fills the list.
 */
export function followDispatcherSubscriptions(
  sessionId: string,
  onUpsert: (subscription: MailboxSubscription) => void,
  onNone: () => void,
  onConnection: (connection: StreamConnection) => void,
  onStatus?: (rows: Subscription[]) => void
): () => void {
  let last = 0n;
  return followConnect(
    (options) =>
      sessionDispatcherClient.watchSubscriptions(
        { sessionId, afterVersion: last, includeProviderStatus: onStatus !== undefined },
        options
      ),
    {
      onConnection,
      onError: (reason) => {
        if (reason instanceof ConnectError && NO_SUBSCRIPTION_CODES.has(reason.code)) {
          last = 0n;
          onNone();
        }
      },
      onFrame: ({ frame }) => {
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
