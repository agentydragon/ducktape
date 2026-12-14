import { log } from "./log.mjs";
import { value, initial } from "./state.mjs";
export function read() {
  return value;
}
export const snapshot = value;
log.push([initial, snapshot].join(" "));
