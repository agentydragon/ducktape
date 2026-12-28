import { streamRegistry, type StreamStatus } from "../transport/stream_status";
import { isoTime, timeAgo } from "./format_time";

/** One line saying how a stream stands: its phase and since when, and why it is not current. */
export function streamDetail({ name, connection, stalled }: StreamStatus): string {
  const since = connection.since;
  const parts = [`${name}: ${connection.phase} since ${timeAgo(since, streamRegistry.now())} (${isoTime(since)})`];
  if (connection.phase === "reconnecting") {
    parts.push(`attempt ${connection.attempt}`);
    if (connection.lastError !== null) parts.push(connection.lastError);
  }
  if (stalled !== null) parts.push(`${stalled}; the server keeps retrying`);
  return parts.join(" · ");
}
