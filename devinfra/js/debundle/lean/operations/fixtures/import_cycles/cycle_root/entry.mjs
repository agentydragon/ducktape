import { value, initial } from "./state.mjs";
export function read() {
  return value;
}
export const snapshot = value;
console.log(initial, snapshot);
