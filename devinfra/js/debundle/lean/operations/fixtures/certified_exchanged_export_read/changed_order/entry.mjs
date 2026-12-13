import { phase } from "./prefix.mjs";
export let live = 0;
function writeLive() {
  live = phase;
}
writeLive();
export const moved = live;
export const result = moved;
