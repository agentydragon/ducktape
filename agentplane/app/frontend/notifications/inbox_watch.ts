import { followWatch, type WatchHandlers } from "../transport/watch_stream";

/** A Session's subscriptions as the Notification Service watches them: a snapshot, then changes. */
export function followNotificationWatch(sessionId: string, handlers: WatchHandlers): () => void {
  return followWatch(`/upstream/notifications/v1/sessions/${encodeURIComponent(sessionId)}/subscriptions:watch`, {
    ...handlers,
    initialFrameTimeoutMs: 5000,
  });
}
