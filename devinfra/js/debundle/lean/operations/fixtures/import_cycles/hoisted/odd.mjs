import { even } from "./entry.mjs";
export function odd(n) {
  return n === 0 ? false : even(n - 1);
}
console.log("odd", odd(3));
