import { timestampFromMs, type Timestamp } from "@bufbuild/protobuf/wkt";

// The visual harness freezes the wall clock before this bundle runs, so relative ages stay put.
export const NOW: number = Date.now();
export const HOUR = 3_600_000;

export function timestampAgo(ms: number): Timestamp {
  return timestampFromMs(NOW - ms);
}

export function ago(ms: number): string {
  return new Date(NOW - ms).toISOString();
}
