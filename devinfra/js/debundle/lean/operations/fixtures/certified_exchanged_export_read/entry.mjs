import { phase } from "./prefix.mjs";
export let live = 0;
export const moved = 7;
function readMoved() {
  live = moved + phase;
}
readMoved();
export const result = live;
