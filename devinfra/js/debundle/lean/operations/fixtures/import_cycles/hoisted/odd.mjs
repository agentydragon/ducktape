import { log } from "./log.mjs";
import { even } from "./entry.mjs";
export function odd(n) {
  return n === 0 ? false : even(n - 1);
}
log.push(["odd", odd(3)].join(" "));
