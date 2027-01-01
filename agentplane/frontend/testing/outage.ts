import { streamRegistry } from "../transport/stream_status";

/** Ages every stream's outage, so a scene shows what an outage that long shows. */
export function ageOutage(milliseconds: number): void {
  streamRegistry.now = () => Date.now() + milliseconds;
  // The registry judges its streams on reports and on its own timer, which still runs on real time. Any report
  // makes it judge them all again.
  const key = Symbol("ageOutage");
  streamRegistry.report(key, "", { phase: "live", since: Date.now() }, null);
  streamRegistry.remove(key);
}
