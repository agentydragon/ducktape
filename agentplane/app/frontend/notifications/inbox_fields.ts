/** The `Inbox` fields (proto paths) a reader watches. A watch sends a frame only when one of them changes. */

/** The notification status page, which shows the inbox's whole delivery state including the next scheduled work. */
export const NOTIFICATION_STATUS_FIELDS = [
  "last_cursor",
  "acknowledged",
  "covered",
  "expired_through",
  "retired",
  "delivery_error",
  "latest_notice",
  "delivery",
] as const;
