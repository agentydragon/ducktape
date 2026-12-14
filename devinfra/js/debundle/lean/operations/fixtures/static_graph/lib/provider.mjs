function nextValue(value) {
  return value + 3;
}
export let current = 0;
export function advance() {
  current = nextValue(current);
}
import { record } from "../before.mjs";

record("provider ready " + current);
