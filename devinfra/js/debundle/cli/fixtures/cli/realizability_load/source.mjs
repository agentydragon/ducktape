import { events } from "./events.mjs";
events.order += "source";
export function record() {
  events.order += ":second";
  return events.order;
}
