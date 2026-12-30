import { streamRegistry } from "../transport/stream_status";

/** Ages every stream's outage, so a scene shows what an outage that long shows. */
export function ageOutage(milliseconds: number): void {
  streamRegistry.now = () => Date.now() + milliseconds;
}
