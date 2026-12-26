import type { Standing, StreamStatus } from "../transport/stream_status";

/** `name` live and current. */
export function liveStream(name: string): StreamStatus {
  return { name, connection: { phase: "live", since: 0 }, stalled: null, standing: "current" };
}

/** `name` reconnecting since `since`, standing as `standing` says. */
export function streamOutage(name: string, standing: Standing, since = 0): StreamStatus {
  return {
    name,
    connection: { phase: "reconnecting", since, attempt: 1, lastError: "fake watch failure" },
    stalled: null,
    standing,
  };
}
